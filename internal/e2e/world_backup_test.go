//go:build e2e

package e2e

import (
	"context"
	"crypto/rand"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jhump/grpctunnel"
	"github.com/jhump/grpctunnel/tunnelpb"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"

	"github.com/wcpe/JianManager/internal/controlplane/config"
	"github.com/wcpe/JianManager/internal/controlplane/database"
	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/service"
	"github.com/wcpe/JianManager/internal/platform/dataroot"
	"github.com/wcpe/JianManager/internal/platform/worldbackup"
	workergrpc "github.com/wcpe/JianManager/internal/worker/grpc"
	"github.com/wcpe/JianManager/internal/worker/process"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// TestE2E_WorldBackup 仅使用显式指定的本机测试桶，进程内建立认证反向隧道，实际执行 restic。
// 预先准备独立的对象存储测试凭据，测试为每个随机实例生成一次性仓库口令。
func TestE2E_WorldBackup(t *testing.T) {
	if os.Getenv("JM_TEST_WORLD_BACKUP") != "1" {
		t.Skip("需要隔离 RustFS 测试桶和预装 restic")
	}
	endpoint, bucket, tool := os.Getenv("JM_TEST_ENDPOINT"), os.Getenv("JM_TEST_BUCKET"), os.Getenv("JM_TEST_RESTIC")
	host, _, err := net.SplitHostPort(endpoint)
	require.NoError(t, err)
	require.True(t, net.ParseIP(host).IsLoopback())
	require.Regexp(t, `^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`, bucket)
	require.True(t, filepath.IsAbs(tool))
	require.Equal(t, "restic", filepath.Base(tool))
	if _, err := os.Stat(tool); err != nil {
		require.NoError(t, err)
	}
	probe := exec.CommandContext(t.Context(), tool, "version")
	probe.Env = []string{}
	require.NoError(t, probe.Run())
	require.True(t, os.Getenv("AWS_ACCESS_KEY_ID") != "" && os.Getenv("AWS_SECRET_ACCESS_KEY") != "")
	t.Setenv("PATH", filepath.Dir(tool)+string(os.PathListSeparator)+os.Getenv("PATH"))
	root, err := dataroot.Init(t.TempDir())
	require.NoError(t, err)
	db, err := database.New(config.DatabaseConfig{Driver: "sqlite", DSN: filepath.Join(t.TempDir(), "world.db")})
	require.NoError(t, err)
	sql, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, sql.Close()) })
	require.NoError(t, database.AutoMigrate(db))
	node := model.Node{UUID: uuid.NewString(), Secret: uuid.NewString(), Name: "world-test", Status: model.NodeStatusOnline}
	require.NoError(t, db.Create(&node).Error)
	inst := model.Instance{UUID: uuid.NewString(), NodeID: node.ID, Status: model.InstanceStatusStopped, Name: "fixture"}
	require.NoError(t, db.Create(&inst).Error)
	st := model.BackupStorage{Name: "test", Type: model.BackupStorageS3, Endpoint: endpoint, Bucket: bucket, Prefix: "jm-fixture/controller", AccessKeyEnv: "${AWS_ACCESS_KEY_ID}", SecretKeyEnv: "${AWS_SECRET_ACCESS_KEY}"}
	_, err = service.NewBackupStorageService(db).Create(&st)
	require.NoError(t, err)
	const passRef = "JM_WORLD_BACKUP_FIXTURE"
	password := uuid.NewString()
	t.Setenv(passRef, password)
	// 只有测试夹具负责初始化；使用单独的环境，不继承宿主上的其他仓库设置。
	repo := "s3:http://" + endpoint + "/" + bucket + "/" + st.Prefix + "/" + worldbackup.RepositoryDir + "/" + inst.UUID
	fixtureDir := t.TempDir()
	restic := func(args ...string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, tool, append([]string{"--no-cache", "-o", "s3.bucket-lookup=path"}, args...)...)
		cmd.Env = []string{"RESTIC_REPOSITORY=" + repo, "RESTIC_PASSWORD=" + password, "AWS_ACCESS_KEY_ID=" + os.Getenv("AWS_ACCESS_KEY_ID"), "AWS_SECRET_ACCESS_KEY=" + os.Getenv("AWS_SECRET_ACCESS_KEY"), "AWS_DEFAULT_REGION=us-east-1", "HOME=" + fixtureDir, "TMPDIR=" + fixtureDir}
		require.NoError(t, cmd.Run())
	}
	restic("init")
	work := root.Abs("var/servers/fixture")
	require.NoError(t, os.MkdirAll(filepath.Join(work, "island"), 0700))
	require.NoError(t, os.MkdirAll(filepath.Join(work, "plugins/Inventory/data"), 0700))
	world := make([]byte, 2<<20)
	_, err = rand.Read(world)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(work, "island/level.dat"), world, 0600))
	pluginPath := "plugins/Inventory/data/items"
	require.NoError(t, os.WriteFile(filepath.Join(work, pluginPath), []byte("first"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(work, "unselected"), []byte("outside"), 0600))
	manager := process.NewManager(t.TempDir())
	require.NoError(t, manager.Create(inst.UUID, inst.Name, "", "", work, nil, false, process.ProcessTypeDirect, "", "", 0, 0))
	pool := cpgrpc.NewClientPool()
	reg := cpgrpc.NewTunnelRegistry(db)
	pool.SetTunnelProvider(reg)
	server := grpc.NewServer(grpc.ChainStreamInterceptor(reg.StreamAuthInterceptor()))
	tunnelpb.RegisterTunnelServiceServer(server, reg.Service())
	// 使用实际回环地址，走与跨进程部署一致的隧道来源判定。
	lis, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	go func() { _ = server.Serve(lis) }()
	t.Cleanup(server.Stop)
	conn, err := grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	reverse := grpctunnel.NewReverseTunnelServer(tunnelpb.NewTunnelServiceClient(conn))
	workerpb.RegisterWorkerServiceServer(reverse, workergrpc.NewServer(manager, node.UUID, nil, nil, root))
	ctx, cancel := context.WithCancel(metadata.AppendToOutgoingContext(t.Context(), "node-uuid", node.UUID, "node-secret", node.Secret))
	t.Cleanup(cancel)
	go func() { _, _ = reverse.Serve(ctx) }()
	require.Eventually(t, func() bool { _, ok := pool.Get(node.UUID); return ok }, 5*time.Second, 10*time.Millisecond)
	require.NoError(t, db.Create(&model.AlertRule{Name: "world-test", TriggerType: model.AlertTriggerBackupFailed, Enabled: true}).Error)
	dispatcher := service.NewAlertDispatcher(db)
	t.Cleanup(dispatcher.Stop)
	svc := service.NewWorldBackupService(db, pool, service.NewTaskService(db))
	t.Cleanup(svc.Stop)
	svc.SetFailureHook(service.NewAlertEventTriggers(db, dispatcher, nil, nil).OnWorldBackupFailed)
	policy, err := svc.PutPolicy(inst.ID, service.WorldBackupPolicyInput{Enabled: true, WorldDirs: []string{"island"}, PluginDirs: []string{"plugins/Inventory/data"}, PasswordEnv: passRef, StorageID: st.ID, IntervalMinutes: 30, KeepLast: 2, ConfirmRetention: true}, 0)
	require.NoError(t, err)
	// 仅移动夹具的到期时刻，触发真实调度器首轮检查。
	require.NoError(t, db.Model(policy).Update("next_run_at", time.Now().UTC().Add(-time.Minute)).Error)
	require.NoError(t, svc.Start())
	wait := func(n int64) model.WorldBackupRun {
		t.Helper()
		var row model.WorldBackupRun
		require.Eventually(t, func() bool {
			page, err := svc.ListRuns(inst.ID, 1, 10)
			if err != nil || page.Total != n || len(page.Items) == 0 {
				return false
			}
			row = page.Items[0]
			return row.FinishedAt != nil
		}, time.Minute, 100*time.Millisecond)
		t.Logf("第 %d 次，触发 %s，状态 %s，文件 %d，逻辑字节 %d，新增字节 %d，保留 %s，错误码 %s", n, row.Trigger, row.State, row.FileCount, row.TotalBytes, row.AddedBytes, row.Retention, row.ErrorCode)
		return row
	}
	require.Eventually(t, func() bool { page, err := svc.ListRuns(inst.ID, 1, 1); return err == nil && page.Total == 1 }, 5*time.Second, 10*time.Millisecond)
	_, err = svc.Run(inst.ID, 0)
	require.ErrorIs(t, err, service.ErrBackupInFlight)
	first := wait(1)
	require.Equal(t, "scheduled", first.Trigger)
	require.Equal(t, "succeeded", first.State)
	require.Equal(t, int64(2), first.FileCount)
	require.NoError(t, os.WriteFile(filepath.Join(work, pluginPath), []byte("second"), 0600))
	_, err = svc.Run(inst.ID, 0)
	require.NoError(t, err)
	second := wait(2)
	require.Equal(t, "manual", second.Trigger)
	require.Equal(t, "succeeded", second.State)
	require.Less(t, second.AddedBytes, first.AddedBytes)
	require.Equal(t, first.RepositoryID, second.RepositoryID)
	require.NotEqual(t, first.SnapshotID, second.SnapshotID)
	t.Setenv(passRef, uuid.NewString())
	_, err = svc.Run(inst.ID, 0)
	require.NoError(t, err)
	require.Equal(t, "AUTH_FAILED", wait(3).ErrorCode)
	t.Setenv(passRef, password)
	restore := t.TempDir()
	restic("restore", first.SnapshotID, "--target", restore)
	for name, want := range map[string][]byte{"island/level.dat": world, pluginPath: []byte("first")} {
		got, err := os.ReadFile(filepath.Join(restore, name))
		require.NoError(t, err)
		require.Equal(t, want, got)
	}
	require.NoFileExists(t, filepath.Join(restore, "unselected"))
	_, err = svc.Run(inst.ID, 0)
	require.NoError(t, err)
	third := wait(4)
	require.Equal(t, "succeeded", third.Retention)
	page, err := svc.ListRuns(inst.ID, 1, 10)
	require.NoError(t, err)
	require.NotNil(t, page.Items[3].RemovedAt)
	require.Nil(t, page.Items[2].RemovedAt)
	// 模拟清理已落到远端但回执丢失。只操作本次创建的隔离仓库，随后必须保留仍可读的第二份。
	require.Equal(t, "succeeded", third.State)
	require.NotEmpty(t, third.SnapshotID)
	restic("forget", third.SnapshotID)
	_, err = svc.Run(inst.ID, 0)
	require.NoError(t, err)
	fourth := wait(5)
	require.Equal(t, "succeeded", fourth.State)
	require.Equal(t, "succeeded", fourth.Retention)
	page, err = svc.ListRuns(inst.ID, 1, 10)
	require.NoError(t, err)
	require.Len(t, page.Items, 5)
	require.Equal(t, third.RunID, page.Items[1].RunID)
	require.NotNil(t, page.Items[1].RemovedAt, "远端缺失的历史快照应从下一次清理清单移除")
	require.Equal(t, second.RunID, page.Items[3].RunID)
	require.Nil(t, page.Items[3].RemovedAt)
	restored := t.TempDir()
	restic("restore", second.SnapshotID, "--target", restored)
	items, err := os.ReadFile(filepath.Join(restored, pluginPath))
	require.NoError(t, err)
	require.Equal(t, "second", string(items))
	cancel()
	require.Eventually(t, func() bool { return !reg.Connected(node.UUID) }, 5*time.Second, 10*time.Millisecond)
	_, err = svc.Run(inst.ID, 0)
	require.NoError(t, err)
	require.Equal(t, "NODE_OFFLINE", wait(6).ErrorCode)
	svc.Stop()
	var n int64
	require.NoError(t, db.Model(&model.AlertEvent{}).Where("target_id = ?", inst.ID).Count(&n).Error)
	require.Equal(t, int64(2), n)
}
