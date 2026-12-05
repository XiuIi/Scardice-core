package dice

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func testDeckAIChatConfig(baseURL, format string) *DeckAIResolvedConfig {
	return &DeckAIResolvedConfig{
		ProviderID:   "p_test",
		ProviderName: "test",
		BaseURL:      baseURL,
		APIKey:       "sk-test",
		APIFormat:    format,
		Timeout:      5 * time.Second,
		PresetID:     "m_test",
		PresetLabel:  "test",
		Model:        "test-model",
	}
}

func TestDeckAIChatOpenAI(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("path = %s", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer sk-test" {
			t.Errorf("authorization = %q", got)
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode body: %v", err)
		}
		if body["model"] != "test-model" {
			t.Errorf("model = %v", body["model"])
		}
		if body["temperature"] != float64(0) {
			t.Errorf("temperature = %v, want 0", body["temperature"])
		}
		messages, _ := body["messages"].([]any)
		if len(messages) != 2 {
			t.Errorf("messages = %d, want 2", len(messages))
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"hello"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":20}}`))
	}))
	defer srv.Close()

	m := NewDeckAIManager(t.TempDir())
	result, err := m.DeckAIChat(context.Background(), testDeckAIChatConfig(srv.URL+"/v1", "openai"), "sys", "user", 100)
	if err != nil {
		t.Fatal(err)
	}
	if result.Content != "hello" || result.TokensIn != 10 || result.TokensOut != 20 {
		t.Fatalf("result = %+v", result)
	}
}

func TestDeckAIChatAnthropic(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" {
			t.Errorf("path = %s", r.URL.Path)
		}
		if got := r.Header.Get("x-api-key"); got != "sk-test" {
			t.Errorf("x-api-key = %q", got)
		}
		if got := r.Header.Get("anthropic-version"); got == "" {
			t.Error("anthropic-version missing")
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode body: %v", err)
		}
		if body["system"] != "sys" {
			t.Errorf("system = %v", body["system"])
		}
		messages, _ := body["messages"].([]any)
		if len(messages) != 1 {
			t.Errorf("messages = %d, want 1", len(messages))
		}
		_, _ = w.Write([]byte(`{"content":[{"type":"text","text":"hello"}],"stop_reason":"end_turn","usage":{"input_tokens":10,"output_tokens":20}}`))
	}))
	defer srv.Close()

	m := NewDeckAIManager(t.TempDir())
	result, err := m.DeckAIChat(context.Background(), testDeckAIChatConfig(srv.URL+"/v1", "anthropic"), "sys", "user", 100)
	if err != nil {
		t.Fatal(err)
	}
	if result.Content != "hello" || result.TokensIn != 10 {
		t.Fatalf("result = %+v", result)
	}
}

func TestDeckAIChatUnauthorizedNoRetry(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.Error(w, "invalid key sk-secret", http.StatusUnauthorized)
	}))
	defer srv.Close()

	m := NewDeckAIManager(t.TempDir())
	_, err := m.DeckAIChat(context.Background(), testDeckAIChatConfig(srv.URL+"/v1", "openai"), "sys", "user", 100)
	if err == nil {
		t.Fatal("401 must fail")
	}
	if strings.Contains(err.Error(), "sk-secret") {
		t.Fatal("error leaked api key")
	}
	if calls.Load() != 1 {
		t.Fatalf("401 retried: calls = %d", calls.Load())
	}
}

func TestDeckAIChatServerErrorRetriesOnce(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"ok"},"finish_reason":"stop"}]}`))
	}))
	defer srv.Close()

	m := NewDeckAIManager(t.TempDir())
	result, err := m.DeckAIChat(context.Background(), testDeckAIChatConfig(srv.URL+"/v1", "openai"), "sys", "user", 100)
	if err != nil {
		t.Fatal(err)
	}
	if result.Content != "ok" || calls.Load() != 2 {
		t.Fatalf("content = %q calls = %d", result.Content, calls.Load())
	}
}

func TestDeckAIChatTemperatureFallback(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		call := calls.Add(1)
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if call == 1 {
			if _, ok := body["temperature"]; !ok {
				t.Error("first request should include temperature")
			}
			http.Error(w, "temperature is not supported", http.StatusBadRequest)
			return
		}
		if _, ok := body["temperature"]; ok {
			t.Error("fallback request must not include temperature")
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"ok"},"finish_reason":"stop"}]}`))
	}))
	defer srv.Close()

	m := NewDeckAIManager(t.TempDir())
	result, err := m.DeckAIChat(context.Background(), testDeckAIChatConfig(srv.URL+"/v1", "openai"), "sys", "user", 100)
	if err != nil {
		t.Fatal(err)
	}
	if result.Content != "ok" || calls.Load() != 2 {
		t.Fatalf("content = %q calls = %d", result.Content, calls.Load())
	}
}

func TestDeckAIChatLengthTruncationRejected(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"partial"},"finish_reason":"length"}]}`))
	}))
	defer srv.Close()

	m := NewDeckAIManager(t.TempDir())
	_, err := m.DeckAIChat(context.Background(), testDeckAIChatConfig(srv.URL+"/v1", "openai"), "sys", "user", 100)
	if err == nil || !strings.Contains(err.Error(), "截断") {
		t.Fatalf("length finish should fail, got %v", err)
	}
}

func TestDeckAIChatTokenLimitFallback(t *testing.T) {
	var calls atomic.Int32
	var mu sync.Mutex
	var sent []int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		if value, ok := body["max_tokens"].(float64); ok {
			sent = append(sent, int(value))
		}
		mu.Unlock()
		if calls.Add(1) == 1 {
			http.Error(w, "max_tokens is too large for this model", http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"ok"},"finish_reason":"stop"}]}`))
	}))
	defer srv.Close()

	m := NewDeckAIManager(t.TempDir())
	result, err := m.DeckAIChat(context.Background(), testDeckAIChatConfig(srv.URL+"/v1", "openai"), "sys", "user", 16384)
	if err != nil {
		t.Fatal(err)
	}
	if result.Content != "ok" {
		t.Fatalf("content = %q", result.Content)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(sent) != 2 || sent[0] != 16384 || sent[1] != 8192 {
		t.Fatalf("max_tokens sequence = %v, want [16384 8192]", sent)
	}
}

func TestDeckAIChatCompletionTokensFallback(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		switch calls.Add(1) {
		case 1:
			if _, ok := body["max_tokens"]; !ok {
				t.Error("first request should use max_tokens")
			}
			http.Error(w, "Unsupported parameter: 'max_tokens' is not supported with this model. Use 'max_completion_tokens' instead.", http.StatusBadRequest)
		default:
			if _, ok := body["max_completion_tokens"]; !ok {
				t.Error("fallback request should use max_completion_tokens")
			}
			if _, ok := body["max_tokens"]; ok {
				t.Error("fallback request must not use max_tokens")
			}
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"ok"},"finish_reason":"stop"}]}`))
		}
	}))
	defer srv.Close()

	m := NewDeckAIManager(t.TempDir())
	result, err := m.DeckAIChat(context.Background(), testDeckAIChatConfig(srv.URL+"/v1", "openai"), "sys", "user", 16384)
	if err != nil {
		t.Fatal(err)
	}
	if result.Content != "ok" {
		t.Fatalf("content = %q", result.Content)
	}
}

func TestDeckAIChatCancelledNotRetried(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	m := NewDeckAIManager(t.TempDir())
	_, err := m.DeckAIChat(ctx, testDeckAIChatConfig(srv.URL+"/v1", "openai"), "sys", "user", 100)
	if err == nil {
		t.Fatal("cancel should fail")
	}
	if calls.Load() != 1 {
		t.Fatalf("cancelled request retried: calls = %d", calls.Load())
	}
}
