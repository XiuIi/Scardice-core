package api

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeOverviewStorageFile(t *testing.T, path string, size int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, make([]byte, size), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func resetOverviewStorageCache() {
	overviewStorageCache.at = time.Time{}
	overviewStorageCache.data = overviewStorageInfo{}
}

// seedOverviewDefaultLayout 造一个默认 data 根布局，并在根目录外放一个无关大文件。
func seedOverviewDefaultLayout(t *testing.T) (root, dataDir string) {
	t.Helper()
	root = t.TempDir()
	dataDir = filepath.Join(root, "data")
	writeOverviewStorageFile(t, filepath.Join(dataDir, "default", "data.db"), 100)
	writeOverviewStorageFile(t, filepath.Join(dataDir, "default", "data-logs.db"), 50)
	writeOverviewStorageFile(t, filepath.Join(dataDir, "decks", "coc", "deck.txt"), 10)
	writeOverviewStorageFile(t, filepath.Join(dataDir, "images", "a.png"), 20)
	writeOverviewStorageFile(t, filepath.Join(dataDir, "helpdoc", "coc", "help.txt"), 30)
	writeOverviewStorageFile(t, filepath.Join(root, "unrelated", "big.bin"), 1000)
	return root, dataDir
}

func assertOverviewStorage(t *testing.T, got overviewStorageInfo, wantData, wantDefault, wantDecks, wantImages, wantHelpdoc, wantLogs int64) {
	t.Helper()
	if got.DataBytes != wantData {
		t.Fatalf("DataBytes = %d, want %d", got.DataBytes, wantData)
	}
	if got.DefaultBytes != wantDefault {
		t.Fatalf("DefaultBytes = %d, want %d", got.DefaultBytes, wantDefault)
	}
	if got.DecksBytes != wantDecks {
		t.Fatalf("DecksBytes = %d, want %d", got.DecksBytes, wantDecks)
	}
	if got.ImagesBytes != wantImages {
		t.Fatalf("ImagesBytes = %d, want %d", got.ImagesBytes, wantImages)
	}
	if got.HelpdocBytes != wantHelpdoc {
		t.Fatalf("HelpdocBytes = %d, want %d", got.HelpdocBytes, wantHelpdoc)
	}
	if got.LogsDBBytes != wantLogs {
		t.Fatalf("LogsDBBytes = %d, want %d", got.LogsDBBytes, wantLogs)
	}
}

func TestCollectOverviewStorageDefaultLayout(t *testing.T) {
	_, dataDir := seedOverviewDefaultLayout(t)
	resetOverviewStorageCache()

	got := collectOverviewStorage(filepath.Join(dataDir, "default"))
	if got.DataDir != filepath.Join(dataDir, "default") {
		t.Fatalf("DataDir = %q, want %q", got.DataDir, filepath.Join(dataDir, "default"))
	}
	// 只统计 data 根下的 210 字节，不包含 root/unrelated/big.bin。
	assertOverviewStorage(t, got, 210, 150, 10, 20, 30, 50)
}

func TestCollectOverviewStorageDataDirIsRoot(t *testing.T) {
	_, dataDir := seedOverviewDefaultLayout(t)
	resetOverviewStorageCache()

	got := collectOverviewStorage(dataDir)
	if got.DataDir != dataDir {
		t.Fatalf("DataDir = %q, want %q", got.DataDir, dataDir)
	}
	assertOverviewStorage(t, got, 210, 150, 10, 20, 30, 50)
}

func TestCollectOverviewStorageIndependentDir(t *testing.T) {
	root := t.TempDir()
	custom := filepath.Join(root, "custom")
	writeOverviewStorageFile(t, filepath.Join(custom, "data.db"), 100)
	writeOverviewStorageFile(t, filepath.Join(custom, "data-logs.db"), 40)
	writeOverviewStorageFile(t, filepath.Join(root, "unrelated", "big.bin"), 999)
	resetOverviewStorageCache()

	got := collectOverviewStorage(custom)
	if got.DataDir != custom {
		t.Fatalf("DataDir = %q, want %q", got.DataDir, custom)
	}
	// 独立目录只统计自身，DefaultBytes 与 DataBytes 相等，LogsDBBytes 取当前目录。
	assertOverviewStorage(t, got, 140, 140, 0, 0, 0, 40)
}
