package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	grpcapi "google.golang.org/grpc"

	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// failingCreateBotWorker CreateBot 恒返回 Success=false（模拟 mcbot 未部署或未就绪），
// 其余复用 fakeBotScaleWorker 的成功桩。
type failingCreateBotWorker struct {
	fakeBotScaleWorker
	reason string
}

func (w *failingCreateBotWorker) CreateBot(context.Context, *workerpb.CreateBotRequest, ...grpcapi.CallOption) (*workerpb.CreateBotResponse, error) {
	return &workerpb.CreateBotResponse{Success: false, Error: w.reason}, nil
}

// TestBotCreate_DelegateFailureSurfacesInBot 真机回归：委托 Worker 失败（如未配置 mcbot 路径）
// 此前只 slog.Warn 吞掉、API 照发 201，bot 永卡 pending、两侧零反馈。修复后失败必须写进
// Bot 本身（status=error + lastError）随创建响应带回，前端据此显示可操作原因。
func TestBotCreate_DelegateFailureSurfacesInBot(t *testing.T) {
	db := newBotScaleDB(t)
	pool := cpgrpc.NewClientPool()
	svc := NewBotService(db, pool)
	node := createBotScaleNode(t, db, "节点A", "node-feedback-a")
	inst := createBotScaleInstance(t, db, node.ID, "生存服", 25565)

	const reason = "启动 mcbot 失败: 未配置 bot_worker.binary 或 Go mcbot 未就绪"
	pool.SetWorkerClientForTest(node.UUID, &failingCreateBotWorker{reason: reason})

	bot, err := svc.Create(CreateBotRequest{InstanceID: inst.ID, Name: "DeadBot", Config: `{"auth":"offline"}`, Behavior: "idle"})
	require.NoError(t, err, "记录创建不因委托失败而报错（保留可重连）")
	require.Equal(t, model.BotStatusError, bot.Status, "委托失败必须反映在返回的 Bot 状态上")
	require.Contains(t, bot.LastError, reason, "失败原因必须随响应带回")

	var fromDB model.Bot
	require.NoError(t, db.First(&fromDB, bot.ID).Error)
	require.Equal(t, model.BotStatusError, fromDB.Status)
	require.Contains(t, fromDB.LastError, reason, "失败原因必须落库供行内展示")
}

// TestBotCreate_DelegateSuccessClearsLastError 委托成功路径：状态置 connecting 且 lastError 清空
// （覆盖「上次失败→依赖装好重连成功」翻篇）。
func TestBotCreate_DelegateSuccessClearsLastError(t *testing.T) {
	db := newBotScaleDB(t)
	pool := cpgrpc.NewClientPool()
	svc := NewBotService(db, pool)
	node := createBotScaleNode(t, db, "节点B", "node-feedback-b")
	inst := createBotScaleInstance(t, db, node.ID, "空岛服", 25566)
	pool.SetWorkerClientForTest(node.UUID, &fakeBotScaleWorker{})

	bot, err := svc.Create(CreateBotRequest{InstanceID: inst.ID, Name: "OkBot", Config: `{"auth":"offline"}`, Behavior: "idle"})
	require.NoError(t, err)
	require.Equal(t, model.BotStatusConnecting, bot.Status)
	require.Empty(t, bot.LastError)

	var fromDB model.Bot
	require.NoError(t, db.First(&fromDB, bot.ID).Error)
	require.Equal(t, model.BotStatusConnecting, fromDB.Status)
	require.Empty(t, fromDB.LastError)
}

// TestAccumulateStressBotOutcome 压测结果账本累计纯函数。
func TestAccumulateStressBotOutcome(t *testing.T) {
	s, f := accumulateStressBotOutcome(0, 0, true)
	require.Equal(t, 1, s)
	require.Equal(t, 0, f)
	s, f = accumulateStressBotOutcome(s, f, false)
	require.Equal(t, 1, s)
	require.Equal(t, 1, f)
}
