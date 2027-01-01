package gitops

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sync/atomic"
	"time"

	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// Service 管理单个配置源，每个控制面进程仅装配一次。
type Service struct {
	logger  *slog.Logger
	store   repository
	github  githubClient
	ctx     context.Context
	cancel  context.CancelFunc
	done    chan struct{}
	wake    chan struct{}
	pending atomic.Pointer[signal]
}

type signal struct {
	revision uint64
	trigger  string
}

// New 启动串行检查循环。恢复时重新查询启用的绑定，覆盖上次中断留下的同步中状态。
func New(db *gorm.DB, client func() *http.Client) *Service {
	return NewWithLogger(db, client, slog.Default())
}

// NewWithLogger 允许每个同步器独立输出结构化诊断。
func NewWithLogger(db *gorm.DB, client func() *http.Client, logger *slog.Logger) *Service {
	return newService(db, client, logger, nil)
}
func newService(db *gorm.DB, client func() *http.Client, logger *slog.Logger, mirror *localMirror) *Service {
	if logger == nil {
		logger = slog.Default()
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &Service{logger: logger, store: repository{db}, github: githubClient{client: client, mirror: mirror}, ctx: ctx, cancel: cancel,
		done: make(chan struct{}), wake: make(chan struct{}, 1)}
	src, err := s.Source(ctx)
	if err != nil {
		s.enqueue(0, "poll")
	} else if src != nil && src.Enabled {
		s.enqueue(src.Revision, "poll")
	}
	go s.run()
	return s
}

// Close 中止在途请求并等待后台循环退出，以便安全关闭数据库。
func (s *Service) Close() {
	s.cancel()
	<-s.done
}

// Source 未绑定时返回空指针，查询不会触发同步。
func (s *Service) Source(ctx context.Context) (*model.GitOpsSource, error) {
	return s.store.source(ctx)
}

// Mirror reports whether this installation uses only a read-only local Git source.
func (s *Service) Mirror() bool { return s != nil && s.github.mirror != nil }

// Save 在绑定持久化完成后才唤醒调度器，响应不等待外部请求。
func (s *Service) Save(ctx context.Context, b model.GitOpsBinding) (*model.GitOpsSource, error) {
	if s.Mirror() && !s.github.mirror.allows(b) {
		return nil, ErrForbidden
	}
	if err := validateBinding(b); err != nil {
		return nil, err
	}
	src, err := s.store.save(ctx, b)
	if err != nil {
		return nil, err
	}
	s.enqueue(src.Revision, "binding")
	return src, nil
}

// Sync 接受一次手动检查，同一修订在运行期间只保留一次后续检查。
func (s *Service) Sync(ctx context.Context) error {
	src, err := s.Source(ctx)
	if err != nil {
		return err
	}
	if src == nil {
		return ErrNotFound
	}
	if !src.Enabled {
		return ErrSourceDisabled
	}
	s.enqueue(src.Revision, "manual")
	return nil
}

func (s *Service) enqueue(rev uint64, trigger string) {
	// 只保留最新修订的唤醒原因。迟到的旧通知不能挤掉新绑定，网络请求也不会阻塞入队。
	next := &signal{rev, trigger}
	for {
		old := s.pending.Load()
		if old != nil && old.revision > rev {
			return
		}
		if s.pending.CompareAndSwap(old, next) {
			break
		}
	}
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *Service) run() {
	defer close(s.done)
	timer := time.NewTimer(time.Minute)
	timer.Stop()
	defer timer.Stop()
	var lastRevision uint64
	var failures int
	next := signal{trigger: "poll"}
	for {
		var req signal
		select {
		case <-s.ctx.Done():
			return
		case <-timer.C:
			req = next
		case <-s.wake:
			queued := s.pending.Swap(nil)
			if queued == nil {
				continue
			}
			req = *queued
		}
		src, err := s.Source(s.ctx)
		if err != nil {
			if s.ctx.Err() != nil {
				return
			}
			s.logger.Warn("读取 GitHub 配置源失败，稍后重试")
			next = signal{trigger: "poll"}
			timer.Reset(30 * time.Second)
			continue
		}
		if src == nil || !src.Enabled {
			timer.Stop()
			continue
		}
		if req.revision != 0 && req.revision != src.Revision {
			continue
		}
		timer.Stop()
		if src.Revision != lastRevision {
			lastRevision, failures = src.Revision, 0
		}
		if src.RetryAt != nil && time.Until(*src.RetryAt) > 0 {
			// 限流期间保留唤醒请求，手动刷新、通知、重启均不可提前访问上游。
			next = req
			timer.Reset(time.Until(*src.RetryAt))
			continue
		}
		err = s.check(src.GitOpsBinding, req.trigger)
		if s.ctx.Err() != nil {
			return
		}
		interval := time.Duration(src.PollSeconds) * time.Second
		if err != nil {
			failures = min(failures+1, 7)
			interval = min(interval<<failures, time.Hour)
			var limited rateLimited
			if errors.As(err, &limited) {
				interval = max(interval, time.Until(limited.until))
			}
		} else {
			failures = 0
		}
		next = signal{trigger: "poll"}
		timer.Reset(interval)
	}
}

func (s *Service) check(b model.GitOpsBinding, trigger string) error {
	started, err := s.store.begin(s.ctx, b.Revision, trigger)
	if err != nil || !started {
		return err
	}
	v, err := s.github.head(s.ctx, b)
	if s.ctx.Err() != nil {
		return s.ctx.Err()
	}
	if err == nil {
		err = s.store.succeed(s.ctx, b, v)
	}
	if err != nil {
		var retryAt *time.Time
		var limited rateLimited
		if errors.As(err, &limited) {
			retryAt = &limited.until
		}
		if persistErr := s.store.fail(s.ctx, b.Revision, ErrorCode(err), retryAt); persistErr != nil && s.ctx.Err() == nil {
			s.logger.Warn("写入 GitHub 配置源检查结果失败", "revision", b.Revision)
		}
	}
	return err
}
