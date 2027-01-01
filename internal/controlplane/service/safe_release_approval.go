package service

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/gitops"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/topology"
)

type safeReleaseRequest struct {
	Plan    SafeReleasePlan `json:"plan"`
	Order   uint            `json:"order"`
	Version uint64          `json:"version"`
	Command string          `json:"command"`
}

func (s *SafeReleaseService) Submit(ctx context.Context, actor uint, in SafeReleaseInput, digest, reason string) (*model.ApprovalTicket, bool, error) {
	out, err := s.Preview(ctx, actor, in)
	if err != nil {
		return nil, false, err
	}
	if out.PlanDigest != digest {
		return nil, false, topology.ErrDrift
	}
	return s.ticket(ctx, safeReleaseRequest{Plan: out.Plan, Command: "begin"}, reason)
}

func (s *SafeReleaseService) Get(ctx context.Context, actor, id uint) (*model.SafeRelease, error) {
	if err := s.authorize(actor); err != nil {
		return nil, err
	}
	var row model.SafeRelease
	if id == 0 || s.db.WithContext(ctx).Where("id = ? AND actor = ?", id, actor).Take(&row).Error != nil {
		return nil, gitops.ErrNotFound
	}
	return &row, nil
}

func (s *SafeReleaseService) Pause(ctx context.Context, actor, id uint, version uint64) error {
	if err := s.authorize(actor); err != nil {
		return err
	}
	res := s.db.WithContext(ctx).Model(&model.SafeRelease{}).Where("id = ? AND actor = ? AND state = ? AND version = ?", id, actor, "running", version).
		Update("pause_requested", true)
	if res.Error != nil || res.RowsAffected != 1 {
		return ErrSafeReleaseBlocked
	}
	return nil
}

func allowedContinuation(op *model.SafeRelease, command string) bool {
	switch command {
	case "retry":
		return op.State == "paused"
	case "cancel":
		return op.State == "paused" && (op.Phase == "drain" || op.Phase == "cancel" || op.Phase == "stopping")
	case "restore":
		return op.State == "stopped" && op.Phase == "stopped"
	}
	return false
}

// 每次继续使用新的审批票据，活动订单、排空操作号及目标保持不变。
func (s *SafeReleaseService) Continue(ctx context.Context, actor, id uint, version uint64, command, reason string) (*model.ApprovalTicket, bool, error) {
	op, err := s.Get(ctx, actor, id)
	if err != nil {
		return nil, false, err
	}
	req := safeReleaseRequest{Order: id, Version: version, Command: command}
	if op.Version != version || !allowedContinuation(op, command) || json.Unmarshal([]byte(op.PlanJSON), &req.Plan) != nil ||
		req.Plan.Actor != actor || req.Plan.InstanceID != op.InstanceID {
		return nil, false, ErrSafeReleaseBlocked
	}
	return s.ticket(ctx, req, reason)
}

func (s *SafeReleaseService) ticket(ctx context.Context, req safeReleaseRequest, reason string) (*model.ApprovalTicket, bool, error) {
	if strings.TrimSpace(reason) == "" || len([]rune(reason)) > 256 {
		return nil, false, gitops.ErrInvalidRequest
	}
	p := req.Plan
	inst, err := s.current(ctx, p)
	if err != nil {
		return nil, false, err
	}
	evidence := captureInstanceTargetSnapshot(s.db, inst, time.Now().UTC().Format(time.RFC3339))
	evidence["namespace"], evidence["serverId"], evidence["operation"] = p.Namespace, p.ServerID, p.Operation
	raw, _ := json.Marshal(req)
	return s.topology.approvals.SubmitApproval(SubmitApprovalParams{
		ApplicantUserID: p.Actor, ApplicantKind: model.ApprovalApplicantHuman, RequireApplicant: true,
		Action: safeReleaseAction, TargetType: "instance", TargetID: fmt.Sprint(p.InstanceID),
		Payload: map[string]any{"request": string(raw)}, Evidence: evidence,
		Reason: fmt.Sprintf("[%s/%s %s %s 批次 %d 原单 %d] %s", p.Namespace, p.ServerID, p.Operation, req.Command, p.BatchID, req.Order, reason),
	})
}

func (s *SafeReleaseService) execute(ctx context.Context, t *model.ApprovalTicket, payload map[string]any) (any, error) {
	var req safeReleaseRequest
	raw, _ := payload["request"].(string)
	if json.Unmarshal([]byte(raw), &req) != nil || t.Action != safeReleaseAction || t.Status != model.ApprovalStatusExecuting ||
		t.ApplicantKind != model.ApprovalApplicantHuman || t.ApplicantUserID != req.Plan.Actor || t.TargetType != "instance" ||
		t.TargetID != fmt.Sprint(req.Plan.InstanceID) || t.DecidedByUserID == nil || *t.DecidedByUserID == req.Plan.Actor {
		return nil, ErrApprovalPayloadTampered
	}
	decider, err := s.topology.authz.LoadUserAccess(*t.DecidedByUserID)
	if err != nil || !decider.Can("approval.decide") {
		return nil, ErrTopologyForbidden
	}
	inst, err := s.current(ctx, req.Plan)
	if err != nil {
		return nil, err
	}
	lease, err := s.reserve(ctx, req.Plan, *inst)
	if err != nil {
		return nil, err
	}
	defer lease.Done()
	ctx = context.WithValue(ctx, safeReleaseAuthorityKey{}, safeReleaseAuthority{reviewer: *t.DecidedByUserID, lease: lease})
	op, err := s.claim(ctx, t.ID, req)
	if err != nil {
		return nil, err
	}
	if err = s.run(ctx, op, req.Plan); err != nil {
		// 失败一律持有原操作号等待复核。禁止把远端响应、路径和敏感值写入错误列。
		reason := "CHECK_FAILED"
		if ctx.Err() != nil {
			reason = "INTERRUPTED"
		}
		res := s.db.Model(&model.SafeRelease{}).Where("id = ? AND state = ? AND approval_id = ?", op.ID, "running", t.ID).
			Updates(map[string]any{"state": "paused", "last_error": reason, "version": gorm.Expr("version + 1"), "pause_requested": false})
		if res.Error != nil {
			return nil, ErrSafeReleaseBlocked
		}
		return nil, err
	}
	return op, nil
}

// 主管理员也必须等 Agent 归还测试区。原有槽位锁序为命名空间行再到区域行，事务内仅做本地读写。
func (s *SafeReleaseService) reserve(ctx context.Context, p SafeReleasePlan, inst model.Instance) (*TestLeaseClaim, error) {
	if p.Namespace != "dev" && p.Namespace != "test" {
		return nil, nil
	}
	leases := s.topology.testLeases
	if leases == nil {
		return nil, ErrTestLeaseRequired
	}
	op := uuid.NewString()
	err := leases.change(ctx, p.Namespace, func(tx *gorm.DB, slots []model.TestZoneLease, now time.Time) error {
		scope, err := leases.resolveScope(tx, inst)
		if err != nil || scope.pending || scope.namespace != p.Namespace {
			return ErrTestLeaseReconcile
		}
		var current model.TestZoneLease
		for _, slot := range slots {
			if activeSlot(slot, now) && scope.overlaps(slot.Zone) {
				return ErrTestLeaseBusy
			}
			if slot.Zone == scope.zone {
				current = slot
			}
		}
		until := now.Add(10 * time.Minute)
		current = model.TestZoneLease{ID: current.ID, Namespace: p.Namespace, Zone: scope.zone, LeaseID: op, InFlight: op, BusyUntil: &until, ExpiresAt: now}
		if err := tx.Save(&current).Error; err != nil {
			return err
		}
		return leaseEvent(tx, current, &AgentPrincipal{ActAsUserID: p.Actor}, "dispatch.safe_release")
	})
	if err != nil {
		return nil, err
	}
	bg, cancel := context.WithCancel(context.Background())
	claim := &TestLeaseClaim{service: leases, ID: op, operation: op, stop: cancel}
	go claim.keepBusy(bg)
	return claim, nil
}

func (s *SafeReleaseService) claim(ctx context.Context, approval uint, req safeReleaseRequest) (*model.SafeRelease, error) {
	p := req.Plan
	db := s.db.WithContext(ctx)
	if req.Command == "begin" && req.Order == 0 {
		preview, err := s.Preview(ctx, p.Actor, p.SafeReleaseInput)
		if err != nil {
			return nil, err
		}
		if preview.Plan != p {
			return nil, topology.ErrDrift
		}
		raw, _ := json.Marshal(p)
		op := &model.SafeRelease{ID: approval, ApprovalID: approval, InstanceID: p.InstanceID, ActiveInstanceID: &p.InstanceID,
			Actor: p.Actor, OperationID: uuid.NewString(), PlanJSON: string(raw), Version: 1, Phase: "drain", State: "running"}
		if err = db.Create(op).Error; err != nil {
			return nil, ErrSafeReleaseBlocked
		}
		return op, nil
	}
	op, err := s.Get(ctx, p.Actor, req.Order)
	if err != nil {
		return nil, err
	}
	raw, _ := json.Marshal(p)
	if !allowedContinuation(op, req.Command) || op.InstanceID != p.InstanceID || op.PlanJSON != string(raw) || req.Version != op.Version {
		return nil, ErrSafeReleaseBlocked
	}
	if err = s.checkRoute(ctx, p); err != nil {
		return nil, err
	}
	// 中断后先检查原动作有效期及节点持久凭据，只有明确未下发才可重新进入前置步骤。
	reset, err := s.unsent(ctx, op, p)
	if err != nil {
		return nil, err
	}
	if req.Command == "cancel" {
		if op.Phase != "drain" && op.Phase != "cancel" {
			return nil, ErrSafeReleaseBlocked
		}
		op.Phase = "cancel"
	}
	err = db.Transaction(func(tx *gorm.DB) error {
		res := tx.Model(&model.SafeRelease{}).Where("id = ? AND version = ? AND state = ?", op.ID, op.Version, op.State).
			Updates(map[string]any{"approval_id": approval, "phase": op.Phase, "state": "running", "version": op.Version + 1, "last_error": "", "pause_requested": false, "recovered": op.Recovered})
		if res.Error != nil || res.RowsAffected != 1 {
			return ErrSafeReleaseBlocked
		}
		if reset != nil {
			want := model.InstanceStatusRunning
			if op.Phase == "stopped" {
				want = model.InstanceStatusStopped
			}
			if newer, e := saveLifecycle(tx, reset, lifecycleChanges(want, "")); e != nil || newer != nil {
				return ErrSafeReleaseBlocked
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	op.State, op.Version, op.ApprovalID, op.LastError, op.PauseRequested = "running", op.Version+1, approval, "", false
	return op, nil
}

// unsent 在新审批下确认上一轮是否只写了过渡态。例如控制面在下发前退出，或 Worker 在最终直探发现玩家。
// 只有期限已过且节点仍能出具同一代的原状态凭据才能回退。缺回复、换代、在途一律不重发。
func (s *SafeReleaseService) unsent(ctx context.Context, op *model.SafeRelease, p SafeReleasePlan) (*model.Instance, error) {
	if op.Phase != "stopping" && op.Phase != "starting" {
		return nil, nil
	}
	inst, err := s.current(ctx, p)
	if err != nil {
		return nil, err
	}
	f, err := s.inspect(ctx, p)
	if err != nil {
		return nil, err
	}
	revision := p.LifecycleRevision + op.Recovered
	switch {
	case op.Phase == "stopping" && f.State == "RUNNING" && f.ProcessId == p.ProcessID && f.StoppedOperationId == "":
		if inst.LifecycleRevision != revision+1 || (inst.Status != model.InstanceStatusRunning && inst.Status != model.InstanceStatusStopping) {
			return nil, ErrSafeReleaseBlocked
		}
		op.Phase = "drain"
	case op.Phase == "starting" && f.State == "STOPPED" && f.ProcessId == p.ProcessID && f.StoppedOperationId == op.OperationID && op.NewProcessID == "":
		if inst.LifecycleRevision != revision+2 || (inst.Status != model.InstanceStatusStopped && inst.Status != model.InstanceStatusStarting) {
			return nil, ErrSafeReleaseBlocked
		}
		op.Phase = "stopped"
	default:
		return nil, nil
	}
	if op.DispatchUntilMs <= 0 || time.Now().UnixMilli() <= op.DispatchUntilMs || f.CheckedAtMs <= op.DispatchUntilMs {
		return nil, ErrSafeReleaseBlocked
	}
	op.Recovered++
	if transientLifecycle(inst.Status) {
		return inst, nil
	}
	return nil, nil
}

type safeReleaseAuthorityKey struct{}
type safeReleaseAuthority struct {
	reviewer uint
	lease    *TestLeaseClaim
}

// 二次复核人与测试区占用在排空、停服、启动和开放前各重验一次。
func (s *SafeReleaseService) recheckAuthority(ctx context.Context, p SafeReleasePlan) error {
	if p.Namespace == "prod" {
		return ErrProductionConfirmation
	}

	grant, ok := ctx.Value(safeReleaseAuthorityKey{}).(safeReleaseAuthority)
	if !ok || grant.reviewer == 0 || grant.reviewer == p.Actor {
		return ErrTopologyForbidden
	}
	if err := s.authorize(p.Actor); err != nil {
		return err
	}
	u, err := s.topology.authz.LoadUserAccess(grant.reviewer)
	if err != nil || !u.Can("approval.decide") {
		return ErrTopologyForbidden
	}
	if p.Namespace == "dev" || p.Namespace == "test" {
		if grant.lease == nil {
			return ErrTestLeaseRequired
		}
		var slot model.TestZoneLease
		if s.db.WithContext(ctx).Where("lease_id = ? AND namespace = ? AND in_flight = ?", grant.lease.ID, p.Namespace, grant.lease.operation).
			Take(&slot).Error != nil || slot.Released || !leaseBusy(slot, time.Now()) {
			return ErrTestLeaseLost
		}
	}
	return nil
}
