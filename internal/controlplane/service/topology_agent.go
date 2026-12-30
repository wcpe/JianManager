package service

import (
	"context"

	"github.com/wcpe/JianManager/internal/controlplane/gitops"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/topology"
)

// DevTopologyPublisher 仅在开启开发模式、装配了 Beacon 发布客户端时提供。
type DevTopologyPublisher struct{ release *TopologyReleaseService }

func NewDevTopologyPublisher(s *TopologyReleaseService, devMode bool) *DevTopologyPublisher {
	if !devMode || s == nil || s.client == nil {
		return nil
	}
	return &DevTopologyPublisher{release: s}
}

// checkAgentScope 从验证通过的清单取全部目标，不接受客户端传入的目标子集。
// 独立核对 MCP 令牌的实时权限与快照范围。后续 load 仍会核对管理员身份和冻结内容。
func (s *TopologyReleaseService) checkAgentScope(ctx context.Context, p *AgentPrincipal, id uint, ns string, write bool) error {
	if p == nil || p.PolicyVersion != AgentPolicyVersionV2 || p.TokenID == 0 || p.ActAsUserID == 0 || id == 0 ||
		(ns != "test" && ns != "dev") || !s.AllowsNamespace(ns) {
		return ErrTopologyForbidden
	}
	db := s.db.WithContext(ctx)
	live, err := NewAgentTokenService(db).PrincipalByID(p.TokenID)
	if err != nil || live.PolicyVersion != AgentPolicyVersionV2 || live.ActAsUserID != p.ActAsUserID {
		return ErrTopologyForbidden
	}
	var manifest model.ReleaseManifest
	if err = db.Where("id = ? AND created_by = ? AND environment = ? AND state = ?", id, p.ActAsUserID, ns, gitops.ManifestStateVerified).First(&manifest).Error; err != nil ||
		!gitops.IsTopologyLock(manifest.ArtifactLockID) {
		return ErrTopologyForbidden
	}
	var src model.GitOpsSource
	if db.First(&src, 1).Error != nil || !src.Enabled || src.Revision != manifest.Revision || src.Commit != manifest.SourceCommit || src.Tree != manifest.SourceTree {
		return topology.ErrDrift
	}
	var snaps []model.ReleaseManifestTargetSnapshot
	if db.Where("manifest_id = ?", id).Find(&snaps).Error != nil || len(snaps) == 0 {
		return ErrTopologyForbidden
	}
	var instances []model.Instance
	targets := make([]uint, 0, len(snaps))
	for _, snap := range snaps {
		targets = append(targets, snap.TargetID)
	}
	if db.Where("id IN ?", targets).Find(&instances).Error != nil || len(instances) != len(snaps) {
		return ErrTopologyForbidden
	}
	for _, inst := range instances {
		target := AgentTrustedTarget{ResourceType: AgentResourceInstance, InstanceID: inst.ID, NodeID: inst.NodeID}
		if !gitops.MatchesInstanceEnvironment(inst, ns) {
			return ErrTopologyForbidden
		}
		for _, principal := range []*AgentPrincipal{p, live} {
			if _, err := Authorize(principal, AgentActionGitOpsTopologyPreview, target); err != nil {
				return ErrTopologyForbidden
			}
			if write {
				if _, err := Authorize(principal, AgentActionGitOpsTopologyApply, target); err != nil {
					return ErrTopologyForbidden
				}
			}
		}
	}
	return nil
}

func (d *DevTopologyPublisher) Preview(ctx context.Context, p *AgentPrincipal, id uint, ns string) (TopologyPreview, error) {
	if d == nil || d.release == nil {
		return TopologyPreview{}, ErrTopologyForbidden
	}
	if err := d.release.checkAgentScope(ctx, p, id, ns, false); err != nil {
		return TopologyPreview{}, err
	}
	preview, err := d.release.Preview(ctx, p.ActAsUserID, id, "apply")
	if err != nil {
		return TopologyPreview{}, err
	}
	if preview.Plan.Namespace != ns || preview.Plan.ManifestID != id {
		return TopologyPreview{}, topology.ErrDrift
	}
	return preview, nil
}

// Apply 只发布已预览的版本。重试先重新预览，回读一致时只核对回执。
func (d *DevTopologyPublisher) Apply(ctx context.Context, p *AgentPrincipal, id uint, ns, digest string) (*model.TopologyPublication, error) {
	if d == nil || d.release == nil || len(digest) != 64 {
		return nil, ErrTopologyForbidden
	}
	if err := d.release.checkAgentScope(ctx, p, id, ns, true); err != nil {
		return nil, err
	}
	preview, err := d.Preview(ctx, p, id, ns)
	if err != nil {
		return nil, err
	}
	if preview.PlanDigest != digest {
		return nil, topology.ErrDrift
	}
	return d.release.publish(ctx, preview.Plan, nil, p)
}
