//nolint:testpackage
package dice

import (
	"archive/zip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.uber.org/zap"
)

func TestCleanupStaleBackupTempFiles(t *testing.T) {
	t.Chdir(t.TempDir())

	if err := os.MkdirAll(BackupDir, 0o755); err != nil {
		t.Fatalf("MkdirAll(%s) error = %v", BackupDir, err)
	}

	oldPart := filepath.Join(BackupDir, "bak_old.zip"+BackupTempSuffix)
	freshPart := filepath.Join(BackupDir, "bak_new.zip"+BackupTempSuffix)
	finalFile := filepath.Join(BackupDir, "bak_done.zip")
	for _, path := range []string{oldPart, freshPart, finalFile} {
		if err := os.WriteFile(path, []byte("test"), 0o644); err != nil {
			t.Fatalf("WriteFile(%s) error = %v", path, err)
		}
	}
	oldTime := time.Now().Add(-25 * time.Hour)
	if err := os.Chtimes(oldPart, oldTime, oldTime); err != nil {
		t.Fatalf("Chtimes(%s) error = %v", oldPart, err)
	}

	cleanupStaleBackupTempFiles()

	if _, err := os.Stat(oldPart); !os.IsNotExist(err) {
		t.Fatalf("old temp file %s should be removed, err = %v", oldPart, err)
	}
	for _, path := range []string{freshPart, finalFile} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("%s should be kept, err = %v", path, err)
		}
	}
}

func TestBackupCleanRejectsNonPositiveKeepCount(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.MkdirAll(BackupDir, 0o755); err != nil {
		t.Fatalf("MkdirAll(%s) error = %v", BackupDir, err)
	}
	backupName := "bak_261130_120000_r0_00000000.zip"
	for _, name := range []string{backupName, "notes.txt"} {
		if err := os.WriteFile(filepath.Join(BackupDir, name), []byte("test"), 0o644); err != nil {
			t.Fatalf("WriteFile(%s) error = %v", name, err)
		}
	}

	dm := &DiceManager{BackupCleanStrategy: BackupCleanStrategyByCount, BackupCleanKeepCount: 0}
	if err := dm.BackupClean(false); err == nil {
		t.Fatal("BackupClean() should reject non-positive KeepCount")
	}
	for _, name := range []string{backupName, "notes.txt"} {
		if _, err := os.Stat(filepath.Join(BackupDir, name)); err != nil {
			t.Fatalf("%s should be kept, err = %v", name, err)
		}
	}
}

func TestBackupCleanOnlyDeletesBackupFiles(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.MkdirAll(BackupDir, 0o755); err != nil {
		t.Fatalf("MkdirAll(%s) error = %v", BackupDir, err)
	}
	names := []string{
		"bak_261130_120000_r0_00000000.zip",
		"bak_261130_120001_r0_00000000.zip",
		"notes.txt",
	}
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(BackupDir, name), []byte("test"), 0o644); err != nil {
			t.Fatalf("WriteFile(%s) error = %v", name, err)
		}
	}

	dm := &DiceManager{BackupCleanStrategy: BackupCleanStrategyByCount, BackupCleanKeepCount: 1}
	if err := dm.BackupClean(false); err != nil {
		t.Fatalf("BackupClean() error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(BackupDir, "notes.txt")); err != nil {
		t.Fatalf("non-backup file should be kept, err = %v", err)
	}
}

func TestBackupIncludesDatabaseSnapshot(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.MkdirAll("data", 0o755); err != nil {
		t.Fatalf("MkdirAll(data) error = %v", err)
	}
	if err := os.WriteFile(filepath.Join("data", "dice.yaml"), []byte("test: true\n"), 0o600); err != nil {
		t.Fatalf("WriteFile(dice.yaml) error = %v", err)
	}
	mockDB, err := newMockDatabaseOperator(filepath.Join("data", "source.db"))
	if err != nil {
		t.Fatalf("newMockDatabaseOperator() error = %v", err)
	}
	t.Cleanup(mockDB.Close)
	if err := mockDB.db.Exec("CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT)").Error; err != nil {
		t.Fatalf("create table: %v", err)
	}
	if err := mockDB.db.Exec("INSERT INTO t (v) VALUES (?)", "snapshot").Error; err != nil {
		t.Fatalf("insert: %v", err)
	}

	dm := &DiceManager{}
	d := &Dice{
		BaseConfig: BaseConfig{DataDir: "data", Name: "test"},
		DBOperator: mockDB,
		ImSession:  &IMSession{},
		Logger:     zap.NewNop().Sugar(),
	}
	d.Parent = dm
	dm.Dice = []*Dice{d}

	path, err := dm.Backup(BackupSelectionBasic, false)
	if err != nil {
		t.Fatalf("Backup() error = %v", err)
	}
	zr, err := zip.OpenReader(path)
	if err != nil {
		t.Fatalf("zip.OpenReader() error = %v", err)
	}
	defer zr.Close()

	found := map[string]bool{}
	for _, f := range zr.File {
		found[f.Name] = true
	}
	for _, want := range []string{"data/data.db", "data/data-logs.db"} {
		if !found[want] {
			t.Fatalf("backup missing %s, entries=%v", want, found)
		}
	}
}

func TestBackupFailsWhenRequiredConfigMissing(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.MkdirAll("data", 0o755); err != nil {
		t.Fatalf("MkdirAll(data) error = %v", err)
	}
	mockDB, err := newMockDatabaseOperator(filepath.Join("data", "source.db"))
	if err != nil {
		t.Fatalf("newMockDatabaseOperator() error = %v", err)
	}
	t.Cleanup(mockDB.Close)

	dm := &DiceManager{}
	d := &Dice{
		BaseConfig: BaseConfig{DataDir: "data", Name: "test"},
		DBOperator: mockDB,
		ImSession:  &IMSession{},
		Logger:     zap.NewNop().Sugar(),
	}
	d.Parent = dm
	dm.Dice = []*Dice{d}

	if _, err := dm.Backup(BackupSelectionBasic, false); err == nil {
		t.Fatal("Backup() should fail when data/dice.yaml is missing")
	}
	entries, err := os.ReadDir(BackupDir)
	if err != nil {
		t.Fatalf("ReadDir(%s) error = %v", BackupDir, err)
	}
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".zip") {
			t.Fatalf("failed backup should not leave a final zip: %s", entry.Name())
		}
	}
}

func TestBackupIncludesTypeScriptScripts(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.MkdirAll(filepath.Join("data", "scripts"), 0o755); err != nil {
		t.Fatalf("MkdirAll(scripts) error = %v", err)
	}
	if err := os.WriteFile(filepath.Join("data", "dice.yaml"), []byte("test: true\n"), 0o600); err != nil {
		t.Fatalf("WriteFile(dice.yaml) error = %v", err)
	}
	if err := os.WriteFile(filepath.Join("data", "scripts", "demo.ts"), []byte("export const a = 1;\n"), 0o644); err != nil {
		t.Fatalf("WriteFile(demo.ts) error = %v", err)
	}
	mockDB, err := newMockDatabaseOperator(filepath.Join("data", "source.db"))
	if err != nil {
		t.Fatalf("newMockDatabaseOperator() error = %v", err)
	}
	t.Cleanup(mockDB.Close)

	dm := &DiceManager{}
	d := &Dice{
		BaseConfig: BaseConfig{DataDir: "data", Name: "test"},
		DBOperator: mockDB,
		ImSession:  &IMSession{},
		Logger:     zap.NewNop().Sugar(),
	}
	d.Parent = dm
	dm.Dice = []*Dice{d}

	path, err := dm.Backup(BackupSelectionJS, false)
	if err != nil {
		t.Fatalf("Backup() error = %v", err)
	}
	zr, err := zip.OpenReader(path)
	if err != nil {
		t.Fatalf("zip.OpenReader() error = %v", err)
	}
	defer zr.Close()

	found := false
	for _, f := range zr.File {
		if f.Name == "data/scripts/demo.ts" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("backup missing TypeScript script, entries=%v", zr.File)
	}
}
