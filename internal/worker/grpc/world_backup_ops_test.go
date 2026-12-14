package grpc

import (
	"context"
	"os"
	"path/filepath"
	"testing"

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
