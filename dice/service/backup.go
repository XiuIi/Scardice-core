package service

import (
	"errors"
	"strings"

	"gorm.io/gorm"
)

// ErrBackupUnsupported 表示当前数据库后端不支持本地快照备份。
var ErrBackupUnsupported = errors.New("当前数据库后端不支持本地快照备份")

// Vacuum 执行数据库的 vacuum 操作
func Vacuum(db *gorm.DB, path string) error {
	// 检查数据库驱动是否为 SQLite
	if !strings.Contains(db.Name(), "sqlite") {
		return nil
	}

	// 使用 GORM 执行 vacuum 操作，并将数据库保存到指定路径
	err := db.Exec("VACUUM INTO ?", path).Error
	return err // 返回错误
}

// BackupDatabase 把 SQLite 数据库导出为一个一致性快照。
// 非 SQLite 后端返回 ErrBackupUnsupported，由调用方决定备份失败，
// 不能静默生成一个缺少用户数据的 zip。
func BackupDatabase(db *gorm.DB, path string) error {
	if db == nil {
		return errors.New("数据库未初始化")
	}
	if !strings.Contains(db.Name(), "sqlite") {
		return ErrBackupUnsupported
	}
	return Vacuum(db, path)
}

// FlushWAL 执行 WAL 日志的检查点和内存收缩
// TODO: 在确认备份逻辑后删除该函数并收归到engine内，由engine统一做备份
func FlushWAL(db *gorm.DB) error {
	// 检查数据库驱动是否为 SQLite
	if !strings.Contains(db.Name(), "sqlite") {
		return nil
	}

	// 执行 WAL 检查点操作
	if err := db.Exec("PRAGMA wal_checkpoint(TRUNCATE);").Error; err != nil {
		return err // 返回错误
	}
	// 执行内存收缩操作
	err := db.Exec("PRAGMA shrink_memory;").Error
	return err // 返回错误
}
