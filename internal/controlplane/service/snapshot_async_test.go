package service

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// TestSnapshotAsyncFailureFinalizesSnapshot 验证任务失败后无需等待面板重启即可读到终态。
func TestSnapshotAsyncFailureFinalizesSnapshot(t *testing.T) {
	svc, _, db, inst, fake := newSnapshotHarness(t)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	tasks := NewTaskService(db)
	svc.SetTaskService(tasks)
	fake.createResp.Success = false
	fake.createResp.Error = "归档失败" + strings.Repeat("错误", 120)
	snap, err := svc.Create(inst.ID, "example", SnapshotCreateOptions{})
	require.NoError(t, err)
	var job model.Task
	require.NoError(t, db.Where("instance_id = ? AND kind = ?", inst.ID, model.TaskKindSnapshotCreate).First(&job).Error)
	waitTaskState(t, tasks, job.TaskID, model.TaskStateFailed)
	got, err := svc.GetByID(snap.ID)
	require.NoError(t, err)
	require.Equal(t, model.SnapshotStateFailed, got.State)
	require.Contains(t, got.FailureReason, "归档失败")
	require.LessOrEqual(t, len(got.FailureReason), 512)
	require.True(t, utf8.ValidString(got.FailureReason))
	require.Zero(t, got.RootBackupID)
	require.False(t, svc.snapshotInFlight(got.ID))
}
