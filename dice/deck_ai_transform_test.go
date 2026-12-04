package dice

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestBuildDeckAIParserUserMessageIncludesSizeAndInfoYaml(t *testing.T) {
	message := buildDeckAIParserUserMessage(DeckAITransformInput{
		Meta: map[string]any{
			"filename": "x.txt",
			"size":     int64(1234),
			"encoding": "UTF-8",
		},
		SourceLines: 2,
		InfoYaml:    "name: 测试牌堆\nauthor: 某人",
		Sample:      "a",
	})
	if !strings.Contains(message, "大小：1234 字节") {
		t.Fatalf("size missing or zero: %s", message)
	}
	if !strings.Contains(message, "info.yaml 摘要") || !strings.Contains(message, "name: 测试牌堆") {
		t.Fatalf("info.yaml summary missing: %s", message)
	}
}

func deckAITestChatResponse(content string) []byte {
	body, _ := json.Marshal(map[string]any{
		"choices": []any{map[string]any{
			"message":       map[string]any{"content": content},
			"finish_reason": "stop",
		}},
		"usage": map[string]any{"prompt_tokens": 1, "completion_tokens": 2},
	})
	return body
}

func newDeckAITestChatServer(t *testing.T, contents ...string) *httptest.Server {
	t.Helper()
	var calls atomic.Int32
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		index := int(calls.Add(1)) - 1
		if index >= len(contents) {
			index = len(contents) - 1
		}
		_, _ = w.Write(deckAITestChatResponse(contents[index]))
	}))
}

func TestTransformDeckParser(t *testing.T) {
	useDeckAISandboxTestSpawn(t)
	parser := `{"code":"function convert(source, meta) { return {\"roll\": source.split(/\\n/).filter(Boolean)}; }","notes":"","detectedFormat":"text","error":""}`
	srv := newDeckAITestChatServer(t, parser)
	defer srv.Close()

	m := NewDeckAIManager(t.TempDir())
	result, err := m.TransformDeck(context.Background(), testDeckAIChatConfig(srv.URL+"/v1", "openai"), DeckAITransformInput{
		Source:      "a\nb",
		Sample:      "a\nb",
		SourceLines: 2,
		Meta:        map[string]any{"filename": "x.txt", "size": 3, "encoding": "UTF-8"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Mode != "parser" || result.Format != "Dice!" {
		t.Fatalf("result = %+v", result)
	}
	if result.Attempts != 1 || result.TokensIn != 1 || result.TokensOut != 2 {
		t.Fatalf("attempts/tokens = %d/%d/%d", result.Attempts, result.TokensIn, result.TokensOut)
	}
	if !strings.Contains(string(result.DeckJSON), `"a"`) || !strings.Contains(string(result.DeckJSON), `"b"`) {
		t.Fatalf("deck = %s", result.DeckJSON)
	}
}

func TestTransformDeckRepairsParser(t *testing.T) {
	useDeckAISandboxTestSpawn(t)
	bad := `{"code":"function convert() { return 42; }","error":""}`
	good := `{"code":"function convert(source, meta) { return {\"roll\": source.split(/\\n/).filter(Boolean)}; }","error":""}`
	srv := newDeckAITestChatServer(t, bad, good)
	defer srv.Close()

	m := NewDeckAIManager(t.TempDir())
	result, err := m.TransformDeck(context.Background(), testDeckAIChatConfig(srv.URL+"/v1", "openai"), DeckAITransformInput{
		Source:      "a\nb",
		Sample:      "a\nb",
		SourceLines: 2,
		Meta:        map[string]any{"filename": "x.txt"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Mode != "parser" || result.Attempts != 2 {
		t.Fatalf("result = %+v", result)
	}
}

func TestTransformDeckDirectFallback(t *testing.T) {
	useDeckAISandboxTestSpawn(t)
	parserFail := `{"code":null,"error":"这种格式无法写解析器"}`
	direct := `{"roll":["a","b"]}`
	srv := newDeckAITestChatServer(t, parserFail, direct)
	defer srv.Close()

	m := NewDeckAIManager(t.TempDir())
	result, err := m.TransformDeck(context.Background(), testDeckAIChatConfig(srv.URL+"/v1", "openai"), DeckAITransformInput{
		Source:      "a\nb",
		Sample:      "a\nb",
		SourceLines: 2,
		Meta:        map[string]any{"filename": "x.txt"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Mode != "direct" || result.Attempts != 2 {
		t.Fatalf("result = %+v", result)
	}
	if !strings.Contains(string(result.DeckJSON), `"roll"`) {
		t.Fatalf("deck = %s", result.DeckJSON)
	}
}

func TestTransformDeckDirectRepair(t *testing.T) {
	useDeckAISandboxTestSpawn(t)
	parserFail := `{"code":null,"error":"无法写解析器"}`
	invalid := `{"roll":"not-an-array"}`
	valid := `{"roll":["a"]}`
	srv := newDeckAITestChatServer(t, parserFail, invalid, valid)
	defer srv.Close()

	m := NewDeckAIManager(t.TempDir())
	result, err := m.TransformDeck(context.Background(), testDeckAIChatConfig(srv.URL+"/v1", "openai"), DeckAITransformInput{
		Source:      "a",
		Sample:      "a",
		SourceLines: 1,
		Meta:        map[string]any{"filename": "x.txt"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Mode != "direct" || result.Attempts != 3 {
		t.Fatalf("result = %+v", result)
	}
}

func TestTransformDeckDirectRequiresSmallSource(t *testing.T) {
	useDeckAISandboxTestSpawn(t)
	parserFail := `{"code":null,"error":"无法写解析器"}`
	srv := newDeckAITestChatServer(t, parserFail)
	defer srv.Close()

	source := strings.Repeat("x", deckAIDirectSourceMax+1)
	m := NewDeckAIManager(t.TempDir())
	_, err := m.TransformDeck(context.Background(), testDeckAIChatConfig(srv.URL+"/v1", "openai"), DeckAITransformInput{
		Source:      source,
		Sample:      source[:1024],
		SourceLines: 10,
		Meta:        map[string]any{"filename": "big.txt"},
	})
	if err == nil || !strings.Contains(err.Error(), "超过 32KB") {
		t.Fatalf("err = %v", err)
	}
}

func TestTransformDeckSameCodeStops(t *testing.T) {
	useDeckAISandboxTestSpawn(t)
	bad := `{"code":"function convert() { return 42; }","error":""}`
	direct := `{"roll":["a"]}`
	srv := newDeckAITestChatServer(t, bad, bad, direct)
	defer srv.Close()

	m := NewDeckAIManager(t.TempDir())
	result, err := m.TransformDeck(context.Background(), testDeckAIChatConfig(srv.URL+"/v1", "openai"), DeckAITransformInput{
		Source:      "a",
		Sample:      "a",
		SourceLines: 1,
		Meta:        map[string]any{"filename": "x.txt"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Mode != "direct" {
		t.Fatalf("result = %+v", result)
	}
}

func TestExtractDeckAIJSON(t *testing.T) {
	cases := []struct {
		input string
		want  string
	}{
		{`{"a":1}`, `{"a":1}`},
		{"```json\n{\"a\":1}\n```", `{"a":1}`},
		{"说明文字 {\"a\":1} 结尾", `{"a":1}`},
	}
	for _, tt := range cases {
		got, err := extractDeckAIJSON(tt.input)
		if err != nil {
			t.Fatalf("%q: %v", tt.input, err)
		}
		if got != tt.want {
			t.Fatalf("%q: got %q, want %q", tt.input, got, tt.want)
		}
	}
	if _, err := extractDeckAIJSON("没有 JSON"); err == nil {
		t.Fatal("missing JSON should fail")
	}
}

func TestBuildDeckAISample(t *testing.T) {
	short := "hello"
	if got := BuildDeckAISample(short, 32); got != short {
		t.Fatalf("short sample changed: %q", got)
	}
	long := strings.Repeat("牌", 20000)
	got := BuildDeckAISample(long, 32)
	if len(got) > 33*1024 {
		t.Fatalf("sample too large: %d", len(got))
	}
	if !strings.Contains(got, "中间省略") {
		t.Fatal("long sample should contain omission marker")
	}
}
