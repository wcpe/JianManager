package service

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"

	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
)

func TestConfigService_WriteWithCASRejectsStaleThenWrites(t *testing.T) {
	db := newConfigTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Node{}, &model.Instance{}))
	const nodeUUID = "node-cas"
	const instUUID = "inst-cas"
	workDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(workDir, "server.properties"), []byte("motd=old\n"), 0644))
	pool := cpgrpc.NewClientPool()
	conn := newConfigWorkerConn(t, nodeUUID, instUUID, workDir)
	pool.SetWorkerClientForTest(nodeUUID, workerpb.NewWorkerServiceClient(conn))
	node := &model.Node{UUID: nodeUUID, Name: "cas-node", Host: "127.0.0.1", GRPCPort: 1, WSPort: 2, Secret: "s"}
	require.NoError(t, db.Create(node).Error)
	inst := &model.Instance{UUID: instUUID, NodeID: node.ID, Name: "cas", Type: model.InstanceTypeMinecraftJava, ProcessType: model.ProcessTypeDirect, StartCommand: "java -jar server.jar", WorkDir: workDir}
	require.NoError(t, db.Create(inst).Error)
	svc := NewConfigService(db, pool)

	zero := uint(0)
	_, _, err := svc.WriteWithCAS(inst.ID, "server.properties", "motd=bad\n", "stale", 1, CASBaseline{ExpectedRevision: &zero, ExpectedSHA256: "deadbeef"})
	require.ErrorIs(t, err, ErrCASConflict)
	got, rerr := os.ReadFile(filepath.Join(workDir, "server.properties"))
	require.NoError(t, rerr)
	require.Equal(t, "motd=old\n", string(got), "CAS 冲突必须零副作用")

	cur, rerr := svc.Read(inst.ID, "server.properties")
	require.NoError(t, rerr)
	versionID, _, werr := svc.WriteWithCAS(inst.ID, "server.properties", "motd=new\n", "ok", 1, CASBaseline{ExpectedRevision: &zero, ExpectedSHA256: sha256HexText(cur.Content)})
	require.NoError(t, werr)
	require.NotZero(t, versionID)
	got, rerr = os.ReadFile(filepath.Join(workDir, "server.properties"))
	require.NoError(t, rerr)
	require.Equal(t, "motd=new\n", string(got))

	_, _, err = svc.WriteWithCAS(inst.ID, "server.properties", "motd=bad2\n", "stale2", 1, CASBaseline{ExpectedRevision: &zero, ExpectedSHA256: sha256HexText(cur.Content)})
	require.ErrorIs(t, err, ErrCASConflict, "旧基线在成功写入后必须失效")
}

func newFileCASFixture(t *testing.T) (*FileService, *FileVersionService, uint, string) {
	t.Helper()
	db := newConfigTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Node{}, &model.Instance{}, &model.FileVersion{}))
	const nodeUUID = "node-file-cas"
	const instUUID = "inst-file-cas"
	workDir := t.TempDir()
	pool := cpgrpc.NewClientPool()
	conn := newConfigWorkerConn(t, nodeUUID, instUUID, workDir)
	pool.SetWorkerClientForTest(nodeUUID, workerpb.NewWorkerServiceClient(conn))
	node := &model.Node{UUID: nodeUUID, Name: "file-cas-node", Host: "127.0.0.1", GRPCPort: 1, WSPort: 2, Secret: "s", Status: model.NodeStatusOnline}
	require.NoError(t, db.Create(node).Error)
	inst := &model.Instance{UUID: instUUID, NodeID: node.ID, Name: "file-cas", Type: model.InstanceTypeMinecraftJava, ProcessType: model.ProcessTypeDirect, StartCommand: "java -jar server.jar", WorkDir: workDir}
	require.NoError(t, db.Create(inst).Error)
	return NewFileService(db, pool), NewFileVersionService(db, pool, DefaultFileVersionConfig()), inst.ID, workDir
}

func TestFileService_CASRenameChmodDeleteZeroSideEffect(t *testing.T) {
	fileSvc, _, instID, workDir := newFileCASFixture(t)
	require.NoError(t, os.WriteFile(filepath.Join(workDir, "notes.txt"), []byte("old"), 0644))
	wrong := CASBaseline{ExpectedSHA256: "deadbeef"}
	good := CASBaseline{ExpectedSHA256: sha256HexText("old")}

	require.ErrorIs(t, fileSvc.WithCAS(instID, "notes.txt", wrong, func() error {
		return fileSvc.RenameFile(instID, "notes.txt", "renamed.txt")
	}), ErrCASConflict)
	_, statErr := os.Stat(filepath.Join(workDir, "notes.txt"))
	require.NoError(t, statErr, "冲突时不得重命名")
	_, statErr = os.Stat(filepath.Join(workDir, "renamed.txt"))
	require.True(t, os.IsNotExist(statErr), "冲突时不得产生新路径")

	require.NoError(t, fileSvc.WithCAS(instID, "notes.txt", good, func() error {
		return fileSvc.RenameFile(instID, "notes.txt", "renamed.txt")
	}))
	_, statErr = os.Stat(filepath.Join(workDir, "renamed.txt"))
	require.NoError(t, statErr)

	goodRenamed := CASBaseline{ExpectedSHA256: sha256HexText("old")}
	require.ErrorIs(t, fileSvc.WithCAS(instID, "renamed.txt", wrong, func() error {
		_, err := fileSvc.ChmodPath(instID, "renamed.txt", "600")
		return err
	}), ErrCASConflict)
	info, err := os.Stat(filepath.Join(workDir, "renamed.txt"))
	require.NoError(t, err)
	require.NotZero(t, info.Mode().Perm()&0600, "冲突时权限不应改变")
	beforeMode := info.Mode().Perm()
	require.NoError(t, fileSvc.WithCAS(instID, "renamed.txt", goodRenamed, func() error {
		_, err := fileSvc.ChmodPath(instID, "renamed.txt", "600")
		return err
	}))
	info, err = os.Stat(filepath.Join(workDir, "renamed.txt"))
	require.NoError(t, err)
	if runtime.GOOS != "windows" && beforeMode != 0600 {
		require.Equal(t, os.FileMode(0600), info.Mode().Perm())
	}

	require.ErrorIs(t, fileSvc.WithCAS(instID, "renamed.txt", wrong, func() error {
		return fileSvc.DeleteFile(instID, "renamed.txt")
	}), ErrCASConflict)
	_, statErr = os.Stat(filepath.Join(workDir, "renamed.txt"))
	require.NoError(t, statErr, "冲突时不得删除")
	require.NoError(t, fileSvc.WithCAS(instID, "renamed.txt", goodRenamed, func() error {
		return fileSvc.DeleteFile(instID, "renamed.txt")
	}))
	_, statErr = os.Stat(filepath.Join(workDir, "renamed.txt"))
	require.True(t, os.IsNotExist(statErr))
}

func TestFileService_CASRollbackZeroSideEffect(t *testing.T) {
	fileSvc, verSvc, instID, workDir := newFileCASFixture(t)
	require.NoError(t, os.WriteFile(filepath.Join(workDir, "app.conf"), []byte("v1"), 0644))
	require.NoError(t, verSvc.SnapshotBeforeWrite(instID, "app.conf", 1))
	versions, err := verSvc.Versions(instID, "app.conf")
	require.NoError(t, err)
	require.NotEmpty(t, versions)
	versionID := versions[0].ID
	require.NoError(t, os.WriteFile(filepath.Join(workDir, "app.conf"), []byte("v2"), 0644))

	wrong := CASBaseline{ExpectedSHA256: sha256HexText("v1")}
	require.ErrorIs(t, fileSvc.WithCAS(instID, "app.conf", wrong, func() error {
		_, err := verSvc.Rollback(instID, "app.conf", versionID, 1)
		return err
	}), ErrCASConflict)
	got, err := os.ReadFile(filepath.Join(workDir, "app.conf"))
	require.NoError(t, err)
	require.Equal(t, "v2", string(got), "CAS 冲突时回滚必须零副作用")

	good := CASBaseline{ExpectedRevision: uintPtrForTest(uint(versions[0].ID)), ExpectedSHA256: sha256HexText("v2")}
	require.NoError(t, fileSvc.WithCAS(instID, "app.conf", good, func() error {
		_, err := verSvc.Rollback(instID, "app.conf", versionID, 1)
		return err
	}))
	got, err = os.ReadFile(filepath.Join(workDir, "app.conf"))
	require.NoError(t, err)
	require.Equal(t, "v1", string(got))
}

func uintPtrForTest(v uint) *uint { return &v }
