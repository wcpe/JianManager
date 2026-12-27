package mcp

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/service"
)

// 审批执行结果的回读（file_issue_transfer_ticket 的「批准了拿不到」缺口）。
//
// 这组用例守住三件事：
//  1. 执行产出的票据确实落到票据上，能被申请人取回（核心缺口）；
//  2. 票据过期后取回时按冻结参数重签，而不是给一张失效凭据；
//  3. 别人的票依然取不到——回读结果不能成为绕过限域的新入口。

// approvalResultDeps 造一张已 succeeded、带执行结果的票据。
func approvalResultDeps(t *testing.T, resultJSON string) (ToolDeps, *model.ApprovalTicket) {
	t.Helper()
	db := newStatelessTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.ApprovalTicket{}, &model.ApprovalReceipt{}))
	svc := service.NewApprovalService(db)
	ticket, _, err := svc.SubmitApproval(service.SubmitApprovalParams{
		ApplicantUserID:  1,
		ApplicantKind:    model.ApprovalApplicantAgent,
		TokenID:          "9",
		Action:           "mcp.file_issue_transfer_ticket",
		TargetType:       "instance",
		TargetID:         "7",
		Payload:          map[string]any{"id": 7, "direction": "upload", "path": "plugins/folia.jar"},
		Evidence:         map[string]any{"status": "RUNNING"},
		Reason:           "上传 Folia jar",
		RequireApplicant: true,
	})
	require.NoError(t, err)
	require.NoError(t, db.Model(&model.ApprovalTicket{}).Where("id = ?", ticket.ID).
		Updates(map[string]any{
			"status":      model.ApprovalStatusSucceeded,
			"result_json": resultJSON,
		}).Error)
	return ToolDeps{Approval: svc}, ticket
}

func TestApprovalGet_ReturnsTransferTicketResult(t *testing.T) {
	future := time.Now().Add(3 * time.Minute).UTC().Format(time.RFC3339Nano)
	deps, ticket := approvalResultDeps(t,
		`{"ticket":"tk-abc","direction":"upload","path":"plugins/folia.jar","expiresAt":"`+future+`",`+
			`"uploadEndpoint":"private-endpoint","extra":{"diagnostic":"private-data"}}`)

	list := CallTool(t.Context(), deps, tokenPrincipal(9), "approval_list", nil)
	require.False(t, list.IsError, firstText(list))
	require.NotContains(t, firstText(list), "tk-abc")
	stored, err := deps.Approval.GetApproval(ticket.ID, nil)
	require.NoError(t, err)
	require.Nil(t, stored.ResultConsumedAt, "列表不应标记取件")

	res := CallTool(t.Context(), deps, tokenPrincipal(9), "approval_get",
		map[string]any{"id": float64(ticket.ID)})
	require.False(t, res.IsError, firstText(res))
	txt := firstText(res)
	// 核心断言：票据明文能取回。这正是修复前丢失的那一项。
	require.Contains(t, txt, "tk-abc", "执行产出的票据必须能被申请人事后取回")
	require.Contains(t, txt, "folia.jar")
	require.NotContains(t, txt, "private-")
	var response struct {
		Result map[string]any `json:"result"`
	}
	require.NoError(t, json.Unmarshal([]byte(txt), &response))
	require.Equal(t, map[string]any{
		"ticket": "tk-abc", "direction": "upload", "path": "plugins/folia.jar", "expiresAt": future,
		"uploadEndpoint":   "PUT /api/v1/agent-transfer/upload?ticket=<ticket>",
		"downloadEndpoint": "GET /api/v1/agent-transfer/download?ticket=<ticket>",
	}, response.Result)
	stored, err = deps.Approval.GetApproval(ticket.ID, nil)
	require.NoError(t, err)
	require.NotNil(t, stored.ResultConsumedAt)
}

// TestApprovalGet_IgnoresUnrelatedResults 非传输动作和未成功的传输动作都不得取件或重签。
func TestApprovalGet_IgnoresUnrelatedResults(t *testing.T) {
	const expired = `{"ticket":"private-old","direction":"upload","path":"plugins/folia.jar","expiresAt":"2000-01-01T00:00:00Z"}`
	const live = `{"ticket":"private-live","direction":"upload","path":"plugins/folia.jar","expiresAt":"2099-01-01T00:00:00Z"}`
	for _, tc := range []struct{ name, action, status, result string }{
		{"非传输结果", "instance_stop", model.ApprovalStatusSucceeded, `{"diagnostic":"private-data"}`},
		{"非传输动作附过期票", "instance_stop", model.ApprovalStatusSucceeded, expired},
		{"失败附过期票", "file_issue_transfer_ticket", model.ApprovalStatusFailed, expired},
		{"待审附有效票", "mcp.file_issue_transfer_ticket", model.ApprovalStatusPending, live},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, svc, tickets, principal, _, ticket := seedEmptyResultTransferCase(t, tc.action)
			require.NoError(t, db.Model(ticket).Updates(map[string]any{"status": tc.status, "result_json": tc.result}).Error)
			deps := ToolDeps{Approval: svc, Transfer: tickets}
			res := CallTool(t.Context(), deps, principal, "approval_get", map[string]any{"id": float64(ticket.ID)})
			require.False(t, res.IsError, firstText(res))
			require.Contains(t, firstText(res), `"status":"`+tc.status+`"`)
			require.NotContains(t, firstText(res), `"result`)
			require.NotContains(t, firstText(res), "private-")
			require.Zero(t, transferTicketRowCount(t, db))
			stored, err := svc.GetApproval(ticket.ID, nil)
			require.NoError(t, err)
			require.Nil(t, stored.ResultConsumedAt)
		})
	}
}

func TestApprovalGet_ReissuesExpiredTransferTicket(t *testing.T) {
	// 过期票据：直接返回它只会让调用方白白撞一次 401。
	past := time.Now().Add(-time.Minute).UTC().Format(time.RFC3339Nano)
	deps, ticket := approvalResultDeps(t,
		`{"ticket":"tk-stale","direction":"upload","path":"plugins/folia.jar","expiresAt":"`+past+`"}`)

	// 重签需要 Transfer 服务；未装配时应明确报错而不是回退成旧票。
	res := CallTool(t.Context(), deps, tokenPrincipal(9), "approval_get",
		map[string]any{"id": float64(ticket.ID)})
	require.False(t, res.IsError, "取票本身不应失败"+firstText(res))
	require.NotContains(t, firstText(res), "tk-stale", "过期票据不得原样返回")
	require.Contains(t, firstText(res), "重新签发失败", "应明确告知重签失败的原因")
	require.NotContains(t, firstText(res), "传输票据服务不可用", "不透传底层签发错误")
}

func TestApprovalGet_ResultNotVisibleToOtherToken(t *testing.T) {
	future := time.Now().Add(3 * time.Minute).UTC().Format(time.RFC3339Nano)
	deps, ticket := approvalResultDeps(t,
		`{"ticket":"tk-secret","direction":"upload","path":"plugins/folia.jar","expiresAt":"`+future+`"}`)

	// 限域先于结果读取：别人的票连「存在」都不该暴露。
	res := CallTool(t.Context(), deps, tokenPrincipal(10), "approval_get",
		map[string]any{"id": float64(ticket.ID)})
	require.True(t, res.IsError)
	require.Contains(t, firstText(res), "不存在")
	require.NotContains(t, firstText(res), "tk-secret", "越权调用不得泄露票据明文")
}

func TestApprovalGet_CorruptResultDoesNotHideTicket(t *testing.T) {
	for name, raw := range map[string]string{
		"无效格式": `{not-json`,
		"空值":   `null`,
		"未知结果": `{"detail":"private-data"}`,
		"错误类型": `{"ticket":{"extra":"private-data"},"expiresAt":"2099-01-01T00:00:00Z"}`,
	} {
		t.Run(name, func(t *testing.T) {
			deps, ticket := approvalResultDeps(t, raw)
			res := CallTool(t.Context(), deps, tokenPrincipal(9), "approval_get",
				map[string]any{"id": float64(ticket.ID)})
			// 结果损坏不应隐藏审批状态，否则申请人可能误以为未审批而重复提交。
			require.False(t, res.IsError, firstText(res))
			require.Contains(t, firstText(res), "已损坏")
			require.Contains(t, firstText(res), `"status":"succeeded"`)
			require.NotContains(t, firstText(res), `"result"`)
			require.NotContains(t, firstText(res), "private-")
			stored, err := deps.Approval.GetApproval(ticket.ID, nil)
			require.NoError(t, err)
			require.Nil(t, stored.ResultConsumedAt)
		})
	}
}

// TestApprovalGet_ReissuedTicketIsUsable 重签成功的完整路径：过期票换成新票且能真用。
//
// 这条用例把「取回」与「能用」连起来——只断言响应里有 ticket 字段是不够的，
// 关键是签出来的票必须真的能通过 Consume（一次性 + 签名 + 授权三重校验）。
func TestApprovalGet_ReissuedTicketIsUsable(t *testing.T) {
	db := newStatelessTestDB(t)
	require.NoError(t, db.AutoMigrate(
		&model.ApprovalTicket{}, &model.ApprovalReceipt{},
		&model.Node{}, &model.Instance{}, &model.AgentTransferTicket{},
	))
	agentSvc, principal, inst := seedContentPrincipal(t, db)
	tickets, terr := service.NewAgentTransferTicketService(
		service.DeriveAgentTransferTicketSecret([]byte("master")), agentSvc, nil)
	require.NoError(t, terr)

	svc := service.NewApprovalService(db)
	past := time.Now().Add(-time.Minute).UTC().Format(time.RFC3339Nano)
	ticket, _, err := svc.SubmitApproval(service.SubmitApprovalParams{
		ApplicantUserID:  1,
		ApplicantKind:    model.ApprovalApplicantAgent,
		TokenID:          "1",
		Action:           "file_issue_transfer_ticket",
		TargetType:       "instance",
		TargetID:         "1",
		Payload:          map[string]any{"id": inst.ID, "direction": "upload", "path": "plugins/folia.jar"},
		Evidence:         map[string]any{"status": model.InstanceStatusStopped},
		Reason:           "上传 Folia jar",
		RequireApplicant: true,
	})
	require.NoError(t, err)
	// 造一张「执行时签过、但现在已经过期」的结果。
	require.NoError(t, db.Model(&model.ApprovalTicket{}).Where("id = ?", ticket.ID).
		Updates(map[string]any{
			"status":      model.ApprovalStatusSucceeded,
			"result_json": `{"ticket":"tk-stale","direction":"upload","path":"plugins/folia.jar","expiresAt":"` + past + `"}`,
		}).Error)

	deps := ToolDeps{Approval: svc, Transfer: tickets, Agent: agentSvc}
	res := CallTool(t.Context(), deps, principal, "approval_get", map[string]any{"id": float64(ticket.ID)})
	require.False(t, res.IsError, firstText(res))
	txt := firstText(res)
	require.Contains(t, txt, `"reissued":true`, "过期票应被重签而不是原样返回")
	require.NotContains(t, txt, "tk-stale", "过期票不得出现在响应里")

	// 从响应里取出新票，验证它真的可用。
	var payload struct {
		Result struct {
			Ticket string `json:"ticket"`
		} `json:"result"`
	}
	require.NoError(t, json.Unmarshal([]byte(txt), &payload))
	require.NotEmpty(t, payload.Result.Ticket, "响应应包含重签后的票据")
	claims, cerr := tickets.Consume(payload.Result.Ticket)
	require.NoError(t, cerr, "重签的票必须真能消费")
	require.Equal(t, inst.ID, claims.InstanceID)
}

// TestApprovalGet_ReissueFailsAfterScopeRevoked 收权之后重签必须失败。
//
// 批准不等于永久授权：票据上记录的 tokenId 在批准后可能已被吊销或收窄。
// 重签走调用方**当前**主体的授权，因此收权会当场生效——
// 若改成按历史 tokenId 重建主体，审批就成了绕过收权的手段。
func TestApprovalGet_ReissueFailsAfterScopeRevoked(t *testing.T) {
	db := newStatelessTestDB(t)
	require.NoError(t, db.AutoMigrate(
		&model.ApprovalTicket{}, &model.ApprovalReceipt{},
		&model.Node{}, &model.Instance{}, &model.AgentTransferTicket{},
	))
	agentSvc, principal, inst := seedContentPrincipal(t, db)
	tickets, terr := service.NewAgentTransferTicketService(
		service.DeriveAgentTransferTicketSecret([]byte("master")), agentSvc, nil)
	require.NoError(t, terr)

	svc := service.NewApprovalService(db)
	past := time.Now().Add(-time.Minute).UTC().Format(time.RFC3339Nano)
	ticket, _, err := svc.SubmitApproval(service.SubmitApprovalParams{
		ApplicantUserID:  1,
		ApplicantKind:    model.ApprovalApplicantAgent,
		TokenID:          "1",
		Action:           "file_issue_transfer_ticket",
		TargetType:       "instance",
		TargetID:         "1",
		Payload:          map[string]any{"id": inst.ID, "direction": "upload", "path": "plugins/folia.jar"},
		Evidence:         map[string]any{"status": model.InstanceStatusStopped},
		Reason:           "上传 Folia jar",
		RequireApplicant: true,
	})
	require.NoError(t, err)
	require.NoError(t, db.Model(&model.ApprovalTicket{}).Where("id = ?", ticket.ID).
		Updates(map[string]any{
			"status":      model.ApprovalStatusSucceeded,
			"result_json": `{"ticket":"tk-stale","direction":"upload","path":"plugins/folia.jar","expiresAt":"` + past + `"}`,
		}).Error)

	// 调用方主体被收窄到另一个实例：重签的授权判定必然失败。
	revoked := &service.AgentPrincipal{
		TokenID:           principal.TokenID,
		PolicyVersion:     service.AgentPolicyVersionV2,
		Capabilities:      []string{service.AgentCapabilityInstanceContent, service.AgentCapabilityInstanceRead},
		ScopedInstanceIDs: []uint{inst.ID + 999},
	}
	deps := ToolDeps{Approval: svc, Transfer: tickets, Agent: agentSvc}
	res := CallTool(t.Context(), deps, revoked, "approval_get", map[string]any{"id": float64(ticket.ID)})
	require.False(t, res.IsError, firstText(res))
	txt := firstText(res)
	require.Contains(t, txt, "重新签发失败", "收权后重签必须失败")
	require.NotContains(t, txt, "tk-stale", "失败时也不得把过期票交出去")
}

// ── 历史遗留：已 succeeded 但结果为空 ─────────────────────────────────────
//
// 下面这组用例守的是另一条缺口：结果落库能力上线**之前**就已成功的票，
// result_json 是空的。这类票的表现为「批准了却拿不到」，与过期票同样致命，
// 但成因不同——不是凭据过期，而是凭据根本没被存下来。

// seedEmptyResultTransferCase 造一张已 succeeded、result_json 为空的历史票据。
//
// 用真实授权链路（不是假主体），因为恢复路径必须复用当前主体做实时授权。
func seedEmptyResultTransferCase(
	t *testing.T, action string,
) (*gorm.DB, *service.ApprovalService, *service.AgentTransferTicketService, *service.AgentPrincipal, *model.Instance, *model.ApprovalTicket) {
	t.Helper()
	db := newStatelessTestDB(t)
	require.NoError(t, db.AutoMigrate(
		&model.ApprovalTicket{}, &model.ApprovalReceipt{},
		&model.Node{}, &model.Instance{}, &model.AgentTransferTicket{},
	))
	agentSvc, principal, inst := seedContentPrincipal(t, db)
	tickets, terr := service.NewAgentTransferTicketService(
		service.DeriveAgentTransferTicketSecret([]byte("master")), agentSvc, nil)
	require.NoError(t, terr)

	svc := service.NewApprovalService(db)
	ticket, _, err := svc.SubmitApproval(service.SubmitApprovalParams{
		ApplicantUserID:  1,
		ApplicantKind:    model.ApprovalApplicantAgent,
		TokenID:          fmt.Sprintf("%d", principal.TokenID),
		Action:           action,
		TargetType:       "instance",
		TargetID:         fmt.Sprintf("%d", inst.ID),
		Payload:          map[string]any{"id": inst.ID, "direction": "upload", "path": "plugins/folia.jar"},
		Evidence:         map[string]any{"status": model.InstanceStatusStopped},
		Reason:           "上传 Folia jar",
		RequireApplicant: true,
	})
	require.NoError(t, err)
	// 关键前置：状态已成功，但结果为空——历史遗留的真实形态。
	require.NoError(t, db.Model(&model.ApprovalTicket{}).Where("id = ?", ticket.ID).
		Updates(map[string]any{
			"status":      model.ApprovalStatusSucceeded,
			"result_json": "",
		}).Error)
	return db, svc, tickets, principal, inst, ticket
}

// transferTicketRowCount 数一下库里已签发的传输票据行数，用来断言「没有重复签发」。
func transferTicketRowCount(t *testing.T, db *gorm.DB) int64 {
	t.Helper()
	var n int64
	require.NoError(t, db.Model(&model.AgentTransferTicket{}).Count(&n).Error)
	return n
}

// TestApprovalGet_RecoversMissingTransferTicketResult 空结果的历史票据应被重建并能真用。
//
// 修复前：这张票永远只能返回状态 succeeded 而没有任何票据，申请人拿不到凭据。
func TestApprovalGet_RecoversMissingTransferTicketResult(t *testing.T) {
	_, svc, tickets, principal, inst, ticket := seedEmptyResultTransferCase(t, "file_issue_transfer_ticket")
	deps := ToolDeps{Approval: svc, Transfer: tickets}

	res := CallTool(t.Context(), deps, principal, "approval_get", map[string]any{"id": float64(ticket.ID)})
	require.False(t, res.IsError, firstText(res))
	txt := firstText(res)
	require.Contains(t, txt, `"reissued":true`, "空结果应被重建而不是一直空着")
	require.NotContains(t, txt, "resultError", "恢复成功不应带失败原因")

	var payload struct {
		Result struct {
			Ticket    string `json:"ticket"`
			Direction string `json:"direction"`
			Path      string `json:"path"`
		} `json:"result"`
	}
	require.NoError(t, json.Unmarshal([]byte(txt), &payload))
	require.NotEmpty(t, payload.Result.Ticket, "响应应包含重建后的票据")
	require.Equal(t, "upload", payload.Result.Direction)
	require.Equal(t, "plugins/folia.jar", payload.Result.Path)

	// 「取回」必须连上「能用」：重建的票要能通过 Consume 的三重校验。
	claims, cerr := tickets.Consume(payload.Result.Ticket)
	require.NoError(t, cerr, "重建的票必须真能消费")
	require.Equal(t, inst.ID, claims.InstanceID)
}

// TestApprovalGet_RecoveredResultIsPersisted 重建产物必须回写，否则每次轮询都会重新签票。
func TestApprovalGet_RecoveredResultIsPersisted(t *testing.T) {
	db, svc, tickets, principal, _, ticket := seedEmptyResultTransferCase(t, "file_issue_transfer_ticket")
	deps := ToolDeps{Approval: svc, Transfer: tickets}
	first := CallTool(t.Context(), deps, principal, "approval_get", map[string]any{"id": float64(ticket.ID)})
	require.False(t, first.IsError, firstText(first))

	// 回写生效：库里的 result_json 已非空，且内容就是本次签发的那张票。
	var stored model.ApprovalTicket
	require.NoError(t, db.First(&stored, ticket.ID).Error)
	require.NotEmpty(t, stored.ResultJSON, "重建产物必须回写，否则一次性凭据可被无限刷新")
	require.Contains(t, stored.ResultJSON, `"ticket"`)

	rowsAfterFirst := transferTicketRowCount(t, db)

	// 第二次读取：必须复用已回写的结果，不再签发新票。
	second := CallTool(t.Context(), deps, principal, "approval_get", map[string]any{"id": float64(ticket.ID)})
	require.False(t, second.IsError, firstText(second))
	require.Equal(t, rowsAfterFirst, transferTicketRowCount(t, db), "回写后重复读取不得再签发新票")

	var firstTicket, secondTicket struct {
		Result struct {
			Ticket string `json:"ticket"`
		} `json:"result"`
	}
	require.NoError(t, json.Unmarshal([]byte(firstText(first)), &firstTicket))
	require.NoError(t, json.Unmarshal([]byte(firstText(second)), &secondTicket))
	require.Equal(t, firstTicket.Result.Ticket, secondTicket.Result.Ticket,
		"重复读取应拿到同一张票（未过期时不重签）")
}

// TestApprovalGet_ConcurrentRecoveryProjectsStoredResult 条件写未命中时同样不能透传库里的结果。
func TestApprovalGet_ConcurrentRecoveryProjectsStoredResult(t *testing.T) {
	db, svc, tickets, principal, _, ticket := seedEmptyResultTransferCase(t, "file_issue_transfer_ticket")
	observed, err := svc.GetApproval(ticket.ID, nil)
	require.NoError(t, err)
	// 模拟读到结果为空之后，另一请求率先完成补写。
	stored := `{"ticket":"tk-first","direction":"upload","path":"plugins/folia.jar","expiresAt":"2099-01-01T00:00:00Z","extra":"private-data"}`
	require.NoError(t, db.Model(ticket).Update("result_json", stored).Error)
	out := map[string]any{}
	appendApprovalResult(ToolDeps{Approval: svc, Transfer: tickets}, principal, observed, out)
	data, err := json.Marshal(out)
	require.NoError(t, err)
	require.Contains(t, string(data), "tk-first")
	require.NotContains(t, string(data), "private-data")
}

// TestApprovalGet_RecoveredResultNotVisibleToOtherToken 恢复路径不得成为越权读取的新入口。
func TestApprovalGet_RecoveredResultNotVisibleToOtherToken(t *testing.T) {
	_, svc, tickets, principal, _, ticket := seedEmptyResultTransferCase(t, "file_issue_transfer_ticket")
	deps := ToolDeps{Approval: svc, Transfer: tickets}

	foreign := &service.AgentPrincipal{
		TokenID:       principal.TokenID + 1,
		PolicyVersion: service.AgentPolicyVersionV2,
		Capabilities:  []string{service.AgentCapabilityInstanceContent, service.AgentCapabilityInstanceRead},
	}
	res := CallTool(t.Context(), deps, foreign, "approval_get", map[string]any{"id": float64(ticket.ID)})
	require.True(t, res.IsError)
	require.Contains(t, firstText(res), "不存在")
	require.NotContains(t, firstText(res), `"ticket"`, "越权调用不得触发重建、更不得泄露凭据")
}

// TestApprovalGet_EmptyResultWithoutTransferServiceReportsError 未装配传输服务时要说清原因。
func TestApprovalGet_EmptyResultWithoutTransferServiceReportsError(t *testing.T) {
	_, svc, _, principal, _, ticket := seedEmptyResultTransferCase(t, "file_issue_transfer_ticket")
	deps := ToolDeps{Approval: svc} // Transfer 故意缺失

	res := CallTool(t.Context(), deps, principal, "approval_get", map[string]any{"id": float64(ticket.ID)})
	require.False(t, res.IsError, "取票本身不应失败："+firstText(res))
	require.Contains(t, firstText(res), "重新签发失败", "应明确告知重建失败的原因")
	require.NotContains(t, firstText(res), "传输票据服务不可用", "不透传底层签发错误")
}

// TestApprovalGet_EmptyResultForOtherActionStaysEmpty 只有传输票据可重建，其余动作不得凭空造结果。
func TestApprovalGet_EmptyResultForOtherActionStaysEmpty(t *testing.T) {
	_, svc, tickets, principal, _, ticket := seedEmptyResultTransferCase(t, "instance_stop")
	deps := ToolDeps{Approval: svc, Transfer: tickets}

	res := CallTool(t.Context(), deps, principal, "approval_get", map[string]any{"id": float64(ticket.ID)})
	require.False(t, res.IsError, firstText(res))
	require.NotContains(t, firstText(res), `"result"`, "非传输票据动作没有可重建的凭据")
	require.NotContains(t, firstText(res), "resultError", "没结果不等于出错")
}

// TestApprovalGet_RecoversActionWithMCPPrefix 历史票据的 action 带 mcp. 前缀时同样能恢复。
func TestApprovalGet_RecoversActionWithMCPPrefix(t *testing.T) {
	_, svc, tickets, principal, _, ticket := seedEmptyResultTransferCase(t, "mcp.file_issue_transfer_ticket")
	deps := ToolDeps{Approval: svc, Transfer: tickets}

	res := CallTool(t.Context(), deps, principal, "approval_get", map[string]any{"id": float64(ticket.ID)})
	require.False(t, res.IsError, firstText(res))
	require.Contains(t, firstText(res), `"reissued":true`, "mcp. 前缀不应让恢复失效")
}

// 保证测试用的 DB 类型显式可见（helper 返回 *gorm.DB）。
var _ *gorm.DB

// seedContentPrincipal 造节点 + 实例 + 一把持 instance.content 的 V2 Token，
// 返回鉴权服务、已认证主体与实例。重签用例需要真实授权链路才能验证
// 「收权后重签会失败」——用假主体测不出这一点。
func seedContentPrincipal(t *testing.T, db *gorm.DB) (*service.AgentTokenService, *service.AgentPrincipal, *model.Instance) {
	t.Helper()
	node := &model.Node{
		Name: "n1", Host: "127.0.0.1", GRPCPort: 9100, WSPort: 9101,
		Secret: "s1", Status: model.NodeStatusOnline,
	}
	require.NoError(t, db.Create(node).Error)
	inst := &model.Instance{
		NodeID: node.ID, Name: "i1", Type: model.InstanceTypeGeneric,
		ProcessType: model.ProcessTypeDirect, StartCommand: "x",
		Status: model.InstanceStatusStopped,
	}
	require.NoError(t, db.Create(inst).Error)

	svc := service.NewAgentTokenService(db)
	_, plain, err := svc.Issue(service.IssueAgentTokenRequest{
		Name:                 "content-agent",
		ScopedInstanceIDs:    []uint{inst.ID},
		PolicyVersion:        service.AgentPolicyVersionV2,
		CapabilitiesProvided: true,
		Capabilities:         []string{service.AgentCapabilityInstanceContent, service.AgentCapabilityInstanceRead},
		CreatedBy:            1,
	})
	require.NoError(t, err)
	p, err := svc.Authenticate(plain)
	require.NoError(t, err)
	return svc, p, inst
}
