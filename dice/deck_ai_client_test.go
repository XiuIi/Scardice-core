package dice

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func newTestDeckAIProvider(t *testing.T, m *DeckAIManager, baseURL, key, format string) string {
	t.Helper()
	view, err := m.UpsertProvider(DeckAIProviderInput{
		Name:       "test",
		BaseURL:    baseURL,
		APIKey:     key,
		APIFormat:  format,
		TimeoutSec: 20,
	})
	if err != nil {
		t.Fatalf("upsert provider: %v", err)
	}
	return view.Providers[0].ID
}

func TestFetchModelsOpenAIAndCache(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/v1/models" {
			t.Errorf("path = %s, want /v1/models", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer sk-test" {
			t.Errorf("authorization = %q", got)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]string{
				{"id": "b-model"},
				{"id": "a-model"},
				{"id": "a-model"},
				{"id": "bad\nmodel"},
			},
		})
	}))
	defer srv.Close()

	m := NewDeckAIManager(t.TempDir())
	pid := newTestDeckAIProvider(t, m, srv.URL+"/v1", "sk-test", "openai")

	result, err := m.FetchModels(pid, true)
	if err != nil {
		t.Fatal(err)
	}
	if result.Cached {
		t.Fatal("first fetch should not be cached")
	}
	want := []string{"a-model", "b-model"}
	if len(result.Items) != len(want) {
		t.Fatalf("items = %v, want %v", result.Items, want)
	}
	for i := range want {
		if result.Items[i] != want[i] {
			t.Fatalf("items = %v, want %v", result.Items, want)
		}
	}

	cached, err := m.FetchModels(pid, false)
	if err != nil {
		t.Fatal(err)
	}
	if !cached.Cached {
		t.Fatal("second fetch should use cache")
	}
	if calls.Load() != 1 {
		t.Fatalf("server calls = %d, want 1", calls.Load())
	}
}

func TestFetchModelsAnthropicHeaders(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("x-api-key"); got != "sk-ant" {
			t.Errorf("x-api-key = %q", got)
		}
		if got := r.Header.Get("anthropic-version"); got == "" {
			t.Error("anthropic-version missing")
		}
		if got := r.Header.Get("Authorization"); got != "" {
			t.Errorf("unexpected Authorization header %q", got)
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"claude-3-5-sonnet"}]}`))
	}))
	defer srv.Close()

	m := NewDeckAIManager(t.TempDir())
	pid := newTestDeckAIProvider(t, m, srv.URL, "sk-ant", "anthropic")
	result, err := m.FetchModels(pid, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 1 || result.Items[0] != "claude-3-5-sonnet" {
		t.Fatalf("items = %v", result.Items)
	}
}

func TestFetchModelsLocalWithoutKey(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "" {
			t.Errorf("local provider should not send Authorization, got %q", got)
		}
		_, _ = w.Write([]byte(`{"models":[{"name":"llama3"}]}`))
	}))
	defer srv.Close()

	m := NewDeckAIManager(t.TempDir())
	pid := newTestDeckAIProvider(t, m, srv.URL+"/v1", "", "openai")
	result, err := m.FetchModels(pid, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 1 || result.Items[0] != "llama3" {
		t.Fatalf("items = %v", result.Items)
	}
}

func TestFetchModelsFailureKeepsOldCache(t *testing.T) {
	var fail atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail.Load() {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"m1"}]}`))
	}))
	defer srv.Close()

	m := NewDeckAIManager(t.TempDir())
	pid := newTestDeckAIProvider(t, m, srv.URL+"/v1", "k", "openai")
	if _, err := m.FetchModels(pid, true); err != nil {
		t.Fatal(err)
	}

	fail.Store(true)
	if _, err := m.FetchModels(pid, true); err == nil {
		t.Fatal("refresh should fail")
	}
	cached, err := m.FetchModels(pid, false)
	if err != nil {
		t.Fatal(err)
	}
	if !cached.Cached || len(cached.Items) != 1 || cached.Items[0] != "m1" {
		t.Fatalf("old cache lost after failure: %+v", cached)
	}
}

func TestFetchModelsRejectsOversizedBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"id":"` + strings.Repeat("x", deckAIModelsMaxBody) + `"}]}`))
	}))
	defer srv.Close()

	m := NewDeckAIManager(t.TempDir())
	pid := newTestDeckAIProvider(t, m, srv.URL+"/v1", "k", "openai")
	if _, err := m.FetchModels(pid, true); err == nil {
		t.Fatal("oversized response must fail")
	}
}

func TestFetchModelsUnauthorizedMessage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "invalid key sk-secret", http.StatusUnauthorized)
	}))
	defer srv.Close()

	m := NewDeckAIManager(t.TempDir())
	pid := newTestDeckAIProvider(t, m, srv.URL+"/v1", "sk-secret", "openai")
	_, err := m.FetchModels(pid, true)
	if err == nil {
		t.Fatal("401 must fail")
	}
	if strings.Contains(err.Error(), "sk-secret") {
		t.Fatal("error message leaked api key")
	}
}
