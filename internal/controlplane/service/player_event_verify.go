package service

import (
	"context"
	"log/slog"
	"time"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// 老节点只在本机应答 WS 控制帧，空闲连接没有可透传的心跳。
// 流建立后先留出正常心跳周期，旧连接只在缺少证据时经当前隧道读一次。
// 后续只核实超过半个租期没有活动的已知连接，不周期性扫库。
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
		timer.Reset(15 * time.Second)
	}
}

// 仅从与本轮事件流关联的 Worker 取证。获取并发名额和等待回执均不占用名册锁。
func (s *PlayerEventService) checkBridgeLeases(ctx context.Context, node string, worker workerpb.WorkerServiceClient, initial bool) {
	candidates := make(map[string]bool)
	if initial && s.db != nil {
		var ids []string
		db := s.db.WithContext(ctx)
		nodes := db.Model(&model.Node{}).Select("id").Where("uuid = ?", node)
		err := db.Model(&model.Instance{}).Where("node_id IN (?) AND type = ? AND status = ? AND role <> ?", nodes, model.InstanceTypeMinecraftJava, model.InstanceStatusRunning, model.InstanceRoleBeacon).Pluck("uuid", &ids).Error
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
			resp, err := worker.QueryBridgeStatus(call, &workerpb.QueryBridgeStatusRequest{InstanceUuid: id})
			if err != nil || call.Err() != nil {
				resp = nil
			}
			s.finishBridgeCheck(ctx, pending, resp)
		}()
	}
}

// 以指针标识每次查询。旧流、旧节点和并发到达的真实事件均能作废旧结果。
type bridgeVerification struct{ node, id string }

func (s *PlayerEventService) reserveBridgeCheck(ctx context.Context, check *bridgeVerification, cold bool) bool {
	s.updateMu.Lock()
	defer s.updateMu.Unlock()
	if ctx.Err() != nil || s.leasePending[check.id] != nil {
		return false
	}
	s.roster.mu.RLock()
	defer s.roster.mu.RUnlock()
	entry := s.roster.byInstance[check.id]
	if entry == nil {
		if !cold {
			return false
		}
	} else if idle := time.Since(entry.seen); entry.node != check.node || idle < probeLease/2 || idle >= probeLease {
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
	if ctx.Err() != nil || resp == nil || (!resp.Connected && !resp.Success) {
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
