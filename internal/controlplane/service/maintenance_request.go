package service

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"time"

	"github.com/wcpe/JianManager/internal/controlplane/gitops"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var requestReference = regexp.MustCompile("^[a-zA-Z0-9_-]{8,64}$")

type MaintenanceView struct {
	model.MaintenanceRequest
	Failure       string `json:"failure,omitempty"`
	OrderState    string `json:"orderState,omitempty"`
	HasRunReceipt bool   `json:"hasRunReceipt"`
}

func (s *ReleaseDesk) ProposeMaintenance(ctx context.Context, p *AgentPrincipal, i *model.Instance, kind, key string) (MaintenanceView, error) {
	empty := MaintenanceView{}
	if s == nil || p == nil || p.ActAsUserID == 0 || i == nil || !requestReference.MatchString(key) || !slices.Contains([]string{"stop", "start", "restart"}, kind) {
		return empty, gitops.ErrInvalidRequest
	}
	env := deskEnvironment(i)
	if !s.plane.permits(env) || env == "" || i.ImportState != "" || i.RuntimeDriftPID != 0 || i.ProcessType != model.ProcessTypeDaemon || i.Type != model.InstanceTypeMinecraftJava && !(env == "test" && isBedrock(i)) {
		return empty, ErrDeskBlocked
	}
	return s.insertProposal(ctx, p, i, key, DeskRequest{Kind: kind}, "")
}

// Both proposals and takeover are bound to a personal snapshot. An agent
// cannot supply file bodies, an emergency change, or the execution decision.
func (s *ReleaseDesk) ProposeRelease(ctx context.Context, p *AgentPrincipal, i *model.Instance, key string, in DeskRequest) (MaintenanceView, error) {
	empty := MaintenanceView{}
	if s == nil || p == nil || p.ActAsUserID == 0 || i == nil || in.Target != i.ID || !requestReference.MatchString(key) || in.Live || in.Proof != nil || in.Content != "" || in.Path != "" || in.Before != "" {
		return empty, gitops.ErrInvalidRequest
	}
	bound, env, err := s.target(p.ActAsUserID, i.ID, false)
	if err != nil || deskBinding(bound) != deskBinding(i) || i.ProcessType != model.ProcessTypeDaemon {
		return empty, gitops.ErrForbidden
	}
	if env != "test" && env != "staging" && env != "prod" {
		return empty, ErrDeskBlocked
	}
	switch in.Kind {
	case "test":
		if env != "test" || in.ParentID != 0 || in.WorkspaceID == 0 || len(in.Commit) != 40 {
			return empty, gitops.ErrInvalidRequest
		}
	case "rollback":
		if in.ParentID == 0 || in.WorkspaceID != 0 || in.Commit != "" {
			return empty, gitops.ErrInvalidRequest
		}
	default:
		return empty, gitops.ErrInvalidRequest
	}
	digest, err := s.proposalInput(ctx, p.ActAsUserID, bound, in)
	if err != nil {
		return empty, err
	}
	return s.insertProposal(ctx, p, bound, key, in, digest)
}

func (s *ReleaseDesk) proposalInput(ctx context.Context, owner uint, i *model.Instance, in DeskRequest) (string, error) {
	switch in.Kind {
	case "test":
		if deskEnvironment(i) != "test" {
			return "", ErrDeskBlocked
		}
		files, e := s.committed(ctx, owner, i, in)
		if e != nil {
			return "", e
		}
		return deskDigest(files), nil
	case "rollback":
		old, e := s.Detail(ctx, owner, in.ParentID)
		if e != nil || old.OwnerID != owner || old.InstanceID != i.ID || old.Environment != deskEnvironment(i) || old.WaveID != 0 || len(old.Files) == 0 || !slices.Contains([]string{"verified", "pending_restart", "failed"}, old.State) {
			return "", ErrDeskBlocked
		}
		return old.Digest, nil
	}
	return "", ErrDeskBlocked
}

func (s *ReleaseDesk) insertProposal(ctx context.Context, p *AgentPrincipal, i *model.Instance, key string, in DeskRequest, input string) (MaintenanceView, error) {
	empty := MaintenanceView{}
	kind := in.Kind
	identity := deskDigest([]any{p.ActAsUserID, p.TokenID, p.CredentialID})
	dedup := deskDigest([]any{identity, key})
	row := model.MaintenanceRequest{WorkspaceID: in.WorkspaceID, Commit: in.Commit, ParentID: in.ParentID, InputDigest: input, InstanceID: i.ID, OwnerID: p.ActAsUserID, AgentID: p.TokenID, Identity: identity, Dedup: dedup, Binding: deskBinding(i), Kind: kind, State: "proposed", ExpiresAt: time.Now().UTC().Add(15 * time.Minute)}
	db := s.db.WithContext(ctx)
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error; err != nil {
		return empty, err
	}
	var found model.MaintenanceRequest
	if err := db.Where("dedup=? AND identity=? AND instance_id=? AND kind=?", dedup, identity, i.ID, kind).Take(&found).Error; err != nil || found.InputDigest != input || found.WorkspaceID != in.WorkspaceID || found.Commit != in.Commit || found.ParentID != in.ParentID {
		return empty, gitops.ErrInputChanged
	}
	return s.maintenanceView(ctx, found)
}
func (s *ReleaseDesk) maintenanceView(ctx context.Context, row model.MaintenanceRequest) (MaintenanceView, error) {
	out := MaintenanceView{MaintenanceRequest: row}
	if row.State == "proposed" && !time.Now().Before(row.ExpiresAt) {
		out.State = "expired"
	}
	if row.OrderID != 0 {
		var order model.ReleaseOperation
		if err := s.db.WithContext(ctx).Select("state,receipt,failure").Where("id=? AND instance_id=?", row.OrderID, row.InstanceID).Take(&order).Error; err != nil {
			return MaintenanceView{}, err
		}
		out.OrderState = order.State
		if order.State == "failed" {
			switch order.Failure {
			case "PLAYERS_ONLINE", "PLAYER_COUNT_UNAVAILABLE":
				out.Failure = order.Failure
			default:
				out.Failure = "RECHECK_FILES_AND_PROCESS"
			}
		}
		out.HasRunReceipt = order.State == "verified" && validSum(order.Receipt)
	}
	return out, nil
}
func (s *ReleaseDesk) Maintenance(ctx context.Context, id uint, p *AgentPrincipal) ([]MaintenanceView, error) {
	var rows []model.MaintenanceRequest
	db := s.db.WithContext(ctx).Where("instance_id=?", id)
	if p != nil {
		db = db.Where("identity=?", deskDigest([]any{p.ActAsUserID, p.TokenID, p.CredentialID}))
	}
	if e := db.Order("id DESC").Limit(50).Find(&rows).Error; e != nil {
		return nil, e
	}
	out := make([]MaintenanceView, 0, len(rows))
	for _, row := range rows {
		v, e := s.maintenanceView(ctx, row)
		if e != nil {
			return nil, e
		}
		out = append(out, v)
	}
	return out, nil
}
func (s *ReleaseDesk) PendingMaintenance(ctx context.Context, actor, id uint) ([]MaintenanceView, error) {
	if _, _, err := s.target(actor, id, false); err != nil {
		return nil, err
	}
	return s.Maintenance(ctx, id, nil)
}

type Takeover struct {
	RequestID uint   `json:"requestId"`
	Action    string `json:"action"`
	Kind      string `json:"kind"`
	Reason    string `json:"reason"`
}

func (s *ReleaseDesk) TakeMaintenance(ctx context.Context, actor, id uint, in Takeover) (MaintenanceView, error) {
	var row model.MaintenanceRequest
	empty := MaintenanceView{}
	i, _, e := s.target(actor, id, false)
	if e != nil {
		return empty, e
	}
	if in.RequestID == 0 || s.db.WithContext(ctx).Where("id=? AND instance_id=? AND kind=?", in.RequestID, id, in.Kind).Take(&row).Error != nil {
		return empty, gitops.ErrNotFound
	}
	if row.State != "proposed" || !time.Now().Before(row.ExpiresAt) {
		return empty, gitops.ErrInputChanged
	}
	var order DeskDetail
	switch in.Action {
	case "reject":
		row.State = "rejected"
	case "accept":
		if deskBinding(i) != row.Binding {
			return empty, gitops.ErrInputChanged
		}
		request := DeskRequest{Target: id, Reason: in.Reason, Kind: row.Kind, WorkspaceID: row.WorkspaceID, Commit: row.Commit, ParentID: row.ParentID}
		if row.Kind == "test" || row.Kind == "rollback" {
			if row.OwnerID != actor {
				return empty, gitops.ErrForbidden
			}
			current, err := s.proposalInput(ctx, actor, i, request)
			if err != nil || !validSum(row.InputDigest) || current != row.InputDigest {
				return empty, gitops.ErrInputChanged
			}
		}
		order, e = s.prepareRequest(ctx, actor, request, false)
		if e != nil {
			return empty, e
		}
		row.State = "accepted"
	default:
		return empty, gitops.ErrInvalidRequest
	}
	e = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if row.State == "accepted" {
			var current model.Instance
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&current, id).Error; err != nil || deskBinding(&current) != row.Binding {
				return gitops.ErrInputChanged
			}
			tool := "maintenance_propose"
			if row.Kind == "test" || row.Kind == "rollback" {
				tool = "gitops_release_propose"
			}
			if s.AgentWriteAllowed != nil && !s.AgentWriteAllowed(row.OwnerID, row.AgentID, order.Environment, tool) {
				return gitops.ErrForbidden
			}
			if row.AgentID != 0 {
				var a model.AgentToken
				if e := tx.First(&a, row.AgentID).Error; e != nil || a.Revoked || !time.Now().Before(a.ExpiresAt) {
					return gitops.ErrForbidden
				}
			}
			if e := tx.Create(&order.ReleaseOperation).Error; e != nil {
				return e
			}
			row.OrderID = order.ID
		}
		r := tx.Model(&model.MaintenanceRequest{}).Where("id=? AND state=? AND expires_at>?", row.ID, "proposed", time.Now().UTC()).Updates(map[string]any{"state": row.State, "order_id": row.OrderID})
		if r.Error != nil || r.RowsAffected != 1 {
			return gitops.ErrRevisionConflict
		}
		return nil
	})
	if e != nil {
		return empty, e
	}
	return s.maintenanceView(ctx, row)
}

// ReleaseSummary deliberately omits the workspace, reasons, names, files and
// audit identities. It is scoped to the authorized instance and user.
type ReleaseSummary struct {
	ID         uint       `json:"id"`
	WaveID     uint       `json:"waveId,omitempty"`
	Kind       string     `json:"kind"`
	State      string     `json:"state"`
	VerifiedAt *time.Time `json:"verifiedAt,omitempty"`
	NeedsSync  bool       `json:"needsSync"`
}

func (s *ReleaseDesk) ReleaseSummaries(ctx context.Context, actor, id uint) ([]ReleaseSummary, error) {
	if _, _, e := s.target(actor, id, false); e != nil {
		return nil, e
	}
	var rows []ReleaseSummary
	err := s.db.WithContext(ctx).Model(&model.ReleaseOperation{}).Select("id,wave_id,kind,state,verified_at,needs_sync").Where("instance_id=? AND owner_id=?", id, actor).Order("id DESC").Limit(40).Scan(&rows).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	return rows, nil
}
