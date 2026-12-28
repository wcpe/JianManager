// Package memdb 为控制面测试创建独立的 SQLite 内存库。
package memdb

import (
	"fmt"
	"sync/atomic"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

var sequence atomic.Uint64

// DSN 只在同一连接池内共享数据。不能用测试名作库名，同一进程多轮执行时测试名会重用。
func DSN() string {
	return fmt.Sprintf("file:jm_test_%d?mode=memory&cache=shared&_pragma=busy_timeout(5000)", sequence.Add(1))
}

// Open 每次创建一份空库。迁移和数据准备由测试决定。
func Open(t testing.TB, opts ...gorm.Option) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(DSN()), opts...)
	if err != nil {
		t.Fatalf("打开测试内存库失败: %v", err)
	}
	CloseAfterTest(t, db)
	return db
}

// CloseAfterTest 也适用于经生产构造函数打开的测试库。
func CloseAfterTest(t testing.TB, db *gorm.DB) {
	t.Helper()
	pool, err := db.DB()
	if err != nil {
		t.Fatalf("获取测试库连接池失败: %v", err)
	}
	t.Cleanup(func() {
		if err := pool.Close(); err != nil {
			t.Errorf("关闭测试库连接池失败: %v", err)
		}
	})
}
