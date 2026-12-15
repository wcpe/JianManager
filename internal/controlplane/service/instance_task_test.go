package service

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"gorm.io/gorm"

	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// 两个服务使用独立连接池，避免单连接或服务内存表掩盖并发问题。
func otherInstanceTaskDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })
	return db
}

type waitingBackupWorker struct {
	workerpb.WorkerServiceClient
	entered chan string
	finish  chan struct{}
}

func (w *waitingBackupWorker) RestoreBackup(_ context.Context, _ *workerpb.RestoreBackupRequest, _ ...grpc.CallOption) (*workerpb.RestoreBackupResponse, error) {
	w.entered <- model.TaskKindBackupRestore
	<-w.finish
	return &workerpb.RestoreBackupResponse{Success: true}, nil
}

func (w *waitingBackupWorker) CreateBackup(_ context.Context, _ *workerpb.CreateBackupRequest, _ ...grpc.CallOption) (*workerpb.CreateBackupResponse, error) {
	w.entered <- model.TaskKindSnapshotCreate
	<-w.finish
	return &workerpb.CreateBackupResponse{Success: true, RelPath: "snap.tar.gz", FileCount: 1}, nil
}

func (w *waitingBackupWorker) CreateWorldBackup(_ context.Context, _ *workerpb.CreateWorldBackupRequest, _ ...grpc.CallOption) (*workerpb.CreateWorldBackupResponse, error) {
	w.entered <- model.TaskKindWorldBackup
	<-w.finish
	return worldReceipt(1), nil
}

func waitInstanceOperation[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case result := <-ch:
		return result
	case <-time.After(4 * time.Second):
		t.Fatal("数据库或实例锁跨越了节点调用")
		var zero T
		return zero
	}
}

func TestWorldBackupRejectsInflightSnapshotCreate(t *testing.T) {
	f := newWorldFixture(t)
	p := f.save(t)
	for _, state := range []model.TaskState{model.TaskStatePending, model.TaskStateRunning} {
		task := &model.Task{TaskID: uuid.NewString(), InstanceID: f.inst.ID, NodeID: f.node.ID, State: state, Kind: model.TaskKindSnapshotCreate}
		require.NoError(t, f.db.Create(task).Error)
		_, err := f.svc.Run(f.inst.ID, 42)
		require.ErrorIs(t, err, ErrBackupInFlight)
		require.NoError(t, f.svc.runDue(*p.NextRunAt))
		saved, err := f.svc.GetPolicy(f.inst.ID)
		require.NoError(t, err)
		require.True(t, saved.NextRunAt.Equal(*p.NextRunAt), "准入失败不得吞掉本轮调度")
		require.NoError(t, f.db.Model(task).Update("state", model.TaskStateSucceeded).Error)
	}
	require.Equal(t, "NODE_OFFLINE", f.run(t).ErrorCode)
}

func TestInstanceTaskConcurrentAdmission(t *testing.T) {
	for _, against := range []string{model.TaskKindBackupRestore, model.TaskKindWorldBackup, model.TaskKindSnapshotCreate} {
		t.Run(against, func(t *testing.T) {
			f := newWorldFixture(t)
			f.save(t)
			require.NoError(t, f.db.AutoMigrate(&model.InstanceSnapshot{}, &model.InstanceBinaryBinding{}))
			second := otherInstanceTaskDB(t)
			b := makeBackup(t, f.db, f.inst.ID, model.BackupModeFull, nil, nil)
			w := &waitingBackupWorker{entered: make(chan string, 3), finish: make(chan struct{})}
			release := sync.OnceFunc(func() { close(w.finish) })
			defer release()
			pool := f.svc.pool
			pool.SetWorkerClientForTest(f.node.UUID, w)
			backup := NewBackupService(second, pool)
			backup.SetTaskService(NewTaskService(second))
			other := NewBackupService(f.db, pool)
			other.SetTaskService(f.svc.tasks)
			snapshots := NewSnapshotService(f.db, other, nil)
			snapshots.SetTaskService(f.svc.tasks)
			start := make(chan struct{})
			results := make(chan error, 2)
			go func() {
				<-start
				results <- backup.Restore(b.ID)
			}()
			go func() {
				<-start
				var err error
				switch against {
				case model.TaskKindBackupRestore:
					err = other.Restore(b.ID)
				case model.TaskKindWorldBackup:
					_, err = f.svc.Run(f.inst.ID, 42)
				case model.TaskKindSnapshotCreate:
					_, err = snapshots.Create(f.inst.ID, "并发创建", SnapshotCreateOptions{})
				}
				results <- err
			}()
			close(start)
			one, two := waitInstanceOperation(t, results), waitInstanceOperation(t, results)
			waitInstanceOperation(t, w.entered)
			var active int64
			require.NoError(t, f.db.Model(&model.Task{}).Where("state IN ?", []string{"pending", "running"}).Count(&active).Error)
			release()
			require.Eventually(t, func() bool {
				var n int64
				return f.db.Model(&model.Task{}).Where("state IN ?", []string{"pending", "running"}).Count(&n).Error == nil && n == 0
			}, 4*time.Second, 10*time.Millisecond)
			require.EqualValues(t, 1, active, "并发结果 %v、%v", one, two)
			require.True(t, (one == nil) != (two == nil), "并发结果 %v、%v", one, two)
			rejected := errors.Join(one, two)
			require.True(t, errors.Is(rejected, ErrBackupInFlight) || errors.Is(rejected, ErrSnapshotOperationInFlight), "冲突应报告同实例在途操作，实际 %v", rejected)
			require.Empty(t, w.entered)
		})
	}
}

func TestInstanceTaskRollbackHoldsAdmissionDuringPreSnapshot(t *testing.T) {
	f := newWorldFixture(t)
	f.save(t)
	require.NoError(t, f.db.AutoMigrate(&model.InstanceSnapshot{}, &model.InstanceBinaryBinding{}))
	second := otherInstanceTaskDB(t)
	pool := cpgrpc.NewClientPool()
	pool.SetWorkerClientForTest(f.node.UUID, &fakeBackupWorker{createResp: &workerpb.CreateBackupResponse{Success: true, RelPath: "base.tar.gz", FileCount: 1}})
	backups := NewBackupService(second, pool)
	backups.SetTaskService(NewTaskService(second))
	s := NewSnapshotService(second, backups, NewInstanceService(second, NewGroupService(second), pool))
	s.SetTaskService(backups.tasks)
	target, err := s.Create(f.inst.ID, "基线", SnapshotCreateOptions{Synchronous: true})
	require.NoError(t, err)
	w := &waitingBackupWorker{entered: make(chan string, 3), finish: make(chan struct{})}
	release := sync.OnceFunc(func() { close(w.finish) })
	defer release()
	pool.SetWorkerClientForTest(f.node.UUID, w)
	result := make(chan error, 1)
	go func() {
		_, err := s.Rollback(context.Background(), target.ID, 42)
		result <- err
	}()
	require.Equal(t, model.TaskKindSnapshotCreate, waitInstanceOperation(t, w.entered))
	_, worldErr := f.svc.Run(f.inst.ID, 42)
	restoreErr := backups.Restore(target.RootBackupID)
	release()
	require.NoError(t, waitInstanceOperation(t, result))
	require.Eventually(t, func() bool {
		var n int64
		return f.db.Model(&model.Task{}).Where("kind = ? AND state = ?", model.TaskKindSnapshotRollback, model.TaskStateSucceeded).Count(&n).Error == nil && n == 1
	}, 4*time.Second, 10*time.Millisecond)
	require.ErrorIs(t, worldErr, ErrBackupInFlight)
	require.ErrorIs(t, restoreErr, ErrBackupInFlight)
	require.Equal(t, "NODE_OFFLINE", f.run(t).ErrorCode)
}

func TestInstanceTaskCancelCannotReleaseRunningOperation(t *testing.T) {
	f := newWorldFixture(t)
	f.save(t)
	for _, kind := range []string{model.TaskKindBackupCreate, model.TaskKindBackupRestore, model.TaskKindSnapshotCreate, model.TaskKindSnapshotRollback, model.TaskKindBinaryUpgrade, model.TaskKindWorldBackup} {
		for _, state := range []model.TaskState{model.TaskStatePending, model.TaskStateRunning} {
			task := model.Task{TaskID: uuid.NewString(), InstanceID: f.inst.ID, NodeID: f.node.ID, Kind: kind, State: state}
			require.NoError(t, f.db.Create(&task).Error)
			require.NoError(t, f.svc.tasks.Cancel(nil, task.TaskID))
			require.NoError(t, f.svc.tasks.Cancel(nil, task.TaskID))
			require.Empty(t, f.svc.tasks.PendingCancelTaskIDsByNodeUUID(f.node.UUID))
			require.NoError(t, f.svc.tasks.IngestSnapshots(f.node.UUID, []*workerpb.TaskSnapshot{{TaskId: task.TaskID, State: "canceled"}}))
			var got model.Task
			require.NoError(t, f.db.First(&got, task.ID).Error)
			require.Equal(t, state, got.State, kind)
			require.True(t, got.CancelRequested)
			require.NoError(t, f.svc.tasks.MarkSucceeded(task.TaskID, ""))
			require.ErrorIs(t, f.svc.tasks.Cancel(nil, task.TaskID), ErrTaskAlreadyTerminal)
		}
	}
}

func TestInstanceTaskRecoveryBoundaries(t *testing.T) {
	f := newWorldFixture(t)
	f.save(t)
	kinds := []string{model.TaskKindBackupCreate, model.TaskKindBackupRestore, model.TaskKindSnapshotCreate, model.TaskKindSnapshotRollback, model.TaskKindBinaryUpgrade}
	for _, kind := range kinds {
		for _, state := range []model.TaskState{model.TaskStatePending, model.TaskStateRunning, model.TaskStateSucceeded, model.TaskStateCanceled, model.TaskStateFailed} {
			require.NoError(t, f.db.Create(&model.Task{TaskID: uuid.NewString(), InstanceID: f.inst.ID, Kind: kind, State: state, Error: "原值"}).Error)
		}
	}
	for _, kind := range []string{model.TaskKindWorldBackup, model.TaskKindJDKInstall, model.TaskKindImport, model.TaskKindProvision} {
		require.NoError(t, f.db.Create(&model.Task{TaskID: uuid.NewString(), InstanceID: f.inst.ID + 1, Kind: kind, State: model.TaskStateRunning}).Error)
	}
	for i := 0; i < 3; i++ {
		require.NoError(t, RecoverInterruptedInstanceTasks(f.db))
		var interrupted, others, terminal int64
		require.NoError(t, f.db.Model(&model.Task{}).Where("kind IN ? AND state = ? AND error = ?", kinds, model.TaskStateFailed, "INTERRUPTED").Count(&interrupted).Error)
		require.EqualValues(t, 2*len(kinds), interrupted)
		require.NoError(t, f.db.Model(&model.Task{}).Where("kind IN ? AND error = ?", kinds, "原值").Count(&terminal).Error)
		require.EqualValues(t, 3*len(kinds), terminal)
		require.NoError(t, f.db.Model(&model.Task{}).Where("state = ?", model.TaskStateRunning).Count(&others).Error)
		require.EqualValues(t, 4, others)
	}
	require.Equal(t, "NODE_OFFLINE", f.run(t).ErrorCode)
}

func TestInstanceTaskAdmissionFailureReleasesReservation(t *testing.T) {
	f := newWorldFixture(t)
	f.save(t)
	backup := makeBackup(t, f.db, f.inst.ID, model.BackupModeFull, nil, nil)
	s := NewBackupService(f.db, f.svc.pool)
	s.SetTaskService(f.svc.tasks)
	require.NoError(t, f.db.Exec(`CREATE TRIGGER reject_task BEFORE INSERT ON tasks BEGIN SELECT RAISE(ABORT, '模拟登记失败'); END`).Error)
	require.Error(t, s.Restore(backup.ID))
	require.False(t, s.isRestoreInFlight(f.inst.ID))
	_, err := s.Create(f.inst.ID, "失败归档")
	require.Error(t, err)
	require.False(t, s.isCreateInFlight(f.inst.ID))
	require.EqualValues(t, 1, countBackups(t, f.db), "登记事务失败不能留下孤儿归档")
	require.NoError(t, f.db.Exec(`DROP TRIGGER reject_task`).Error)
	require.Equal(t, "NODE_OFFLINE", f.run(t).ErrorCode)
}
