package service

import (
	"os"
	"path/filepath"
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
