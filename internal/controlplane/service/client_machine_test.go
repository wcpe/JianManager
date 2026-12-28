package service

import (
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

func newClientMachineDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := "file:" + t.Name() + "?mode=memory&cache=shared"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	// 关闭底层连接：共享内存库在最后一个连接关闭后才释放。不关就长期占着句柄，
	// 整包跑时累积数百个未释放的库，后续用例的 AutoMigrate（要写锁）会长时间等锁
	// ——表现为「单个用例秒过、整包随机卡住」，且每次卡住的用例都不一样。
	if sqlDB, derr := db.DB(); derr == nil {
		t.Cleanup(func() { _ = sqlDB.Close() })
	}
	require.NoError(t, db.AutoMigrate(&model.ClientMachine{}))
	return db
}

// TestClientMachine_RecordUpsert 机器码登记 upsert：首登 hit=1、再登 hit=2 不增行、不同机器码独立、空入参不登记。
func TestClientMachine_RecordUpsert(t *testing.T) {
	db := newClientMachineDB(t)
	svc := NewClientMachineService(db)

	require.NoError(t, svc.Record("ch1", "machineA"))
	var m model.ClientMachine
	require.NoError(t, db.Where("channel_id = ? AND machine_id = ?", "ch1", "machineA").First(&m).Error)
	require.Equal(t, int64(1), m.HitCount)
	firstSeen := m.FirstSeen
	// 固定已登记时间，验证再次登记只刷新最后一次出现时间，不依赖宿主时钟精度。
	previous := firstSeen.Add(-time.Hour)
	require.NoError(t, db.Model(&m).UpdateColumns(map[string]any{"last_seen": previous, "first_seen": previous}).Error)

	require.NoError(t, svc.Record("ch1", "machineA"))
	require.NoError(t, db.Where("channel_id = ? AND machine_id = ?", "ch1", "machineA").First(&m).Error)
	require.Equal(t, int64(2), m.HitCount, "再次登记应累加 hit_count")
	require.True(t, m.LastSeen.After(previous), "last_seen 应抬升")
	require.True(t, m.FirstSeen.Equal(previous), "first_seen 应保持不变")

	// 同机器码再登记不新增行（upsert）。
	var rowsA int64
	db.Model(&model.ClientMachine{}).Where("channel_id = ? AND machine_id = ?", "ch1", "machineA").Count(&rowsA)
	require.Equal(t, int64(1), rowsA)

	// 不同机器码独立成行。
	require.NoError(t, svc.Record("ch1", "machineB"))
	var total int64
	db.Model(&model.ClientMachine{}).Count(&total)
	require.Equal(t, int64(2), total)

	// 空 channel/machine 不登记。
	require.NoError(t, svc.Record("ch1", ""))
	require.NoError(t, svc.Record("", "x"))
	db.Model(&model.ClientMachine{}).Count(&total)
	require.Equal(t, int64(2), total)
}

// TestClientMachine_TruncatesOverlongID 超长机器码截断登记（防滥用撑表）。
func TestClientMachine_TruncatesOverlongID(t *testing.T) {
	db := newClientMachineDB(t)
	svc := NewClientMachineService(db)
	long := ""
	for i := 0; i < 300; i++ {
		long += "a"
	}
	require.NoError(t, svc.Record("ch1", long))
	var m model.ClientMachine
	require.NoError(t, db.Where("channel_id = ?", "ch1").First(&m).Error)
	require.LessOrEqual(t, len(m.MachineID), machineIDMaxLen)
}
