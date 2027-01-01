package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"regexp"
	"slices"
	"strings"

	"github.com/wcpe/JianManager/internal/controlplane/gitops"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type OperationInput struct {
	Kind         string `json:"kind"`
	Targets      []uint `json:"targets"`
	Gateways     []uint `json:"gateways"`
	Refuge       uint   `json:"refuge"`
	Delegate     bool   `json:"delegate"`
	AgentToken   uint   `json:"-"`
	Reason       string `json:"reason"`
	Revision     uint64 `json:"revision"`
	Digest       string `json:"digest"`
	Confirmation string `json:"confirmation"`
}

type opMember struct {
	ID                  uint
	Name, Binding, Role string
	NodeID              uint
	Port                int
	Endpoint            string
}
type scopePlan struct {
	Members []opMember
	Routes  map[uint]map[uint]string
}
type operationLog struct {
	GroupID uint          `json:"groupId,omitempty"`
	Final   []MemberView  `json:"final,omitempty"`
	Backups map[uint]uint `json:"backups"`

	StartRevision map[uint]uint64 `json:"startRevision,omitempty"`
	Verified      map[uint]string `json:"verified"`
}
type MemberView struct {
	ID         uint   `json:"id"`
	Name       string `json:"name"`
	Role       string `json:"role"`
	NodeID     uint   `json:"nodeId"`
	State      string `json:"state"`
	Online     *int   `json:"online"`
	Fresh      bool   `json:"fresh"`
	Held       bool   `json:"held"`
	Arrivals   int    `json:"arrivals"`
	SnapshotID uint   `json:"snapshotId,omitempty"`
}
type OperationView struct {
	model.OperationPlan
	Members      []MemberView `json:"members"`
	GroupID      uint         `json:"groupId,omitempty"`
	FromAgent    bool         `json:"fromAgent"`
	Blockers     []string     `json:"blockers"`
	Confirmation string       `json:"confirmation"`
}

var aliasPattern = regexp.MustCompile("^[a-z0-9_-]{1,64}$")

func opMarker(o *model.OperationPlan) string {
	return deskDigest([]any{"scope", o.ID, o.Digest, o.CreatedAt.UnixNano()})
}

func opHold(tx *gorm.DB, id uint) bool {
	if !tx.Migrator().HasTable(&model.OperationHold{}) {
		return false
	}
	var count int64
	return tx.Model(&model.OperationHold{}).Where("instance_id=?", id).Count(&count).Error != nil || count > 0
}
func (s *ReleaseDesk) opInstance(ctx context.Context, id uint) (*model.Instance, error) {
	var i model.Instance
	if e := s.db.WithContext(ctx).Preload("Node").First(&i, id).Error; e != nil {
		return nil, e
	}
	return &i, nil
}
func (s *ReleaseDesk) scope(ctx context.Context, actor uint, a OperationInput) (scopePlan, error) {
	p := scopePlan{Routes: map[uint]map[uint]string{}}
	if len(a.Targets) == 0 || len(a.Targets) > 12 || len(a.Gateways) > 8 || actor == 0 {
		return p, gitops.ErrInvalidRequest
	}
	types := map[uint]string{}
	if a.Kind == "retire" {
		if len(a.Targets) != 1 || len(a.Gateways) != 0 || a.Refuge != 0 {
			return p, gitops.ErrInvalidRequest
		}
	} else if a.Kind != "drain" || len(a.Gateways) == 0 || a.Refuge == 0 {
		return p, gitops.ErrInvalidRequest
	}
	for _, kind := range []string{"gateway", "target", "refuge"} {
		ids := a.Targets
		switch kind {
		case "gateway":
			ids = a.Gateways
		case "refuge":
			if a.Refuge == 0 {
				continue
			}
			ids = []uint{a.Refuge}
		}
		for _, id := range ids {
			if id == 0 || types[id] != "" {
				return p, gitops.ErrInvalidRequest
			}
			types[id] = kind
			i, env, e := s.target(actor, id, false)
			if e != nil || env != "test" || i.ProcessType != model.ProcessTypeDaemon {
				return p, ErrDeskBlocked
			}
			if a.Kind == "drain" {
				tags := model.ParseTags(i.Tags)
				if kind == "gateway" {
					if i.Role != model.InstanceRoleProxy || !slices.Contains(tags, "platform:velocity") {
						return p, ErrDeskBlocked
					}
				} else if i.Role != model.InstanceRoleBackend || !(slices.Contains(tags, "platform:paper") || slices.Contains(tags, "platform:folia")) {
					return p, ErrDeskBlocked
				}
			}
			var node model.Node
			if s.db.WithContext(ctx).First(&node, i.NodeID).Error != nil {
				return p, ErrDeskBlocked
			}
			p.Members = append(p.Members, opMember{id, i.Name, stableWindowBinding(i), kind, i.NodeID, i.ServerPort, deskDigest(node.Host)})
		}
	}
	if a.Kind == "drain" {
		if e := s.registered(ctx, &p); e != nil {
			return p, e
		}
	}
	return p, nil
}
func (s *ReleaseDesk) registered(ctx context.Context, scope *scopePlan) error {
	var gateways, targets []uint
	var refuge uint
	for _, m := range scope.Members {
		switch m.Role {
		case "gateway":
			gateways = append(gateways, m.ID)
		case "target":
			targets = append(targets, m.ID)
		case "refuge":
			refuge = m.ID
		}
	}
	var rows []model.ServerRegistration
	if s.db.WithContext(ctx).Where("enabled=? AND (proxy_id IN ? OR backend_id IN ?)", true, gateways, targets).Find(&rows).Error != nil {
		return ErrDeskBlocked
	}
	routes := map[uint]map[uint]string{}
	for _, r := range rows {
		if !slices.Contains(gateways, r.ProxyID) || !slices.Contains(targets, r.BackendID) && r.BackendID != refuge || !aliasPattern.MatchString(r.Alias) {
			return ErrDeskBlocked
		}
		if routes[r.ProxyID] == nil {
			routes[r.ProxyID] = map[uint]string{}
		}
		if routes[r.ProxyID][r.BackendID] != "" {
			return ErrDeskBlocked
		}
		routes[r.ProxyID][r.BackendID] = r.Alias
	}
	for _, id := range gateways {
		if len(routes[id]) != len(targets)+1 || routes[id][refuge] == "" {
			return ErrDeskBlocked
		}
	}
	if len(scope.Routes) > 0 && deskDigest(routes) != deskDigest(scope.Routes) {
		return gitops.ErrInputChanged
	}
	scope.Routes = routes
	return nil
}
func opDependencies(tx *gorm.DB, id uint, retire bool) ([]string, error) {
	checks := []struct {
		key    string
		m      any
		filter string
		args   []any
	}{
		{"schedule", &model.Schedule{}, "instance_id=? AND enabled=?", []any{id, true}},
		{"task", &model.Task{}, "instance_id=? AND state IN ?", []any{id, []string{"pending", "running"}}},
		{"release", &model.ReleaseOperation{}, "instance_id=? AND (state IN ? OR needs_sync=?)", []any{id, []string{"running", "ready", "review"}, true}},
		{"window", &model.ServiceWindow{}, "held_target=? OR held_gateway=?", []any{id, id}},
		{"delivery", &model.DeliveryTarget{}, "target_id=? AND batch_id IN (?)", []any{id, tx.Model(&model.DeliveryBatch{}).Select("id").Where("state IN ?", []string{"pending", "preparing", "applying", "approved", "paused", "awaiting_approval"})}},
	}
	var result []string
	for _, c := range checks {
		var n int64
		if e := tx.Model(c.m).Where(c.filter, c.args...).Count(&n).Error; e != nil {
			return nil, e
		}
		if n != 0 {
			result = append(result, c.key)
		}
	}
	if retire {
		var count int64
		if e := tx.Model(&model.ServerRegistration{}).Where("proxy_id=? OR backend_id=?", id, id).Count(&count).Error; e != nil {
			return nil, e
		}
		if count > 0 {
			result = append(result, "route")
		}
		if e := tx.Model(&model.NetworkMember{}).Where("instance_id=?", id).Count(&count).Error; e != nil {
			return nil, e
		}
		if count > 0 {
			result = append(result, "network")
		}
		if CheckManagedFileTreeWrite(tx, id) != nil {
			result = append(result, "managed")
		}
		if e := tx.Model(&model.ApprovalTicket{}).Where("target_type=? AND target_id=? AND status IN ?", "instance", fmt.Sprint(id), []string{"pending", "executing"}).Count(&count).Error; e != nil {
			return nil, e
		}
		if count > 0 {
			result = append(result, "approval")
		}
	}
	return result, nil
}

func decodeOperation(o *model.OperationPlan) (scopePlan, operationLog, error) {
	var p scopePlan
	var history operationLog
	if json.Unmarshal([]byte(o.Scope), &p) != nil || len(p.Members) == 0 || o.Digest != deskDigest([]any{o.OwnerID, o.AgentToken, o.Kind, o.Reason, p}) || json.Unmarshal([]byte(o.Receipts), &history) != nil {
		return p, history, ErrDeskBlocked
	}
	if history.Backups == nil {
		history.Backups = map[uint]uint{}
	}
	if history.StartRevision == nil {
		history.StartRevision = map[uint]uint64{}
	}
	if history.Verified == nil {
		history.Verified = map[uint]string{}
	}
	return p, history, nil
}
func (s *ReleaseDesk) PreviewOperation(ctx context.Context, actor uint, a OperationInput, save bool) (OperationView, error) {
	empty := OperationView{}
	reason := strings.TrimSpace(a.Reason)
	if len([]rune(reason)) < 4 || len(reason) > 160 || !deskNameReason(reason) || s.snapshots == nil {
		return empty, gitops.ErrInvalidRequest
	}
	p, e := s.scope(ctx, actor, a)
	if e != nil {
		return empty, e
	}
	raw, _ := json.Marshal(p)
	o := model.OperationPlan{AgentToken: a.AgentToken, OwnerID: actor, TargetID: a.Targets[0], Kind: a.Kind, State: "review", Revision: 1, Reason: reason, Scope: string(raw), Receipts: "{}"}
	o.Digest = deskDigest([]any{actor, a.AgentToken, a.Kind, reason, p})
	v, e := s.operationView(ctx, actor, &o)
	if e != nil || !save {
		return v, e
	}
	if len(v.Blockers) != 0 || a.Digest != o.Digest {
		return empty, gitops.ErrInputChanged
	}
	e = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		ids := make([]uint, 0, len(p.Members))
		for _, m := range p.Members {
			ids = append(ids, m.ID)
		}
		var all []model.Instance
		if tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id IN ?", ids).Order("id").Find(&all).Error != nil || len(ids) != len(all) {
			return ErrDeskBlocked
		}
		for _, m := range p.Members {
			deps, e := opDependencies(tx, m.ID, a.Kind == "retire")
			if e != nil || len(deps) > 0 || opHold(tx, m.ID) {
				return ErrDeskBlocked
			}
			if !slices.ContainsFunc(all, func(i model.Instance) bool { return i.ID == m.ID && stableWindowBinding(&i) == m.Binding }) {
				return gitops.ErrInputChanged
			}
		}
		if a.Kind == "retire" {
			var owner model.GroupInstance
			if e := tx.Where("instance_id=?", o.TargetID).Limit(1).Find(&owner).Error; e != nil || owner.GroupID == 0 || owner.GroupID != v.GroupID {
				return ErrDeskBlocked
			}
			data, _ := json.Marshal(operationLog{GroupID: owner.GroupID})
			o.Receipts = string(data)
		}
		if e := tx.Create(&o).Error; e != nil {
			return e
		}
		for _, id := range ids {
			if e := tx.Create(&model.OperationHold{InstanceID: id, OperationID: o.ID}).Error; e != nil {
				return gitops.ErrRevisionConflict
			}
		}
		return nil
	})
	if e != nil {
		return empty, e
	}
	v.OperationPlan = o
	return v, nil
}
func (s *ReleaseDesk) Operation(ctx context.Context, actor, id uint) (OperationView, error) {
	var o model.OperationPlan
	if actor == 0 || id == 0 || s.db.WithContext(ctx).First(&o, id).Error != nil {
		return OperationView{}, gitops.ErrNotFound
	}
	return s.operationView(ctx, actor, &o)
}

// OperationScope authorizes the persisted membership before starting any
// Worker queries. Live receipts are always checked by ActOperation.
func (s *ReleaseDesk) OperationScope(ctx context.Context, actor, id uint) (OperationView, error) {
	var o model.OperationPlan
	if actor == 0 || id == 0 || s.db.WithContext(ctx).First(&o, id).Error != nil || o.OwnerID != actor || o.State == "detached" {
		return OperationView{}, gitops.ErrForbidden
	}
	members, _, e := decodeOperation(&o)
	if e != nil {
		return OperationView{}, e
	}
	v := OperationView{OperationPlan: o}
	for _, m := range members.Members {
		if !s.allowed(actor, m.ID, false) {
			return OperationView{}, gitops.ErrForbidden
		}
		v.Members = append(v.Members, MemberView{ID: m.ID})
	}
	return v, nil
}
func (s *ReleaseDesk) Operations(ctx context.Context, actor, id uint) ([]OperationView, error) {
	if actor == 0 || id == 0 {
		return nil, gitops.ErrInvalidRequest
	}
	var rows []model.OperationPlan
	if e := s.db.WithContext(ctx).Where("target_id=? OR id IN (?)", id, s.db.Model(&model.OperationHold{}).Select("operation_id").Where("instance_id=?", id)).Order("id DESC").Limit(12).Find(&rows).Error; e != nil {
		return nil, e
	}
	out := []OperationView{}
	for j := range rows {
		v, e := s.operationView(ctx, actor, &rows[j])
		if e == nil {
			out = append(out, v)
		}
	}
	return out, nil
}

func (s *ReleaseDesk) operationView(ctx context.Context, actor uint, o *model.OperationPlan) (OperationView, error) {
	v := OperationView{OperationPlan: *o, FromAgent: o.AgentToken != 0, Blockers: []string{}}
	p, h, e := decodeOperation(o)
	if e != nil {
		return v, e
	}
	n, ok := s.node.(*deskWorker)
	if !ok {
		return v, ErrDeskBlocked
	}
	if o.Kind == "retire" {
		v.GroupID = h.GroupID
		if o.State != "detached" {
			var owner model.GroupInstance
			if e := s.db.WithContext(ctx).Where("instance_id=?", o.TargetID).Limit(1).Find(&owner).Error; e != nil {
				return v, e
			}
			v.GroupID = owner.GroupID
			if v.GroupID == 0 {
				v.Blockers = append(v.Blockers, "group")
			}
			if o.ID != 0 && h.GroupID != owner.GroupID {
				v.Blockers = append(v.Blockers, "identity")
			}
		}
	}
	var names []string
	for _, m := range p.Members {
		if !(o.State == "detached" && actor == o.OwnerID) && !s.allowed(actor, m.ID, actor != o.OwnerID) {
			return OperationView{}, gitops.ErrForbidden
		}
		names = append(names, m.Name)
		row := MemberView{ID: m.ID, Name: m.Name, NodeID: m.NodeID, Role: m.Role, SnapshotID: h.Backups[m.ID]}
		v.Members = append(v.Members, row)
	}
	v.Confirmation = strings.Join(names, ",")
	if o.State == "completed" && len(h.Final) == len(v.Members) {
		for i, m := range h.Final {
			if m.ID != v.Members[i].ID || m.Role != v.Members[i].Role {
				return OperationView{}, ErrDeskBlocked
			}
			v.Members[i].Arrivals = m.Arrivals
		}
	}
	if o.State == "completed" || o.State == "cancelled" || o.State == "detached" {
		return v, nil
	}
	if o.Kind == "drain" && s.registered(ctx, &p) != nil {
		v.Blockers = append(v.Blockers, "route")
	}
	for j, m := range p.Members {
		row := &v.Members[j]
		i, err := s.opInstance(ctx, m.ID)
		if err != nil || m.Endpoint != deskDigest(i.Node.Host) || m.Binding != stableWindowBinding(i) || s.nodeReady(ctx, i) != nil {
			v.Blockers = append(v.Blockers, "identity")
			continue
		}
		row.State = string(i.Status)
		deps, err := opDependencies(s.db.WithContext(ctx), m.ID, o.Kind == "retire")
		if err != nil {
			return v, err
		}
		v.Blockers = append(v.Blockers, deps...)
		if o.ID == 0 && opHold(s.db, m.ID) {
			v.Blockers = append(v.Blockers, "occupied")
		}
		if o.Kind == "retire" {
			if i.Status != model.InstanceStatusStopped || i.PID != 0 || i.RuntimeDriftPID != 0 || i.AutoStart {
				v.Blockers = append(v.Blockers, "stopFirst")
			} else {
				row.Fresh = true
			}
			continue
		}
		if i.Status == model.InstanceStatusStopped && i.PID == 0 && m.Role == "target" && o.ID != 0 && o.State != "review" && o.State != "approved" {
			row.Fresh = true
			continue
		}
		pulse, e := n.pulse(ctx, i)
		if e != nil {
			v.Blockers = append(v.Blockers, "stale")
			continue
		}
		row.Online = pulse.Online
		row.Fresh = true
		if m.Role != "gateway" {
			continue
		}
		row.Held = pulse.Owner == opMarker(o)
		if !row.Held && pulse.Owner != "open" {
			v.Blockers = append(v.Blockers, "foreign")
		}
		if !matchingRoutes(p, m, pulse) {
			v.Blockers = append(v.Blockers, "route")
			continue
		}
		for _, target := range p.Members {
			if target.Role == "target" {
				row.Arrivals += pulse.Routes[p.Routes[m.ID][target.ID]].Joined
			}
		}
	}
	return v, nil
}

func matchingRoutes(p scopePlan, gate opMember, pulse windowPulse) bool {
	routes := p.Routes[gate.ID]
	if len(routes) == 0 || len(routes) != len(pulse.Routes) {
		return false
	}
	total := 0
	for _, m := range p.Members {
		if m.Role == "gateway" {
			continue
		}
		alias := routes[m.ID]
		r, ok := pulse.Routes[alias]
		if !ok || r.Joined < 0 || r.Port != m.Port || r.Online == nil || *r.Online < 0 {
			return false
		}
		if m.Role == "refuge" && pulse.Owner != "open" && pulse.Refuge != alias {
			return false
		}
		// The same-node mode requires an explicit loopback backend. For a remote
		// route the endpoint must match the Worker address checked separately.
		if gate.NodeID == m.NodeID {
			if ip := net.ParseIP(r.Host); ip == nil || !ip.IsLoopback() {
				return false
			}
		} else if deskDigest(r.Host) != m.Endpoint || r.Host == "" || net.ParseIP(r.Host) == nil || net.ParseIP(r.Host).IsLoopback() {
			return false
		}
		total += *r.Online
	}
	return pulse.Online != nil && *pulse.Online == total
}

type ScheduledAction struct {
	ID       uint   `json:"id"`
	Action   string `json:"action"`
	Enabled  bool   `json:"enabled"`
	CronExpr string `json:"cron"`
}

func (s *ReleaseDesk) ScheduleSummary(ctx context.Context, actor, id uint) ([]ScheduledAction, error) {
	if _, _, e := s.target(actor, id, false); e != nil {
		return nil, e
	}
	rows := []ScheduledAction{}
	e := s.db.WithContext(ctx).Model(&model.Schedule{}).Select("id,action,enabled,cron_expr").Where("instance_id=?", id).Order("id").Find(&rows).Error
	return rows, e
}
