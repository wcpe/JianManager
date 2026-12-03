package service

import (
	"testing"

	"github.com/stretchr/testify/require"

	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// TestInstanceCreate_AutoRestartFalsePersists 回归：创建时显式关闭崩溃自动重启必须落库。
// GORM 对带 default:true 标签的 bool 字段会跳过零值写入——false 到不了 INSERT，
// 数据库默认值 true 永远胜出（真机验收抓到：向导关闭后 auto_restart 仍为 1）。
// 修复后模型去掉 default 标签、值在路由/MCP 层显式解析，false 必须原样落库。
func TestInstanceCreate_AutoRestartFalsePersists(t *testing.T) {
	db := newInstanceUpdateSyncDB(t)
	node := &model.Node{UUID: "node-autorestart-create", Name: "autorestart-node", Host: "127.0.0.1", Status: model.NodeStatusOnline, OS: "linux"}
	require.NoError(t, db.Create(node).Error)

	pool := cpgrpc.NewClientPool()
	pool.SetWorkerClientForTest(node.UUID, &captureInstanceUpdateWorker{})
	svc := NewInstanceService(db, NewGroupService(db), pool)
	t.Cleanup(svc.Shutdown)

	create := func(name string, autoRestart bool) uint {
		inst, err := svc.Create(CreateInstanceRequest{
			NodeID: node.ID, Name: name, Type: model.InstanceTypeMinecraftJava,
			ProcessType: model.ProcessTypeDaemon, StartCommand: "java -jar server.jar nogui",
			AutoRestart: autoRestart,
		})
		require.NoError(t, err)
		return inst.ID
	}

	offID := create("restart-off", false)
	onID := create("restart-on", true)

	var off, on model.Instance
	require.NoError(t, db.First(&off, offID).Error)
	require.NoError(t, db.First(&on, onID).Error)
	require.False(t, off.AutoRestart, "显式关闭必须落库为 false")
	require.True(t, on.AutoRestart, "显式开启必须落库为 true")
}
