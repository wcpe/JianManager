package router

import (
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
