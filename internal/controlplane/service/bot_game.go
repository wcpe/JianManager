package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	pb "github.com/wcpe/JianManager/proto/botgamepb"
)

// BotGameService 为每个独立 Bot 串行准入手动操作和测试，状态只保留最近一次运行。
type BotGameService struct {
	bots    *BotService
	routes  *BotStressSessionService
	files   BotRouteFiles
	players *PlayerService
	auth    *AuthzService
	mu      sync.Mutex
	reports map[uint]*gameRun
	active  int
}

var (
	ErrGameBusy        = errors.New("机器人正在执行其他操作")
	ErrGameInvalid     = errors.New("游戏操作参数无效")
	ErrGameUnavailable = errors.New("请升级 Worker 和 mcbot 以支持游戏交互")
	ErrGameMissing     = errors.New("未找到该测试运行")
)

// NewBotGameService 不新建网络连接，复用控制面的授权、文件、名册和节点通道。
func NewBotGameService(bots *BotService, routes *BotStressSessionService, files BotRouteFiles, players *PlayerService, auth *AuthzService) *BotGameService {
	return &BotGameService{bots: bots, routes: routes, files: files, players: players, auth: auth, reports: make(map[uint]*gameRun)}
}

func (s *BotGameService) target(id uint) (*model.Bot, pb.BotGameServiceClient, error) {
	var b model.Bot
	if err := s.bots.db.First(&b, id).Error; err != nil {
		return nil, nil, ErrBotNotFound
	}
	if isFleetOwnedBot(&b) {
		return nil, nil, ErrBotFleetManaged
	}
	c, _, _, err := s.bots.getWorkerClient(&b)
	if err != nil {
		return nil, nil, errors.New("执行节点未连接")
	}
	if c.BotGame == nil {
		return nil, nil, ErrGameUnavailable
	}
	return &b, c.BotGame, nil
}

func gameRPCError(err error) error {
	if err == nil {
		return nil
	}
	switch status.Code(err) {
	case codes.Unimplemented:
		return ErrGameUnavailable
	case codes.Aborted, codes.FailedPrecondition, codes.InvalidArgument, codes.PermissionDenied, codes.ResourceExhausted, codes.NotFound:
		return errors.New(status.Convert(err).Message())
	case codes.DeadlineExceeded:
		return context.DeadlineExceeded
	case codes.Canceled:
		return context.Canceled
	default:
		return errors.New("游戏通道不可用，请核对 Worker 和 mcbot 状态")
	}
}

// Snapshot 查询时不启动客户端或自动重连。
func (s *BotGameService) Snapshot(ctx context.Context, id uint) (*pb.GameSnapshot, error) {
	b, c, err := s.target(id)
	if err != nil {
		return nil, err
	}
	return gameSnapshot(ctx, c, b.UUID)
}
func gameSnapshot(ctx context.Context, c pb.BotGameServiceClient, id string) (*pb.GameSnapshot, error) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	snap, err := c.Snapshot(ctx, &pb.GameTarget{BotId: id})
	if err != nil {
		return nil, gameRPCError(err)
	}
	if snap == nil || snap.Connection == "" {
		return nil, ErrGameUnavailable
	}
	return snap, nil
}

func gameAction(ctx context.Context, c pb.BotGameServiceClient, id string, a *pb.GameAction) (*pb.GameReceipt, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	a.BotId = id
	out, err := c.Act(ctx, a)
	if err != nil {
		return nil, gameRPCError(err)
	}
	if out == nil || !out.Accepted || out.Action != a.Action {
		return nil, errors.New("动作未获执行端确认")
	}
	return out, nil
}

func checkGameAction(a *pb.GameAction) error {
	if a == nil {
		return ErrGameInvalid
	}
	switch a.Action {
	case "move_to", "look", "stop", "jump", "respawn", "use_item", "switch_item", "interact", "place", "dig", "interact_entity", "attack", "click_slot", "close_window":
	case "chat", "command":
		if a.Action == "chat" && strings.HasPrefix(a.Text, "/") || strings.TrimSpace(a.Text) == "" || utf8.RuneCountInString(a.Text) > 256 || strings.ContainsAny(a.Text, "\x00\r\n") {
			return ErrGameInvalid
		}
	default:
		return ErrGameInvalid
	}
	if a.Pitch < -90 || a.Pitch > 90 || a.Hand < 0 || a.Hand > 1 || a.Face < 0 || a.Face > 5 || a.Button < 0 || a.Button > 1 ||
		a.Slot < 0 || a.Slot > 511 || a.Action == "switch_item" && a.Slot > 8 || a.Radius < 0 || a.Radius > 8 || a.DurationMs < 0 || a.DurationMs > 2500 {
		return ErrGameInvalid
	}
	if (a.Action == "place" || a.Action == "dig" || a.Action == "interact") && (math.Trunc(a.X) != a.X || math.Trunc(a.Y) != a.Y || math.Trunc(a.Z) != a.Z) {
		return ErrGameInvalid
	}
	if (a.Action == "attack" || a.Action == "interact_entity") && a.EntityId <= 0 {
		return ErrGameInvalid
	}
	for _, n := range []float64{a.X, a.Y, a.Z, float64(a.Yaw), float64(a.Pitch), a.Radius} {
		if math.IsNaN(n) || math.IsInf(n, 0) || math.Abs(n) > 30000000 {
			return ErrGameInvalid
		}
	}
	return nil
}

// Act 不接受调用方指定执行节点、Bot UUID 或空白连接标识。
func (s *BotGameService) Act(ctx context.Context, id uint, a *pb.GameAction) (*pb.GameReceipt, error) {
	if checkGameAction(a) != nil || a.Connection == "" || a.BotId != "" {
		return nil, ErrGameInvalid
	}
	if _, busy := s.bots.gameOwners.LoadOrStore(id, "manual"); busy {
		return nil, ErrGameBusy
	}
	defer s.bots.gameOwners.Delete(id)
	b, c, err := s.target(id)
	if err != nil {
		return nil, err
	}
	return gameAction(ctx, c, b.UUID, a)
}

// BotTestStep 将普通游戏动作和控制面的等待、断言分开，禁止注入其他 Bot 标识。
type BotTestStep struct {
	Kind       string         `json:"kind"`
	TimeoutMS  int            `json:"timeoutMs,omitempty"`
	DurationMS int            `json:"durationMs,omitempty"`
	ServerID   uint           `json:"serverId,omitempty"`
	Text       string         `json:"text,omitempty"`
	Container  bool           `json:"container,omitempty"`
	ItemID     int32          `json:"itemId,omitempty"`
	Count      int32          `json:"count,omitempty"`
	Minimum    float32        `json:"minimum,omitempty"`
	Action     *pb.GameAction `json:"-"`
}

type BotTestStepResult struct {
	Kind      string `json:"kind"`
	State     string `json:"state"`
	Detail    string `json:"detail,omitempty"`
	ElapsedMS int64  `json:"elapsedMs"`
}

// BotTestReport 不回显命令正文、聊天内容、节点地址或连接标识。
type BotTestReport struct {
	ID        string              `json:"id"`
	BotID     uint                `json:"botId"`
	State     string              `json:"state"`
	StartedAt time.Time           `json:"startedAt"`
	EndedAt   *time.Time          `json:"endedAt,omitempty"`
	Steps     []BotTestStepResult `json:"steps"`
	Cleanup   string              `json:"cleanup,omitempty"`
}

type gameRun struct {
	report BotTestReport
	cancel context.CancelFunc
}

func (r *gameRun) copy() BotTestReport {
	out := r.report
	out.Steps = append([]BotTestStepResult(nil), out.Steps...)
	return out
}

func checkTestSteps(steps []BotTestStep) error {
	if len(steps) < 1 || len(steps) > 64 {
		return ErrGameInvalid
	}
	hasWindow := false
	for n, step := range steps {
		if a := step.Action; a != nil && (a.BotId != "" || a.Connection != "" || a.SpawnRound != 0 || a.WindowId != 0 || a.StateId != 0 ||
			a.Action != step.Kind && !(step.Kind == "assert_position" && a.Action == "move_to")) {
			return ErrGameInvalid
		}
		if step.Container && (step.Kind != "click_slot" || !hasWindow) {
			return ErrGameInvalid
		}
		if step.Kind == "wait_window" {
			hasWindow = true
		}
		if step.Kind == "close_window" || step.Kind == "switch_server" {
			hasWindow = false
		}
		if step.TimeoutMS < 0 || step.TimeoutMS > 120000 || step.DurationMS < 0 || step.DurationMS > 60000 || utf8.RuneCountInString(step.Text) > 256 {
			return ErrGameInvalid
		}
		switch step.Kind {
		case "connect":
			if n != 0 {
				return ErrGameInvalid
			}
		case "disconnect":
			if n != len(steps)-1 {
				return ErrGameInvalid
			}
		case "wait_ready", "wait_window":
		case "log":
			if strings.TrimSpace(step.Text) == "" {
				return ErrGameInvalid
			}
		case "wait":
			if step.DurationMS <= 0 || step.TimeoutMS > 0 && step.DurationMS >= step.TimeoutMS {
				return ErrGameInvalid
			}
		case "wait_message":
			if strings.TrimSpace(step.Text) == "" {
				return ErrGameInvalid
			}
		case "switch_server", "wait_server":
			if step.ServerID == 0 {
				return ErrGameInvalid
			}
		case "assert_health":
			if step.Minimum < 0 || step.Minimum > 2048 {
				return ErrGameInvalid
			}
		case "assert_item":
			if step.ItemID < 0 || step.Count < 1 {
				return ErrGameInvalid
			}
		case "assert_position":
			if checkGameAction(step.Action) != nil || step.Action.Action != "move_to" {
				return ErrGameInvalid
			}
		default:
			if step.Action == nil || step.Action.Action != step.Kind || step.Action.BotId != "" || checkGameAction(step.Action) != nil {
				return fmt.Errorf("%w：第 %d 步", ErrGameInvalid, n+1)
			}
		}
	}
	return nil
}

// StartTest 对一个 Bot 创建限时任务。相同 Bot 不能重入，重试必须显式再次提交。
func (s *BotGameService) StartTest(id uint, access *UserAccess, steps []BotTestStep, cleanup bool) (BotTestReport, error) {
	if err := checkTestSteps(steps); err != nil {
		return BotTestReport{}, err
	}
	b, c, err := s.target(id)
	if err != nil {
		return BotTestReport{}, err
	}
	for _, step := range steps {
		if step.Kind == "switch_server" || step.Kind == "wait_server" {
			if !s.canObserve(access, step.ServerID) {
				return BotTestReport{}, errors.New("无法核对目标实例名册")
			}
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active >= 32 {
		return BotTestReport{}, ErrGameBusy
	}
	key := uuid.NewString()
	if _, busy := s.bots.gameOwners.LoadOrStore(id, key); busy {
		return BotTestReport{}, ErrGameBusy
	}
	if len(s.reports) >= 256 {
		var old *gameRun
		for _, r := range s.reports {
			if r.report.EndedAt != nil && (old == nil || r.report.StartedAt.Before(old.report.StartedAt)) {
				old = r
			}
		}
		if old != nil {
			delete(s.reports, old.report.BotID)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	r := &gameRun{cancel: cancel, report: BotTestReport{ID: key, BotID: id, State: "running", StartedAt: time.Now().UTC()}}
	for _, step := range steps {
		r.report.Steps = append(r.report.Steps, BotTestStepResult{Kind: step.Kind, State: "pending"})
	}
	s.active++
	s.reports[id] = r
	e := &gameExecution{service: s, client: c, bot: b, access: access, run: r, cleanup: cleanup}
	go e.execute(ctx, steps)
	return r.copy(), nil
}

// Report 返回当前 Bot 的最近一次测试，不跨 Bot 查找。
func (s *BotGameService) Report(id uint) (BotTestReport, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.reports[id]
	if r == nil {
		return BotTestReport{}, false
	}
	return r.copy(), true
}

// CancelTest 用运行编号防止旧页面中止后来启动的任务。
func (s *BotGameService) CancelTest(id uint, runID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.reports[id]
	if r == nil || r.report.ID != runID {
		return ErrGameMissing
	}
	if r.report.EndedAt == nil {
		r.cancel()
	}
	return nil
}

type gameExecution struct {
	service      *BotGameService
	bot          *model.Bot
	client       pb.BotGameServiceClient
	run          *gameRun
	access       *UserAccess
	connection   string
	cursor       uint32
	cleanup      bool
	disconnected bool
	windowID     int32
	windowRound  uint32
	move         *pb.GameSnapshot
}

func (s *BotGameService) canObserve(a *UserAccess, id uint) bool {
	if s.auth == nil || s.players == nil || a == nil || !a.Can("player.read") {
		return false
	}
	ok, err := s.auth.CanAccessInstance(a, id)
	return err == nil && ok
}

func (e *gameExecution) lifecycle(ctx context.Context, action BotBatchAction) error {
	if action == BotBatchStop {
		// 旧测试只能下线它观测到的连接，不能接管后续重连。
		if _, err := e.snapshot(ctx); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	r, err := e.service.bots.Batch(BotBatchRequest{IDs: []uint{e.bot.ID}, Action: action, programID: e.run.report.ID}, nil, false)
	if err != nil || r == nil || r.Succeeded != 1 || r.Skipped != 0 || r.Failed != 0 {
		return errors.New("生命周期请求未获节点确认")
	}
	return nil
}
func (e *gameExecution) snapshot(ctx context.Context) (*pb.GameSnapshot, error) {
	state, err := gameSnapshot(ctx, e.client, e.bot.UUID)
	if err != nil {
		return nil, err
	}
	if e.connection == "" {
		e.connection = state.Connection
		for _, msg := range state.Messages {
			e.cursor = max(e.cursor, msg.Cursor)
		}
	} else if state.Connection != e.connection {
		return nil, errors.New("连接已更换，已停止执行")
	}
	return state, nil
}
func (e *gameExecution) execute(ctx context.Context, steps []BotTestStep) {
	overall := "completed"
	s := e.service
	r := e.run
	defer func() {
		if recover() != nil {
			overall = "failed"
		}
		cleanup := ""
		if e.cleanup && !e.disconnected {
			cleanup = "failed"
			stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if e.connection == "" {
				cleanup = "skipped"
			} else if e.lifecycle(stopCtx, BotBatchStop) == nil {
				cleanup = "requested"
			} else {
				overall = "failed"
			}
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		r.cancel()
		s.active--
		now := time.Now().UTC()
		r.report.EndedAt = &now
		r.report.State = overall
		r.report.Cleanup = cleanup
		for n := range r.report.Steps {
			item := &r.report.Steps[n]
			if item.State == "pending" {
				item.State = "skipped"
			} else if item.State == "running" {
				item.State = "failed"
			}
		}
		s.bots.gameOwners.CompareAndDelete(e.bot.ID, r.report.ID)
	}()
	for n, step := range steps {
		if ctx.Err() != nil {
			overall = "cancelled"
			return
		}
		s.mu.Lock()
		r.report.Steps[n].State = "running"
		s.mu.Unlock()
		start := time.Now()
		timeout := step.TimeoutMS
		if timeout == 0 {
			timeout = 15000
		}
		child, done := context.WithTimeout(ctx, time.Duration(timeout)*time.Millisecond)
		detail, err := e.step(child, step)
		if err == nil {
			err = child.Err()
		}
		done()
		s.mu.Lock()
		item := &r.report.Steps[n]
		item.ElapsedMS = time.Since(start).Milliseconds()
		item.State = "passed"
		item.Detail = detail
		if err != nil {
			overall = "failed"
			if errors.Is(ctx.Err(), context.Canceled) {
				overall = "cancelled"
			}
			item.State = overall
			item.Detail = err.Error()
			if errors.Is(err, context.DeadlineExceeded) {
				item.Detail = "等待超时，未能确认结果"
			}
			if errors.Is(err, context.Canceled) {
				item.Detail = "已取消"
			}
		}
		s.mu.Unlock()
		if err != nil {
			return
		}
	}
}

func gameWait(ctx context.Context, delay time.Duration, probe func() (bool, error)) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		ok, err := probe()
		if err != nil || ok {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
	}
}

func (e *gameExecution) waitServer(ctx context.Context, id uint) error {
	if !e.service.canObserve(e.access, id) {
		return errors.New("无权读取子服名册")
	}
	cfg := parseBotConn(e.bot.Config)
	name := cfg.Username
	if name == "" {
		name = sanitizeMCUsername(e.bot.Name)
	}
	return gameWait(ctx, time.Second, func() (bool, error) {
		if _, err := e.snapshot(ctx); err != nil {
			return false, err
		}
		roster, err := e.service.players.OnlinePlayers([]uint{id}, true)
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		if err != nil {
			return false, err
		}
		for _, p := range roster.Players {
			if id == p.InstanceID && strings.EqualFold(name, p.Name) {
				return true, nil
			}
		}
		return false, nil
	})
}

func (e *gameExecution) route(id uint) (*BotRouteCheck, error) {
	var cfg struct {
		ProxyID uint   `json:"proxyId"`
		Server  string `json:"server"`
		Port    int    `json:"port"`
	}
	s := e.service
	a := e.access
	if json.Unmarshal([]byte(e.bot.Config), &cfg) != nil || cfg.ProxyID == 0 || s.routes == nil || s.files == nil || !s.canObserve(a, id) || !a.Can("file.read") || (!a.Can("network.read") && !a.Can("network.manage")) {
		return nil, errors.New("需要已登记且可访问的代理入口")
	}
	if ok, err := s.auth.CanAccessInstance(a, cfg.ProxyID); err != nil || !ok {
		return nil, errors.New("无权读取代理")
	}
	result, err := s.routes.CheckBotRoute(s.files, cfg.ProxyID, id)
	if err != nil || !result.Ready || result.Server != cfg.Server || result.Port != cfg.Port {
		return nil, ErrBotRouteChanged
	}
	return result, nil
}

func (e *gameExecution) dispatch(ctx context.Context, state *pb.GameSnapshot, a *pb.GameAction) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	a.Connection = state.Connection
	a.SpawnRound = state.SpawnRound
	receipt, err := gameAction(ctx, e.client, e.bot.UUID, a)
	if err == nil && (a.Action == "chat" || a.Action == "command") {
		e.cursor = receipt.MessageCursor
	}
	return err
}

func (e *gameExecution) step(ctx context.Context, step BotTestStep) (string, error) {
	switch step.Kind {
	case "connect", "wait_ready":
		if step.Kind == "connect" && e.bot.Status != model.BotStatusConnected && e.bot.Status != model.BotStatusConnecting {
			if err := e.lifecycle(ctx, BotBatchStart); err != nil {
				return "", err
			}
		}
		return "已就绪", gameWait(ctx, 350*time.Millisecond, func() (bool, error) {
			p, err := e.snapshot(ctx)
			if errors.Is(err, ErrGameUnavailable) || err != nil && e.connection != "" {
				return false, err
			}
			return err == nil && p.Ready, nil
		})
	case "wait":
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(time.Duration(step.DurationMS) * time.Millisecond):
			return "等待完成", nil
		}
	case "log":
		return step.Text, nil
	case "disconnect":
		err := e.lifecycle(ctx, BotBatchStop)
		e.disconnected = err == nil
		return "节点已受理下线", err
	case "wait_server":
		return "名册已确认", e.waitServer(ctx, step.ServerID)
	case "switch_server":
		route, err := e.route(step.ServerID)
		if err != nil {
			return "", err
		}
		p, err := e.snapshot(ctx)
		if err != nil {
			return "", err
		}
		if err = e.dispatch(ctx, p, &pb.GameAction{Action: "command", Text: "/server " + route.Alias}); err != nil {
			return "", err
		}
		return "名册已确认 · " + route.Alias, e.waitServer(ctx, step.ServerID)
	case "wait_message", "wait_window", "assert_health", "assert_item", "assert_position", "move_to":
		delay := 400 * time.Millisecond
		if step.Kind == "move_to" {
			delay = 140 * time.Millisecond
			defer func() {
				if e.move != nil {
					stopCtx, cancel := context.WithTimeout(context.Background(), time.Second)
					defer cancel()
					_ = e.dispatch(stopCtx, e.move, &pb.GameAction{Action: "stop"})
					e.move = nil
				}
			}()
		}
		return "已观测", gameWait(ctx, delay, func() (bool, error) {
			p, err := e.snapshot(ctx)
			if err != nil {
				return false, err
			}
			switch step.Kind {
			case "wait_message":
				for _, msg := range p.Messages {
					if msg.Cursor > e.cursor && strings.Contains(msg.Text, step.Text) {
						e.cursor = msg.Cursor
						return true, nil
					}
				}
			case "wait_window":
				if p.Window != nil && p.Window.Id > 0 && p.Window.Size > 0 {
					e.windowID, e.windowRound = p.Window.Id, p.SpawnRound
					return true, nil
				}
				return false, nil
			case "assert_health":
				return p.HealthKnown && p.Health >= step.Minimum, nil
			case "assert_item":
				var count int32
				for _, slot := range p.GetInventory().GetSlots() {
					if slot.ItemId == step.ItemID {
						count += slot.Count
					}
				}
				return count >= step.Count, nil
			default:
				a := step.Action
				if !p.Ready {
					return false, nil
				}
				if e.move != nil && p.SpawnRound != e.move.SpawnRound {
					return false, errors.New("移动期间已切换世界")
				}
				// mcbot 行走引擎按水平半径 + 1e-5 停步。高度差应消耗三维容差，
				// 否则恰好踩到半径边缘时客户端已停而测试仍在等待。
				radius := max(a.Radius, .1)
				dy := p.Y - a.Y
				if math.Hypot(math.Hypot(p.X-a.X, p.Z-a.Z), dy) <= radius+1e-5 {
					return true, nil
				}
				if step.Kind == "move_to" {
					e.move = p
					move := proto.Clone(a).(*pb.GameAction)
					move.Radius = math.Sqrt(max(0, radius*radius-dy*dy))
					return false, e.dispatch(ctx, p, move)
				}
			}
			return false, nil
		})
	default:
		p, err := e.snapshot(ctx)
		if err != nil {
			return "", err
		}
		a := proto.Clone(step.Action).(*pb.GameAction)
		if a.Action == "click_slot" || a.Action == "close_window" {
			window := p.Inventory
			if step.Container || a.Action == "close_window" {
				window = p.Window
				if window == nil || (step.Container || e.windowID != 0) && (window.Id != e.windowID || p.SpawnRound != e.windowRound) {
					return "", errors.New("容器已切换或关闭，请重新等待容器")
				}
			} else if p.Window != nil {
				return "", errors.New("打开容器时不能点击背包")
			}
			if window == nil {
				return "", errors.New("没有窗口快照")
			}
			a.WindowId = window.Id
			a.StateId = window.StateId
		}
		return "客户端已受理", e.dispatch(ctx, p, a)
	}
}
