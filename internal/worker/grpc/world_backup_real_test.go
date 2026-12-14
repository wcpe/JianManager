package grpc

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/platform/dataroot"
	"github.com/wcpe/JianManager/internal/worker/process"
	"github.com/wcpe/JianManager/internal/worker/storage"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// 仅显式授权的回环测试桶可运行。每次随机分配实例专用前缀，独立命令负责初始化和隔离恢复。
func TestWorldBackupRustFS(t *testing.T) {
	if os.Getenv("JM_TEST_WORLD_BACKUP_RUSTFS") != "1" {
		t.Skip("未启用隔离 RustFS 测试")
	}
	const prefix = "jm-fixture/worker/"
	instance := uuid.NewString()
	remote := &workerpb.StorageBackendSpec{Type: "s3", Endpoint: os.Getenv("JM_TEST_ENDPOINT"), Bucket: os.Getenv("JM_TEST_BUCKET"), Prefix: prefix, Region: os.Getenv("AWS_DEFAULT_REGION"), AccessKey: os.Getenv("AWS_ACCESS_KEY_ID"), SecretKey: os.Getenv("AWS_SECRET_ACCESS_KEY")}
	host, _, err := net.SplitHostPort(remote.Endpoint)
	require.NoError(t, err)
	require.True(t, net.ParseIP(host).IsLoopback() || host == "localhost")
	require.True(t, remote.AccessKey != "" && remote.SecretKey != "" && remote.Bucket != "" && !strings.ContainsAny(remote.Bucket, "/\\?#%"))
	bin := os.Getenv("JM_TEST_RESTIC")
	require.True(t, filepath.IsAbs(bin))
	t.Setenv("PATH", filepath.Dir(bin))
	pw, err := os.ReadFile(os.Getenv("RESTIC_PASSWORD_FILE"))
	require.NoError(t, err)
	password := strings.TrimSpace(string(pw))
	require.True(t, len(password) > 0)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	root, err := dataroot.Init(t.TempDir())
	require.NoError(t, err)
	dir := filepath.Join(root.ServersDir(), instance)
	manager := process.NewManager(root.ServersDir())
	require.NoError(t, manager.Create(instance, "world", "", "", dir, nil, false, process.ProcessTypeDirect, "", "", 0, 0))
	client := lifecycleRPCClient(t, NewServer(manager, "node", nil, nil, root))
	world, plugin := "自定义世界", "plugins/Example/save"
	marker := "sample-" + uuid.NewString()
	region := make([]byte, 2<<20)
	_, err = rand.Read(region)
	require.NoError(t, err)
	writeFile(t, dir, world+"/level.dat", marker, time.Now())
	writeFile(t, dir, world+"/region/r.0.0.mca", string(region), time.Now())
	writeFile(t, dir, plugin+"/db", "first", time.Now())
	writeFile(t, dir, "plugins/Example/config.yml", "outside", time.Now())
	base := prefix + "world-backups/" + instance + "/"
	repository := "s3:http://" + remote.Endpoint + "/" + remote.Bucket + "/" + strings.TrimSuffix(base, "/")
	external := func(args ...string) []byte {
		t.Helper()
		cmd := exec.CommandContext(ctx, bin, append([]string{"--no-cache", "--json", "-o", "s3.bucket-lookup=path"}, args...)...)
		cmd.Env = []string{"RESTIC_REPOSITORY=" + repository, "RESTIC_PASSWORD=" + password, "AWS_ACCESS_KEY_ID=" + remote.AccessKey, "AWS_SECRET_ACCESS_KEY=" + remote.SecretKey, "AWS_DEFAULT_REGION=" + remote.Region, "HOME=" + root.Base(), "TMPDIR=" + root.Base()}
		cmd.Dir = dir
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("独立验证命令 %s 失败，%v", args[0], err)
		}
		return out
	}
	external("init")
	req := &workerpb.CreateWorldBackupRequest{InstanceUuid: instance, WorldDirs: []string{world}, PluginDirs: []string{plugin}, Storage: remote, Password: password}
	backup := func() *workerpb.CreateWorldBackupResponse {
		t.Helper()
		req.RunId = uuid.NewString()
		res, err := client.CreateWorldBackup(ctx, req)
		require.NoError(t, err)
		return res
	}
	first := backup()
	require.True(t, first.Success, "首份失败 %s", first.ErrorCode)
	require.Len(t, first.RepositoryId, 64)
	require.Len(t, first.SnapshotId, 64)
	require.Equal(t, int64(3), first.FileCount)
	require.Equal(t, "skipped", first.Retention)
	req.ExpectedRepositoryId, req.KnownSnapshotIds = first.RepositoryId, []string{first.SnapshotId}
	writeFile(t, dir, plugin+"/db", "second", time.Now())
	second := backup()
	require.True(t, second.Success, "增量失败 %s", second.ErrorCode)
	require.NotEqual(t, first.SnapshotId, second.SnapshotId)
	require.Less(t, second.AddedBytes, first.AddedBytes)
	require.Less(t, second.AddedBytes, second.TotalBytes)
	t.Logf("首份及第二份共 %d 个文件，首份新增 %d 字节，第二份逻辑 %d 字节、新增 %d 字节", second.FileCount, first.AddedBytes, second.TotalBytes, second.AddedBytes)
	req.Password = uuid.NewString()
	require.Equal(t, "AUTH_FAILED", backup().ErrorCode)
	req.Password = password
	req.ExpectedRepositoryId = strings.Repeat("0", 64)
	require.Equal(t, "REPOSITORY_MISMATCH", backup().ErrorCode)
	req.ExpectedRepositoryId = first.RepositoryId
	restore := func(id, data string) {
		t.Helper()
		target := t.TempDir()
		external("restore", id, "--target", target)
		for name, content := range map[string][]byte{world + "/level.dat": []byte(marker), world + "/region/r.0.0.mca": region, plugin + "/db": []byte(data)} {
			b, err := os.ReadFile(filepath.Join(target, name))
			require.NoError(t, err)
			require.True(t, bytes.Equal(content, b), "恢复内容不符 %s", name)
		}
		require.NoFileExists(t, filepath.Join(target, "plugins/Example/config.yml"))
	}
	restore(first.SnapshotId, "first")
	restore(second.SnapshotId, "second")
	t.Log("错密和仓库身份不符均被拒绝，两次隔离恢复字节一致")
	// 同标签未入账、异标签误入账的快照都不能被策略移除。
	independent := func(tag string) string {
		t.Helper()
		out := external("backup", "--quiet", "--host", "jm-"+instance, "--tag", tag, "--", world)
		var result struct {
			ID string `json:"snapshot_id"`
		}
		require.NoError(t, json.Unmarshal(out, &result))
		require.Len(t, result.ID, 64)
		return result.ID
	}
	unknown := independent("jm-instance=" + instance)
	other := independent("jm-instance=" + uuid.NewString())
	req.KnownSnapshotIds, req.KeepLast = []string{other, second.SnapshotId, first.SnapshotId}, 2
	third := backup()
	require.True(t, third.Success, "保留备份失败 %s", third.ErrorCode)
	require.Equal(t, "succeeded", third.Retention)
	require.Equal(t, []string{first.SnapshotId}, third.RemovedSnapshotIds)
	var list []struct {
		ID string `json:"id"`
	}
	require.NoError(t, json.Unmarshal(external("snapshots"), &list))
	var ids []string
	for _, s := range list {
		ids = append(ids, s.ID)
	}
	require.ElementsMatch(t, []string{second.SnapshotId, third.SnapshotId, unknown, other}, ids)
	restore(second.SnapshotId, "second")
	t.Log("保留最近两份，异标签及未入账快照均保留，上次快照仍可恢复")
	store, err := storage.NewS3ObjectStore(specToConfig(remote))
	require.NoError(t, err)
	keys, err := store.List(ctx, base)
	require.NoError(t, err)
	require.NotEmpty(t, keys)
	for _, key := range keys {
		require.True(t, strings.HasPrefix(key, base))
		body, err := store.Download(ctx, key)
		require.NoError(t, err)
		data, err := io.ReadAll(body)
		require.NoError(t, body.Close())
		require.NoError(t, err)
		require.False(t, bytes.Contains(data, []byte(marker)) || bytes.Contains(data, region[:64]))
	}
	t.Logf("已逐个读取本次仓库的 %d 个对象，均不含明文样本", len(keys))
}
