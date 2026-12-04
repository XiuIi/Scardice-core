package dice

import (
	"context"
	"os"
	"strings"
	"testing"
)

func TestDeckAISandboxHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_DECK_AI_SANDBOX_HELPER") != "1" {
		return
	}
	os.Exit(RunDeckAISandboxChild(os.Stdin, os.Stdout, os.Stderr))
}

func useDeckAISandboxTestSpawn(t *testing.T) {
	t.Helper()
	old := deckAISandboxSpawn
	deckAISandboxSpawn = func() (string, []string, []string, error) {
		return os.Args[0],
			[]string{"-test.run=TestDeckAISandboxHelperProcess"},
			[]string{"GO_WANT_DECK_AI_SANDBOX_HELPER=1"},
			nil
	}
	t.Cleanup(func() {
		deckAISandboxSpawn = old
	})
}

func runDeckAISandboxTest(t *testing.T, code, source string, limits DeckAISandboxLimits) (*DeckAISandboxOutput, error) {
	t.Helper()
	useDeckAISandboxTestSpawn(t)
	return RunDeckAISandbox(context.Background(), DeckAISandboxInput{
		Code:   code,
		Source: source,
		Meta:   map[string]any{"filename": "test.txt"},
		Limits: limits,
	})
}

func TestDeckAISandboxOK(t *testing.T) {
	out, err := runDeckAISandboxTest(t,
		`function convert(source, meta) { return {"roll": source.split("\n")}; }`,
		"a\nb", DeckAISandboxLimits{TimeoutMS: 2000})
	if err != nil {
		t.Fatal(err)
	}
	if !out.OK || out.Error != "" {
		t.Fatalf("output = %+v", out)
	}
	list, ok := out.Deck["roll"].([]any)
	if !ok || len(list) != 2 {
		t.Fatalf("deck = %+v", out.Deck)
	}
}

func TestDeckAISandboxTimeout(t *testing.T) {
	out, err := runDeckAISandboxTest(t,
		`function convert() { while (true) {} }`,
		"x", DeckAISandboxLimits{TimeoutMS: 200})
	if err != nil {
		t.Fatal(err)
	}
	if out.OK || !strings.Contains(out.Error, "超时") {
		t.Fatalf("output = %+v", out)
	}
}

func TestDeckAISandboxSyntaxError(t *testing.T) {
	out, err := runDeckAISandboxTest(t, `function convert( {`, "x", DeckAISandboxLimits{TimeoutMS: 2000})
	if err != nil {
		t.Fatal(err)
	}
	if out.OK || !strings.Contains(out.Error, "执行失败") {
		t.Fatalf("output = %+v", out)
	}
}

func TestDeckAISandboxNonObjectRejected(t *testing.T) {
	out, err := runDeckAISandboxTest(t, `function convert() { return 42; }`, "x", DeckAISandboxLimits{TimeoutMS: 2000})
	if err != nil {
		t.Fatal(err)
	}
	if out.OK || !strings.Contains(out.Error, "不是 JSON 对象") {
		t.Fatalf("output = %+v", out)
	}
}

func TestDeckAISandboxFunctionRejected(t *testing.T) {
	out, err := runDeckAISandboxTest(t, `function convert() { return function() {}; }`, "x", DeckAISandboxLimits{TimeoutMS: 2000})
	if err != nil {
		t.Fatal(err)
	}
	if out.OK || !strings.Contains(out.Error, "没有返回对象") {
		t.Fatalf("output = %+v", out)
	}
}

func TestDeckAISandboxPromiseRejected(t *testing.T) {
	out, err := runDeckAISandboxTest(t, `function convert() { return Promise.resolve({}); }`, "x", DeckAISandboxLimits{TimeoutMS: 2000})
	if err != nil {
		t.Fatal(err)
	}
	if out.OK || !strings.Contains(out.Error, "Promise") {
		t.Fatalf("output = %+v", out)
	}
}

func TestDeckAISandboxCircularRejected(t *testing.T) {
	out, err := runDeckAISandboxTest(t,
		`function convert() { const a = {}; a.self = a; return a; }`,
		"x", DeckAISandboxLimits{TimeoutMS: 2000})
	if err != nil {
		t.Fatal(err)
	}
	if out.OK || !strings.Contains(out.Error, "无法序列化") {
		t.Fatalf("output = %+v", out)
	}
}

func TestDeckAISandboxConsoleCollected(t *testing.T) {
	out, err := runDeckAISandboxTest(t,
		`function convert() { console.log("hello", "sandbox"); return {"a": ["1"]}; }`,
		"x", DeckAISandboxLimits{TimeoutMS: 2000})
	if err != nil {
		t.Fatal(err)
	}
	if !out.OK {
		t.Fatalf("output = %+v", out)
	}
	if len(out.Logs) != 1 || !strings.Contains(out.Logs[0], "hello sandbox") {
		t.Fatalf("logs = %v", out.Logs)
	}
}

func TestDeckAISandboxRequireUnavailable(t *testing.T) {
	out, err := runDeckAISandboxTest(t, `function convert() { require("fs"); return {}; }`, "x", DeckAISandboxLimits{TimeoutMS: 2000})
	if err != nil {
		t.Fatal(err)
	}
	if out.OK || !strings.Contains(out.Error, "require") {
		t.Fatalf("output = %+v", out)
	}
}

func TestDeckAISandboxOutputLimit(t *testing.T) {
	out, err := runDeckAISandboxTest(t,
		`function convert() { return {"a": ["x".repeat(5000)]}; }`,
		"x", DeckAISandboxLimits{MaxOutputBytes: 1000, TimeoutMS: 2000})
	if err != nil {
		t.Fatal(err)
	}
	if out.OK || !strings.Contains(out.Error, "输出超过") {
		t.Fatalf("output = %+v", out)
	}
}

func TestDeckAISandboxInputLimits(t *testing.T) {
	useDeckAISandboxTestSpawn(t)
	if _, err := RunDeckAISandbox(context.Background(), DeckAISandboxInput{
		Code:   strings.Repeat("x", deckAISandboxMaxCodeBytes+1),
		Source: "x",
	}); err == nil {
		t.Fatal("oversized code must be rejected")
	}
	if _, err := RunDeckAISandbox(context.Background(), DeckAISandboxInput{
		Code:   "function convert() { return {}; }",
		Source: strings.Repeat("x", deckAISandboxMaxSource+1),
	}); err == nil {
		t.Fatal("oversized source must be rejected")
	}
}
