package service

import (
	"context"
	"errors"
	"regexp"
	"time"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

var (
	// ErrMcbotUnsupported 兼容没有运行时维护接口的旧 Worker。
	ErrMcbotUnsupported = errors.New("当前 Worker 不支持 mcbot 更新，请先升级 Worker")
	// ErrMcbotBusy 表示节点存在连接、预留或正在切换版本。
	ErrMcbotBusy = errors.New("节点已有 Bot 任务、预留或更新，请等待空闲后重试")
	// ErrMcbotConfirmation 表示更新请求缺少检查结果的精确确认。
	ErrMcbotConfirmation = errors.New("请确认 mcbot 正式版和对应的 SHA-256")
	// ErrMcbotUnavailable 表示节点不可用或隧道不通。
	ErrMcbotUnavailable = errors.New("节点当前不可用，无法检查 mcbot")
	mcbotTag            = regexp.MustCompile(`^v[0-9]{1,9}\.[0-9]{1,9}\.[0-9]{1,9}$`)
	mcbotDigest         = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// McbotUpdate 是检查后确认的发行版本及内容摘要。
type McbotUpdate struct {
	Version string `json:"version"`
	SHA256  string `json:"sha256"`
}

// McbotStatus 描述 Worker 所在平台可安装的正式版本，省略本机路径。
type McbotStatus struct {
	CurrentVersion  string `json:"currentVersion"`
	LatestVersion   string `json:"latestVersion"`
	SHA256          string `json:"sha256"`
	Platform        string `json:"platform"`
	UpdateAvailable bool   `json:"updateAvailable"`
	Busy            bool   `json:"busy"`
	Updated         bool   `json:"updated"`
}

// SetBotReservations 复用压测预检的进程级容量租约。
func (s *NodeService) SetBotReservations(store *BotLoadReservationStore) { s.botReservations = store }

// 只在注册和释放独占标记时持锁，不能在租约锁内访问网络。
func (s *BotLoadReservationStore) beginRuntimeUpdate(id uint) (func(), error) {
	if s == nil {
		return nil, ErrMcbotUnavailable
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cleanupLocked()
	if s.runtimeUpdates[id] || s.snapshotLocked(0)[id] > 0 {
		return nil, ErrMcbotBusy
	}
	if s.runtimeUpdates == nil {
		s.runtimeUpdates = make(map[uint]bool)
	}
	s.runtimeUpdates[id] = true
	return func() { s.mu.Lock(); delete(s.runtimeUpdates, id); s.mu.Unlock() }, nil
}

// ManageMcbot 只通过已建立的节点隧道访问运行时。nil 只读，更新须确认摘要。
func (s *NodeService) ManageMcbot(ctx context.Context, id uint, update *McbotUpdate) (*McbotStatus, error) {
	req := &workerpb.ManageMcbotRequest{}
	if update != nil {
		if !mcbotTag.MatchString(update.Version) || !mcbotDigest.MatchString(update.SHA256) {
			return nil, ErrMcbotConfirmation
		}
		req.Update = true
		req.Version = update.Version
		req.Sha256 = update.SHA256
	}
	node, err := s.GetByID(id)
	if err != nil {
		return nil, err
	}
	if s.pool == nil {
		return nil, ErrMcbotUnavailable
	}
	client, ok := s.pool.Get(node.UUID)
	if !ok || client.Worker == nil {
		return nil, ErrMcbotUnavailable
	}
	if update != nil {
		release, err := s.botReservations.beginRuntimeUpdate(id)
		if err != nil {
			return nil, err
		}
		defer release()
	}
	busy, err := s.mcbotBusy(ctx, id)
	if err != nil {
		return nil, err
	}
	if update != nil && busy {
		return nil, ErrMcbotBusy
	}
	rpc, cancel := context.WithTimeout(ctx, 150*time.Second)
	defer cancel()
	reply, err := client.Worker.ManageMcbot(rpc, req)
	if err != nil {
		switch status.Code(err) {
		case codes.Unimplemented:
			return nil, ErrMcbotUnsupported
		case codes.InvalidArgument:
			return nil, ErrMcbotConfirmation
		case codes.FailedPrecondition, codes.Aborted:
			return nil, errors.New(status.Convert(err).Message())
		}
		return nil, ErrMcbotUnavailable
	}
	if reply == nil || reply.CurrentVersion == "" || reply.LatestVersion == "" || !mcbotDigest.MatchString(reply.Sha256) {
		return nil, ErrMcbotUnavailable
	}
	return &McbotStatus{CurrentVersion: reply.CurrentVersion, LatestVersion: reply.LatestVersion, Platform: reply.Platform, SHA256: reply.Sha256, UpdateAvailable: reply.UpdateAvailable, Updated: reply.Updated, Busy: busy || reply.Busy}, nil
}

func (s *NodeService) mcbotBusy(ctx context.Context, id uint) (bool, error) {
	// 容量目录会扣除已受理数；升级时即使全部已受理，运行中的批次仍占用执行节点。
	var active int64
	err := s.db.WithContext(ctx).Model(&model.BotLoadBatch{}).
		Where("executor_node_id = ? AND state IN ?", id, []model.BotLoadBatchState{
			model.BotLoadBatchPlanned, model.BotLoadBatchDispatching, model.BotLoadBatchRunning,
		}).Count(&active).Error
	if err != nil {
		return false, ErrMcbotUnavailable
	}
	return active > 0 || s.botReservations.Snapshot(0)[id] > 0, nil
}
