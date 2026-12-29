package service

import (
	"context"
	"log/slog"
	"time"

	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
)

const (
	bridgeCheckInterval = 15 * time.Second
	maxBridgeBackoff    = 120 * time.Second
)

// 老节点只在本机应答 WS 控制帧，空闲连接没有可透传的心跳。
// 流建立后先留出正常心跳周期，旧连接只在缺少证据时经当前隧道读一次。
// 后续只核实空闲连接和暂时未取到结果的候选，不周期性扫库。
func (s *PlayerEventService) verifyIdleBridges(ctx context.Context, node string, worker workerpb.WorkerServiceClient) {
	timer := time.NewTimer(30 * time.Second)
	defer timer.Stop()
	initial := true
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		s.checkBridgeLeases(ctx, node, worker, initial)
		initial = false
		timer.Reset(bridgeCheckInterval)
	}
}

// 初扫和重试使用同一适用范围，旧库未设置角色的实例也应核实。
func (s *PlayerEventService) bridgeCandidates(ctx context.Context, node string) *gorm.DB {
	db := s.db.WithContext(ctx)
	nodes := db.Model(&model.Node{}).Select("id").Where("uuid = ?", node)
	return db.Model(&model.Instance{}).Where("node_id IN (?) AND type = ? AND status = ? AND (role IS NULL OR role <> ?)", nodes, model.InstanceTypeMinecraftJava, model.InstanceStatusRunning, model.InstanceRoleBeacon)
}

// 仅从与本轮事件流关联的 Worker 取证。获取并发名额和等待回执均不占用名册锁。
func (s *PlayerEventService) checkBridgeLeases(ctx context.Context, node string, worker workerpb.WorkerServiceClient, initial bool) {
	candidates := make(map[string]bool)
	if initial && s.db != nil {
		var ids []string
		err := s.bridgeCandidates(ctx, node).Pluck("uuid", &ids).Error
		if err != nil && ctx.Err() == nil {
			slog.Warn("读取待核对探针失败", "nodeUUID", node, "err", err)
		}
		for _, id := range ids {
			candidates[id] = true
		}
	}
	s.roster.mu.RLock()
	for id, entry := range s.roster.byInstance {
		if idle := time.Since(entry.seen); entry.node == node && idle >= probeLease/2 && idle < probeLease {
			candidates[id] = false
		} else {
			delete(candidates, id)
		}
	}
	s.roster.mu.RUnlock()

	// 核实失败不能续租。只在退避结束后重新取证，即使名单从未建立或已被清理。
	s.updateMu.Lock()
	for id, pending := range s.leasePending {
		if pending.node == node && !pending.retryAt.IsZero() && !time.Now().Before(pending.retryAt) {
			candidates[id] = false
		}
	}
	s.updateMu.Unlock()

	for id, cold := range candidates {
		select {
		case <-ctx.Done():
			return
		case s.leaseSlots <- struct{}{}:
		}
		pending := &bridgeVerification{node: node, id: id}
		if !s.reserveBridgeCheck(ctx, pending, cold) {
			<-s.leaseSlots
			continue
		}
		go func() {
			defer func() { <-s.leaseSlots }()
			call, cancel := context.WithTimeout(ctx, bridgeStatusTimeout)
			defer cancel()
			if pending.backoff > 0 && s.db != nil {
				// 只按 UUID 检查本次重试目标，停服、删除或迁出节点后终止重试。
				var count int64
				if err := s.bridgeCandidates(call, node).Where("uuid = ?", id).Count(&count).Error; err != nil {
					s.finishBridgeCheck(ctx, pending, nil)
					return
				}
				if count == 0 {
					s.finishBridgeCheck(ctx, pending, &workerpb.QueryBridgeStatusResponse{Success: true})
					return
				}
			}
			resp, err := worker.QueryBridgeStatus(call, &workerpb.QueryBridgeStatusRequest{InstanceUuid: id})
			if err != nil || call.Err() != nil {
				resp = nil
			}
			s.finishBridgeCheck(ctx, pending, resp)
		}()
	}
}

// 以指针标识每次查询。旧流、旧节点和并发到达的真实事件均能作废旧结果。
type bridgeVerification struct {
	node, id string
	backoff  time.Duration
	retryAt  time.Time // 零值表示查询在途，非零值表示等待退避。
}

func (s *PlayerEventService) reserveBridgeCheck(ctx context.Context, check *bridgeVerification, cold bool) bool {
	s.updateMu.Lock()
	defer s.updateMu.Unlock()
	if ctx.Err() != nil {
		return false
	}
	prior := s.leasePending[check.id]
	if prior != nil {
		if prior.node != check.node || prior.retryAt.IsZero() || time.Now().Before(prior.retryAt) {
			return false
		}
		check.backoff = prior.backoff
	}
	s.roster.mu.RLock()
	defer s.roster.mu.RUnlock()
	entry := s.roster.byInstance[check.id]
	if entry == nil && !cold && prior == nil {
		// 候选在等待并发额度期间收到了真正的断线通知。
		return false
	}
	if entry != nil && (entry.node != check.node || time.Since(entry.seen) < probeLease/2) {
		return false
	}
	s.leasePending[check.id] = check
	return true
}

func (s *PlayerEventService) finishBridgeCheck(ctx context.Context, check *bridgeVerification, resp *workerpb.QueryBridgeStatusResponse) {
	s.updateMu.Lock()
	defer s.updateMu.Unlock()
	if s.leasePending[check.id] != check {
		return
	}
	delete(s.leasePending, check.id)
	if ctx.Err() != nil {
		return
	}
	if resp == nil || (!resp.Connected && !resp.Success) {
		// 15、30、60、120 秒后依次重试，共用已有的每节点定时器和全局并发上限。
		// 每轮只记录一个候选，明确离线、事件流中断或实际会话变化时立即撤销。
		check.backoff = min(maxBridgeBackoff, max(bridgeCheckInterval, check.backoff*2))
		check.retryAt = time.Now().Add(check.backoff)
		s.leasePending[check.id] = check
		return
	}
	// 探针未实现状态查询或响应超时，Worker 仍可确认本机有连接。仅在明确未连接时提前失效。
	kind := "heartbeat"
	if !resp.Connected {
		kind = "disconnected"
	}
	ts := time.Now().UnixMilli()
	s.applyEventLocked(check.node, &workerpb.PluginEvent{InstanceUuid: check.id, Type: kind, Timestamp: ts}, PlayerEvent{InstanceUUID: check.id, Type: kind, Timestamp: ts})
}
