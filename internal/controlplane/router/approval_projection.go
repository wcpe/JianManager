package router

import (
	"encoding/json"
	"regexp"
	"time"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// approvalPublicView 是人类 HTTP 审批面投影；凭据、冻结正文、证据和 Token 标识不出现在响应中。
func approvalPublicView(t *model.ApprovalTicket) map[string]any {
	if t == nil {
		return nil
	}
	out := map[string]any{
		"id": t.ID, "uuid": t.UUID, "applicantUserId": t.ApplicantUserID,
		"applicantKind": t.ApplicantKind, "action": t.Action, "targetType": t.TargetType,
		"targetId": t.TargetID, "status": t.Status, "reason": t.Reason, "expiresAt": t.ExpiresAt,
		"createdAt": t.CreatedAt, "updatedAt": t.UpdatedAt,
	}
	if t.Action == "gitops.delivery.apply" && t.TargetType == "delivery_batch" {
		if delivery, ok := projectDelivery(t.PayloadFrozen); ok {
			out["delivery"] = delivery
		}
	}
	if t.DecidedByUserID != nil {
		out["decidedByUserId"] = *t.DecidedByUserID
	}
	if t.DecidedAt != nil {
		out["decidedAt"] = *t.DecidedAt
	}
	if t.FailureReason != "" {
		out["failureReason"] = t.FailureReason
	}
	if t.ConsumedAt != nil {
		out["consumedAt"] = t.ConsumedAt.Format(time.RFC3339Nano)
	}
	return out
}

func approvalPublicList(items []model.ApprovalTicket) []map[string]any {
	out := make([]map[string]any, 0, len(items))
	for i := range items {
		out = append(out, approvalPublicView(&items[i]))
	}
	return out
}

var approvalDigest = regexp.MustCompile("^[0-9a-f]{64}$")
var approvalManifestNumber = regexp.MustCompile("^[1-9][0-9]{0,18}$")
var approvalVersionText = regexp.MustCompile("^[a-zA-Z0-9_().+~-]{1,128}$")

// Project only typed identifiers and catalog display metadata. Never expose the frozen body.
func projectDelivery(frozen string) (map[string]any, bool) {
	var v struct {
		ManifestID              string `json:"manifestId"`
		TargetIDs               []uint `json:"targetIds"`
		JarLockID               string `json:"jarLockId"`
		JarLockDigest           string `json:"jarLockDigest"`
		Plugin, Version, SHA256 string
	}
	if json.Unmarshal([]byte(frozen), &v) != nil || !approvalManifestNumber.MatchString(v.ManifestID) || len(v.TargetIDs) == 0 || len(v.TargetIDs) > 256 {
		return nil, false
	}
	out := map[string]any{"manifestId": v.ManifestID, "targetIds": v.TargetIDs}
	if v.JarLockID != "" || v.JarLockDigest != "" {
		if !approvalDigest.MatchString(v.JarLockID) || !approvalDigest.MatchString(v.JarLockDigest) || !approvalDigest.MatchString(v.SHA256) || !approvalVersionText.MatchString(v.Plugin) || !approvalVersionText.MatchString(v.Version) || len(v.TargetIDs) != 1 {
			return nil, false
		}
		out["jarLockId"], out["jarLockDigest"], out["sha256"] = v.JarLockID, v.JarLockDigest, v.SHA256
		out["plugin"], out["version"] = v.Plugin, v.Version
	}
	return out, true
}
