package service

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/gitops"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/topology"
)

var (
	ErrTopologyForbidden = errors.New("当前身份或命名空间未获准发布拓扑")
	ErrTopologyHistory   = errors.New("该清单没有可回滚的已核对发布记录")
	ErrTopologyRecord    = errors.New("Beacon 已生效但本地发布记录未确认，请重新预览并对账")
)

type topologySource interface {
	GetVisible(context.Context, uint, uint) (*model.ReleaseManifest, error)
	LoadTopology(context.Context, uint, uint) (topology.Manifest, error)
}

type TopologyReleaseService struct {
	testLeases   *TestLeaseService
	db           *gorm.DB
	manifests    topologySource
	approvals    *ApprovalService
	authz        *AuthzService
	client       *topology.Client
	namespaces   []string
	adminReviews map[uint]adminReview
}

func NewTopologyReleaseService(db *gorm.DB, manifests topologySource, approvals *ApprovalService, authz *AuthzService, client *topology.Client, namespaces []string) *TopologyReleaseService {
	return &TopologyReleaseService{db: db, manifests: manifests, approvals: approvals, authz: authz, client: client, namespaces: slices.Clone(namespaces)}
}

func (s *TopologyReleaseService) Register(exec *ApprovalExecutor) {
	exec.RegisterAdapterWithResult(model.TopologyApplyAction, s.execute)
	exec.RegisterAdapterWithResult(model.TopologyRollbackAction, s.execute)
}

type TopologyPlan struct {
	Actor            uint   `json:"actor"`
	Operation        string `json:"operation"`
	ManifestID       uint   `json:"manifestId"`
	ReleaseDigest    string `json:"releaseDigest"`
	EndpointDigest   string `json:"endpointDigest"`
	Namespace        string `json:"namespace"`
	NamespaceID      uint   `json:"namespaceId"`
	ExpectedRevision uint64 `json:"expectedRevision"`
	ExpectedDigest   string `json:"expectedDigest"`
	Revision         uint64 `json:"revision"`
	SourceCommit     string `json:"sourceCommit"`
	ManifestDigest   string `json:"manifestDigest"`
	SourcePath       string `json:"sourcePath"`
}

type TopologyPreview struct {
	Plan           TopologyPlan                `json:"plan"`
	PlanDigest     string                      `json:"planDigest"`
	Changes        []topology.RouteGroupChange `json:"changes"`
	AlreadyApplied bool                        `json:"alreadyApplied"`
}

// AllowsNamespace 与预览和执行共用同一份发布白名单。
func (s *TopologyReleaseService) AllowsNamespace(ns string) bool {
	return s != nil && ns != "" && slices.Contains(s.namespaces, ns)
}

func planDigest(plan TopologyPlan) string {
	raw, _ := json.Marshal(plan)
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

// 每次都从已验证清单重建目标。审批执行时也检查用户、实例和 Git 仓库绑定。
func (s *TopologyReleaseService) load(ctx context.Context, actor, id uint, op string) (TopologyPlan, topology.Manifest, error) {
	var empty TopologyPlan
	var zero topology.Manifest
	if actor == 0 || id == 0 || (op != "apply" && op != "rollback") {
		return empty, zero, gitops.ErrInvalidRequest
	}
	user, err := s.authz.LoadUserAccess(actor)
	if err != nil || !user.IsPlatformAdmin {
		return empty, zero, ErrTopologyForbidden
	}
	ctx = gitops.WithManifestTargetAccess(ctx, func(target uint) bool { return target != 0 && user.IsPlatformAdmin })
	release, err := s.manifests.GetVisible(ctx, actor, id)
	if err != nil {
		return empty, zero, err
	}
	if !s.AllowsNamespace(release.Environment) {
		return empty, zero, ErrTopologyForbidden
	}
	m, err := s.manifests.LoadTopology(ctx, actor, id)
	if err != nil {
		return empty, zero, err
	}
	raw, err := m.CanonicalBytes()
	if err != nil || len(raw) > 65535 || release.State != gitops.ManifestStateVerified || release.CreatedBy != actor || release.ID != id || m.Metadata.Namespace != release.Environment {
		return empty, zero, gitops.ErrTopologyInvalid
	}
	var snaps []model.ReleaseManifestTargetSnapshot
	db := s.db.WithContext(ctx)
	if err = db.Where("manifest_id = ?", id).Find(&snaps).Error; err != nil {
		return empty, zero, err
	}
	if len(snaps) == 0 {
		return empty, zero, gitops.ErrInputChanged
	}
	targets := map[string]model.InstanceRole{}
	for _, snap := range snaps {
		var inst model.Instance
		if !snap.Authorized || snap.TargetID == 0 || db.First(&inst, snap.TargetID).Error != nil || !gitops.TargetMatches(release.ArtifactLockID, inst, snap) {
			return empty, zero, gitops.ErrInputChanged
		}
		if _, dup := targets[inst.Name]; dup {
			return empty, zero, gitops.ErrInputChanged
		}
		targets[inst.Name] = inst.Role
	}
	for _, server := range m.Spec.Servers {
		if string(targets[server.InstanceRef]) != server.Kind {
			return empty, zero, gitops.ErrInputChanged
		}
	}
	return TopologyPlan{Actor: actor, Operation: op, ManifestID: id, ReleaseDigest: release.Digest, EndpointDigest: s.client.EndpointDigest(), Namespace: release.Environment, SourcePath: "environments/" + release.Environment + "/topology.yaml", SourceCommit: release.SourceCommit, ManifestDigest: fmt.Sprintf("%x", sha256.Sum256(raw))}, m, nil
}

func (s *TopologyReleaseService) checkRollback(ctx context.Context, p TopologyPlan) error {
	if p.Operation != "rollback" {
		return nil
	}
	var n int64
	err := s.db.WithContext(ctx).Model(&model.TopologyPublication{}).Where("endpoint_digest = ? AND namespace_id = ? AND namespace = ? AND manifest_id = ? AND manifest_digest = ? AND source_commit = ? AND revision < ?", p.EndpointDigest, p.NamespaceID, p.Namespace, p.ManifestID, p.ManifestDigest, p.SourceCommit, p.ExpectedRevision).Count(&n).Error
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrTopologyHistory
	}
	return nil
}

func (s *TopologyReleaseService) Preview(ctx context.Context, actor, id uint, op string) (TopologyPreview, error) {
	var out TopologyPreview
	p, m, err := s.load(ctx, actor, id, op)
	if err != nil {
		return out, err
	}
	state, err := s.client.Current(ctx, p.Namespace)
	if err != nil {
		return out, err
	}
	p.NamespaceID = state.NamespaceID
	p.ExpectedRevision = state.Revision
	p.ExpectedDigest = state.ManifestDigest
	p.Revision = state.Revision + 1
	if p.Revision == 0 {
		return out, topology.ErrDrift
	}
	if err = s.checkRollback(ctx, p); err != nil {
		return out, err
	}
	if state.ManifestDigest == p.ManifestDigest && state.SourceCommit == p.SourceCommit {
		p.Revision = state.Revision
		out.AlreadyApplied = true
	}
	before := state.Manifest
	if before == nil {
		first := m
		first.Spec.Virtual.RouteGroups = nil
		first.Spec.Servers = nil
		first.Spec.Pools = nil
		first.Spec.Routes = nil
		first.Spec.Physical.Clusters = slices.Clone(m.Spec.Physical.Clusters)
		for i := range first.Spec.Physical.Clusters {
			first.Spec.Physical.Clusters[i].Proxies = nil
		}
		before = &first
	}
	out.Changes, err = topology.DiffRouteGroups(*before, m)
	out.Plan = p
	out.PlanDigest = planDigest(p)
	return out, err
}

func (s *TopologyReleaseService) Submit(ctx context.Context, actor, id uint, op, digest, reason string) (*model.ApprovalTicket, bool, error) {
	if strings.TrimSpace(reason) == "" || len([]rune(reason)) > 512 || digest == "" {
		return nil, false, gitops.ErrInvalidRequest
	}
	out, err := s.Preview(ctx, actor, id, op)
	if err != nil {
		return nil, false, err
	}
	if digest != out.PlanDigest {
		return nil, false, topology.ErrDrift
	}
	raw, _ := json.Marshal(out.Plan)
	return s.approvals.SubmitApproval(SubmitApprovalParams{
		ApplicantUserID: actor, ApplicantKind: model.ApprovalApplicantHuman, RequireApplicant: true,
		Action: "gitops.topology." + op, TargetType: "release_manifest", TargetID: strconv.FormatUint(uint64(id), 10),
		Payload:  map[string]any{"plan": string(raw), "planDigest": digest},
		Evidence: map[string]any{"namespace": out.Plan.Namespace, "changes": out.Changes, "alreadyApplied": out.AlreadyApplied},
		Reason:   fmt.Sprintf("[%s r%d → r%d, Git %.12s] %s", out.Plan.Namespace, out.Plan.ExpectedRevision, out.Plan.Revision, out.Plan.SourceCommit, reason),
	})
}

// Review 允许复核人查看根据冻结来源重新计算的差异。通用审批接口不公开正文或凭据。
func (s *TopologyReleaseService) Review(ctx context.Context, reviewer, ticketID uint) (TopologyPreview, error) {
	var empty TopologyPreview
	access, err := s.authz.LoadUserAccess(reviewer)
	if err != nil || !access.Can("approval.decide") {
		return empty, ErrTopologyForbidden
	}
	t, err := s.approvals.GetApproval(ticketID, nil)
	if err != nil || (t.Action != model.TopologyApplyAction && t.Action != model.TopologyRollbackAction) || t.TargetType != "release_manifest" {
		return empty, gitops.ErrNotFound
	}
	if t.Status != model.ApprovalStatusPending || s.approvals.isExpired(t) {
		return empty, gitops.ErrInputChanged
	}
	id, err := strconv.ParseUint(t.TargetID, 10, 32)
	if err != nil {
		return empty, gitops.ErrInputChanged
	}
	preview, err := s.Preview(ctx, t.ApplicantUserID, uint(id), strings.TrimPrefix(t.Action, "gitops.topology."))
	if err != nil {
		return empty, err
	}
	raw, _ := json.Marshal(preview.Plan)
	hash, err := hashApprovalPayload(map[string]any{"plan": string(raw), "planDigest": preview.PlanDigest})
	if err != nil || hash != t.PayloadHash {
		return empty, topology.ErrDrift
	}
	return preview, nil
}

func (s *TopologyReleaseService) execute(ctx context.Context, t *model.ApprovalTicket, payload map[string]any) (any, error) {
	var approved TopologyPlan
	raw, _ := payload["plan"].(string)
	if json.Unmarshal([]byte(raw), &approved) != nil || planDigest(approved) != payload["planDigest"] ||
		t.ApplicantKind != model.ApprovalApplicantHuman || t.Status != model.ApprovalStatusExecuting || t.DecidedByUserID == nil || t.ApplicantUserID != approved.Actor ||
		t.Action != "gitops.topology."+approved.Operation || t.TargetType != "release_manifest" || t.TargetID != fmt.Sprint(approved.ManifestID) {
		return nil, ErrApprovalPayloadTampered
	}
	decider, err := s.authz.LoadUserAccess(*t.DecidedByUserID)
	if err != nil || !decider.Can("approval.decide") || (*t.DecidedByUserID == t.ApplicantUserID && !s.canReviewOwn(t)) {
		return nil, ErrTopologyForbidden
	}
	return s.publish(ctx, approved, &t.ID, nil)
}

// publish 共用冻结输入、版本前置条件、Beacon 回读和本地回执，来源必须唯一。
func (s *TopologyReleaseService) publish(ctx context.Context, approved TopologyPlan, approvalID *uint, agent *AgentPrincipal) (*model.TopologyPublication, error) {
	if (agent == nil) == (approvalID == nil) {
		return nil, ErrTopologyForbidden
	}
	p, m, err := s.load(ctx, approved.Actor, approved.ManifestID, approved.Operation)
	if err != nil {
		return nil, err
	}
	p.NamespaceID, p.ExpectedRevision, p.ExpectedDigest, p.Revision = approved.NamespaceID, approved.ExpectedRevision, approved.ExpectedDigest, approved.Revision
	if p != approved {
		return nil, topology.ErrDrift
	}
	if err = s.checkRollback(ctx, p); err != nil {
		return nil, err
	}
	if _, err = topology.PlanRevision(p.ExpectedRevision, p.ExpectedDigest, p.Revision, p.ManifestDigest); err != nil {
		return nil, err
	}
	var agentID *uint
	if agent != nil {
		// Git 和 Beacon 远程读取耗时较长，写入前再确认调用主体与绑定。
		if p.Operation != "apply" || s.checkAgentScope(ctx, agent, p.ManifestID, p.Namespace, true) != nil {
			return nil, ErrTopologyForbidden
		}
		agentID = &agent.TokenID
	}
	routing, err := s.testLeases.prepareRouting(ctx, p, m, agent)
	if err != nil {
		return nil, err
	}
	defer routing.allowRetry()
	if p.Revision == p.ExpectedRevision {
		// 仅用于丢失本地回执后的对账，不发送 apply。
		state, err := s.client.Current(ctx, p.Namespace)
		if err != nil {
			return nil, err
		}
		if state.NamespaceID != p.NamespaceID || state.Revision != p.Revision || state.ManifestDigest != p.ManifestDigest || state.SourceCommit != p.SourceCommit {
			return nil, topology.ErrDrift
		}
	} else {
		_, err = s.client.Publish(ctx, topology.ApplyRequest{NamespaceID: p.NamespaceID, ExpectedRevision: p.ExpectedRevision, ExpectedDigest: p.ExpectedDigest, Revision: p.Revision, SourcePath: p.SourcePath, SourceCommit: p.SourceCommit, ManifestDigest: p.ManifestDigest, Manifest: m})
		if err != nil {
			return nil, err
		}
	}
	pub := model.TopologyPublication{ApprovalID: approvalID, AgentTokenID: agentID, EndpointDigest: p.EndpointDigest, NamespaceID: p.NamespaceID, Namespace: p.Namespace, Revision: p.Revision, ManifestID: p.ManifestID, Operation: p.Operation, SourcePath: p.SourcePath, SourceCommit: p.SourceCommit, ManifestDigest: p.ManifestDigest}
	db := s.db.WithContext(ctx)
	var existing model.TopologyPublication
	save := func(tx *gorm.DB) error {
		if err := tx.Where("endpoint_digest = ? AND namespace_id = ? AND revision = ?", p.EndpointDigest, p.NamespaceID, p.Revision).Attrs(pub).FirstOrCreate(&existing).Error; err != nil {
			return err
		}
		if existing.Namespace != p.Namespace || existing.SourcePath != p.SourcePath || existing.ManifestDigest != p.ManifestDigest || existing.SourceCommit != p.SourceCommit {
			return ErrTopologyRecord
		}
		return routing.finish(tx)
	}
	// 未参与测试区互斥的发布保留原来的回执写入路径。
	if routing != nil {
		err = db.Transaction(save)
	} else {
		err = save(db)
	}
	if err != nil {
		return nil, ErrTopologyRecord
	}
	return &existing, nil
}
