package service

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"gorm.io/gorm"

	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// stubSettings 是 SettingsReader 的测试替身：按固定 map 返回生效值。
type stubSettings map[string]string

func (s stubSettings) EffectiveValue(key string) string { return s[key] }

type fakeBackupWorker struct {
	workerpb.WorkerServiceClient
	createReq  *workerpb.CreateBackupRequest
	createResp *workerpb.CreateBackupResponse
	restoreReq *workerpb.RestoreBackupRequest
	// restoreErr 非 nil 时让 RestoreBackup 返回该错误（M-6 失败路径测试注入用）。
	restoreErr error
	// restoreResp 覆盖默认成功响应；为 nil 时用默认成功。
	restoreResp *workerpb.RestoreBackupResponse
}

func (f *fakeBackupWorker) CreateBackup(_ context.Context, in *workerpb.CreateBackupRequest, _ ...grpc.CallOption) (*workerpb.CreateBackupResponse, error) {
	f.createReq = in
	return f.createResp, nil
}

func (f *fakeBackupWorker) RestoreBackup(_ context.Context, in *workerpb.RestoreBackupRequest, _ ...grpc.CallOption) (*workerpb.RestoreBackupResponse, error) {
	f.restoreReq = in
	if f.restoreErr != nil {
		return nil, f.restoreErr
	}
	if f.restoreResp != nil {
		return f.restoreResp, nil
	}
	return &workerpb.RestoreBackupResponse{Success: true, RestoredFiles: 3}, nil
}

// makeBackupAt 写一条已完成备份并把 CreatedAt 校准到指定时刻（用 Update 绕过 gorm autoCreateTime）。
func makeBackupAt(t *testing.T, db *gorm.DB, instanceID uint, createdAt time.Time) *model.Backup {
	t.Helper()
	b := makeBackup(t, db, instanceID, model.BackupModeFull, nil, nil)
	require.NoError(t, db.Model(&model.Backup{}).Where("id = ?", b.ID).Update("created_at", createdAt).Error)
	return b
}

// countBackups 统计未软删的备份条数。
func countBackups(t *testing.T, db *gorm.DB) int64 {
	t.Helper()
	var n int64
	require.NoError(t, db.Model(&model.Backup{}).Count(&n).Error)
	return n
}

func newBackupTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	// 关闭底层连接：共享内存库在最后一个连接关闭后才释放。不关就长期占着句柄，
	// 整包跑时累积数百个未释放的库，后续用例的 AutoMigrate（要写锁）会长时间等锁
	// ——表现为「单个用例秒过、整包随机卡住」，且每次卡住的用例都不一样。
	if sqlDB, derr := db.DB(); derr == nil {
		t.Cleanup(func() { _ = sqlDB.Close() })
	}
	require.NoError(t, db.AutoMigrate(&model.Backup{}, &model.Node{}, &model.Instance{}))
	return db
}

// makeBackup 写一条已完成备份，manifest 为给定文件指纹集合。
func makeBackup(t *testing.T, db *gorm.DB, instanceID uint, mode model.BackupMode, parent *uint, entries []*workerpb.BackupManifestEntry) *model.Backup {
	t.Helper()
	mj, err := json.Marshal(entries)
	require.NoError(t, err)
	b := &model.Backup{
		InstanceID: instanceID,
		Name:       "bk",
		Mode:       mode,
		ParentID:   parent,
		Status:     model.BackupStatusCompleted,
		FilePath:   "var/backups/x.tar.gz",
		Manifest:   string(mj),
	}
	require.NoError(t, db.Create(b).Error)
	return b
}

func entry(path string, size, mtime int64) *workerpb.BackupManifestEntry {
	return &workerpb.BackupManifestEntry{Path: path, Size: size, ModTime: mtime}
}

// TestLatestCompleted 返回最近一次已完成备份，无则 nil。
func TestLatestCompleted(t *testing.T) {
	db := newBackupTestDB(t)
	svc := NewBackupService(db, nil)

	got, err := svc.latestCompleted(1)
	require.NoError(t, err)
	require.Nil(t, got)

	makeBackup(t, db, 1, model.BackupModeFull, nil, nil)
	last := makeBackup(t, db, 1, model.BackupModeFull, nil, nil)

	got, err = svc.latestCompleted(1)
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Equal(t, last.ID, got.ID)
}

// TestCreateIncrementalWithoutBase 无已完成备份时创建增量被拒。
func TestCreateIncrementalWithoutBase(t *testing.T) {
	db := newBackupTestDB(t)
	svc := NewBackupService(db, nil)

	_, err := svc.CreateWithOptions(1, "inc", CreateOptions{Incremental: true})
	require.ErrorIs(t, err, ErrNoFullBaseForIncremental)
}

// TestResolveChain 自增量回溯到全量基，顺序为全量基在前。
func TestResolveChain(t *testing.T) {
	db := newBackupTestDB(t)
	svc := NewBackupService(db, nil)

	full := makeBackup(t, db, 1, model.BackupModeFull, nil, nil)
	inc1 := makeBackup(t, db, 1, model.BackupModeIncremental, &full.ID, nil)
	inc2 := makeBackup(t, db, 1, model.BackupModeIncremental, &inc1.ID, nil)

	chain, err := svc.resolveChain(inc2)
	require.NoError(t, err)
	require.Len(t, chain, 3)
	require.Equal(t, full.ID, chain[0].ID) // 全量基在前
	require.Equal(t, inc1.ID, chain[1].ID)
	require.Equal(t, inc2.ID, chain[2].ID)
}

// TestBackupChainRestoreArgs_PreservesChecksums 恢复链请求参数必须带上每段归档校验和。
func TestBackupChainRestoreArgs_PreservesChecksums(t *testing.T) {
	chain := []model.Backup{
		{FilePath: "var/backups/full.tar.gz", StorageKey: "inst/full.tar.gz", Checksum: "aaa"},
		{FilePath: "var/backups/inc.tar.gz", StorageKey: "inst/inc.tar.gz", Checksum: "bbb"},
	}

	relPaths, storageKeys, checksums := backupChainRestoreArgs(chain)

	require.Equal(t, []string{"var/backups/full.tar.gz", "var/backups/inc.tar.gz"}, relPaths)
	require.Equal(t, []string{"inst/full.tar.gz", "inst/inc.tar.gz"}, storageKeys)
	require.Equal(t, []string{"aaa", "bbb"}, checksums)
}

func TestBackupExecuteBackup_PersistsWorkerChecksum(t *testing.T) {
	db := newBackupTestDB(t)
	pool := cpgrpc.NewClientPool()
	node := &model.Node{UUID: "node-1", Name: "alpha", Host: "127.0.0.1", GRPCPort: 9001, WSPort: 9002, Secret: "s"}
	require.NoError(t, db.Create(node).Error)
	inst := &model.Instance{
		UUID: "inst-1", NodeID: node.ID, Name: "survival", Type: model.InstanceTypeMinecraftJava,
		Role: model.InstanceRoleBackend, ProcessType: model.ProcessTypeDirect, Status: model.InstanceStatusStopped,
		StartCommand: "java -jar server.jar",
	}
	require.NoError(t, db.Create(inst).Error)

	checksum := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	fake := &fakeBackupWorker{createResp: &workerpb.CreateBackupResponse{
		Success: true, RelPath: "var/backups/inst-1/full.tar.gz", SizeBytes: 1024, FileCount: 1,
		Manifest:       []*workerpb.BackupManifestEntry{entry("server.properties", 12, 100)},
		ChecksumSha256: checksum, ChecksumAlgo: "sha256",
	}}
	pool.SetWorkerClientForTest(node.UUID, fake)
	svc := NewBackupService(db, pool)
	backup := &model.Backup{InstanceID: inst.ID, Name: "full", Type: model.BackupTypeManual, Mode: model.BackupModeFull, Status: model.BackupStatusPending}
	require.NoError(t, db.Create(backup).Error)

	svc.executeBackup(backup, nil)

	var saved model.Backup
	require.NoError(t, db.First(&saved, backup.ID).Error)
	require.Equal(t, model.BackupStatusCompleted, saved.Status)
	require.Equal(t, checksum, saved.Checksum)
	require.Equal(t, "sha256", saved.ChecksumAlgo)
	require.Equal(t, "inst-1", fake.createReq.InstanceUuid)
	require.Equal(t, backup.UUID, fake.createReq.BackupUuid)
}

func TestBackupExecuteRestore_PassesStorageKeysAndChecksums(t *testing.T) {
	db := newBackupTestDB(t)
	pool := cpgrpc.NewClientPool()
	node := &model.Node{UUID: "node-restore", Name: "alpha", Host: "127.0.0.1", GRPCPort: 9001, WSPort: 9002, Secret: "s"}
	require.NoError(t, db.Create(node).Error)
	inst := &model.Instance{
		UUID: "inst-restore", NodeID: node.ID, Name: "survival", Type: model.InstanceTypeMinecraftJava,
		Role: model.InstanceRoleBackend, ProcessType: model.ProcessTypeDirect, Status: model.InstanceStatusStopped,
		StartCommand: "java -jar server.jar",
	}
	require.NoError(t, db.Create(inst).Error)
	full := makeBackup(t, db, inst.ID, model.BackupModeFull, nil, nil)
	full.FilePath = "var/backups/full.tar.gz"
	full.StorageKey = "remote/full.tar.gz"
	full.Checksum = "aaa"
	require.NoError(t, db.Save(full).Error)
	inc := makeBackup(t, db, inst.ID, model.BackupModeIncremental, &full.ID, nil)
	inc.FilePath = "var/backups/inc.tar.gz"
	inc.StorageKey = "remote/inc.tar.gz"
	inc.Checksum = "bbb"
	require.NoError(t, db.Save(inc).Error)
	fake := &fakeBackupWorker{}
	pool.SetWorkerClientForTest(node.UUID, fake)
	svc := NewBackupService(db, pool)

	svc.executeRestore(inc, []model.Backup{*full, *inc}, nil)

	require.NotNil(t, fake.restoreReq)
	require.Equal(t, "inst-restore", fake.restoreReq.InstanceUuid)
	require.Equal(t, []string{"var/backups/full.tar.gz", "var/backups/inc.tar.gz"}, fake.restoreReq.RelPaths)
	require.Equal(t, []string{"remote/full.tar.gz", "remote/inc.tar.gz"}, fake.restoreReq.StorageKeys)
	require.Equal(t, []string{"aaa", "bbb"}, fake.restoreReq.ChecksumSha256)
}

// TestRestore_InstanceStateGuard 恢复前校验实例运行态（真机验收缺陷回归）：
// 进程可能存活的状态（STARTING/RUNNING/STOPPING）一律拒绝——运行中的 MC 服世界数据持在内存，
// 覆盖工作目录会被下次自动存档覆盖回去（恢复静默失效）且有损坏风险；
// STOPPED/CRASHED（进程已退出）放行，崩溃后恢复备份是主要使用场景。
func TestRestore_InstanceStateGuard(t *testing.T) {
	tests := []struct {
		status  model.InstanceStatus
		wantErr bool
	}{
		{model.InstanceStatusStarting, true},
		{model.InstanceStatusRunning, true},
		{model.InstanceStatusStopping, true},
		{model.InstanceStatusStopped, false},
		{model.InstanceStatusCrashed, false},
	}
	for _, tt := range tests {
		t.Run(string(tt.status), func(t *testing.T) {
			db := newBackupTestDB(t)
			// 空 pool：放行路径的异步恢复仅记「节点未连接」，不影响同步返回值断言。
			svc := NewBackupService(db, cpgrpc.NewClientPool())
			node := &model.Node{UUID: "node-guard-" + string(tt.status), Name: "alpha", Host: "127.0.0.1", GRPCPort: 9001, WSPort: 9002, Secret: "s"}
			require.NoError(t, db.Create(node).Error)
			inst := &model.Instance{
				UUID: "inst-guard-" + string(tt.status), NodeID: node.ID, Name: "survival", Type: model.InstanceTypeMinecraftJava,
				Role: model.InstanceRoleBackend, ProcessType: model.ProcessTypeDirect, Status: tt.status,
				StartCommand: "java -jar server.jar",
			}
			require.NoError(t, db.Create(inst).Error)
			backup := makeBackup(t, db, inst.ID, model.BackupModeFull, nil, nil)

			err := svc.Restore(backup.ID)
			if tt.wantErr {
				require.ErrorIs(t, err, ErrInstanceNotStopped)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

// TestResolveChain_BrokenParent 父备份缺失时报链断裂。
func TestResolveChain_BrokenParent(t *testing.T) {
	db := newBackupTestDB(t)
	svc := NewBackupService(db, nil)

	missing := uint(999)
	orphan := makeBackup(t, db, 1, model.BackupModeIncremental, &missing, nil)

	_, err := svc.resolveChain(orphan)
	require.Error(t, err)
	require.Contains(t, err.Error(), "断裂")
}

// TestChainManifest_MergesLatestFingerprint 合并链清单，后出现的覆盖同路径条目。
func TestChainManifest_MergesLatestFingerprint(t *testing.T) {
	db := newBackupTestDB(t)
	svc := NewBackupService(db, nil)

	// 全量：a(v1)、b(v1)。
	full := makeBackup(t, db, 1, model.BackupModeFull, nil, []*workerpb.BackupManifestEntry{
		entry("a.txt", 3, 100), entry("b.txt", 3, 100),
	})
	// 增量：a 改 v2、新增 c。
	inc := makeBackup(t, db, 1, model.BackupModeIncremental, &full.ID, []*workerpb.BackupManifestEntry{
		entry("a.txt", 5, 200), entry("b.txt", 3, 100), entry("c.txt", 4, 200),
	})

	// 以 inc 为父构建下一次增量的基准（应反映 a 的最新指纹与 c 的存在）。
	merged, err := svc.chainManifest(&inc.ID)
	require.NoError(t, err)

	m := map[string]*workerpb.BackupManifestEntry{}
	for _, e := range merged {
		m[e.Path] = e
	}
	require.Len(t, m, 3)
	require.Equal(t, int64(5), m["a.txt"].Size) // 取最新（增量覆盖全量）
	require.Equal(t, int64(200), m["a.txt"].ModTime)
	require.Contains(t, m, "c.txt")
}

// TestDelete_RejectedWhenReferenced 删除有增量子备份的备份被拒，避免割裂链。
func TestDelete_RejectedWhenReferenced(t *testing.T) {
	db := newBackupTestDB(t)
	svc := NewBackupService(db, nil)

	full := makeBackup(t, db, 1, model.BackupModeFull, nil, nil)
	makeBackup(t, db, 1, model.BackupModeIncremental, &full.ID, nil)

	err := svc.Delete(full.ID)
	require.Error(t, err)
	require.Contains(t, err.Error(), "增量备份依赖")

	// 叶子（无子）可删。
	leaf := makeBackup(t, db, 2, model.BackupModeFull, nil, nil)
	require.NoError(t, svc.Delete(leaf.ID))
}

// TestPruneExpired_RemovesOldKeepsRecent 保留 N 天：超 N 天的旧备份被裁剪、未超期的保留。
func TestPruneExpired_RemovesOldKeepsRecent(t *testing.T) {
	db := newBackupTestDB(t)
	svc := NewBackupService(db, nil)
	svc.SetSettingsReader(stubSettings{SettingKeyBackupRetentionDays: "30"})

	now := time.Now()
	old1 := makeBackupAt(t, db, 1, now.AddDate(0, 0, -40))   // 超 30 天
	old2 := makeBackupAt(t, db, 1, now.AddDate(0, 0, -31))   // 超 30 天
	recent := makeBackupAt(t, db, 1, now.AddDate(0, 0, -10)) // 未超期
	require.Equal(t, int64(3), countBackups(t, db))

	deleted := svc.pruneExpiredOnce()
	require.Equal(t, 2, deleted)

	// 超期的被删，未超期的留。
	require.Equal(t, int64(1), countBackups(t, db))
	var survivors []model.Backup
	require.NoError(t, db.Find(&survivors).Error)
	require.Len(t, survivors, 1)
	require.Equal(t, recent.ID, survivors[0].ID)

	// 已删的确实查不到（软删）。
	require.ErrorIs(t, db.First(&model.Backup{}, old1.ID).Error, gorm.ErrRecordNotFound)
	require.ErrorIs(t, db.First(&model.Backup{}, old2.ID).Error, gorm.ErrRecordNotFound)
}

// TestPruneExpired_ZeroDaysKeepsAll 保留天数<=0 视为不裁剪：全部保留。
func TestPruneExpired_ZeroDaysKeepsAll(t *testing.T) {
	db := newBackupTestDB(t)
	svc := NewBackupService(db, nil)
	svc.SetSettingsReader(stubSettings{SettingKeyBackupRetentionDays: "0"})

	makeBackupAt(t, db, 1, time.Now().AddDate(0, 0, -100))
	require.Equal(t, 0, svc.pruneExpiredOnce()) // 不裁剪
	require.Equal(t, int64(1), countBackups(t, db))
}

// TestPruneExpired_KeepsChainWhenChildNotExpired 超期全量基有未超期增量子时跳过该基（保链可恢复）。
func TestPruneExpired_KeepsChainWhenChildNotExpired(t *testing.T) {
	db := newBackupTestDB(t)
	svc := NewBackupService(db, nil)
	svc.SetSettingsReader(stubSettings{SettingKeyBackupRetentionDays: "30"})

	now := time.Now()
	// 全量基已超期，但其增量子未超期 → 删基会割裂链，应被 Delete 拒绝、本轮跳过。
	full := makeBackupAt(t, db, 1, now.AddDate(0, 0, -40))
	inc := makeBackup(t, db, 1, model.BackupModeIncremental, &full.ID, nil)
	require.NoError(t, db.Model(&model.Backup{}).Where("id = ?", inc.ID).Update("created_at", now.AddDate(0, 0, -5)).Error)

	deleted := svc.pruneExpiredOnce()
	require.Equal(t, 0, deleted)                    // 基被拒删，子未超期不在裁剪集
	require.Equal(t, int64(2), countBackups(t, db)) // 链完整保留
}

// TestBackup_CreateRejectsConcurrentCreate 同一实例并发创建备份必须被拒：
// 两个任务会同时打包同一工作目录（抢 IO）并产出两份语义重复的归档。
func TestBackup_CreateRejectsConcurrentCreate(t *testing.T) {
	db := newBackupTestDB(t)
	svc := NewBackupService(db, nil)

	// 先占住名额（模拟第一个任务正在跑），再发起第二个。
	release, ok := svc.beginBackup(1)
	require.True(t, ok)
	defer release()

	_, err := svc.CreateWithOptions(1, "dup", CreateOptions{})
	require.ErrorIs(t, err, ErrBackupInFlight)

	// 释放后可以正常创建（不误伤正常路径）。
	release()
	backup, err := svc.CreateWithOptions(1, "ok", CreateOptions{})
	require.NoError(t, err)
	require.NotZero(t, backup.ID)
}

// TestBackup_RestoreAndCreateAreMutuallyExclusive 恢复与创建必须互斥：
// 恢复在解包覆盖工作目录，备份在打包同一目录，并发会产出半新半旧的混合归档。
func TestBackup_RestoreAndCreateAreMutuallyExclusive(t *testing.T) {
	db := newBackupTestDB(t)
	svc := NewBackupService(db, nil)

	releaseRestore, ok := svc.beginRestore(1)
	require.True(t, ok)
	// 恢复在途时不能开新备份。
	_, err := svc.CreateWithOptions(1, "blocked-by-restore", CreateOptions{})
	require.ErrorIs(t, err, ErrBackupInFlight)
	releaseRestore()

	// 反向：备份在途时不能开恢复。
	releaseCreate, ok := svc.beginBackup(1)
	require.True(t, ok)
	_, ok = svc.beginRestore(1)
	require.False(t, ok, "备份在途时恢复应被拒")
	releaseCreate()

	// 释放后恢复可进入。
	release, ok := svc.beginRestore(1)
	require.True(t, ok)
	release()
}

// TestRestore_RejectedWhenWorldBackupInFlight 反向互斥缺口回归：
// 世界备份在途（pending/running）时恢复必须拒绝——进程内 restoreInFlight 集合
// 只覆盖本进程的备份恢复，世界备份任务由另一编排器驱动，不查任务表就会
// 「备份打包途中被恢复覆盖工作目录」，备份命中源变化或以恢复后状态静默成功。
func TestRestore_RejectedWhenWorldBackupInFlight(t *testing.T) {
	db := newBackupTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Task{}))
	node := &model.Node{UUID: "node-wb-restore-" + t.Name(), Name: "alpha", Host: "127.0.0.1", GRPCPort: 9001, WSPort: 9002, Secret: "s"}
	require.NoError(t, db.Create(node).Error)
	inst := &model.Instance{
		UUID: "inst-wb-restore-" + t.Name(), NodeID: node.ID, Name: "survival", Type: model.InstanceTypeMinecraftJava,
		Role: model.InstanceRoleBackend, ProcessType: model.ProcessTypeDirect, Status: model.InstanceStatusStopped,
		StartCommand: "java -jar server.jar",
	}
	require.NoError(t, db.Create(inst).Error)
	backup := makeBackup(t, db, inst.ID, model.BackupModeFull, nil, nil)

	require.NoError(t, db.Create(&model.Task{
		TaskID: "inflight-wb-restore", NodeID: node.ID, InstanceID: inst.ID,
		Kind: model.TaskKindWorldBackup, State: model.TaskStateRunning, Title: "在途世界备份",
	}).Error)

	// 空 pool：放行路径的异步恢复仅记「节点未连接」，不影响同步返回值断言。
	svc := NewBackupService(db, cpgrpc.NewClientPool())
	err := svc.Restore(backup.ID)
	require.ErrorIs(t, err, ErrBackupInFlight, "世界备份在途时恢复必须拒绝")

	// 在途任务落终态后应恢复放行。
	require.NoError(t, db.Model(&model.Task{}).Where("task_id = ?", "inflight-wb-restore").
		Update("state", model.TaskStateSucceeded).Error)
	svc = NewBackupService(db, cpgrpc.NewClientPool())
	require.NoError(t, svc.Restore(backup.ID))
}
