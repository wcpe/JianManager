package service

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// 历史头部可能已在中断前消失，保留数量只约束本次实际删除，不能用来截断对账名单。
func TestWorldBackupAcceptsOnlyConfirmedHistory(t *testing.T) {
	first, second, current := worldReceipt(1).SnapshotId, worldReceipt(2).SnapshotId, worldReceipt(3).SnapshotId
	for _, tc := range []struct {
		name          string
		keep          int32
		retention     string
		removed, want []string
		failed        bool
	}{
		{"确认头部已缺失", 2, "succeeded", []string{second}, []string{second}, false},
		{"部分清理成功", 1, "failed", []string{first}, []string{first}, true},
		{"异常前后均有合法项", 2, "succeeded", []string{first, "bad", current, first, worldReceipt(4).SnapshotId, second}, []string{first, second}, true},
		{"重复也只记一次", 1, "succeeded", []string{first, first}, []string{first}, true},
		{"本次不可入账", 1, "succeeded", []string{current}, nil, true},
		{"禁用清理", 0, "skipped", []string{first}, nil, true},
		{"跳过清理", 1, "skipped", []string{first}, nil, true},
		{"未知保留结果", 1, "invalid", []string{first}, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp := worldReceipt(3)
			resp.Retention, resp.RemovedSnapshotIds = tc.retention, tc.removed
			req := &workerpb.CreateWorldBackupRequest{ExpectedRepositoryId: resp.RepositoryId, KnownSnapshotIds: []string{second, first}, KeepLast: tc.keep}
			var run model.WorldBackupRun
			removed, code := acceptWorldReceipt(&run, req, resp)
			require.Empty(t, code)
			require.Equal(t, "succeeded", run.State)
			require.Equal(t, current, run.SnapshotID)
			require.Equal(t, tc.want, removed)
			if tc.failed {
				require.Equal(t, "failed", run.Retention)
				require.Equal(t, "RETENTION_FAILED", run.ErrorCode)
			} else {
				require.Equal(t, "succeeded", run.Retention)
				require.Empty(t, run.ErrorCode)
			}
		})
	}
}

func TestWorldBackupMixedReceiptPersistsOnlyAllowedSubset(t *testing.T) {
	f := newWorldFixture(t)
	f.save(t)
	f.worker(func(context.Context, *workerpb.CreateWorldBackupRequest) (*workerpb.CreateWorldBackupResponse, error) {
		return worldReceipt(1), nil
	})
	first := f.run(t)
	foreign := first
	foreign.ID, foreign.RunID, foreign.TaskID, foreign.Location = 0, "elsewhere", "elsewhere", "another-location"
	require.NoError(t, f.db.Create(&foreign).Error)
	f.worker(func(context.Context, *workerpb.CreateWorldBackupRequest) (*workerpb.CreateWorldBackupResponse, error) {
		resp := worldReceipt(2)
		resp.RemovedSnapshotIds = []string{resp.SnapshotId, first.SnapshotID, first.SnapshotID, strings.Repeat("c", 64)}
		return resp, nil
	})
	latest := f.run(t)
	f.svc.Stop()
	require.Equal(t, "succeeded", latest.State)
	require.Equal(t, "RETENTION_FAILED", latest.ErrorCode)
	require.Equal(t, "failed", latest.Retention)
	require.Nil(t, latest.RemovedAt)
	var removed []uint
	require.NoError(t, f.db.Model(&model.WorldBackupRun{}).Where("removed_at IS NOT NULL").Pluck("id", &removed).Error)
	require.Equal(t, []uint{first.ID}, removed)
	require.Equal(t, int64(1), countWorldAlerts(t, f.db))
	var task model.Task
	require.NoError(t, f.db.Where("task_id = ?", latest.TaskID).Take(&task).Error)
	require.Equal(t, model.TaskStateSucceeded, task.State)
	require.Contains(t, task.Result, `"retention":"failed"`)
}

// 模拟清理已完成但回执尚未持久化时的中断。只在下次收到可靠回执后收敛旧记录。
func TestWorldBackupReconcileAfterInterruptedReceipt(t *testing.T) {
	f := newWorldFixture(t)
	f.save(t)
	f.worker(func(context.Context, *workerpb.CreateWorldBackupRequest) (*workerpb.CreateWorldBackupResponse, error) {
		return worldReceipt(1), nil
	})
	first := f.run(t)
	started := make(chan struct{})
	f.worker(func(ctx context.Context, req *workerpb.CreateWorldBackupRequest) (*workerpb.CreateWorldBackupResponse, error) {
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	})
	ticket, err := f.svc.Run(f.inst.ID, 42)
	require.NoError(t, err)
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("未派发备份")
	}
	f.svc.Stop()
	require.Equal(t, "interrupted", f.wait(t, ticket.TaskID).State)
	for i := 0; i < 2; i++ {
		f.svc = NewWorldBackupService(f.db, f.svc.pool, NewTaskService(f.db))
		t.Cleanup(f.svc.Stop)
		require.NoError(t, f.svc.Start())
		seen := make(chan []string, 1)
		f.worker(func(_ context.Context, req *workerpb.CreateWorldBackupRequest) (*workerpb.CreateWorldBackupResponse, error) {
			seen <- req.KnownSnapshotIds
			resp := worldReceipt(i + 3)
			if i == 0 {
				resp.RemovedSnapshotIds = []string{first.SnapshotID}
			}
			return resp, nil
		})
		run := f.run(t)
		f.svc.Stop()
		require.Equal(t, "succeeded", run.Retention)
		require.Empty(t, run.ErrorCode)
		if i == 0 {
			require.Equal(t, []string{first.SnapshotID}, <-seen)
		} else {
			require.Equal(t, []string{worldReceipt(3).SnapshotId}, <-seen)
		}
	}
}

func TestWorldBackupCancelIdempotentWhileRunning(t *testing.T) {
	f := newWorldFixture(t)
	f.save(t)
	// 模拟 MySQL 已经是相同值时报告零行，SQLite 默认会把匹配行也算进去。
	require.NoError(t, f.db.Exec(`CREATE TRIGGER unchanged_cancel BEFORE UPDATE OF cancel_requested ON tasks
		WHEN OLD.cancel_requested = 1 AND NEW.cancel_requested = 1 BEGIN SELECT RAISE(IGNORE); END`).Error)
	started, canceled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	defer close(release)
	f.worker(func(ctx context.Context, req *workerpb.CreateWorldBackupRequest) (*workerpb.CreateWorldBackupResponse, error) {
		close(started)
		<-ctx.Done()
		close(canceled)
		<-release
		return nil, ctx.Err()
	})
	ticket, err := f.svc.Run(f.inst.ID, 42)
	require.NoError(t, err)
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("未派发备份")
	}
	require.NoError(t, f.svc.tasks.Cancel(nil, ticket.TaskID))
	select {
	case <-canceled:
	case <-time.After(3 * time.Second):
		t.Fatal("未中断在途调用")
	}
	require.NoError(t, f.svc.tasks.Cancel(nil, ticket.TaskID))
	require.Empty(t, f.svc.tasks.PendingCancelTaskIDsByNodeUUID(f.node.UUID))
	_, err = f.svc.Run(f.inst.ID, 42)
	require.ErrorIs(t, err, ErrBackupInFlight)
	release <- struct{}{}
	require.Equal(t, "interrupted", f.wait(t, ticket.TaskID).State)
	require.ErrorIs(t, f.svc.tasks.Cancel(nil, ticket.TaskID), ErrTaskAlreadyTerminal)
	require.Zero(t, countWorldAlerts(t, f.db))
}
