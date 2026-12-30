package grpc

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// LifecycleSnapshot 心跳与状态查询共用同一投影，避免两条路径丢失熔断现场。
func LifecycleSnapshot(l *workerpb.InstanceLifecycle, previous *model.InstanceLifecycle) *model.InstanceLifecycle {
	if l == nil {
		return nil
	}
	o := &model.InstanceLifecycle{
		Business: l.Business, Wrapper: l.Wrapper, Connected: l.Connected, AutoRestart: l.AutoRestart,
		CheckedAtMs: l.CheckedAtMs, ConfirmedAtMs: l.ConfirmedAtMs, PendingReason: l.PendingReason,
		CircuitReason: l.CircuitReason, InFlight: l.InFlight,
	}
	if previous != nil && o.ConfirmedAtMs == 0 {
		o.ConfirmedAtMs = previous.ConfirmedAtMs
	}
	if o.PendingReason == "" {
		switch {
		case o.InFlight:
			o.PendingReason = "生命周期操作仍在执行"
		case o.Business != "running" && o.Business != "exited":
			o.PendingReason = "业务进程仍待确认"
		}
	}
	return o
}

// LifecyclePending 防止仅凭状态名写入与进程证据冲突的终态。旧 Worker 不上报快照。
func LifecyclePending(status model.InstanceStatus, o *model.InstanceLifecycle) bool {
	if o == nil {
		return false
	}
	if o.PendingReason == "" {
		switch {
		case status == model.InstanceStatusStopped && (o.Business != "exited" || o.Wrapper != "exited"):
			o.PendingReason = "等待托管进程与业务进程均退出"
		case status == model.InstanceStatusRunning && o.Business != "running",
			status == model.InstanceStatusCrashed && o.Business != "exited":
			o.PendingReason = "运行状态与进程记录不一致，等待再次复核"
		}
	}
	return o.PendingReason != ""
}

// LifecycleJSON 对应 Instance.Lifecycle 的 JSON 列。GORM 的 map 更新不会调用字段序列化器。
func LifecycleJSON(o *model.InstanceLifecycle) string {
	b, err := json.Marshal(o)
	if err != nil {
		slog.Error("序列化实例进程快照失败", "error", err)
		return `{"business":"unknown","wrapper":"unknown","pendingReason":"进程快照暂不可用"}`
	}
	return string(b)
}

// liveInstanceStates 读取 Worker 内存中的状态。无隧道时沿用心跳对账，
// 不尝试直连。已连接但暂时取不到清单时返回空表，留待下一拍再核实。
func (h *ControlPlaneHandler) liveInstanceStates(nodeUUID string) map[string]string {
	if h.pool == nil {
		return nil
	}
	client, ok := h.pool.Get(nodeUUID)
	if !ok || client.Worker == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	reply, err := client.Worker.ListInstances(ctx, &workerpb.ListInstancesRequest{})
	if err != nil {
		slog.Warn("核对启停后的节点清单失败", "nodeUUID", nodeUUID, "error", err)
		return map[string]string{}
	}
	states := make(map[string]string, len(reply.GetInstances()))
	for _, item := range reply.GetInstances() {
		states[item.GetInstanceUuid()] = item.GetState()
	}
	return states
}
