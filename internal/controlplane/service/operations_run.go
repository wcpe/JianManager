package service

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/wcpe/JianManager/internal/controlplane/gitops"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func opStep(kind, state, action string) bool {
	if kind != "drain" && kind != "retire" {
		return false
	}
	if action == "approve" {
		return state == "review"
	}
	if action == "cancel" {
		return state == "review" || state == "approved" || state == "archived" || state == "held"
	}
	if kind == "retire" {
		switch action {
		case "archive":
			return state == "approved"
		case "detach":
			return state == "archived"
		}
		return false
	}
	if kind != "drain" {
		return false
	}
	switch action {
	case "hold":
		return state == "approved" || state == "reopened" || state == "held"
	case "move", "notice", "stop":
		return state == "held"
	case "backup":
		return state == "stopped"
	case "start":
		return state == "backed_up"
	case "open":
		return state == "ready"
	case "complete":
		return state == "reopened"
	}
	return false
}

func (s *ReleaseDesk) ActOperation(ctx context.Context, actor, id uint, action string, in OperationInput) (OperationView, error) {
	empty := OperationView{}
	var o model.OperationPlan
	if actor == 0 || id == 0 || s.db.WithContext(ctx).First(&o, id).Error != nil {
		return empty, gitops.ErrNotFound
	}
	if !opStep(o.Kind, o.State, action) || o.Busy != "" || o.Revision != in.Revision || in.Digest != o.Digest {
		return empty, gitops.ErrRevisionConflict
	}
	review := action == "approve"
	if in.Delegate && (!review || o.AgentToken == 0) {
		return empty, gitops.ErrForbidden
	}
	if review {
		o.Delegated = in.Delegate
	}
	if in.AgentToken != 0 {
		if !o.Delegated || in.AgentToken != o.AgentToken || !slices.Contains([]string{"hold", "move", "notice", "stop", "backup", "start", "archive"}, action) || time.Since(o.CreatedAt) > time.Hour {
			return empty, gitops.ErrForbidden
		}
	} else if !review {
		o.Delegated = false
	}
	if o.AgentToken != 0 && (in.AgentToken != 0 || review || o.State == "approved" && action != "cancel") {
		var token model.AgentToken
		if s.AgentWriteAllowed == nil || !s.AgentWriteAllowed(o.OwnerID, o.AgentToken, "test", "operations_request") || in.AgentToken != 0 && !s.AgentWriteAllowed(o.OwnerID, o.AgentToken, "test", "operations_advance") || s.db.First(&token, o.AgentToken).Error != nil || token.Revoked || !time.Now().Before(token.ExpiresAt) {
			return empty, gitops.ErrForbidden
		}
	}
	if (actor == o.OwnerID) == review {
		return empty, gitops.ErrForbidden
	}
	scope, h, e := decodeOperation(&o)
	if e != nil {
		return empty, e
	}
	names := []string{}
	for _, m := range scope.Members {
		names = append(names, m.Name)
		if !s.allowed(actor, m.ID, review) || !s.allowed(o.OwnerID, m.ID, false) {
			return empty, gitops.ErrForbidden
		}
		if action != "cancel" && !review && (o.ReviewerID == o.OwnerID || o.ReviewerID == 0 || !s.allowed(o.ReviewerID, m.ID, true)) {
			return empty, gitops.ErrForbidden
		}
	}
	if in.Confirmation != strings.Join(names, ",") {
		return empty, gitops.ErrInvalidRequest
	}
	if (review || o.State == "approved" && action != "cancel") && time.Since(o.CreatedAt) > time.Hour {
		return empty, gitops.ErrApprovalStale
	}
	r := s.db.WithContext(ctx).Model(&model.OperationPlan{}).Where("id=? AND revision=? AND busy='' AND state=? AND digest=?", id, o.Revision, o.State, o.Digest).Update("busy", action)
	if r.Error != nil || r.RowsAffected != 1 {
		return empty, gitops.ErrRevisionConflict
	}
	run, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Minute)
	defer cancel()
	o.Failure = ""
	e = s.runOperation(run, &o, scope, &h, actor, action)
	if e == nil && o.State == "detached" {
		return s.operationView(run, actor, &o)
	}
	if e != nil {
		o.Failure = "RECHECK"
		if e == errPlayersOnline {
			o.Failure = "PLAYERS_ONLINE"
		}
	}
	raw, _ := json.Marshal(h)
	o.Receipts = string(raw)
	o.Revision++
	o.Busy = ""
	if err := s.db.Transaction(func(tx *gorm.DB) error {
		saved := tx.Model(&model.OperationPlan{}).Where("id=? AND revision=? AND busy=?", o.ID, in.Revision, action).Select("*").Updates(&o)
		if saved.Error != nil || saved.RowsAffected != 1 {
			return gitops.ErrRevisionConflict
		}
		if o.State == "cancelled" || o.State == "completed" || o.State == "detached" {
			return tx.Where("operation_id=?", o.ID).Delete(&model.OperationHold{}).Error
		}
		return nil
	}); err != nil {
		return empty, err
	}
	if e != nil {
		return empty, e
	}
	return s.operationView(run, actor, &o)
}

func (s *ReleaseDesk) checkMembers(ctx context.Context, o *model.OperationPlan, scope scopePlan) error {
	for _, m := range scope.Members {
		if !s.allowed(o.OwnerID, m.ID, false) || o.ReviewerID == 0 || !s.allowed(o.ReviewerID, m.ID, true) {
			return gitops.ErrForbidden
		}
		var held model.OperationHold
		if s.db.WithContext(ctx).Where("instance_id=? AND operation_id=?", m.ID, o.ID).Take(&held).Error != nil {
			return ErrDeskBlocked
		}
		i, e := s.opInstance(ctx, m.ID)
		if e != nil || deskDigest(i.Node.Host) != m.Endpoint || stableWindowBinding(i) != m.Binding || s.nodeReady(ctx, i) != nil {
			return ErrDeskBlocked
		}
	}
	return nil
}

func (s *ReleaseDesk) runOperation(ctx context.Context, o *model.OperationPlan, p scopePlan, h *operationLog, actor uint, action string) error {
	if action == "cancel" && o.Kind == "retire" && o.State == "archived" {
		// An interrupted detach might already have unregistered the Worker.
		// Reassert the stopped binding before releasing the reservation.
		n, ok := s.node.(*deskWorker)
		if !ok {
			return ErrDeskBlocked
		}
		i, e := s.opInstance(ctx, o.TargetID)
		if e != nil || !canColdStart(i) || stableWindowBinding(i) != p.Members[0].Binding || n.inst.registerOnWorker(i) != nil {
			return ErrDeskBlocked
		}
	}
	if action == "cancel" && (o.State == "review" || o.Kind == "retire") {
		o.State = "cancelled"
		return nil
	}
	v, e := s.operationView(ctx, actor, o)
	if e != nil {
		return e
	}
	if len(v.Blockers) != 0 {
		return ErrDeskBlocked
	}
	if action == "approve" {
		o.ReviewerID = actor
		o.State = "approved"
		return nil
	}
	if action == "cancel" && o.Kind == "retire" {
		o.State = "cancelled"
		return nil
	}
	if e = s.checkMembers(ctx, o, p); e != nil {
		return e
	}
	if o.Kind == "retire" {
		return s.retireStep(ctx, o, p, h, action)
	}
	return s.drainStep(ctx, o, p, h, v, action)
}

func (s *ReleaseDesk) changeGate(ctx context.Context, o *model.OperationPlan, p scopePlan, m opMember, action string) error {
	n := s.node.(*deskWorker)
	i, e := s.opInstance(ctx, m.ID)
	if e != nil || stableWindowBinding(i) != m.Binding {
		return ErrDeskBlocked
	}
	var refuge string
	for _, b := range p.Members {
		if b.Role == "refuge" {
			refuge = p.Routes[m.ID][b.ID]
		}
	}
	before, e := n.pulse(ctx, i)
	if e != nil || !matchingRoutes(p, m, before) {
		return ErrDeskBlocked
	}
	marker := opMarker(o)
	if action == "open" && before.Owner == "open" || action == "hold" && before.Owner == marker {
		return nil
	}
	if action == "hold" && before.Owner != "open" || action != "hold" && before.Owner != marker {
		return ErrDeskBlocked
	}
	command := "jmwindow " + action + " " + marker
	if action == "move" || action == "hold" {
		command += " " + refuge
	}
	if e = n.inst.sendCommandInternal(i.ID, command, i.NodeID); e != nil {
		return ErrDeskBlocked
	}
	if action == "notice" || action == "move" {
		return nil
	}
	want := marker
	if action == "open" {
		want = "open"
	}
	for range 25 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
		pulse, err := n.pulse(ctx, i)
		if err == nil && pulse.Owner == want && matchingRoutes(p, m, pulse) {
			return nil
		}
	}
	return ErrDeskBlocked
}
func (s *ReleaseDesk) drainStep(ctx context.Context, o *model.OperationPlan, p scopePlan, h *operationLog, v OperationView, action string) error {
	var targets, edges []opMember
	for j, m := range p.Members {
		row := v.Members[j]
		if !row.Fresh {
			return ErrDeskBlocked
		}
		if m.Role == "gateway" {
			edges = append(edges, m)
			if !row.Held && !slices.Contains([]string{"hold", "cancel", "open", "complete"}, action) {
				return ErrDeskBlocked
			}
			if action == "complete" && (row.Held || row.Arrivals == 0) {
				return ErrDeskBlocked
			}
		} else if m.Role == "target" {
			targets = append(targets, m)
			if action == "cancel" && row.State != "RUNNING" {
				return ErrDeskBlocked
			}
			if action == "stop" && row.Online != nil && *row.Online != 0 {
				return errPlayersOnline
			}
		} else if row.State != "RUNNING" {
			return ErrDeskBlocked
		}
	}
	switch action {
	case "hold", "move", "notice", "cancel", "open":
		if action == "open" {
			for _, m := range targets {
				i, e := s.opInstance(ctx, m.ID)
				if e != nil || i.Status != model.InstanceStatusRunning {
					return ErrDeskBlocked
				}
				gen, e := s.node.Inspect(ctx, i)
				if e != nil || gen != h.Verified[m.ID] {
					return ErrDeskBlocked
				}
			}
		}
		task := action
		if task == "cancel" {
			task = "open"
		}
		for _, g := range edges {
			if e := s.checkMembers(ctx, o, p); e != nil {
				return e
			}
			if e := s.changeGate(ctx, o, p, g, task); e != nil {
				// A partially reopened set is not a successful release.
				if task == "open" && action != "cancel" {
					for _, other := range edges {
						_ = s.changeGate(ctx, o, p, other, "hold")
					}
				}
				return e
			}
		}
		if action == "hold" {
			o.State = "held"
		}
		if action == "open" {
			o.State = "reopened"
		}
		if action == "cancel" {
			o.State = "cancelled"
		}
	case "stop", "backup", "start":
		if action == "stop" {
			slices.Reverse(targets)
		}
		for _, m := range targets {
			if e := s.checkMembers(ctx, o, p); e != nil {
				return e
			}
			fresh, e := s.operationView(ctx, o.OwnerID, o)
			if e != nil || len(fresh.Blockers) > 0 {
				return ErrDeskBlocked
			}
			for _, row := range fresh.Members {
				if !row.Fresh || row.Role == "gateway" && !row.Held {
					return ErrDeskBlocked
				}
				if action == "stop" && row.Role == "target" && row.Online != nil && *row.Online > 0 {
					return errPlayersOnline
				}
			}
			i, e := s.opInstance(ctx, m.ID)
			if e != nil {
				return e
			}
			n := s.node.(*deskWorker)
			switch action {
			case "stop":
				if i.Status == model.InstanceStatusStopped && i.PID == 0 {
					continue
				}
				prior, e := n.Inspect(ctx, i)
				if e != nil {
					return e
				}
				if e = n.Stop(ctx, i, prior); e != nil {
					return e
				}
			case "backup":
				if i.Status != model.InstanceStatusStopped || i.PID != 0 {
					return ErrDeskBlocked
				}
				if h.Backups[m.ID] == 0 {
					snap, e := s.snapshots.Create(m.ID, fmt.Sprintf("drain-%d", o.ID), SnapshotCreateOptions{Kind: model.SnapshotKindManual, TriggeredBy: o.OwnerID, Synchronous: true})
					if e != nil {
						return ErrDeskBlocked
					}
					h.Backups[m.ID] = snap.ID
				}
				if _, e = s.snapshots.GetRollableByID(h.Backups[m.ID]); e != nil {
					return ErrDeskBlocked
				}
			case "start":
				if i.Status == model.InstanceStatusRunning {
					// If the initial probe timed out, accept only the generation
					// launched by this ticket. Never adopt an unrelated restart.
					if h.Verified[m.ID] == "" {
						if h.StartRevision[m.ID] == 0 || i.LifecycleRevision != h.StartRevision[m.ID] {
							return ErrDeskBlocked
						}
						gen, e := n.Verify(ctx, i, "", nil)
						if e != nil {
							return e
						}
						now, e := s.opInstance(ctx, m.ID)
						if e != nil || now.LifecycleRevision != h.StartRevision[m.ID] || stableWindowBinding(now) != m.Binding {
							return ErrDeskBlocked
						}
						h.Verified[m.ID] = gen
						if e = s.progressOperation(ctx, o, h); e != nil {
							return e
						}
					}
					run, e := n.Inspect(ctx, i)
					if e != nil || run != h.Verified[m.ID] {
						return ErrDeskBlocked
					}
					continue
				}
				if !canColdStart(i) {
					return ErrDeskBlocked
				}
				h.StartRevision[m.ID] = i.LifecycleRevision + 1
				delete(h.Verified, m.ID)
				if e = s.progressOperation(ctx, o, h); e != nil {
					return e
				}
				if e = n.start(ctx, i, true); e != nil {
					return e
				}
				gen, e := n.Verify(ctx, i, "", nil)
				if e != nil {
					return e
				}
				h.Verified[m.ID] = gen
			}
			if e := s.progressOperation(ctx, o, h); e != nil {
				return e
			}
		}
		o.State = map[string]string{"stop": "stopped", "backup": "backed_up", "start": "ready"}[action]
	case "complete":
		for _, m := range targets {
			i, e := s.opInstance(ctx, m.ID)
			if e != nil || i.Status != model.InstanceStatusRunning {
				return ErrDeskBlocked
			}
			gen, e := s.node.Inspect(ctx, i)
			if e != nil || gen != h.Verified[m.ID] {
				return ErrDeskBlocked
			}
		}
		h.Final = v.Members
		o.State = "completed"
	default:
		return ErrDeskBlocked
	}
	return nil
}

func (s *ReleaseDesk) progressOperation(ctx context.Context, o *model.OperationPlan, h *operationLog) error {
	data, e := json.Marshal(h)
	if e != nil {
		return e
	}
	r := s.db.WithContext(ctx).Model(&model.OperationPlan{}).Where("id=? AND revision=? AND busy<>''", o.ID, o.Revision).Update("receipts", string(data))
	if r.Error != nil || r.RowsAffected != 1 {
		return gitops.ErrRevisionConflict
	}
	return nil
}

func (s *ReleaseDesk) retireStep(ctx context.Context, o *model.OperationPlan, p scopePlan, h *operationLog, action string) error {
	n := s.node.(*deskWorker)
	defer n.inst.acquireInstanceOperation(o.TargetID)()
	i, e := s.opInstance(ctx, o.TargetID)
	if e != nil || i.Status != model.InstanceStatusStopped || i.PID != 0 || i.RuntimeDriftPID != 0 || stableWindowBinding(i) != p.Members[0].Binding {
		return ErrDeskBlocked
	}
	if action == "archive" {
		snap, e := s.snapshots.Create(i.ID, fmt.Sprintf("handover-%d", o.ID), SnapshotCreateOptions{Kind: model.SnapshotKindManual, TriggeredBy: o.OwnerID, Synchronous: true})
		if e != nil {
			return e
		}
		h.Backups[i.ID] = snap.ID
	}
	snap, e := s.snapshots.GetRollableByID(h.Backups[i.ID])
	if e != nil || snap.InstanceID != i.ID {
		return ErrDeskBlocked
	}
	var archive model.Backup
	if s.db.WithContext(ctx).First(&archive, snap.RootBackupID).Error != nil || archive.InstanceID != i.ID || !validSum(archive.Checksum) || archive.ParentID != nil || archive.StorageID != nil {
		return ErrDeskBlocked
	}
	_, c, e := n.bound(i)
	if e != nil {
		return e
	}
	ok, e := c.Worker.VerifyArchive(ctx, &workerpb.VerifyArchiveRequest{InstanceUuid: i.UUID, BackupUuid: archive.UUID, Checksum: archive.Checksum})
	if e != nil || !ok.GetVerified() || ok.GetRestoredFiles() == 0 {
		return ErrDeskBlocked
	}
	if action == "archive" {
		h.Verified[i.ID] = archive.Checksum
		o.State = "archived"
		return nil
	}
	if action != "detach" || h.Verified[i.ID] != archive.Checksum {
		return ErrDeskBlocked
	}
	if e = s.checkMembers(ctx, o, p); e != nil {
		return e
	}
	deps, e := opDependencies(s.db.WithContext(ctx), i.ID, true)
	if e != nil || len(deps) > 0 {
		return ErrDeskBlocked
	}
	// No deletion of snapshots, storage, group ownership or original files.
	res, e := c.Worker.RemoveInstance(ctx, &workerpb.RemoveInstanceRequest{InstanceUuid: i.UUID, WorkDir: i.WorkDir, SkipWorkDir: true})
	if e != nil || !res.GetSuccess() || !res.GetWorkDirSkipped() {
		_ = n.inst.registerOnWorkerLocked(i)
		return ErrDeskBlocked
	}
	e = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var current model.Instance
		if tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&current, i.ID).Error != nil || stableWindowBinding(&current) != stableWindowBinding(i) || current.PID != 0 || current.Status != model.InstanceStatusStopped {
			return ErrDeskBlocked
		}
		deps, err := opDependencies(tx, i.ID, true)
		if err != nil || len(deps) > 0 {
			return ErrDeskBlocked
		}
		// Retain the former group ID in the archive, not an active quota slot.
		var group model.GroupInstance
		if tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("instance_id=?", i.ID).Limit(1).Find(&group).Error != nil || h.GroupID == 0 || group.GroupID != h.GroupID {
			return ErrDeskBlocked
		}
		if group.ID != 0 {
			res := tx.Delete(&group)
			if res.Error != nil || res.RowsAffected != 1 {
				return ErrDeskBlocked
			}
		}
		if err = tx.Delete(&current).Error; err != nil {
			return err
		}
		// Commit the soft deletion, operation result and hold release together.
		next := *o
		next.State = "detached"
		next.Failure = ""
		next.Revision++
		next.Busy = ""
		saved := tx.Model(&model.OperationPlan{}).Where("id=? AND revision=? AND busy=?", o.ID, o.Revision, "detach").Select("*").Updates(&next)
		if saved.Error != nil || saved.RowsAffected != 1 {
			return gitops.ErrRevisionConflict
		}
		if err := tx.Where("operation_id=?", o.ID).Delete(&model.OperationHold{}).Error; err != nil {
			return err
		}
		return nil
	})
	if e != nil {
		_ = n.inst.registerOnWorkerLocked(i)
	} else {
		o.State = "detached"
		o.Revision++
		o.Busy = ""
	}
	return e
}

func (s *ReleaseDesk) ArchivedOperations(ctx context.Context, actor uint) ([]OperationView, error) {
	if actor == 0 {
		return nil, gitops.ErrForbidden
	}
	var rows []model.OperationPlan
	if e := s.db.WithContext(ctx).Where("owner_id=? AND state=? AND kind=?", actor, "detached", "retire").Order("id DESC").Limit(100).Find(&rows).Error; e != nil {
		return nil, e
	}
	out := []OperationView{}
	for j := range rows {
		v, e := s.operationView(ctx, actor, &rows[j])
		if e != nil {
			return nil, e
		}
		out = append(out, v)
	}
	return out, nil
}
func (s *ReleaseDesk) VerifyRetired(ctx context.Context, actor, id uint, in OperationInput) (OperationView, error) {
	var i model.Instance
	v, e := s.Operation(ctx, actor, id)
	if e != nil || v.Kind != "retire" || actor != v.OwnerID || v.State != "detached" || len(v.Members) != 1 || in.Digest != v.Digest || in.Revision != v.Revision || v.Confirmation != in.Confirmation {
		return OperationView{}, gitops.ErrForbidden
	}
	p, h, e := decodeOperation(&v.OperationPlan)
	if e != nil || s.db.WithContext(ctx).Unscoped().Preload("Node").First(&i, v.TargetID).Error != nil || stableWindowBinding(&i) != p.Members[0].Binding || !i.DeletedAt.Valid || i.Node.UUID == "" || i.Node.DeletedAt.Valid {
		return OperationView{}, ErrDeskBlocked
	}
	var b model.Backup
	var snap model.InstanceSnapshot
	if s.db.WithContext(ctx).First(&snap, v.Members[0].SnapshotID).Error != nil || snap.InstanceID != i.ID || s.db.WithContext(ctx).First(&b, snap.RootBackupID).Error != nil || b.InstanceID != i.ID || !validSum(b.Checksum) || h.Verified[i.ID] != b.Checksum {
		return OperationView{}, ErrDeskBlocked
	}
	c, online := s.node.(*deskWorker).inst.pool.Get(i.Node.UUID)
	if !online || c.Worker == nil {
		return OperationView{}, ErrDeskBlocked
	}
	ok, e := c.Worker.VerifyArchive(ctx, &workerpb.VerifyArchiveRequest{InstanceUuid: i.UUID, BackupUuid: b.UUID, Checksum: b.Checksum})
	if e != nil || !ok.GetVerified() || ok.GetRestoredFiles() == 0 {
		return OperationView{}, ErrDeskBlocked
	}
	v.Members[0].Fresh = true
	return v, nil
}
