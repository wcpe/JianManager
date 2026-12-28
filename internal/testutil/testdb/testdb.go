// Package testdb 给需要完整控制面结构的集成测试提供独立的 SQLite 库。
package testdb

import (
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/wcpe/JianManager/internal/controlplane/database"
)

const pragmas = "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)"

// 只复用迁移完成、关闭所有连接后的字节快照。迁移与跨进程重启测试仍从空库开始。
var schema = sync.OnceValues(func() ([]byte, error) {
	dir, err := os.MkdirTemp("", "jm-schema-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "schema.db")
	db, err := open(path)
	if err != nil {
		return nil, err
	}
	pool, err := db.DB()
	if err != nil {
		return nil, err
	}
	// 关闭最后一个 WAL 连接完成检查点，不能复制仍在写入的主文件。
	migrateErr := database.AutoMigrate(db)
	closeErr := pool.Close()
	if migrateErr != nil {
		return nil, migrateErr
	}
	if closeErr != nil {
		return nil, closeErr
	}
	return os.ReadFile(path)
})

func open(path string) (*gorm.DB, error) {
	return gorm.Open(sqlite.Open("file:"+filepath.ToSlash(path)+pragmas), &gorm.Config{Logger: logger.Discard})
}

// New 保留文件库的写锁等待语义，各测试的事务、序列号、连接池和清理相互独立。
func New(t testing.TB) *gorm.DB {
	t.Helper()
	image, err := schema()
	if err != nil {
		t.Fatalf("初始化测试库结构失败: %v", err)
	}
	path := filepath.Join(t.TempDir(), "test.db")
	if err := os.WriteFile(path, image, 0600); err != nil {
		t.Fatal(err)
	}
	db, err := open(path)
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := pool.Close(); err != nil {
			t.Errorf("关闭测试连接失败: %v", err)
		}
	})
	return db
}
