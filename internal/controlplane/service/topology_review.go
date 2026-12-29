package service

import (
	"encoding/json"
	"strconv"

	"github.com/wcpe/JianManager/internal/controlplane/config"
	"github.com/wcpe/JianManager/internal/controlplane/model"
)

type adminReview struct{ namespace, digest string }

// ConfigureAdminReviews 仅在控制面启动时从本机运维配置装配。HTTP 申请、审批参数均不能改变授权范围。
func (s *TopologyReleaseService) ConfigureAdminReviews(reviews []config.TopologyAdminReview) {
	s.adminReviews = make(map[uint]adminReview, len(reviews))
	for _, r := range reviews {
		s.adminReviews[r.TicketID] = adminReview{r.Namespace, r.PlanDigest}
	}
	s.approvals.topologyReview = s
}

// 仅允许平台管理员批准自己提交的初始发布。批准与执行两处均核验冻结计划和实时身份。
func (s *TopologyReleaseService) canReviewOwn(t *model.ApprovalTicket) bool {
	if s == nil || t == nil || t.ID == 0 || t.Action != model.TopologyApplyAction || t.TargetType != "release_manifest" ||
		t.ApplicantUserID == 0 || t.ApplicantKind != model.ApprovalApplicantHuman || t.TokenID != "" {
		return false
	}
	grant, ok := s.adminReviews[t.ID]
	if !ok || (grant.namespace != "test" && grant.namespace != "dev") || !s.AllowsNamespace(grant.namespace) {
		return false
	}
	var frozen map[string]any
	if json.Unmarshal([]byte(t.PayloadFrozen), &frozen) != nil {
		return false
	}
	h, err := hashApprovalPayload(frozen)
	if err != nil || h != t.PayloadHash || frozen["planDigest"] != grant.digest {
		return false
	}
	raw, _ := frozen["plan"].(string)
	var plan TopologyPlan
	if json.Unmarshal([]byte(raw), &plan) != nil || planDigest(plan) != grant.digest || plan.Namespace != grant.namespace ||
		plan.Actor != t.ApplicantUserID || plan.Operation != "apply" || plan.ManifestID == 0 || plan.NamespaceID == 0 ||
		strconv.FormatUint(uint64(plan.ManifestID), 10) != t.TargetID || plan.ExpectedRevision != 0 || plan.ExpectedDigest != "" || plan.Revision != 1 {
		return false
	}
	access, err := s.authz.LoadUserAccess(t.ApplicantUserID)
	return err == nil && access.IsPlatformAdmin && access.Can("approval.decide")
}
