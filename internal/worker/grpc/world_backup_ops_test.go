package grpc

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/wcpe/JianManager/internal/platform/dataroot"
	"github.com/wcpe/JianManager/internal/worker/process"
	"github.com/wcpe/JianManager/proto/workerpb"
)

func TestWorldBackupProtocolAndAdmission(t *testing.T) {
	root, err := dataroot.Init(t.TempDir())
	require.NoError(t, err)
	manager := process.NewManager(t.TempDir())
	s := NewServer(manager, "node", nil, nil, root)
	req := &workerpb.CreateWorldBackupRequest{
		InstanceUuid: uuid.NewString(), RunId: uuid.NewString(), WorldDirs: []string{"custom"}, PluginDirs: []string{"plugins/A/data"},
		Storage:  &workerpb.StorageBackendSpec{Type: "s3", Endpoint: "example.invalid:9000", Bucket: "backup", AccessKey: "test-key", SecretKey: "test-secret"},
		Password: "test-password", KeepLast: 2, KnownSnapshotIds: []string{}, ExpectedRepositoryId: "",
	}
	data, err := proto.Marshal(req)
	require.NoError(t, err)
	var decoded workerpb.CreateWorldBackupRequest
	require.NoError(t, proto.Unmarshal(data, &decoded))
	require.True(t, proto.Equal(&decoded, req))
	assertCode := func(code string) {
		t.Helper()
		got, err := s.CreateWorldBackup(context.Background(), &decoded)
		require.NoError(t, err)
		require.True(t, proto.Equal(&workerpb.CreateWorldBackupResponse{ErrorCode: code, Retention: "skipped"}, got), "%v", got)
	}
	assertCode("INSTANCE_NOT_STOPPED")
	dir := t.TempDir()
	require.NoError(t, manager.Create(req.InstanceUuid, "server", "", "", dir, nil, false, process.ProcessTypeDirect, "", "", 0, 0))
	_, release, err := manager.BeginWorldBackup(context.Background(), req.InstanceUuid)
	require.NoError(t, err)
	assertCode("BACKUP_IN_PROGRESS")
	release()
	decoded.WorldDirs = []string{"../outside"}
	assertCode("INVALID_PATH")
	decoded.WorldDirs = req.WorldDirs
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "plugins/A/data"), 0700))
	require.NoError(t, os.Mkdir(filepath.Join(dir, "custom"), 0700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "custom/level.dat"), []byte("world"), 0600))
	t.Setenv("PATH", t.TempDir())
	assertCode("TOOL_MISSING")
	_, release, err = manager.BeginWorldBackup(context.Background(), req.InstanceUuid)
	require.NoError(t, err)
	release()
}

func TestWorldBackupAndRestoreExcludeEachOther(t *testing.T) {
	root, err := dataroot.Init(t.TempDir())
	require.NoError(t, err)
	manager := process.NewManager(t.TempDir())
	s := NewServer(manager, "node", nil, nil, root)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	id := uuid.NewString()
	dir := t.TempDir()
	require.NoError(t, manager.Create(id, "server", "", "", dir, nil, false, process.ProcessTypeDirect, "", "", 0, 0))
	t.Run("世界备份先占用", func(t *testing.T) {
		file := filepath.Join(dir, "level.dat")
		require.NoError(t, os.WriteFile(file, []byte("before"), 0600))
		archive, err := s.CreateBackup(ctx, &workerpb.CreateBackupRequest{InstanceUuid: id, BackupUuid: uuid.NewString()})
		require.NoError(t, err)
		require.True(t, archive.Success, archive.Error)
		require.NoError(t, os.WriteFile(file, []byte("after"), 0600))
		_, release, err := manager.BeginWorldBackup(ctx, id)
		require.NoError(t, err)
		defer release()
		req := &workerpb.RestoreBackupRequest{InstanceUuid: id, RelPaths: []string{archive.RelPath}}
		res, err := s.RestoreBackup(ctx, req)
		require.NoError(t, err)
		require.False(t, res.Success)
		require.Contains(t, res.Error, process.ErrWorldBackupInProgress.Error())
		data, err := os.ReadFile(file)
		require.NoError(t, err)
		require.Equal(t, "after", string(data))
		release()
		res, err = s.RestoreBackup(ctx, req)
		require.NoError(t, err)
		require.True(t, res.Success, res.Error)
	})
	t.Run("恢复先占用且失败后释放", func(t *testing.T) {
		started, resume := make(chan struct{}), make(chan struct{})
		finish := sync.OnceFunc(func() { close(resume) })
		announce := sync.OnceFunc(func() { close(started) })
		// 用回环存储替身停在下载阶段，覆盖整个恢复流程在写入前的竞争窗口。
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			announce()
			select {
			case <-resume:
			case <-ctx.Done():
			}
			w.WriteHeader(http.StatusNotFound)
		}))
		defer srv.Close()
		defer finish()
		done := make(chan *workerpb.RestoreBackupResponse, 1)
		go func() {
			res, err := s.RestoreBackup(ctx, &workerpb.RestoreBackupRequest{
				InstanceUuid: id, RelPaths: []string{backupRelPath(id, uuid.NewString())}, StorageKeys: []string{"missing"},
				Storage: &workerpb.StorageBackendSpec{Type: "webdav", Endpoint: srv.URL, AccessKey: "u", SecretKey: "p"},
			})
			if err != nil {
				t.Errorf("恢复请求失败 %v", err)
			}
			done <- res
		}()
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		res, err := s.CreateWorldBackup(ctx, &workerpb.CreateWorldBackupRequest{InstanceUuid: id})
		finish()
		require.NoError(t, err)
		require.Equal(t, "BACKUP_IN_PROGRESS", res.ErrorCode)
		select {
		case restore := <-done:
			require.NotNil(t, restore)
			require.False(t, restore.Success)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		_, release, err := manager.BeginWorldBackup(ctx, id)
		require.NoError(t, err)
		release()
	})
}
