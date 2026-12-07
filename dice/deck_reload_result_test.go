package dice

import (
	"os"
	"path/filepath"
	"testing"

	"go.uber.org/zap"
)

func TestDeckReloadCountsParseFailure(t *testing.T) {
	root := switchToTempWorkdir(t)
	decksDir := filepath.Join(root, "data", "decks")
	if err := os.MkdirAll(decksDir, 0o755); err != nil {
		t.Fatalf("mkdir decks dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(decksDir, "good.json"), []byte(`{"_title":["good"],"table":["alpha"]}`), 0o644); err != nil {
		t.Fatalf("write good deck: %v", err)
	}
	if err := os.WriteFile(filepath.Join(decksDir, "bad.json"), []byte(`{"_title":["bad"],"table":`), 0o644); err != nil {
		t.Fatalf("write bad deck: %v", err)
	}

	d := &Dice{Logger: zap.NewNop().Sugar()}
	result := DeckReload(d)

	if result.Skipped {
		t.Fatal("首次重载不应被跳过")
	}
	if result.Failures != 1 {
		t.Fatalf("Failures = %d, want 1", result.Failures)
	}
	if result.OK() {
		t.Fatal("存在解析失败时 OK() 应为 false")
	}
	if len(d.DeckList) != 2 {
		t.Fatalf("DeckList 数量 = %d, want 2", len(d.DeckList))
	}
}

func TestDeckReloadSucceedsWithoutFailures(t *testing.T) {
	root := switchToTempWorkdir(t)
	decksDir := filepath.Join(root, "data", "decks")
	if err := os.MkdirAll(decksDir, 0o755); err != nil {
		t.Fatalf("mkdir decks dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(decksDir, "good.json"), []byte(`{"_title":["good"],"table":["alpha"]}`), 0o644); err != nil {
		t.Fatalf("write good deck: %v", err)
	}

	d := &Dice{Logger: zap.NewNop().Sugar()}
	result := DeckReload(d)

	if !result.OK() {
		t.Fatalf("重载结果 = %+v, want OK", result)
	}
}

func TestDeckReloadSkipsWhenAlreadyLoading(t *testing.T) {
	d := &Dice{Logger: zap.NewNop().Sugar()}
	d.IsDeckLoading.Store(true)
	defer d.IsDeckLoading.Store(false)

	result := DeckReload(d)
	if !result.Skipped {
		t.Fatalf("重载结果 = %+v, want Skipped", result)
	}
	if result.OK() {
		t.Fatal("跳过的重载不应视为成功")
	}
}
