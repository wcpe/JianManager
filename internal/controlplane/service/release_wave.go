package service

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/wcpe/JianManager/internal/controlplane/gitops"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"gorm.io/gorm"
)

type WaveRequest struct {
	Spread         bool       `json:"spread"`
	Paths          []string   `json:"paths,omitempty"`
	SourceRevision uint64     `json:"sourceRevision,omitempty"`
	Targets        []uint     `json:"targets"`
	Size           int        `json:"size"`
	Kind           string     `json:"kind"`
	Reason         string     `json:"reason"`
	WorkspaceID    uint       `json:"workspaceId"`
	Commit         string     `json:"commit"`
	Proof          *TestProof `json:"proof,omitempty"`
	ParentID       uint       `json:"parentId"`
}

type WaveDetail struct {
	model.ReleaseWave
	Orders       []DeskDetail `json:"orders"`
	Confirmation string       `json:"confirmation,omitempty"`
	Nodes        []uint       `json:"nodes"`
}

type WaveAction struct {
	RunAt        *time.Time `json:"runAt,omitempty"`
	scheduled    *time.Time
	Digest       string `json:"digest"`
	Confirmation string `json:"confirmation"`
	Position     int    `json:"position"`
}

func waveDigest(w model.ReleaseWave, orders []DeskDetail) string {
	items := []any{w.OwnerID, w.Environment, w.Kind, w.ParentID, w.Size}
	if w.Spread {
		items = append(items, "spread")
	}
	for _, o := range orders {
		items = append(items, []any{o.ID, o.InstanceID, o.Digest})
	}
	return deskDigest(items)
}

func (v *WaveDetail) next() []DeskDetail {
	if v.Position < 0 || v.Position >= len(v.Orders) || v.Size < 1 {
		return nil
	}
	// Always run a single canary. Later waves are bounded and serial so a
	// failure in one region does not start more processes in that wave.
	count := v.Size
	if v.Spread && len(v.Nodes) == len(v.Orders) {
		seen := map[uint]bool{}
		for j, node := range v.Nodes[v.Position:min(v.Position+count, len(v.Nodes))] {
			if seen[node] {
				count = j
				break
			}
			seen[node] = true
		}
	}
	if v.Position == 0 {
		count = 1
	}
	return v.Orders[v.Position:min(v.Position+count, len(v.Orders))]
}

func (s *ReleaseDesk) Wave(ctx context.Context, actor, id uint) (WaveDetail, error) {
	var v WaveDetail
	if id == 0 || actor == 0 || s.db.WithContext(ctx).First(&v.ReleaseWave, id).Error != nil || !s.plane.permits(v.Environment) {
		return WaveDetail{}, gitops.ErrNotFound
	}
	var children []model.ReleaseOperation
	if err := s.db.WithContext(ctx).Select("id,sequence").Where("wave_id = ?", id).Order("sequence,id").Find(&children).Error; err != nil {
		return WaveDetail{}, err
	}
	for idx, r := range children {
		order, e := s.Detail(ctx, actor, r.ID)
		if e != nil || r.Sequence != idx || order.WaveID != id || order.OwnerID != v.OwnerID || order.Environment != v.Environment {
			return WaveDetail{}, gitops.ErrForbidden
		}
		var p deskPlan
		if json.Unmarshal([]byte(order.Plan), &p) != nil {
			return WaveDetail{}, ErrDeskBlocked
		}
		v.Nodes = append(v.Nodes, p.NodeID)
		v.Orders = append(v.Orders, order)
	}
	if len(v.Orders) == 0 || v.Digest != waveDigest(v.ReleaseWave, v.Orders) {
		return WaveDetail{}, gitops.ErrInputChanged
	}
	var names []string
	for _, r := range v.next() {
		names = append(names, r.InstanceName)
	}
	v.Confirmation = strings.Join(names, ",")
	return v, nil
}

func (s *ReleaseDesk) Waves(ctx context.Context, actor, target uint) ([]model.ReleaseWave, error) {
	if !s.allowed(actor, target, false) && !s.allowed(actor, target, true) {
		return nil, gitops.ErrForbidden
	}
	var rows []model.ReleaseWave
	ids := s.db.Model(&model.ReleaseOperation{}).Select("wave_id").Where("instance_id=? AND wave_id>0", target)
	if err := s.db.WithContext(ctx).Where("id IN (?)", ids).Order("id DESC").Limit(30).Find(&rows).Error; err != nil {
		return nil, err
	}
	visible := make([]model.ReleaseWave, 0, len(rows))
	for _, w := range rows {
		if !s.plane.permits(w.Environment) {
			continue
		}
		var targets []uint
		if err := s.db.WithContext(ctx).Model(&model.ReleaseOperation{}).Where("wave_id=?", w.ID).Pluck("instance_id", &targets).Error; err != nil {
			return nil, err
		}
		if len(targets) > 0 && !slices.ContainsFunc(targets, func(id uint) bool { return !s.allowed(actor, id, w.OwnerID != actor) }) {
			visible = append(visible, w)
		}
	}
	return visible, nil
}

func (s *ReleaseDesk) PrepareWave(ctx context.Context, actor uint, req WaveRequest) (WaveDetail, error) {
	if req.Size < 1 || req.Size > 10 || len(req.Targets) > 32 || (len(req.Paths) > 0 || req.SourceRevision != 0) && req.Kind != "test" {
		return WaveDetail{}, gitops.ErrInvalidRequest
	}
	if req.Kind == "test" && (req.Proof != nil || len(req.Paths) == 0 && req.SourceRevision != 0 || len(req.Paths) > 0 && req.SourceRevision == 0) {
		return WaveDetail{}, gitops.ErrInvalidRequest
	}
	w := model.ReleaseWave{OwnerID: actor, Kind: req.Kind, Size: req.Size, ParentID: req.ParentID}
	var requests []DeskRequest
	var parent WaveDetail
	if req.Kind == "rollback" {
		var err error
		parent, err = s.Wave(ctx, actor, req.ParentID)
		if err != nil || parent.OwnerID != actor || len(req.Targets) > 0 || parent.Kind == "rollback" || !slices.Contains([]string{"verified", "paused", "blocked", "cancelled"}, parent.State) {
			return WaveDetail{}, ErrDeskBlocked
		}
		for j := len(parent.Orders) - 1; j >= 0; j-- {
			row := parent.Orders[j]
			if row.State == "verified" || row.State == "failed" {
				requests = append(requests, DeskRequest{Target: row.InstanceID, Kind: req.Kind, Reason: req.Reason, ParentID: row.ID})
			}
		}
	} else {
		if req.ParentID != 0 || len(req.Targets) < 2 || !slices.Contains([]string{"test", "promote"}, req.Kind) {
			return WaveDetail{}, gitops.ErrInvalidRequest
		}
		if req.Spread {
			ids, e := s.spread(actor, req.Targets)
			if e != nil {
				return WaveDetail{}, e
			}
			req.Targets = ids
			w.Spread = true
		}
		first, _, err := s.target(actor, req.Targets[0], false)
		if err != nil {
			return WaveDetail{}, err
		}
		seen := map[uint]bool{}
		for _, id := range req.Targets {
			if seen[id] || id == 0 {
				return WaveDetail{}, gitops.ErrInvalidRequest
			}
			seen[id] = true
			requests = append(requests, DeskRequest{Paths: req.Paths, SourceRevision: req.SourceRevision, Kind: req.Kind, Reason: req.Reason, Target: id, Commit: req.Commit, WorkspaceID: req.WorkspaceID, Proof: req.Proof, shared: first})
		}
	}
	var orders []DeskDetail
	var reference string
	total := 0
	for _, q := range requests {
		o, e := s.prepareRequest(ctx, actor, q, false)
		if e != nil {
			// Only a failed or previously restored target matching its before-state
			// may be omitted from an inverse plan. Never overwrite a third value.
			if req.Kind == "rollback" && e == gitops.ErrInputChanged && s.unchangedParent(ctx, actor, q.ParentID) {
				continue
			}
			return WaveDetail{}, e
		}
		var plan deskPlan
		if json.Unmarshal([]byte(o.Plan), &plan) != nil {
			return WaveDetail{}, ErrDeskBlocked
		}
		if req.Kind == "promote" || len(req.Paths) > 0 {
			if len(orders) == 0 {
				reference = plan.Source
			}
			if plan.Source == "" || plan.Source != reference {
				return WaveDetail{}, gitops.ErrSourceChanged
			}
		}
		total += len(o.Plan)
		if total > 32<<20 {
			return WaveDetail{}, gitops.ErrPayloadTooLarge
		}
		if len(orders) == 0 {
			w.Environment = o.Environment
			w.State = o.State
		}
		if w.Environment != o.Environment || w.State != o.State {
			return WaveDetail{}, ErrDeskBlocked
		}
		orders = append(orders, o)
	}
	if len(orders) == 0 {
		return WaveDetail{}, ErrDeskBlocked
	}
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if req.Kind == "rollback" {
			q := tx.Model(&model.ReleaseWave{}).Where("id=? AND digest=? AND state=? AND position=?", parent.ID, parent.Digest, parent.State, parent.Position).Update("state", "reversing")
			if q.Error != nil || q.RowsAffected != 1 {
				return gitops.ErrRevisionConflict
			}
		}
		if err := tx.Create(&w).Error; err != nil {
			return err
		}
		for j := range orders {
			r := &orders[j].ReleaseOperation
			r.WaveID, r.Sequence = w.ID, j
			if err := tx.Create(r).Error; err != nil {
				return err
			}
		}
		w.Digest = waveDigest(w, orders)
		return tx.Model(&w).Update("digest", w.Digest).Error
	})
	if err != nil {
		return WaveDetail{}, err
	}
	return s.Wave(ctx, actor, w.ID)
}
func (s *ReleaseDesk) unchangedParent(ctx context.Context, actor, id uint) bool {
	old, e := s.Detail(ctx, actor, id)
	if e != nil || old.State != "failed" && old.State != "verified" {
		return false
	}
	if old.State == "verified" {
		// When resuming a cancelled inverse wave, skip only a proven earlier inverse.
		var count int64
		if s.db.WithContext(ctx).Model(&model.ReleaseOperation{}).Where("parent_id=? AND kind=? AND state=? AND owner_id=? AND instance_id=?", old.ID, "rollback", "verified", actor, old.InstanceID).Count(&count).Error != nil || count == 0 {
			return false
		}
	}
	i, _, e := s.target(actor, old.InstanceID, false)
	if e != nil {
		return false
	}
	for _, f := range old.Files {
		a, err := s.node.Read(ctx, i, f.Path)
		if err != nil || a.SHA256 != f.Before.SHA256 {
			return false
		}
	}
	return true
}

func (s *ReleaseDesk) WaveAct(ctx context.Context, actor, id uint, action string, in WaveAction) (WaveDetail, error) {
	v, e := s.Wave(ctx, actor, id)
	if e != nil {
		return WaveDetail{}, e
	}
	if v.Digest != in.Digest || v.Position != in.Position || (action != "schedule" && in.RunAt != nil) {
		return WaveDetail{}, gitops.ErrRevisionConflict
	}
	if actor != v.OwnerID && action != "approve" && action != "reject" {
		return WaveDetail{}, gitops.ErrForbidden
	}
	next := v.next()
	advance := func(from, to string) error {
		r := s.db.WithContext(ctx).Model(&model.ReleaseWave{}).Where("id=? AND state=? AND position=? AND digest=?", id, from, in.Position, v.Digest).Update("state", to)
		if r.Error != nil || r.RowsAffected != 1 {
			return gitops.ErrRevisionConflict
		}
		return nil
	}
	switch action {
	case "schedule":
		e = s.scheduleWave(ctx, v, in)
	case "approve", "reject", "cancel":
		if action == "cancel" {
			if !slices.Contains([]string{"ready", "paused", "blocked", "review", "scheduled"}, v.State) {
				return WaveDetail{}, ErrDeskBlocked
			}
		} else if v.State != "review" || actor == v.OwnerID && slices.ContainsFunc(v.Orders, func(r DeskDetail) bool { return !r.CanSelfReview }) {
			return WaveDetail{}, gitops.ErrForbidden
		}
		state := map[string]string{"approve": "ready", "reject": "rejected", "cancel": "cancelled"}[action]
		for _, r := range v.Orders {
			if action != "cancel" && (!s.allowed(actor, r.InstanceID, true) || !s.allowed(r.OwnerID, r.InstanceID, false) || !time.Now().Before(r.ExpiresAt)) {
				return WaveDetail{}, gitops.ErrForbidden
			}
			if action == "approve" {
				i, _, err := s.target(r.OwnerID, r.InstanceID, false)
				var p deskPlan
				if err != nil || json.Unmarshal([]byte(r.Plan), &p) != nil || s.preflight(ctx, i, p, r.OwnerID, actor) != nil {
					return WaveDetail{}, ErrDeskBlocked
				}
			}
		}
		e = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			res := tx.Model(&model.ReleaseWave{}).Where("id=? AND digest=? AND state=? AND position=?", id, v.Digest, v.State, v.Position).Updates(map[string]any{"state": state, "run_at": nil})
			if res.Error != nil || res.RowsAffected != 1 {
				return gitops.ErrRevisionConflict
			}
			values := map[string]any{"state": state}
			if action != "cancel" {
				values["reviewer_id"] = actor
			}
			res = tx.Model(&model.ReleaseOperation{}).Where("wave_id=? AND state IN ?", id, []string{"ready", "review"}).Updates(values)
			if res.Error != nil || action != "cancel" && int(res.RowsAffected) != len(v.Orders) {
				return gitops.ErrRevisionConflict
			}
			if v.ParentID != 0 && action != "approve" {
				return tx.Model(&model.ReleaseWave{}).Where("id=? AND state=?", v.ParentID, "reversing").Update("state", "blocked").Error
			}
			return nil
		})
	case "pause":
		if v.State == "running" {
			e = advance(v.State, "pausing")
		} else if v.State == "ready" || v.State == "scheduled" {
			res := s.db.WithContext(ctx).Model(&model.ReleaseWave{}).Where("id=? AND state=? AND position=? AND digest=?", id, v.State, in.Position, v.Digest).Updates(map[string]any{"state": "paused", "run_at": nil})
			if res.Error != nil || res.RowsAffected != 1 {
				return WaveDetail{}, gitops.ErrRevisionConflict
			}
		} else {
			return WaveDetail{}, ErrDeskBlocked
		}
	case "next":
		if in.scheduled != nil {
			if v.State != "scheduled" || v.Environment != "test" || v.RunAt == nil || !v.RunAt.Equal(*in.scheduled) || time.Now().Before(*v.RunAt) {
				return WaveDetail{}, ErrDeskBlocked
			}
		} else if v.State == "scheduled" {
			return WaveDetail{}, ErrDeskBlocked
		}
		if len(next) == 0 || !slices.Contains([]string{"ready", "paused", "blocked", "scheduled"}, v.State) || in.Confirmation != v.Confirmation {
			return WaveDetail{}, ErrDeskBlocked
		}
		for _, o := range next {
			if o.State != "ready" || !time.Now().Before(o.ExpiresAt) {
				return WaveDetail{}, ErrDeskBlocked
			}
		}
		claim := s.db.WithContext(ctx).Model(&model.ReleaseWave{}).Where("id=? AND position=? AND state=? AND digest=?", id, v.Position, v.State, v.Digest)
		if in.scheduled != nil {
			claim = claim.Where("run_at=?", in.scheduled)
		}
		start := claim.Updates(map[string]any{"state": "running", "run_at": nil})
		if start.Error != nil || start.RowsAffected != 1 {
			return WaveDetail{}, gitops.ErrRevisionConflict
		}
		// A disconnect does not cancel an in-flight server, but it cannot advance
		// to another server. Each claim is conditional on the persisted position.
		db := s.db.WithContext(context.WithoutCancel(ctx))
		pos := v.Position
		state := "paused"
		for _, o := range next {
			var fresh model.ReleaseWave
			if db.First(&fresh, id).Error != nil || fresh.State != "running" || fresh.Position != pos || ctx.Err() != nil {
				break
			}
			row, err := s.act(ctx, actor, o.ID, "execute", DeskAction{Digest: o.Digest, Confirmation: o.InstanceName}, id)
			if err != nil || row.State != "verified" || row.Receipt == "" {
				state = "blocked"
				break
			}
			r := db.Model(&model.ReleaseWave{}).Where("id=? AND position=? AND state IN ?", id, pos, []string{"running", "pausing"}).Update("position", pos+1)
			if r.Error != nil || r.RowsAffected != 1 {
				return WaveDetail{}, gitops.ErrRevisionConflict
			}
			pos++
		}
		if pos == len(v.Orders) {
			state = "verified"
		}
		e = db.Transaction(func(tx *gorm.DB) error {
			r := tx.Model(&model.ReleaseWave{}).Where("id=? AND position=? AND state IN ?", id, pos, []string{"running", "pausing"}).Update("state", state)
			if r.Error != nil || r.RowsAffected != 1 {
				return gitops.ErrRevisionConflict
			}
			if state == "verified" && v.ParentID != 0 {
				return tx.Model(&model.ReleaseWave{}).Where("id = ? AND state = ?", v.ParentID, "reversing").Update("state", "reverted").Error
			}
			return nil
		})
	default:
		return WaveDetail{}, gitops.ErrInvalidRequest
	}
	if e != nil {
		return WaveDetail{}, e
	}
	return s.Wave(ctx, actor, id)
}
