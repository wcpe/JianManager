package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wcpe/JianManager/internal/localipc"
	"github.com/wcpe/JianManager/internal/version"
	"github.com/wcpe/JianManager/internal/worker/bot"
	"github.com/wcpe/JianManager/internal/worker/process"
)

const (
	workerPreviewTTL  = time.Minute
	workerPrepareTTL  = 15 * time.Second
	workerStopTimeout = 2 * time.Minute
)

type workerStopPreparePayload struct {
	OperationID  string `json:"operationId"`
	Fingerprint  string `json:"fingerprint"`
	AcceptImpact bool   `json:"acceptImpact"`
}

type workerStopActionPayload struct {
	OperationID string `json:"operationId"`
	Ticket      string `json:"ticket"`
}

type workerStopPreview struct {
	Fingerprint   string                   `json:"fingerprint"`
	Interruptions []string                 `json:"interruptions"`
	Blocked       []string                 `json:"blocked"`
	Daemons       []process.DaemonIdentity `json:"daemons"`
	expires       time.Time
	evidence      process.StopPreflightEvidence
}

type preparedWorkerStop struct {
	workerStopActionPayload
	evidence process.StopPreflightEvidence
	expires  time.Time
	timer    *time.Timer
}

// 管理端点只在受管 Worker 完成身份保存后开放。传输层已核对部署、角色、节点及系统权限。
type workerLocalManagementHandler struct {
	manager        *process.Manager
	generation     uint64
	nodeUUID       string
	tunnelMu       sync.RWMutex
	tunnelOnline   func() bool
	takeoverFailed bool
	extra          func(context.Context) ([]process.StopTargetEvidence, []process.StopTaskEvidence, bool)
	stopBots       func(context.Context, []process.StopTargetEvidence) error
	botStatus      func() bot.ManagedBotReport
	setStopping    func(bool) bool
	shutdown       func()

	// 本代 Worker 只允许一个短时准备。操作 ID 与随机凭据须同时匹配，不能跨代复用。
	mu        sync.Mutex
	preview   *workerStopPreview
	prepared  *preparedWorkerStop
	committed *workerStopActionPayload
	stopping  atomic.Bool
}

func newWorkerLocalManagementHandler(manager *process.Manager, generation uint64) *workerLocalManagementHandler {
	return &workerLocalManagementHandler{manager: manager, generation: generation}
}

// 重新注册成功后沿用同一 IPC 端点和运行代次，不能打断等待中的停机操作。
func (h *workerLocalManagementHandler) attachTunnel(online func() bool) {
	h.tunnelMu.Lock()
	h.tunnelOnline = online
	h.tunnelMu.Unlock()
}

func stopUnavailable(msg string) error {
	return &localipc.ProtocolError{Code: localipc.ErrorUnavailable, Message: msg}
}

func invalidStop(msg string) error {
	return &localipc.ProtocolError{Code: localipc.ErrorInvalidRequest, Message: msg}
}

func (h *workerLocalManagementHandler) Handle(ctx context.Context, req localipc.Request) (any, error) {
	readOnly := req.Action == "status" || req.Action == "health" || req.Action == "preview_stop"
	if !localipc.PermissionAllows(req.Permission, localipc.PermissionRead) || (!readOnly && !localipc.PermissionAllows(req.Permission, localipc.PermissionControl)) {
		return nil, &localipc.ProtocolError{Code: localipc.ErrorPermissionDenied, Message: "Worker 本机操作权限不足"}
	}
	if req.Generation != h.generation || h.generation == 0 {
		return nil, &localipc.ProtocolError{Code: localipc.ErrorGenerationMismatch, Message: "Worker 已换代，请重新预检"}
	}
	if req.Action == "status" || req.Action == "health" {
		saved := h.nodeUUID != ""
		h.tunnelMu.RLock()
		tunnel := h.tunnelOnline
		h.tunnelMu.RUnlock()
		takeover := h.manager.DaemonTakeoverStatus(ctx)
		takeover.Unknown = takeover.Unknown || h.takeoverFailed
		status := map[string]any{
			"role": "worker", "generation": h.generation, "version": version.Version,
			"ready":    saved && tunnel != nil && takeover.Complete() && !h.stopping.Load(),
			"nodeUuid": h.nodeUUID, "identitySaved": saved,
			"tunnelOnline": tunnel != nil && tunnel(),
			"reconnecting": saved && tunnel == nil,
			"takeover":     takeover,
		}
		if req.Action == "status" && h.botStatus != nil {
			status["bot"] = h.botStatus()
		}
		return status, nil
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	if ctx.Err() != nil {
		return nil, stopUnavailable("停机请求已失效")
	}
	if h.prepared != nil && !time.Now().Before(h.prepared.expires) {
		h.release()
	}
	switch req.Action {
	case "preview_stop":
		if len(req.Payload) != 0 && string(req.Payload) != "null" && string(req.Payload) != "{}" {
			return nil, invalidStop("预检不接受外部负载")
		}
		if h.prepared != nil || h.committed != nil {
			return nil, stopUnavailable("Worker 已准备或正在停机")
		}
		return h.previewStop(ctx), nil
	case "prepare_stop":
		var payload workerStopPreparePayload
		if !decodeStopPayload(req.Payload, &payload) || strings.TrimSpace(payload.OperationID) == "" || payload.Fingerprint == "" {
			return nil, invalidStop("停机准备需要 operationId 和本代预览指纹")
		}
		return h.prepare(ctx, payload)
	case "cancel_stop", "commit_stop":
		var payload workerStopActionPayload
		if !decodeStopPayload(req.Payload, &payload) || strings.TrimSpace(payload.OperationID) == "" || payload.Ticket == "" {
			return nil, invalidStop("停机请求需要 operationId 和准备凭据")
		}
		if req.Action == "commit_stop" && h.committed != nil && *h.committed == payload {
			return map[string]bool{"submitted": true}, nil
		}
		if h.prepared == nil || h.prepared.workerStopActionPayload != payload {
			return nil, invalidStop("准备凭据不匹配或已过期，请重新预检")
		}
		if req.Action == "cancel_stop" {
			h.release()
			return map[string]bool{"cancelled": true}, nil
		}
		return h.commit(ctx)
	default:
		return nil, invalidStop("未知 Worker 本机管理动作")
	}
}

func decodeStopPayload(raw json.RawMessage, dst any) bool {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	return json.Valid(raw) && d.Decode(dst) == nil
}

func (h *workerLocalManagementHandler) snapshot(ctx context.Context) process.StopPreflightEvidence {
	if h.manager == nil || h.extra == nil || h.setStopping == nil || h.shutdown == nil || h.takeoverFailed || h.nodeUUID == "" {
		return process.StopPreflightEvidence{}
	}
	e := h.manager.SnapshotStop(ctx)
	bots, tasks, known := h.extra(ctx)
	e.LoadKnown = e.LoadKnown && known
	e.LoadFresh = e.LoadFresh && ctx.Err() == nil
	e.Tasks = append(e.Tasks, tasks...)
	for _, bot := range bots {
		if h.stopBots == nil || !bot.Active || bot.ProcessType != "" || bot.BotShards != 1 ||
			bot.PID <= 0 || bot.Generation == "" || bot.BotConnections < 0 ||
			(bot.BotConnections > 0 && len(bot.BotSessions) == 0) {
			bot.BlockReason = "Bot 分片归属、会话或停止能力未核实，请重新预检"
		}
		e.Targets = append(e.Targets, bot)
	}
	return e
}

func (h *workerLocalManagementHandler) previewStop(ctx context.Context) *workerStopPreview {
	e := h.snapshot(ctx)
	// 非交互确认会先重读一次预览。重复查询不会延长同一指纹的有效期。
	if p := h.preview; p != nil && time.Now().Before(p.expires) && reflect.DeepEqual(e, p.evidence) {
		return p
	}
	p := &workerStopPreview{Fingerprint: rand.Text(), Interruptions: []string{}, Blocked: []string{}, evidence: e, expires: time.Now().Add(workerPreviewTTL)}
	p.Daemons = []process.DaemonIdentity{}
	for _, block := range process.EvaluateStopPreflight(e).Blockers {
		p.Blocked = append(p.Blocked, block.Message)
	}
	for _, target := range e.Targets {
		if !target.Active {
			continue
		}
		if target.ProcessType == process.ProcessTypeDaemon {
			if identity, ok := target.PreservedDaemon(); ok {
				p.Daemons = append(p.Daemons, identity)
			} else if target.BlockReason == "" {
				p.Blocked = append(p.Blocked, "守护实例保活证据不完整，请核对实例状态")
			}
			continue
		}
		label := strings.TrimSpace(target.Name + " " + target.ID)
		switch target.ProcessType {
		case process.ProcessTypeDirect:
			p.Interruptions = append(p.Interruptions, fmt.Sprintf("%s（direct，PID %d）", label, target.PID))
		case process.ProcessTypeDocker:
			p.Interruptions = append(p.Interruptions, fmt.Sprintf("%s（Docker，容器 %s）", label, target.ContainerID))
		default:
			if target.BotConnections > 0 {
				p.Interruptions = append(p.Interruptions, fmt.Sprintf("%s（PID %d，%d 个连接，会话摘要 %s）", label, target.PID, target.BotConnections, strings.Join(target.BotSessions, "、")))
			}
		}
	}
	h.preview = p
	return p
}

func (h *workerLocalManagementHandler) prepare(ctx context.Context, payload workerStopPreparePayload) (any, error) {
	p := h.preview
	if p == nil || h.prepared != nil || h.committed != nil || p.Fingerprint != payload.Fingerprint || !time.Now().Before(p.expires) {
		return nil, stopUnavailable("预览指纹不匹配、已过期或操作冲突，请重新预检")
	}
	if len(p.Blocked) > 0 {
		return nil, stopUnavailable("停机存在阻断项，请先处理并重新预检")
	}
	if len(p.Interruptions) > 0 && !payload.AcceptImpact {
		return nil, stopUnavailable("尚未确认本次停机的业务中断影响")
	}
	h.preview = nil
	if !h.setStopping(true) {
		return nil, stopUnavailable("停机准备期间有其他任务在执行，请等待完成并重新预检")
	}
	h.manager.SetManagedStopping(true)
	e := h.snapshot(ctx)
	if !time.Now().Before(p.expires) || ctx.Err() != nil || !reflect.DeepEqual(e, p.evidence) {
		h.release()
		return nil, stopUnavailable("停机影响已变化或预览已过期，请重新预检")
	}
	prep := &preparedWorkerStop{
		workerStopActionPayload: workerStopActionPayload{OperationID: payload.OperationID, Ticket: rand.Text()},
		evidence:                e, expires: time.Now().Add(workerPrepareTTL),
	}
	h.prepared = prep
	expire := func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.prepared == prep {
			h.release()
		}
	}
	prep.timer = time.AfterFunc(workerPrepareTTL, expire)
	localipc.AfterResponse(ctx, func(sent bool) {
		if !sent {
			expire()
		}
	})
	return map[string]any{"prepared": true, "ticket": prep.Ticket}, nil
}

func (h *workerLocalManagementHandler) release() {
	if h.prepared != nil {
		h.prepared.timer.Stop()
		h.prepared = nil
	}
	h.manager.SetManagedStopping(false)
	h.setStopping(false)
	h.stopping.Store(false)
}

func (h *workerLocalManagementHandler) commit(ctx context.Context) (any, error) {
	p := h.prepared
	checkCtx, cancelCheck := context.WithDeadline(ctx, p.expires)
	current := h.snapshot(checkCtx)
	cancelCheck()
	if ctx.Err() != nil || !time.Now().Before(p.expires) || !reflect.DeepEqual(current, p.evidence) {
		h.release()
		return nil, stopUnavailable("准备期间负载变化或凭据已过期，请重新预检")
	}

	// 一旦开始提交，准备超时不再有权恢复准入。停止失败时保留 Worker 供人工核实。
	p.timer.Stop()
	h.stopping.Store(true)
	ctxStop, cancel := context.WithTimeout(ctx, workerStopTimeout)
	defer cancel()
	// 快照先列实例，再附加实际存活的 Bot 分片。实例停止后保留记录，分片收尾后必须消失。
	var bots []process.StopTargetEvidence
	for _, target := range current.Targets {
		if !target.Active || target.ProcessType == process.ProcessTypeDaemon {
			continue
		}
		if target.BotShards > 0 && target.ProcessType == "" {
			bots = append(bots, target)
			continue
		}
		if _, err := h.manager.StopManagedTarget(ctxStop, target); err != nil {
			h.release()
			return nil, stopUnavailable("停机未完成，" + target.ID + " 的退出结果未核实。请通过面板检查已停止及剩余实例")
		}
	}
	if len(bots) > 0 {
		if ctxStop.Err() != nil || h.stopBots(ctxStop, bots) != nil {
			h.release()
			return nil, stopUnavailable("Bot 分片或会话的退出未核实。请检查已停止及剩余负载，禁止自动重启")
		}
		current.Targets = current.Targets[:len(current.Targets)-len(bots)]
	}
	if !verifiedWorkerStop(current, h.snapshot(ctxStop)) || ctxStop.Err() != nil {
		h.release()
		return nil, stopUnavailable("停机后负载或接管状态未核实，请通过面板检查，禁止自动重启")
	}
	h.prepared = nil
	h.committed = &p.workerStopActionPayload
	// 回执写入后才能关闭监听器。已提交时即便对端丢失回执也只退出一次。
	localipc.AfterResponse(ctx, func(bool) { h.shutdown() })
	return map[string]bool{"submitted": true}, nil
}

func verifiedWorkerStop(before, after process.StopPreflightEvidence) bool {
	if !process.EvaluateStopPreflight(after).Allowed || len(before.Targets) != len(after.Targets) {
		return false
	}
	for i, old := range before.Targets {
		target := after.Targets[i]
		if !old.Active || old.ProcessType == process.ProcessTypeDaemon {
			if !reflect.DeepEqual(target, old) {
				return false
			}
			continue
		}
		if target.Active || old.ID != target.ID || old.ProcessType != target.ProcessType {
			return false
		}
		switch target.ProcessType {
		case process.ProcessTypeDirect:
			if !target.ExitVerified {
				return false
			}
		case process.ProcessTypeDocker:
			if !target.ContainerStopped || old.ContainerID == "" || old.ContainerID != target.ContainerID || old.Generation != target.Generation {
				return false
			}
		default:
			return false
		}
	}
	return true
}
