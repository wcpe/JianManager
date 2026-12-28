package service

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"gorm.io/gorm"

	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/platform/worldbackup"
	"github.com/wcpe/JianManager/internal/testutil/auditcheck"
	"github.com/wcpe/JianManager/proto/workerpb"
)

type worldWorker struct {
	workerpb.WorkerServiceClient
	call func(context.Context, *workerpb.CreateWorldBackupRequest) (*workerpb.CreateWorldBackupResponse, error)
}

func (w worldWorker) CreateWorldBackup(ctx context.Context, req *workerpb.CreateWorldBackupRequest, _ ...grpc.CallOption) (*workerpb.CreateWorldBackupResponse, error) {
	return w.call(ctx, req)
}

type worldFixture struct {
	db    *gorm.DB
	svc   *WorldBackupService
	inst  model.Instance
	node  model.Node
	input WorldBackupPolicyInput
}

func newWorldFixture(t *testing.T) *worldFixture {
	t.Helper()
	db := newBackupTestDB(t)
	sql, err := db.DB()
	require.NoError(t, err)
	sql.SetMaxOpenConns(1)
	require.NoError(t, db.AutoMigrate(&model.WorldBackupPolicy{}, &model.WorldBackupRun{}, &model.BackupStorage{}, &model.ArtifactStorageChannel{}, &model.Task{}, &model.TaskLog{}, &model.AuditLog{}, &model.AlertRule{}, &model.AlertEvent{}, &model.AlertChannel{}))
	node := model.Node{UUID: uuid.NewString(), Name: "world-test", Host: "localhost"}
	require.NoError(t, db.Create(&node).Error)
	inst := model.Instance{UUID: uuid.NewString(), Name: "world", NodeID: node.ID, Status: model.InstanceStatusStopped}
	require.NoError(t, db.Create(&inst).Error)
	st := model.BackupStorage{Name: "world", Type: model.BackupStorageS3, Endpoint: "storage.example.org", Bucket: "archive", Prefix: "isolated", AccessKeyEnv: "${WORLD_TEST_ACCESS}", SecretKeyEnv: "${WORLD_TEST_SECRET}"}
	require.NoError(t, db.Create(&st).Error)
	t.Setenv("WORLD_TEST_ACCESS", "sample-object-access")
	t.Setenv("WORLD_TEST_SECRET", "sample-object-secret")
	t.Setenv("JM_WORLD_BACKUP_TEST", "sample-repository-password")
	require.NoError(t, db.Create(&model.AlertRule{Name: "world", Enabled: true, TriggerType: model.AlertTriggerBackupFailed}).Error)
	svc := NewWorldBackupService(db, cpgrpc.NewClientPool(), NewTaskService(db))
	svc.SetFailureHook(NewAlertEventTriggers(db, NewAlertDispatcher(db), nil, nil).OnWorldBackupFailed)
	t.Cleanup(svc.Stop)
	return &worldFixture{db: db, svc: svc, inst: inst, node: node, input: WorldBackupPolicyInput{Enabled: true, StorageID: st.ID, WorldDirs: []string{"custom"}, PluginDirs: []string{"plugins/Example/data"}, PasswordEnv: "JM_WORLD_BACKUP_TEST", IntervalMinutes: 15, KeepLast: 2, ConfirmRetention: true}}
}

func (f *worldFixture) save(t *testing.T) *model.WorldBackupPolicy {
	t.Helper()
	p, err := f.svc.PutPolicy(f.inst.ID, f.input, 42)
	require.NoError(t, err)
	f.input.Revision = p.Revision
	return p
}

func (f *worldFixture) wait(t *testing.T, taskID string) model.WorldBackupRun {
	t.Helper()
	var run model.WorldBackupRun
	require.Eventually(t, func() bool {
		return f.db.Where("task_id = ?", taskID).First(&run).Error == nil && run.FinishedAt != nil
	}, 5*time.Second, 10*time.Millisecond)
	return run
}

func (f *worldFixture) run(t *testing.T) model.WorldBackupRun {
	t.Helper()
	created, err := f.svc.Run(f.inst.ID, 42)
	require.NoError(t, err)
	return f.wait(t, created.TaskID)
}

func (f *worldFixture) worker(call func(context.Context, *workerpb.CreateWorldBackupRequest) (*workerpb.CreateWorldBackupResponse, error)) {
	f.svc.pool.SetWorkerClientForTest(f.node.UUID, worldWorker{call: call})
}

func worldReceipt(n int) *workerpb.CreateWorldBackupResponse {
	return &workerpb.CreateWorldBackupResponse{Success: true, RepositoryId: strings.Repeat("a", 64), SnapshotId: fmt.Sprintf("%064x", n), FileCount: 3, TotalBytes: 5000, AddedBytes: 300, Retention: "succeeded"}
}

func TestWorldBackupPolicyValidation(t *testing.T) {
	f := newWorldFixture(t)
	for name, mutate := range map[string]func(*WorldBackupPolicyInput){
		"未指定世界": func(p *WorldBackupPolicyInput) { p.WorldDirs = nil },
		"目录重叠":  func(p *WorldBackupPolicyInput) { p.WorldDirs = []string{"a", "a/b"} },
		"插件根":   func(p *WorldBackupPolicyInput) { p.PluginDirs = []string{"plugins/Example"} },
		"目录过多": func(p *WorldBackupPolicyInput) {
			for i := 0; i < 127; i++ {
				p.WorldDirs = append(p.WorldDirs, fmt.Sprint(i))
			}
		},
		"太频繁":   func(p *WorldBackupPolicyInput) { p.IntervalMinutes = 14 },
		"间隔过长":  func(p *WorldBackupPolicyInput) { p.IntervalMinutes = 43201 },
		"负数保留":  func(p *WorldBackupPolicyInput) { p.KeepLast = -1 },
		"超上限":   func(p *WorldBackupPolicyInput) { p.KeepLast = 1001 },
		"其他用途":  func(p *WorldBackupPolicyInput) { p.PasswordEnv = "WORLD_TEST_SECRET" },
		"变量格式":  func(p *WorldBackupPolicyInput) { p.PasswordEnv = "JM_WORLD_BACKUP_invalid" },
		"未登记渠道": func(p *WorldBackupPolicyInput) { p.StorageID++ },
	} {
		t.Run(name, func(t *testing.T) {
			in := f.input
			mutate(&in)
			_, err := f.svc.PutPolicy(f.inst.ID, in, 42)
			require.ErrorIs(t, err, ErrInvalidWorldPolicy)
		})
	}
	p := f.save(t)
	require.Equal(t, 1, p.Revision)
	require.WithinDuration(t, time.Now().Add(15*time.Minute), *p.NextRunAt, time.Second)
	f.input.KeepLast = 1
	f.input.ConfirmRetention = false
	_, err := f.svc.PutPolicy(f.inst.ID, f.input, 42)
	require.ErrorIs(t, err, ErrRetentionConfirmRequired)
	f.input.KeepLast = 3
	f.input.Enabled = false
	p = f.save(t)
	require.Nil(t, p.NextRunAt)
	require.Equal(t, 2, p.Revision)
	require.ErrorIs(t, NewBackupStorageService(f.db).Delete(f.input.StorageID), ErrStorageInUse)
	require.NoError(t, f.db.Create(&model.ArtifactStorageChannel{Name: "artifact", Type: model.ArtifactStorageS3, Endpoint: "http://STORAGE.example.org:80/", Bucket: "archive", Prefix: "isolated/objects"}).Error)
	_, err = f.svc.PutPolicy(f.inst.ID, f.input, 42)
	require.ErrorIs(t, err, ErrInvalidWorldPolicy)
}

func TestWorldBackupSingleFlightScheduleAndStopped(t *testing.T) {
	f := newWorldFixture(t)
	p := f.save(t)
	calls := make(chan *workerpb.CreateWorldBackupRequest, 2)
	gate := make(chan struct{})
	f.worker(func(ctx context.Context, req *workerpb.CreateWorldBackupRequest) (*workerpb.CreateWorldBackupResponse, error) {
		calls <- req
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-gate:
			return worldReceipt(1), nil
		}
	})
	require.NoError(t, f.svc.runDue(*p.NextRunAt))
	select {
	case <-calls:
	case <-time.After(2 * time.Second):
		t.Fatal("到期策略未派发")
	}
	_, err := f.svc.Run(f.inst.ID, 42)
	require.ErrorIs(t, err, ErrBackupInFlight)
	require.Error(t, longOpInFlightGate(f.db, f.inst.ID))
	require.NoError(t, f.svc.runDue(*p.NextRunAt))
	var active model.WorldBackupRun
	require.NoError(t, f.db.First(&active).Error)
	require.Equal(t, "scheduled", active.Trigger)
	close(gate)
	require.Equal(t, "succeeded", f.wait(t, active.TaskID).State)
	require.NoError(t, longOpInFlightGate(f.db, f.inst.ID))
	require.NoError(t, f.db.Model(&f.inst).Update("status", model.InstanceStatusRunning).Error)
	require.NoError(t, f.svc.runDue(p.NextRunAt.Add(16*time.Minute)))
	var latest model.WorldBackupRun
	require.NoError(t, f.db.Last(&latest).Error)
	require.Equal(t, "INSTANCE_NOT_STOPPED", f.wait(t, latest.TaskID).ErrorCode)
	require.Empty(t, calls)
}

func TestWorldBackupHistoryAndRetention(t *testing.T) {
	f := newWorldFixture(t)
	f.save(t)
	requests := make(chan *workerpb.CreateWorldBackupRequest, 4)
	var retentionRun model.WorldBackupRun
	for i := 1; i <= 4; i++ {
		f.worker(func(_ context.Context, req *workerpb.CreateWorldBackupRequest) (*workerpb.CreateWorldBackupResponse, error) {
			requests <- req
			resp := worldReceipt(i)
			if i == 3 {
				resp.Retention = "failed"
				resp.ErrorCode = "RETENTION_FAILED"
			}
			if i == 4 {
				resp.RemovedSnapshotIds = []string{worldReceipt(1).SnapshotId, worldReceipt(2).SnapshotId}
			}
			return resp, nil
		})
		run := f.run(t)
		req := <-requests
		require.Equal(t, "succeeded", run.State)
		require.Equal(t, worldReceipt(i).SnapshotId, run.SnapshotID)
		require.Equal(t, f.inst.UUID, req.InstanceUuid)
		require.Equal(t, "isolated", req.Storage.Prefix)
		require.Equal(t, "sample-repository-password", req.Password)
		require.Equal(t, "sample-object-secret", req.Storage.SecretKey)
		require.Len(t, req.KnownSnapshotIds, i-1)
		if i == 1 {
			require.Empty(t, req.ExpectedRepositoryId)
			foreign := run
			foreign.ID, foreign.InstanceID, foreign.RunID, foreign.TaskID, foreign.SnapshotID = 0, 100, "other", "other", worldReceipt(9).SnapshotId
			require.NoError(t, f.db.Create(&foreign).Error)
		} else {
			require.Equal(t, worldReceipt(1).RepositoryId, req.ExpectedRepositoryId)
			require.Equal(t, worldReceipt(i-1).SnapshotId, req.KnownSnapshotIds[0])
		}
		if i == 3 {
			retentionRun = run
			require.Equal(t, "failed", run.Retention)
			require.Equal(t, "RETENTION_FAILED", run.ErrorCode)
		}
	}
	var removed int64
	require.NoError(t, f.db.Model(&model.WorldBackupRun{}).Where("removed_at IS NOT NULL").Count(&removed).Error)
	require.Equal(t, int64(2), removed)
	p, err := f.svc.GetPolicy(f.inst.ID)
	require.NoError(t, err)
	require.NotNil(t, p.LastSuccessAt)
	f.svc.Stop()
	var alerts []model.AlertEvent
	require.NoError(t, f.db.Find(&alerts).Error)
	require.Len(t, alerts, 1)
	require.Equal(t, f.inst.ID, alerts[0].TargetID)
	require.Equal(t, fmt.Sprintf("实例 #%d 世界备份已成功，保留策略执行失败（%s），任务 %s", f.inst.ID, retentionRun.ErrorCode, retentionRun.TaskID), alerts[0].Message)
}

func TestWorldBackupControlledFailures(t *testing.T) {
	f := newWorldFixture(t)
	f.save(t)
	var policy model.WorldBackupPolicy
	require.NoError(t, f.db.First(&policy).Error)
	require.Equal(t, f.input.PasswordEnv, policy.PasswordEnv)
	require.Equal(t, f.input.WorldDirs, policy.WorldDirs)
	require.Equal(t, f.input.PluginDirs, policy.PluginDirs)
	require.Equal(t, "storage.example.org/archive/isolated/"+worldbackup.RepositoryDir+"/"+f.inst.UUID, policy.Location)

	runs := map[string]model.WorldBackupRun{}
	var wantAlerts []string
	wantStages := map[string][]string{}
	for _, code := range []string{"NODE_OFFLINE", "WORKER_UNSUPPORTED", "TRANSPORT_UNTRUSTED", "AUTH_FAILED", "TOOL_MISSING", "REPOSITORY_UNAVAILABLE", "SOURCE_CHANGED", "UPLOAD_FAILED", "INTERNAL_ERROR", "INTERRUPTED"} {
		if code != "NODE_OFFLINE" {
			f.worker(func(ctx context.Context, req *workerpb.CreateWorldBackupRequest) (*workerpb.CreateWorldBackupResponse, error) {
				switch code {
				case "WORKER_UNSUPPORTED":
					return nil, status.Error(codes.Unimplemented, req.Password)
				case "TRANSPORT_UNTRUSTED":
					return nil, status.Error(codes.FailedPrecondition, req.Password)
				case "INTERNAL_ERROR":
					return &workerpb.CreateWorldBackupResponse{ErrorCode: req.Password}, nil
				case "INTERRUPTED":
					return nil, context.Canceled
				default:
					return &workerpb.CreateWorldBackupResponse{ErrorCode: code}, nil
				}
			})
		}
		run := f.run(t)
		require.Equal(t, code, run.ErrorCode)
		require.Empty(t, run.SnapshotID)
		if code == "INTERRUPTED" {
			require.Equal(t, "interrupted", run.State)
		} else {
			require.Equal(t, "failed", run.State)
		}
		var task model.Task
		require.NoError(t, f.db.Where("task_id = ?", run.TaskID).First(&task).Error)
		require.Equal(t, model.TaskStateFailed, task.State)
		require.Equal(t, code, task.Error)
		require.Empty(t, task.Result)
		require.Equal(t, fmt.Sprintf("实例 #%d 世界备份", f.inst.ID), task.Title)
		stages := []string{"复核停写状态与备份渠道"}
		if code != "NODE_OFFLINE" {
			stages = append(stages, "节点正在核对目录并创建加密快照")
		}
		wantStages[run.TaskID] = stages
		require.Equal(t, stages[len(stages)-1], task.Detail)
		require.Equal(t, policy.Location, run.Location)
		require.Equal(t, f.inst.UUID, run.InstanceUUID)
		require.Empty(t, run.RepositoryID)
		require.Equal(t, "manual", run.Trigger)
		require.Equal(t, "skipped", run.Retention)
		runs[run.TaskID] = run
		if code != "INTERRUPTED" {
			wantAlerts = append(wantAlerts, fmt.Sprintf("实例 #%d 世界备份失败（%s），任务 %s", f.inst.ID, code, run.TaskID))
		}
	}
	f.svc.Stop()

	// 逐条核对持久化的任务、告警和审计字段，不将整表序列化后搜索敏感字面量。
	var logs []model.TaskLog
	require.NoError(t, f.db.Order("task_id, seq").Find(&logs).Error)
	gotStages := map[string][]string{}
	for _, entry := range logs {
		require.EqualValues(t, len(gotStages[entry.TaskID])+1, entry.Seq)
		gotStages[entry.TaskID] = append(gotStages[entry.TaskID], entry.Line)
	}
	require.Equal(t, wantStages, gotStages)
	var alerts []model.AlertEvent
	require.NoError(t, f.db.Find(&alerts).Error)
	var gotAlerts []string
	for _, alert := range alerts {
		require.Equal(t, f.inst.ID, alert.TargetID)
		require.Equal(t, model.AlertTriggerBackupFailed, alert.TriggerType)
		gotAlerts = append(gotAlerts, alert.Message)
	}
	require.ElementsMatch(t, wantAlerts, gotAlerts, "INTERRUPTED 不应告警")
	var audits []model.AuditLog
	require.NoError(t, f.db.Find(&audits).Error)
	perAction := map[string]int{}
	for _, a := range audits {
		perAction[a.Action]++
		switch a.Action {
		case "world_backup.policy":
			fields := auditcheck.Detail(t, a.Detail, "revision", "storageId", "enabled", "keepLast", "confirmed")
			require.Equal(t, map[string]any{"revision": float64(policy.Revision), "storageId": float64(policy.StorageID), "enabled": true, "keepLast": float64(policy.KeepLast), "confirmed": true}, fields)
			require.Empty(t, a.Error)
		case "world_backup.start", "world_backup.finish":
			fields := auditcheck.Detail(t, a.Detail, "taskId", "runId", "revision", "trigger", "state", "retention")
			taskID, ok := fields["taskId"].(string)
			require.True(t, ok)
			run, ok := runs[taskID]
			require.True(t, ok)
			require.Equal(t, run.RunID, fields["runId"])
			require.Equal(t, float64(policy.Revision), fields["revision"])
			require.Equal(t, "manual", fields["trigger"])
			require.Equal(t, "skipped", fields["retention"])
			if a.Action == "world_backup.start" {
				require.Equal(t, "pending", fields["state"])
				require.Empty(t, a.Error)
			} else {
				require.Equal(t, run.State, fields["state"])
				require.Equal(t, run.ErrorCode, a.Error)
			}
		default:
			t.Fatalf("意外审计动作 %s", a.Action)
		}
	}
	require.Equal(t, map[string]int{"world_backup.policy": 1, "world_backup.start": len(runs), "world_backup.finish": len(runs)}, perAction)
}

// countWorldAlerts 统计本夹具库中的备份失败告警事件数。
func countWorldAlerts(t *testing.T, db *gorm.DB) int64 {
	t.Helper()
	var n int64
	require.NoError(t, db.Model(&model.AlertEvent{}).Count(&n).Error)
	return n
}

// TestWorldBackupStartupRecoveryDoesNotAlert 重启回收中断记录不触发告警：
// 上次进程遗留的 pending/running 在启动复核时统一标为 interrupted，属正常回收路径，
// 若每次都告警，每次重启都会产生与真实失败无法区分的噪音。
func TestWorldBackupStartupRecoveryDoesNotAlert(t *testing.T) {
	f := newWorldFixture(t)
	f.save(t)
	id := f.inst.ID
	taskID := uuid.NewString()
	require.NoError(t, f.db.Create(&model.WorldBackupRun{RunID: uuid.NewString(), TaskID: taskID, InstanceID: id, ActiveInstanceID: &id, State: "running"}).Error)
	require.NoError(t, f.db.Create(&model.Task{Kind: model.TaskKindWorldBackup, InstanceID: id, TaskID: taskID, State: model.TaskStateRunning}).Error)

	require.NoError(t, f.svc.Start())

	var run model.WorldBackupRun
	require.NoError(t, f.db.Where("task_id = ?", taskID).First(&run).Error)
	require.Equal(t, "interrupted", run.State)
	require.Equal(t, "INTERRUPTED", run.ErrorCode)
	require.Zero(t, countWorldAlerts(t, f.db), "启动回收中断记录不得触发告警")
}

// TestWorldBackupUserCancelDoesNotAlert 用户在任务中心主动取消不触发告警：
// 取消是用户的明确意图，任务已以 canceled 落终态并可见，再发失败告警属于噪音。
func TestWorldBackupUserCancelDoesNotAlert(t *testing.T) {
	f := newWorldFixture(t)
	f.save(t)
	release := make(chan struct{})
	f.worker(func(ctx context.Context, req *workerpb.CreateWorldBackupRequest) (*workerpb.CreateWorldBackupResponse, error) {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-release:
			return worldReceipt(1), nil
		}
	})
	defer close(release)

	created, err := f.svc.Run(f.inst.ID, 42)
	require.NoError(t, err)
	require.NoError(t, f.svc.tasks.Cancel(nil, created.TaskID))

	run := f.wait(t, created.TaskID)
	require.Equal(t, "interrupted", run.State)
	require.Equal(t, "INTERRUPTED", run.ErrorCode)
	var task model.Task
	require.NoError(t, f.db.Where("task_id = ?", created.TaskID).First(&task).Error)
	require.Equal(t, model.TaskStateCanceled, task.State)
	require.Zero(t, countWorldAlerts(t, f.db), "用户主动取消不得触发告警")
}

// TestWorldBackupPasswordFallsBackToKeyFile 仓库密码与环境凭证同一解析路径：
// 环境变量未命中时回落 <数据根>/etc/qq/<变量名小写>.key 密钥文件，与备份渠道凭证一致。
func TestWorldBackupPasswordFallsBackToKeyFile(t *testing.T) {
	dir := t.TempDir()
	SetCredentialDataRoot(dir)
	t.Cleanup(func() { SetCredentialDataRoot("") })
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "etc", QQSecretSubdir), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "etc", QQSecretSubdir, "jm_world_backup_test.key"), []byte("file-repository-password\n"), 0o600))

	f := newWorldFixture(t)
	// 密码在派发时才解析：夹具注入环境变量后再撤掉，回落才会发生。
	require.NoError(t, os.Unsetenv("JM_WORLD_BACKUP_TEST"))
	f.save(t)
	f.worker(func(_ context.Context, req *workerpb.CreateWorldBackupRequest) (*workerpb.CreateWorldBackupResponse, error) {
		require.Equal(t, "file-repository-password", req.Password, "密码应取自密钥文件回落")
		return worldReceipt(1), nil
	})
	require.Equal(t, "succeeded", f.run(t).State)
}

// countWorldRuns 统计本夹具库中的备份执行记录数。
func countWorldRuns(t *testing.T, db *gorm.DB) int64 {
	t.Helper()
	var n int64
	require.NoError(t, db.Model(&model.WorldBackupRun{}).Count(&n).Error)
	return n
}

// TestWorldBackupStartupScanWaitsForFirstTick 复现审查缺陷 R-01：
// 装配顺序上 Start 先于隧道提供者注入与 gRPC 监听（main.go），若调度协程启动时立即扫描，
// 恰在停机窗口到期的策略会被即刻认领——事务内先把 next_run_at 推进一整个周期，
// 随后派发命中未装配的传输层落 NODE_OFFLINE 失败记录并触发 backup_failed 告警。
// 正确语义是首次扫描发生在第一个节拍之后：节拍前不得产生任何执行记录与告警，
// 节拍到来后到期策略正常派发成功。
func TestWorldBackupStartupScanWaitsForFirstTick(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newWorldFixture(t)
		f.save(t)
		// 把策略改写成「启动时刻已到期」：复刻控制面停机窗口跨过 next_run_at 的现场。
		past := time.Now().UTC().Add(-time.Minute)
		require.NoError(t, f.db.Model(&model.WorldBackupPolicy{}).Where("instance_id = ?", f.inst.ID).Update("next_run_at", past).Error)
		// 传输层就绪（对照组）：worker 假实现已注入连接池，节拍后的扫描必须能派发成功。
		f.worker(func(context.Context, *workerpb.CreateWorldBackupRequest) (*workerpb.CreateWorldBackupResponse, error) {
			return worldReceipt(1), nil
		})

		require.NoError(t, f.svc.Start())

		// 用虚拟时钟走完生产节拍，在边界前一纳秒和边界上分别检查。
		synctest.Wait()
		time.Sleep(f.svc.scanInterval - time.Nanosecond)
		synctest.Wait()
		require.Zero(t, countWorldRuns(t, f.db), "首次节拍之前不得执行到期扫描")
		require.Zero(t, countWorldAlerts(t, f.db), "首次节拍之前不得产生告警")
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		require.EqualValues(t, 1, countWorldRuns(t, f.db), "首个节拍应派发一次")
		var run model.WorldBackupRun
		require.NoError(t, f.db.First(&run).Error)
		require.Equal(t, "succeeded", run.State)
		require.NotNil(t, run.FinishedAt)
		require.Equal(t, "scheduled", run.Trigger)
		require.Empty(t, run.ErrorCode)
		require.Zero(t, countWorldAlerts(t, f.db), "传输层就绪时启动后的首个扫描不得产生失败告警")
	})
}

// TestWorldBackupStartupScanNoTransportNoFalseFailure 复现 R-01 的生产现场：
// worker 未注册、隧道提供者未注入（tunnels == nil），此时到期扫描的派发必然命中 NODE_OFFLINE。
// 首个节拍前不得产生任何执行记录与告警——修复前启动即扫描会立刻落一条 NODE_OFFLINE 失败
// 并触发 backup_failed 告警，且 next_run_at 已被推进一个完整周期。
func TestWorldBackupStartupScanNoTransportNoFalseFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newWorldFixture(t)
		f.save(t)
		past := time.Now().UTC().Add(-time.Minute)
		require.NoError(t, f.db.Model(&model.WorldBackupPolicy{}).Where("instance_id = ?", f.inst.ID).Update("next_run_at", past).Error)
		// 与生产启动窗口一致：不注册任何 worker，传输层未装配。

		require.NoError(t, f.svc.Start())

		synctest.Wait()
		time.Sleep(f.svc.scanInterval - time.Nanosecond)
		synctest.Wait()
		require.Zero(t, countWorldRuns(t, f.db), "传输层未装配时首次节拍前不得落 NODE_OFFLINE 失败记录")
		require.Zero(t, countWorldAlerts(t, f.db), "传输层未装配时首次节拍前不得产生告警")

		// 此时立即停服：进程从未执行过扫描，策略的 next_run_at 必须保持原样不被推进，
		// 下次启动后该策略仍在到期位置等待执行，而不是被推迟一个周期。
		f.svc.Stop()
		var policy model.WorldBackupPolicy
		require.NoError(t, f.db.Where("instance_id = ?", f.inst.ID).First(&policy).Error)
		require.NotNil(t, policy.NextRunAt)
		require.WithinDuration(t, past, *policy.NextRunAt, time.Second, "未扫描就不得推进 next_run_at")
	})
}

func TestWorldBackupRecoverUnknown(t *testing.T) {
	f := newWorldFixture(t)
	f.save(t)
	for i, state := range []string{"pending", "running"} {
		id := uint(i + 1)
		taskID := uuid.NewString()
		require.NoError(t, f.db.Create(&model.WorldBackupRun{RunID: uuid.NewString(), TaskID: taskID, InstanceID: id, ActiveInstanceID: &id, State: state}).Error)
		require.NoError(t, f.db.Create(&model.Task{Kind: model.TaskKindWorldBackup, InstanceID: id, TaskID: taskID, State: model.TaskState(state)}).Error)
	}
	require.NoError(t, f.svc.Start())
	var count int64
	require.NoError(t, f.db.Model(&model.WorldBackupRun{}).Where("state = 'interrupted' AND active_instance_id IS NULL AND finished_at IS NOT NULL").Count(&count).Error)
	require.Equal(t, int64(2), count)
	require.NoError(t, f.db.Model(&model.Task{}).Where("state = 'failed' AND error = 'INTERRUPTED'").Count(&count).Error)
	require.Equal(t, int64(2), count)
	require.Equal(t, "NODE_OFFLINE", f.run(t).ErrorCode)
}
