package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/wcpe/JianManager/internal/controlplane/gitops"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type WindowInput struct {
	Target       uint   `json:"target"`
	Gateway      uint   `json:"gateway"`
	Reason       string `json:"reason"`
	Confirmation string `json:"confirmation"`
	Revision     uint64 `json:"revision"`
}
type WindowView struct {
	CanSelfReview bool `json:"canSelfReview,omitempty"`
	model.ServiceWindow
	TargetName string `json:"targetName"`
	GateName   string `json:"gateName"`
	Online     *int   `json:"online"`
	EdgeOnline *int   `json:"edgeOnline"`
	Blocked    bool   `json:"blocked"`
	Fresh      bool   `json:"fresh"`
	Denied     int    `json:"denied"`
	Joined     int    `json:"joined"`
	Rollable   bool   `json:"rollable"`
}

func (s *ReleaseDesk) WithSnapshots(snapshots *SnapshotService) { s.snapshots = snapshots }
func stableWindowBinding(i *model.Instance) string {
	copy := *i
	copy.LifecycleRevision = 0
	copy.Status = ""
	return deskBinding(&copy)
}
func gateOwner(w *model.ServiceWindow) string {
	return deskDigest([]any{w.ID, w.GateBinding, w.TargetBinding, w.CreatedAt.Unix()})
}

func (s *ReleaseDesk) windowTargets(actor uint, w *model.ServiceWindow, review bool) (*model.Instance, *model.Instance, error) {
	i, env, e := s.target(actor, w.InstanceID, review)
	if e != nil || env != "test" || i.Role != model.InstanceRoleBackend || i.ProcessType != model.ProcessTypeDaemon || !slices.Contains(model.ParseTags(i.Tags), "platform:paper") {
		return nil, nil, ErrDeskBlocked
	}
	g, other, e := s.target(actor, w.GatewayID, review)
	if e != nil || other != env || g.Role != model.InstanceRoleProxy || !slices.Contains(model.ParseTags(g.Tags), "platform:velocity") || g.ProcessType != model.ProcessTypeDaemon {
		return nil, nil, ErrDeskBlocked
	}
	if w.ID != 0 && (w.TargetBinding != stableWindowBinding(i) || w.GateBinding != stableWindowBinding(g)) {
		return nil, nil, gitops.ErrInputChanged
	}
	return i, g, nil
}

func (s *ReleaseDesk) Window(ctx context.Context, actor, target uint) (WindowView, error) {
	var w model.ServiceWindow
	if !s.allowed(actor, target, false) && !s.allowed(actor, target, true) {
		return WindowView{}, gitops.ErrForbidden
	}
	e := s.db.WithContext(ctx).Where("instance_id=?", target).Order("id DESC").Take(&w).Error
	if errors.Is(e, gorm.ErrRecordNotFound) {
		return WindowView{}, nil
	}
	if e != nil {
		return WindowView{}, e
	}
	return s.describeWindow(ctx, actor, &w)
}

func (s *ReleaseDesk) describeWindow(ctx context.Context, actor uint, w *model.ServiceWindow) (WindowView, error) {
	i, g, e := s.windowTargets(actor, w, w.OwnerID != actor)
	if e != nil {
		return WindowView{}, e
	}
	v := WindowView{ServiceWindow: *w, TargetName: i.Name, GateName: g.Name, CanSelfReview: actor == w.OwnerID && w.State == "review" && s.maySelfReview(actor, i.ID, g.ID)}
	if w.SnapshotID != 0 && s.snapshots != nil {
		snap, err := s.snapshots.GetRollableByID(w.SnapshotID)
		v.Rollable = err == nil && snap.InstanceID == i.ID
	}
	n, ok := s.node.(*deskWorker)
	if !ok || w.FinishedAt != nil {
		return v, nil
	}
	a, err := n.pulse(ctx, g)
	if err != nil || a.Port != i.ServerPort || a.Owner != "open" && a.Owner != gateOwner(w) {
		return v, nil
	}
	v.Blocked = a.Owner == gateOwner(w)
	v.EdgeOnline = a.Online
	v.Denied = a.Denied
	v.Joined = a.Joined
	if i.Status == model.InstanceStatusRunning {
		b, err := n.pulse(ctx, i)
		if err != nil {
			return v, nil
		}
		v.Online = b.Online
	} else if i.Status != model.InstanceStatusStopped || i.PID != 0 {
		return v, nil
	}
	v.Fresh = true
	return v, nil
}

// The maintenance window is deliberately confined to an isolated test pair.
// Opening a draft does not stop a process or change admission.
func (s *ReleaseDesk) PlanWindow(ctx context.Context, actor uint, in WindowInput, save bool) (WindowView, error) {
	w := model.ServiceWindow{InstanceID: in.Target, GatewayID: in.Gateway, OwnerID: actor, Reason: strings.TrimSpace(in.Reason), Revision: 1, State: "review"}
	if actor == 0 || in.Target == 0 || in.Gateway == 0 || s.snapshots == nil || len(w.Reason) < 4 || len(w.Reason) > 150 || !deskNameReason(w.Reason) {
		return WindowView{}, gitops.ErrInvalidRequest
	}
	i, g, err := s.windowTargets(actor, &w, false)
	if err != nil {
		return WindowView{}, err
	}
	w.TargetBinding = stableWindowBinding(i)
	w.GateBinding = stableWindowBinding(g)
	if i.Status != model.InstanceStatusRunning || g.Status != model.InstanceStatusRunning || CheckManagedFileTreeWrite(s.db, i.ID) != nil {
		return WindowView{}, ErrDeskBlocked
	}
	if w.BeforeRun, err = s.node.Inspect(ctx, i); err != nil {
		return WindowView{}, err
	}
	v, err := s.describeWindow(ctx, actor, &w)
	if err != nil || !v.Fresh || v.Blocked {
		return WindowView{}, ErrDeskBlocked
	}
	if !save {
		return v, nil
	}
	w.HeldTarget = &w.InstanceID
	w.HeldGateway = &w.GatewayID
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var rows []model.Instance
		if tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id IN ?", []uint{i.ID, g.ID}).Order("id").Find(&rows).Error != nil || len(rows) != 2 {
			return ErrDeskBlocked
		}
		for _, row := range rows {
			if opHold(tx, row.ID) || row.ID == i.ID && deskBinding(&row) != deskBinding(i) || row.ID == g.ID && deskBinding(&row) != deskBinding(g) || longOpInFlightGate(tx, row.ID) != nil {
				return ErrDeskBlocked
			}
		}
		var count int64
		if tx.Model(&model.ReleaseOperation{}).Where("instance_id IN ? AND state=?", []uint{i.ID, g.ID}, "running").Count(&count).Error != nil || count != 0 {
			return ErrDeskBlocked
		}
		if err := tx.Create(&w).Error; err != nil {
			return gitops.ErrRevisionConflict
		}
		return nil
	})
	if err != nil {
		return WindowView{}, err
	}
	v.ServiceWindow = w
	return v, nil
}
func deskNameReason(v string) bool {
	return !strings.ContainsAny(v, "/\\\r\n@") && gitops.ValidateRemoteText(v) == nil
}
func allowedWindowStep(state, action string) bool {
	switch action {
	case "approve":
		return state == "review"
	case "cancel":
		return state == "review" || state == "approved" || state == "draining"
	case "close":
		return state == "approved" || state == "reopened"
	case "notice":
		return state == "draining"
	case "stop":
		return state == "draining" || state == "running"
	case "backup":
		return state == "stopped"
	case "restore":
		return state == "stopped" || state == "backed_up"
	case "start":
		return state == "stopped" || state == "backed_up" || state == "restored"
	case "open":
		return state == "running"
	case "finish":
		return state == "reopened"
	}
	return false
}

func (s *ReleaseDesk) ActWindow(ctx context.Context, actor, id uint, action string, in WindowInput) (WindowView, error) {
	var w model.ServiceWindow
	if id == 0 || actor == 0 || s.db.WithContext(ctx).First(&w, id).Error != nil || w.FinishedAt != nil || w.Busy != "" || w.Revision != in.Revision || !allowedWindowStep(w.State, action) {
		return WindowView{}, gitops.ErrInputChanged
	}
	review := action == "approve"
	if review == (w.OwnerID == actor) && (!review || !s.maySelfReview(actor, w.InstanceID, w.GatewayID)) {
		return WindowView{}, gitops.ErrForbidden
	}
	i, g, e := s.windowTargets(actor, &w, review)
	if e != nil {
		return WindowView{}, e
	}
	if in.Confirmation != i.Name+" + "+g.Name {
		return WindowView{}, gitops.ErrInvalidRequest
	}
	if !review && action != "cancel" && (w.ReviewerID == 0 || w.OwnerID == w.ReviewerID && !s.maySelfReview(w.OwnerID, i.ID, g.ID) || !s.allowed(w.ReviewerID, i.ID, true) || !s.allowed(w.ReviewerID, g.ID, true)) {
		return WindowView{}, gitops.ErrForbidden
	}
	if review && time.Since(w.CreatedAt) > 30*time.Minute {
		return WindowView{}, gitops.ErrApprovalStale
	}
	r := s.db.WithContext(ctx).Model(&model.ServiceWindow{}).Where("id=? AND revision=? AND busy='' AND state=?", id, w.Revision, w.State).Update("busy", action)
	if r.Error != nil || r.RowsAffected != 1 {
		return WindowView{}, gitops.ErrRevisionConflict
	}
	run, cancel := context.WithTimeout(context.WithoutCancel(ctx), 12*time.Minute)
	defer cancel()
	w.Failure = ""
	e = s.runWindow(run, &w, i, g, actor, action)
	if e != nil {
		w.Failure = "CHECK_STATE"
		if errors.Is(e, errPlayersOnline) {
			w.Failure = "PLAYERS_ONLINE"
		}
		if errors.Is(e, errPlayerCountUnavailable) {
			w.Failure = "PLAYER_COUNT_UNAVAILABLE"
		}
	}
	w.Busy = ""
	w.Revision++
	if w.FinishedAt != nil {
		w.HeldTarget = nil
		w.HeldGateway = nil
	}
	r = s.db.Model(&model.ServiceWindow{}).Where("id=? AND busy=? AND revision=?", id, action, in.Revision).Select("*").Updates(&w)
	if r.Error != nil || r.RowsAffected != 1 {
		return WindowView{}, ErrDeskBlocked
	}
	if e != nil {
		return WindowView{}, e
	}
	return s.describeWindow(run, actor, &w)
}

func (n *deskWorker) gate(ctx context.Context, g *model.Instance, w *model.ServiceWindow, action string, port int) error {
	expected := gateOwner(w)
	if action == "open" {
		expected = "open"
	}
	if e := n.inst.SendCommandForExpectedNode(g.ID, "jmwindow "+action+" "+gateOwner(w), g.NodeID); e != nil {
		return ErrDeskBlocked
	}
	for range 24 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(400 * time.Millisecond):
		}
		a, e := n.pulse(ctx, g)
		if e == nil && a.Port == port && a.Owner == expected {
			return nil
		}
	}
	return ErrDeskBlocked
}

func (s *ReleaseDesk) runWindow(ctx context.Context, w *model.ServiceWindow, i, g *model.Instance, actor uint, action string) error {
	n, ok := s.node.(*deskWorker)
	if !ok {
		return ErrDeskBlocked
	}
	now := time.Now().UTC()
	if action == "cancel" && w.State == "review" {
		w.State = "cancelled"
		w.FinishedAt = &now
		return nil
	}
	v, e := s.describeWindow(ctx, actor, w)
	if e != nil || !v.Fresh {
		return errPlayerCountUnavailable
	}
	switch action {
	case "approve":
		if v.Blocked || v.Online == nil {
			return ErrDeskBlocked
		}
		w.ReviewerID = actor
		w.State = "approved"
		return nil
	case "close":
		if v.Online == nil {
			return ErrDeskBlocked
		}
		if !v.Blocked {
			if e = n.gate(ctx, g, w, "close", i.ServerPort); e != nil {
				return e
			}
		}
		w.State = "draining"
		w.ClosedAt = &now
		return nil
	case "notice":
		if !v.Blocked {
			return ErrDeskBlocked
		}
		return n.gate(ctx, g, w, "notice", i.ServerPort)
	case "cancel":
		prior, e := n.Inspect(ctx, i)
		if e != nil || prior != w.BeforeRun || w.SnapshotID != 0 || v.Online == nil {
			return ErrDeskBlocked
		}
		if v.Blocked {
			if e = n.gate(ctx, g, w, "open", i.ServerPort); e != nil {
				return e
			}
		}
		w.State = "cancelled"
		w.FinishedAt = &now
		return nil
	case "finish":
		if v.Blocked || v.Joined < 1 || v.Online == nil || *v.Online < 1 || *v.EdgeOnline < 1 {
			return ErrDeskBlocked
		}
		generation, e := n.Inspect(ctx, i)
		if e != nil || generation != w.VerifiedRun {
			return ErrDeskBlocked
		}
		w.State = "completed"
		w.FinishedAt = &now
		return nil
	}
	if !v.Blocked && action != "open" {
		return ErrDeskBlocked
	}
	if *v.EdgeOnline != 0 || v.Online != nil && *v.Online != 0 {
		return errPlayersOnline
	}
	switch action {
	case "stop":
		previous, e := n.Inspect(ctx, i)
		if e != nil || v.Online == nil {
			return ErrDeskBlocked
		}
		if e = n.Stop(ctx, i, previous); e != nil {
			return e
		}
		w.State = "stopped"
	case "backup":
		if i.Status != model.InstanceStatusStopped || i.PID != 0 {
			return ErrDeskBlocked
		}
		snapshot, e := s.snapshots.Create(i.ID, fmt.Sprintf("maintenance-%d", w.ID), SnapshotCreateOptions{Kind: model.SnapshotKindManual, TriggeredBy: actor, Synchronous: true})
		if e != nil {
			return ErrDeskBlocked
		}
		saved, e := s.snapshots.GetRollableByID(snapshot.ID)
		if e != nil || saved.InstanceID != i.ID {
			return ErrDeskBlocked
		}
		w.SnapshotID = saved.ID
		w.State = "backed_up"
	case "restore":
		if !v.Rollable || i.Status != model.InstanceStatusStopped || i.PID != 0 {
			return ErrDeskBlocked
		}
		result, e := s.snapshots.rollback(ctx, w.SnapshotID, actor, true)
		if e != nil {
			return ErrDeskBlocked
		}
		w.RestorePoint = result.PreRollbackSnapshotID
		if result.TaskID != "" {
			for {
				var task model.Task
				if s.db.WithContext(ctx).Where("task_id=? AND instance_id=?", result.TaskID, i.ID).First(&task).Error != nil {
					return ErrDeskBlocked
				}
				if task.State == model.TaskStateSucceeded {
					break
				}
				if task.State != model.TaskStateRunning && task.State != model.TaskStatePending {
					return ErrDeskBlocked
				}
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(time.Second):
				}
			}
		}
		if e := s.snapshots.ensureStoppedBeforeRestore(i.ID, ctx); e != nil {
			return ErrDeskBlocked
		}
		w.State = "restored"
		w.Restored = true
	case "start":
		if !canColdStart(i) {
			return ErrDeskBlocked
		}
		if e = n.start(ctx, i, true); e != nil {
			return e
		}
		run, e := n.Verify(ctx, i, w.VerifiedRun, nil)
		if e != nil {
			return ErrDeskBlocked
		}
		w.VerifiedRun = run
		w.State = "running"
		w.ReadyAt = &now
	case "open":
		if v.Online == nil || !v.Rollable {
			return ErrDeskBlocked
		}
		run, e := n.Inspect(ctx, i)
		if e != nil || run != w.VerifiedRun {
			return ErrDeskBlocked
		}
		if v.Blocked {
			if e = n.gate(ctx, g, w, "open", i.ServerPort); e != nil {
				return e
			}
		}
		w.State = "reopened"
	default:
		return gitops.ErrInvalidRequest
	}
	return nil
}
