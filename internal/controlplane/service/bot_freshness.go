package service

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// 批量机器人每 10 秒上报一次。允许错过一轮，再给出调度余量，显式掉线仍立即生效。
const (
	botFreshnessStaleWindow   = 10 * time.Second
	botFleetStaleWindow       = 25 * time.Second
	botFreshnessMissingWindow = 90 * time.Second
	botFreshnessSweepInterval = 3 * time.Second
	botStatusErrorCodeStale   = "STATUS_STALE"
	botStatusErrorCodeMissing = "RUNTIME_MISSING"
	botStatusErrorCodeOffline = "EXECUTOR_OFFLINE"
)

// BotFreshnessRepository 封装新鲜度批量归真所需的数据访问。
type BotFreshnessRepository interface {
	// MarkStale 将 LastSeenAt 超窗且 desired=running 的 connected/connecting 收敛为 disconnected。
	MarkStale(ctx context.Context, now time.Time, window time.Duration) (int64, error)
	// MarkRuntimeMissing 将超长未出现在 snapshot 且节点在线的 Bot 标为 error。
	MarkRuntimeMissing(ctx context.Context, now time.Time, window time.Duration) (int64, error)
	// MarkExecutorOffline 节点离线时批量收敛该节点上活动 Bot，聚合一条日志上下文。
	MarkExecutorOffline(ctx context.Context, nodeID uint, now time.Time) (int64, error)
}

type gormBotFreshnessRepository struct {
	db          *gorm.DB
	fleetWindow time.Duration
}

func newGormBotFreshnessRepository(db *gorm.DB) *gormBotFreshnessRepository {
	return &gormBotFreshnessRepository{db: db}
}

// 状态和计数在同一事务中生效。通常没有超时成员，此时不扫描批次。
// 只重算含该类离线成员的批次，避免逐个机器人读写和恢复时重复加一。
func (r *gormBotFreshnessRepository) invalidate(ctx context.Context, scope func(*gorm.DB) *gorm.DB, status model.BotStatus, reason string, now *time.Time) (int64, error) {
	var n int64
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		updates := map[string]any{"status": status, "last_error": reason}
		if now != nil {
			updates["last_seen_at"] = gorm.Expr("CASE WHEN last_seen_at IS NULL OR last_seen_at < ? THEN ? ELSE last_seen_at END", *now, *now)
		}
		// 只记录本次匹配的批次，不用相同的错误码反查所有历史行。
		var changed []model.Bot
		q := scope(tx.Model(&changed).Where("desired_state = ?", model.BotDesiredRunning))
		if tx.Dialector.Name() == "sqlite" {
			// 先写后取批次，避免 SQLite WAL 下读事务升级写事务。
			q = q.Clauses(clause.Returning{Columns: []clause.Column{{Name: "load_batch_id"}}})
		} else {
			// MySQL 没有 UPDATE RETURNING。锁定待处理行，后续更新复用同一筛选条件。
			if err := q.Session(&gorm.Session{}).Select("load_batch_id").Clauses(clause.Locking{Strength: "UPDATE"}).Find(&changed).Error; err != nil {
				return err
			}
		}
		result := q.Updates(updates)
		if result.Error != nil || result.RowsAffected == 0 {
			return result.Error
		}
		n = result.RowsAffected
		var ids []uint
		for _, bot := range changed {
			if bot.LoadBatchID != nil {
				ids = append(ids, *bot.LoadBatchID)
			}
		}
		slices.Sort(ids)
		for chunk := range slices.Chunk(slices.Compact(ids), 500) {
			if err := recountBotBatchConnections(tx.Model(&model.BotLoadBatch{}).Where("id IN ?", chunk)); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return n, nil
}

func (r *gormBotFreshnessRepository) MarkStale(ctx context.Context, now time.Time, window time.Duration) (int64, error) {
	return r.invalidate(ctx, func(q *gorm.DB) *gorm.DB {
		q = q.Where("status IN ?", []model.BotStatus{model.BotStatusConnected, model.BotStatusConnecting}).
			Where("last_seen_at IS NOT NULL AND last_seen_at < ?", now.Add(-window))
		if r.fleetWindow > window {
			q = q.Where("(load_batch_id IS NULL OR last_seen_at < ?)", now.Add(-r.fleetWindow))
		}
		return q
	}, model.BotStatusDisconnected, botStatusErrorCodeStale, nil)
}

func (r *gormBotFreshnessRepository) MarkRuntimeMissing(ctx context.Context, now time.Time, window time.Duration) (int64, error) {
	return r.invalidate(ctx, func(q *gorm.DB) *gorm.DB {
		return q.Where("status IN ?", []model.BotStatus{model.BotStatusDisconnected, model.BotStatusConnecting, model.BotStatusConnected}).
			Where("last_seen_at IS NOT NULL AND last_seen_at < ?", now.Add(-window)).
			Where("executor_node_id IN (SELECT id FROM nodes WHERE deleted_at IS NULL AND status = ?)", model.NodeStatusOnline)
	}, model.BotStatusError, botStatusErrorCodeMissing, nil)
}

func (r *gormBotFreshnessRepository) MarkExecutorOffline(ctx context.Context, nodeID uint, now time.Time) (int64, error) {
	return r.invalidate(ctx, func(q *gorm.DB) *gorm.DB {
		return q.Where("status IN ?", []model.BotStatus{model.BotStatusConnected, model.BotStatusConnecting, model.BotStatusPending}).
			Where("(executor_node_id = ? OR (executor_node_id IS NULL AND instance_id IN (?)))",
				nodeID, r.db.Model(&model.Instance{}).Select("id").Where("node_id = ?", nodeID))
	}, model.BotStatusDisconnected, botStatusErrorCodeOffline, &now)
}

// BotFreshnessService 按时间窗将幽灵在线收敛为 disconnected/error。
type BotFreshnessService struct {
	repository BotFreshnessRepository
	clock      BotLoadClock
	stale      time.Duration
	missing    time.Duration
}

// NewBotFreshnessService 对单体与批量机器人分别使用 10 秒和 25 秒的超时，90 秒判失联。
func NewBotFreshnessService(db *gorm.DB, clock BotLoadClock) *BotFreshnessService {
	repo := newGormBotFreshnessRepository(db)
	repo.fleetWindow = botFleetStaleWindow
	return NewBotFreshnessServiceWithRepository(repo, clock, botFreshnessStaleWindow, botFreshnessMissingWindow)
}

// NewBotFreshnessServiceWithRepository 使用可注入仓储与窗口，便于测试。
func NewBotFreshnessServiceWithRepository(repository BotFreshnessRepository, clock BotLoadClock, stale, missing time.Duration) *BotFreshnessService {
	if stale <= 0 {
		stale = botFreshnessStaleWindow
	}
	if missing <= 0 {
		missing = botFreshnessMissingWindow
	}
	return &BotFreshnessService{
		repository: repository, clock: normalizeBotLoadClock(clock),
		stale: stale, missing: missing,
	}
}

// Sweep 执行一轮新鲜度归真：先 STATUS_STALE，再 RUNTIME_MISSING。
func (s *BotFreshnessService) Sweep(ctx context.Context) error {
	if s == nil || s.repository == nil {
		return nil
	}
	now := s.clock.Now().UTC()
	staleN, err := s.repository.MarkStale(ctx, now, s.stale)
	if err != nil {
		return fmt.Errorf("新鲜度 STATUS_STALE 归真失败: %w", err)
	}
	missingN, err := s.repository.MarkRuntimeMissing(ctx, now, s.missing)
	if err != nil {
		return fmt.Errorf("新鲜度 RUNTIME_MISSING 归真失败: %w", err)
	}
	if staleN > 0 || missingN > 0 {
		slog.Info("Bot 状态新鲜度归真完成", "stale", staleN, "missing", missingN)
	}
	return nil
}

// MarkNodeOffline 节点离线时聚合收敛，避免逐 Bot 刷屏。
func (s *BotFreshnessService) MarkNodeOffline(ctx context.Context, nodeID uint) error {
	if s == nil || s.repository == nil || nodeID == 0 {
		return nil
	}
	n, err := s.repository.MarkExecutorOffline(ctx, nodeID, s.clock.Now().UTC())
	if err != nil {
		return fmt.Errorf("节点离线 Bot 归真失败: %w", err)
	}
	if n > 0 {
		slog.Warn("执行节点离线，批量收敛 Bot 状态", "nodeId", nodeID, "count", n, "category", botStatusErrorCodeOffline)
	}
	return nil
}

// BotFreshnessSweeper 周期性巡检活动 Bot 新鲜度；Stop 后释放 goroutine。
type BotFreshnessSweeper struct {
	service  *BotFreshnessService
	interval time.Duration

	mu     sync.Mutex
	cancel context.CancelFunc
	done   chan struct{}
}

// NewBotFreshnessSweeper 创建默认 3 秒周期的新鲜度巡检器。
func NewBotFreshnessSweeper(service *BotFreshnessService) *BotFreshnessSweeper {
	return &BotFreshnessSweeper{service: service, interval: botFreshnessSweepInterval}
}

// Start 启动后台巡检；重复 Start 幂等。
func (s *BotFreshnessSweeper) Start() {
	if s == nil || s.service == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancel != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	s.done = make(chan struct{})
	// done 经参数传入 loop：字段由 mu 保护且 Stop 会置 nil，goroutine 内直接读
	// 字段会与 Stop 的写形成 data race（-race 下 TestBotFreshnessSweeper_
	// StopReleasesGoroutine 偶发复现）。Start 持锁期间读一次后传值即无竞争。
	done := s.done
	interval := s.interval
	if interval <= 0 {
		interval = botFreshnessSweepInterval
	}
	go s.loop(ctx, interval, done)
}

func (s *BotFreshnessSweeper) loop(ctx context.Context, interval time.Duration, done chan struct{}) {
	defer close(done)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if err := s.service.Sweep(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("Bot 新鲜度巡检失败", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Stop 取消巡检并等待 goroutine 退出。
func (s *BotFreshnessSweeper) Stop() {
	if s == nil {
		return
	}
	s.mu.Lock()
	cancel, done := s.cancel, s.done
	s.cancel = nil
	s.done = nil
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
}
