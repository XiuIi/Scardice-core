package service

import (
	"path/filepath"
	"testing"

	gormsqlite "gorm.io/driver/sqlite"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

func TestBackupDatabaseSQLiteSnapshot(t *testing.T) {
	dir := t.TempDir()
	srcPath := filepath.Join(dir, "data.db")
	dstPath := filepath.Join(dir, "snapshot.db")

	db, err := gorm.Open(gormsqlite.Open(srcPath), &gorm.Config{
		Logger: gormlogger.Default.LogMode(gormlogger.Silent),
	})
	if err != nil {
		t.Fatalf("open source db: %v", err)
	}
	if err := db.Exec("CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT)").Error; err != nil {
		t.Fatalf("create table: %v", err)
	}
	if err := db.Exec("INSERT INTO t (v) VALUES (?)", "hello").Error; err != nil {
		t.Fatalf("insert: %v", err)
	}

	if err := BackupDatabase(db, dstPath); err != nil {
		t.Fatalf("BackupDatabase() error = %v", err)
	}

	copyDB, err := gorm.Open(gormsqlite.Open(dstPath), &gorm.Config{
		Logger: gormlogger.Default.LogMode(gormlogger.Silent),
	})
	if err != nil {
		t.Fatalf("open snapshot db: %v", err)
	}
	var got string
	if err := copyDB.Raw("SELECT v FROM t WHERE id = 1").Scan(&got).Error; err != nil {
		t.Fatalf("read snapshot: %v", err)
	}
	if got != "hello" {
		t.Fatalf("snapshot value = %q, want hello", got)
	}
}
