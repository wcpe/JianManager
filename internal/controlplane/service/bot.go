package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
)

const BotFleetManagedErrorCode = "BOT_FLEET_MANAGED"

var (
	ErrBotNotFound     = errors.New("Bot 不存在")
	ErrBotFleetManaged = errors.New("该 Bot 由压测会话管理，请在对应会话中操作")
)

// botConnConfig 解析 Bot.Config(JSON)中的连接参数，用于向 Worker 下发 Bot 连接目标。
type botConnConfig struct {
	Server   string `json:"server"`
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Username string `json:"username"`
	Version  string `json:"version"`
	Auth     string `json:"auth"`
	// 保留旧请求的代理配置，由 Worker 明确拒绝不支持的连接方式。
	Bungee json.RawMessage `json:"bungee,omitempty"`
	// DisablePhysics 关闭客户端物理模拟。
	//
	// 压测 Bot 长时间停在大厅等待（如等跨服、等插库）时，客户端物理模拟可能使它
	// 持续下坠；服务端 allow-flight=false 的反作弊在落地前就判「floating too long」踢人。
	// 关掉物理即可让 Bot 稳稳停在出生点。不填时由 worker 按 behavior 自行决定（保持旧行为）。
	DisablePhysics *bool `json:"disablePhysics,omitempty"`
}

// disablePhysicsOf 读取「是否关闭客户端物理」；未配置时返回 false（沿用 worker 旧口径）。
func disablePhysicsOf(flag *bool) bool {
	return flag != nil && *flag
}

// parseBotConn 解析连接配置；非法/空 JSON 返回零值（由调用方回退默认）。
func parseBotConn(cfg string) botConnConfig {
	var c botConnConfig
	if cfg != "" {
		if err := json.Unmarshal([]byte(cfg), &c); err != nil {
			slog.Debug("解析 Bot 连接配置失败，使用默认连接参数", "error", err)
		}
	}
	return c
}

// botConnTarget 据 Bot.Config 与所属实例解析 Bot 连接目标（host/port + 其余连接配置）。
// 缺省回环 + 实例 server_port，避免 Bot 连到错误端口；创建与重连复用同一逻辑。
func botConnTarget(bot *model.Bot, instance *model.Instance) (host string, port int, conn botConnConfig) {
	conn = parseBotConn(bot.Config)
	host = conn.Server
	if host == "" {
		host = conn.Host
	}
	if host == "" {
		host = "127.0.0.1"
	}
	port = conn.Port
	if port == 0 && instance != nil {
		port = instance.ServerPort
	}
	if port == 0 {
		port = 25565
	}
	// 默认用 Bot 名作为游戏内用户名（否则 mcbot 用 Bot_xxxx 默认名）。
	if conn.Username == "" {
		conn.Username = sanitizeMCUsername(bot.Name)
	}
	return host, port, conn
}

// sanitizeMCUsername 规整为合法 MC 用户名（[A-Za-z0-9_]，≤16 位）；无合法字符返回空，
// 交由 mcbot 兜底默认名。
func sanitizeMCUsername(name string) string {
	var b strings.Builder
	for _, r := range name {
		if r == '_' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			if b.Len() >= 16 {
				break
			}
		}
	}
	return b.String()
}

// mapWorkerBotStatus 把 Worker/mcbot 上报的状态字符串映射为模型状态枚举。
func mapWorkerBotStatus(s string) model.BotStatus {
	switch s {
	case "connecting":
		return model.BotStatusConnecting
	case "connected":
		return model.BotStatusConnected
	case "disconnected":
		return model.BotStatusDisconnected
	case "error":
		return model.BotStatusError
	case "stopped":
		return model.BotStatusStopped
	default:
		return model.BotStatus(s)
	}
}

// BotService Bot 管理服务。
type BotService struct {
	gameOwners sync.Map // Bot ID → 运行编号，手动操作只持有到 RPC 返回。
	db         *gorm.DB
	pool       *grpc.ClientPool
	resolver   *BotExecutorResolver
}

// NewBotService 创建 Bot 服务。
func NewBotService(db *gorm.DB, pool *grpc.ClientPool) *BotService {
	return &BotService{db: db, pool: pool, resolver: NewBotExecutorResolver(db)}
}

// CreateBotRequest 创建 Bot 请求。
type CreateBotRequest struct {
	InstanceID      uint            `json:"instanceId" binding:"required"`
	Name            string          `json:"name" binding:"required"`
	Config          string          `json:"config"` // JSON
	Behavior        string          `json:"behavior"`
	Target          string          `json:"target"`
	BehaviorConfig  json.RawMessage `json:"behaviorConfig,omitempty"`
	StressSessionID *uint           `json:"-"`
}

// Create 创建 Bot 并委托 Worker 启动 Bot 连接。
func (s *BotService) Create(req CreateBotRequest) (*model.Bot, error) {
	bot := &model.Bot{
		InstanceID:      req.InstanceID,
		Name:            req.Name,
		Config:          req.Config,
		Behavior:        req.Behavior,
		Target:          req.Target,
		Status:          model.BotStatusPending,
		StressSessionID: req.StressSessionID,
		/*
		 * 创建即表达"期望它运行"。
		 *
		 * 不写会落到列的默认值 `stopped`（model/bot.go 的 `default:stopped`），
		 * 于是刚建出来的 Bot 在账本上就是"期望停止"——后续所有按 desired_state 筛选的
		 * 归真机制（新鲜度收敛 / 失效回收 / Worker 重启后的 reconcile）都不会管它。
		 *
		 * 这违反 `docs/specs/bot-runtime-recovery/spec.md`「创建/启动：DesiredState=running，
		 * DesiredStateGeneration 从 1 开始」。Fleet 建 Bot 路径（bot_load_execution.go）
		 * 一直是对的，这里是 V1 单建路径的漏配。
		 */
		DesiredState:           model.BotDesiredRunning,
		DesiredStateGeneration: 1,
	}
	if err := s.db.Create(bot).Error; err != nil {
		return nil, fmt.Errorf("创建 Bot 失败: %w", err)
	}

	// 委托 Worker 创建 Bot 连接。失败不阻塞 DB 创建（记录保留，依赖装好后可重连），
	// 但必须把失败写进 Bot 本身（status=error + lastError）随创建响应带回——此前只 slog.Warn
	// 吞掉，API 照发 201，真机表现为「bot 永远 pending、服务器/bot 两侧零反馈」。
	if err := s.delegateCreateBot(bot, req.BehaviorConfig); err != nil {
		slog.Warn("委托 Worker 创建 Bot 失败", "botID", bot.ID, "error", err)
		bot.Status = model.BotStatusError
		bot.LastError = err.Error()
		_ = s.db.Model(bot).Updates(map[string]any{"status": bot.Status, "last_error": bot.LastError}).Error
	}

	return bot, nil
}

// GetByID 获取 Bot 详情。
func (s *BotService) GetByID(id uint) (*model.Bot, error) {
	var bot model.Bot
	if err := s.db.First(&bot, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrBotNotFound
		}
		return nil, err
	}
	s.refreshStatus(&bot)
	return &bot, nil
}

// Delete 删除 Bot 并委托 Worker 停止连接。
func (s *BotService) Delete(id uint) error {
	if _, busy := s.gameOwners.LoadOrStore(id, "manual"); busy {
		return ErrGameBusy
	}
	defer s.gameOwners.Delete(id)
	var bot model.Bot
	if err := s.db.First(&bot, id).Error; err != nil {
		return ErrBotNotFound
	}

	if isFleetOwnedBot(&bot) {
		return ErrBotFleetManaged
	}
	if err := s.delegateDeleteBot(&bot); err != nil {
		return fmt.Errorf("停止 Bot 失败，已保留记录: %w", err)
	}
	return s.db.Where("load_batch_id IS NULL AND stress_session_id IS NULL").Delete(&model.Bot{}, id).Error
}

// UpdateBehavior 更新 Bot 行为并委托 Worker 切换。
func (s *BotService) UpdateBehavior(id uint, behavior, target string, targetProvided ...bool) error {
	if _, busy := s.gameOwners.LoadOrStore(id, "manual"); busy {
		return ErrGameBusy
	}
	defer s.gameOwners.Delete(id)
	var bot model.Bot
	if err := s.db.First(&bot, id).Error; err != nil {
		return ErrBotNotFound
	}
	if isFleetOwnedBot(&bot) {
		return ErrBotFleetManaged
	}
	provided := len(targetProvided) == 0 || targetProvided[0]
	if !provided {
		target = bot.Target
	}
	if err := s.delegateSetBehavior(&bot, behavior, target); err != nil {
		return err
	}
	changes := map[string]any{"behavior": behavior}
	if provided {
		changes["target"] = target
	}
	return s.db.Model(&bot).Updates(changes).Error
}

func isFleetOwnedBot(bot *model.Bot) bool {
	return bot != nil && (bot.LoadBatchID != nil || bot.StressSessionID != nil)
}

// delegateCreateBot 委托 Worker 创建 Bot 连接。
func (s *BotService) delegateCreateBot(bot *model.Bot, behaviorConfig json.RawMessage) error {
	client, instance, node, err := s.getWorkerClient(bot)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// 解析连接目标：优先 Config 显式指定，否则回退到实例监听端口（同机回环）。
	host, port, conn := botConnTarget(bot, instance)

	resp, err := client.Worker.CreateBot(ctx, &workerpb.CreateBotRequest{
		BotUuid:        bot.UUID,
		InstanceUuid:   instance.UUID,
		Name:           bot.Name,
		Host:           host,
		Port:           int32(port),
		Username:       conn.Username,
		Version:        conn.Version,
		Auth:           conn.Auth,
		Behavior:       bot.Behavior,
		Target:         bot.Target,
		BehaviorConfig: string(behaviorConfig),
		BungeeConfig:   string(conn.Bungee),
		DisablePhysics: disablePhysicsOf(conn.DisablePhysics),
	})
	if err != nil {
		return fmt.Errorf("gRPC CreateBot 失败: %w", err)
	}
	if !resp.Success {
		return fmt.Errorf("Worker CreateBot 失败: %s", resp.Error)
	}

	// Bot 连接是异步的：先置 connecting，真实状态由读取时经 ListBots 拉取回填（refreshStatus）。
	// 委托成功即清空 lastError（覆盖「上次失败→依赖装好重连成功」的翻篇）。
	status := model.BotStatusConnecting
	if resp.Status != "" {
		status = mapWorkerBotStatus(resp.Status)
	}
	bot.Status = status
	bot.LastError = ""
	bot.WorkerID = node.UUID
	_ = s.db.Model(bot).Updates(map[string]any{"status": status, "last_error": "", "worker_id": node.UUID}).Error
	return nil
}

// refreshStatus 只对已知缺失的目标使用记录的 Worker，查询异常时保留上次状态。
func (s *BotService) refreshStatus(bot *model.Bot) {
	if bot.LoadBatchID != nil {
		return
	}
	if _, _, err := s.resolver.Resolve(bot); err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return
	}
	if uuid := observationNodeUUID(bot); uuid != "" {
		_ = s.refreshWorkerBots(context.Background(), uuid, []*model.Bot{bot})
	}
}

// applyBotObservation 只消费成功取得的 Worker 名单。手动 Bot 在 Worker 重启后可能
// 已无对应进程，不能沿用旧的在线标记。保留其期望状态，由用户选择是否重连。
func (s *BotService) applyBotObservation(bot *model.Bot, status string, present bool) {
	if bot.LoadBatchID != nil {
		return
	}
	next, reason := mapWorkerBotStatus(status), bot.LastError
	if !present {
		if isFleetOwnedBot(bot) || bot.DesiredState != model.BotDesiredRunning ||
			(bot.Status != model.BotStatusConnected && bot.Status != model.BotStatusConnecting) {
			return
		}
		next, reason = model.BotStatusDisconnected, botStatusErrorCodeMissing
	} else if reason == botStatusErrorCodeMissing && (next == model.BotStatusConnected || next == model.BotStatusConnecting) {
		reason = ""
	}
	if next == "" || (next == bot.Status && reason == bot.LastError) {
		return
	}
	// 快照请求在途期间可能已触发停止、删除或重连。旧观测不能覆盖更新的代次。
	updates := map[string]any{"status": next}
	if reason != bot.LastError {
		updates["last_error"] = reason
	}
	result := s.db.Model(&model.Bot{}).
		Where("id = ? AND uuid = ? AND status = ? AND desired_state_generation = ? AND load_batch_id IS NULL",
			bot.ID, bot.UUID, bot.Status, bot.DesiredStateGeneration).
		Updates(updates)
	if result.Error != nil {
		slog.Warn("回写 Bot 状态失败", "botID", bot.ID, "error", result.Error)
	} else if result.RowsAffected > 0 {
		bot.Status, bot.LastError = next, reason
	}
}

// SendCommand 向 Bot 下发聊天/控制命令（同步委托 Worker，复用 SendBotCommand RPC）。
// 链路：CP → Worker(SendBotCommand) → mcbot（SendCommand）。
func (s *BotService) SendCommand(id uint, command string) error {
	if _, busy := s.gameOwners.LoadOrStore(id, "manual"); busy {
		return ErrGameBusy
	}
	defer s.gameOwners.Delete(id)
	var bot model.Bot
	if err := s.db.First(&bot, id).Error; err != nil {
		return ErrBotNotFound
	}

	if isFleetOwnedBot(&bot) {
		return ErrBotFleetManaged
	}

	client, _, _, err := s.getWorkerClient(&bot)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	resp, err := client.Worker.SendBotCommand(ctx, &workerpb.SendBotCommandRequest{
		BotUuid: bot.UUID,
		Command: command,
	})
	if err != nil {
		return fmt.Errorf("gRPC SendBotCommand 失败: %w", err)
	}
	if !resp.Success {
		return fmt.Errorf("Worker SendBotCommand 失败: %s", resp.Error)
	}
	return nil
}

// StreamEvents 订阅单个 Bot 在所属 Worker 上的实时事件流。
func (s *BotService) StreamEvents(ctx context.Context, id uint) (*model.Bot, workerpb.WorkerService_StreamBotEventsClient, error) {
	var bot model.Bot
	if err := s.db.First(&bot, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, ErrBotNotFound
		}
		return nil, nil, err
	}

	client, _, _, err := s.getWorkerClient(&bot)
	if err != nil {
		return nil, nil, err
	}
	stream, err := client.Worker.StreamBotEvents(ctx, &workerpb.StreamBotEventsRequest{BotUuid: bot.UUID})
	if err != nil {
		return nil, nil, fmt.Errorf("gRPC StreamBotEvents 失败: %w", err)
	}
	return &bot, stream, nil
}

// delegateDeleteBot 委托 Worker 停止 Bot。
func (s *BotService) delegateDeleteBot(bot *model.Bot) error {
	client, _, _, err := s.getWorkerClient(bot)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	resp, err := client.Worker.DeleteBot(ctx, &workerpb.DeleteBotRequest{BotUuid: bot.UUID})
	if err != nil {
		return fmt.Errorf("gRPC DeleteBot 失败: %w", err)
	}
	if !resp.Success {
		return fmt.Errorf("Worker DeleteBot 失败: %s", resp.Error)
	}
	return nil
}

// delegateSetBehavior 委托 Worker 切换 Bot 行为。
func (s *BotService) delegateSetBehavior(bot *model.Bot, behavior, target string) error {
	client, _, _, err := s.getWorkerClient(bot)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	resp, err := client.Worker.SetBotBehavior(ctx, &workerpb.SetBotBehaviorRequest{
		BotUuid:  bot.UUID,
		Behavior: behavior,
		Target:   target,
	})
	if err != nil {
		return fmt.Errorf("gRPC SetBotBehavior 失败: %w", err)
	}
	if !resp.Success {
		return fmt.Errorf("Worker SetBotBehavior 失败: %s", resp.Error)
	}
	return nil
}

// getWorkerClient 按规则解析实际执行节点并取得 gRPC 客户端。
func (s *BotService) getWorkerClient(bot *model.Bot) (*grpc.Client, *model.Instance, *model.Node, error) {
	node, instance, err := s.resolver.Resolve(bot)
	if err != nil {
		return nil, nil, nil, err
	}
	client, ok := s.pool.Get(node.UUID)
	if !ok {
		return nil, nil, nil, fmt.Errorf("Worker %s 未连接", node.UUID)
	}
	return client, instance, node, nil
}
