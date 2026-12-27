package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/service"
)

// 审批票据自查工具（spec §8.4 补齐）。
//
// 【为何需要】审批拦截层在需要审批时返回 `awaiting_approval` + `requestId`，
// 但**此前的 MCP 工具面没有审批查询工具**：Agent 提交后就只能盲等，
// 要么反复查目标状态猜「批了没」，要么完全放弃回读。而原文要求
// 「使 Agent 提交后能轮询结果、闭环不断在盲等」。
//
// 【限域口径：按 TokenID 而非 applicant】一个用户可能持多把 Token（CI 一把、
// 本地调试一把）。按 applicant 限域会让 Token A 看到 Token B 的票（含冻结参数与
// 目标），比必要范围宽。所有查询都强制带当前 principal 的 TokenID，
// 拿不到 TokenID（助手委托链）就直接拒绝——那条链没有自己的票。
var approvalToolSpecs = []toolSpec{
	{
		Def: ToolDef{
			Name: "approval_list",
			Description: "列出本 Token 提交的审批票据（按 token 严格限域；可用 status 过滤，默认倒序）。" +
				"高危操作被拦截返回 awaiting_approval 后，用它查有没有人批了",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"status": map[string]any{
						"type":        "string",
						"description": "按状态过滤：pending / rejected / executing / succeeded / failed / expired / withdrawn",
					},
					"limit": map[string]any{
						"type":        "number",
						"description": "返回条数上限（默认 20，最大 100）",
					},
				},
				"required": []string{},
			},
		},
		Action: service.AgentActionApprovalList,
		Exec:   execApprovalList,
	},
	{
		Def: ToolDef{
			Name:        "approval_get",
			Description: "查询本 Token 提交的审批状态和目标摘要；仅成功的文件传输申请可取回传输票据",
			InputSchema: approvalIDSchema(),
		},
		Action: service.AgentActionApprovalGet,
		Exec:   execApprovalGet,
	},
	{
		Def: ToolDef{
			Name:        "approval_withdraw",
			Description: "撤回本 Token 提交的待审票据（仅 pending 可撤；已决策/已执行/已过期不可撤）",
			InputSchema: approvalIDSchema(),
		},
		Action: service.AgentActionApprovalWithdraw,
		Exec:   execApprovalWithdraw,
	},
}

func approvalIDSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"id": map[string]any{"type": "integer", "minimum": 1, "description": "受理回执中的票据 ID（ticketId）"},
		},
		"required": []string{"id"},
	}
}

// approvalTokenScope 取当前 principal 的 Token 限域键。
//
// 返回 false 表示「这个调用方没有 Token」（助手委托链），直接拒绝：
// 那条链提交的票 applicant_kind=agent 但 token_id 为空，按空串查会把所有人的
// 无 Token 票混在一起，比不查更危险。
func approvalTokenScope(p *service.AgentPrincipal) (string, bool) {
	if p == nil || p.TokenID == 0 {
		return "", false
	}
	return fmt.Sprintf("%d", p.TokenID), true
}

func execApprovalList(_ context.Context, deps ToolDeps, p *service.AgentPrincipal, _ string, args map[string]any) ToolResult {
	if _, err := service.Authorize(p, service.AgentActionApprovalList, service.AgentTrustedTarget{}); err != nil {
		return toolForbidden(err)
	}
	if deps.Approval == nil {
		return toolErr("审批服务不可用")
	}
	tokenID, ok := approvalTokenScope(p)
	if !ok {
		return toolErr("审批自查仅支持 Agent Token 调用：当前调用身份没有 Token，无法确定票据归属")
	}

	status, err := optionalString(args, "status")
	if err != nil {
		return toolErr("参数 status 须为字符串")
	}
	limit := 20
	if v, ok := args["limit"]; ok {
		n, err := toUint(v)
		if err != nil {
			return toolErr("参数 limit 须为非负整数")
		}
		if n > 0 {
			limit = int(min(n, 100))
		}
	}

	tickets, err := deps.Approval.ListApprovals(service.ApprovalListFilter{
		TokenID: &tokenID,
		Status:  status,
		Limit:   limit,
	})
	if err != nil {
		return toolErr("查询审批票据失败")
	}
	out := make([]map[string]any, 0, len(tickets))
	for i := range tickets {
		out = append(out, summarizeApproval(&tickets[i]))
	}
	return toolOK(map[string]any{"items": out, "count": len(out)})
}

// ownApproval 让取件和撤回共享归属判断，对越权和不存在返回相同的固定错误。
func ownApproval(deps ToolDeps, p *service.AgentPrincipal, args map[string]any) (*model.ApprovalTicket, error) {
	if deps.Approval == nil {
		return nil, errors.New("审批服务不可用")
	}
	tokenID, ok := approvalTokenScope(p)
	if !ok {
		return nil, errors.New("审批自查仅支持 Agent Token 调用：当前调用身份没有 Token，无法确定票据归属")
	}
	id, err := requireID(args)
	if _, isString := args["id"].(string); isString || err != nil || id == 0 {
		return nil, errors.New("参数 id 须为正整数")
	}
	t, err := deps.Approval.GetApproval(id, nil)
	if err != nil || t.TokenID != tokenID {
		return nil, service.ErrApprovalNotFound
	}
	return t, nil
}

func execApprovalGet(_ context.Context, deps ToolDeps, p *service.AgentPrincipal, _ string, args map[string]any) ToolResult {
	if _, err := service.Authorize(p, service.AgentActionApprovalGet, service.AgentTrustedTarget{}); err != nil {
		return toolForbidden(err)
	}
	t, err := ownApproval(deps, p, args)
	if err != nil {
		return toolErr(err.Error())
	}
	out := summarizeApproval(t)
	appendApprovalResult(deps, p, t, out)
	return toolOK(out)
}

// 只有原令牌可以取回成功的传输票据，不能仅凭结果里有 ticket 字段就重签。
func appendApprovalResult(
	deps ToolDeps, p *service.AgentPrincipal, t *model.ApprovalTicket, out map[string]any,
) {
	if t.Status != model.ApprovalStatusSucceeded {
		return
	}
	if t.Action == "secret_reveal" || t.Action == service.AgentActionSecretReveal {
		if t.ResultJSON == "" {
			out["resultError"] = "审批结果缺失，无法取回揭示凭据"
			return
		}
		result := service.ProjectSecretRevealResult(t.ResultJSON)
		if result == nil {
			out["resultError"] = "审批执行结果已损坏，无法解析"
			return
		}
		out["result"] = result
		return
	}
	if !isTransferTicketAction(t.Action) {
		return
	}
	if t.ResultJSON == "" {
		recoverMissingResult(deps, p, t, out)
		return
	}
	result := projectTransferResult(t.ResultJSON)
	if result == nil {
		// 结果损坏不能隐藏审批状态，否则申请人可能误以为未审批而重复提交。
		out["resultError"] = "审批执行结果已损坏，无法解析"
		return
	}
	if ticketExpired(result["expiresAt"]) {
		// 取件时凭据可能已经过期，只按已批准的冻结参数重签，失败时也不返回旧票。
		refreshed, rerr := reissueTransferTicket(deps, p, t)
		if rerr != nil {
			out["resultError"] = "传输票据已过期且重新签发失败"
			return
		}
		result = refreshed
	}
	out["result"] = result
	if t.ResultConsumedAt == nil {
		// 记录首次取走时刻（审计用）。失败不影响本次返回。
		_ = deps.Approval.MarkResultConsumed(t.ID)
	}
}

// recoverMissingResult 为「已 succeeded 但结果为空」的历史票据重建一次凭据。
//
// 【为什么需要它】结果落库能力上线前就已成功的票，result_json 是空的。
// approval_get 对它们只能回一句「没有结果」，而这批票对应的动作**已经真实发生过**
// （传输票据当时签过，只是没存），申请人却永远拿不到——与「批准了却拿不到」同构。
// 按冻结参数重建即可恢复，且不削弱任何约束：仍走当前主体的实时授权。
//
// 【为什么重建后要回写】不回写的话，每一次轮询都会签一张新票，
// 一次性凭据就变成了可无限刷新的东西，也把过期重签的保护绕开了。
// 回写走 ApprovalService 的条件写（result_json 为空才写），并发重建只会生效一次。
//
// 【为什么只对传输票据做】其它结果不是凭据而是「做成了什么」的记录，
// 无法从冻结参数重建；凭空造一个只会有误导性。
func recoverMissingResult(
	deps ToolDeps, p *service.AgentPrincipal, t *model.ApprovalTicket, out map[string]any,
) {
	refreshed, rerr := reissueTransferTicket(deps, p, t)
	if rerr != nil {
		out["resultError"] = "审批结果缺失且重新签发失败"
		return
	}
	raw, err := json.Marshal(refreshed)
	if err != nil {
		out["resultError"] = "审批结果不可用"
		return
	}
	saved, err := deps.Approval.SaveResultIfAbsent(t.ID, string(raw))
	if err != nil {
		// 回写失败时仍交付本次已成功签发的票据。
		out["resultPersistError"] = "审批结果回写失败，下次查询会重新签发"
	} else if !saved {
		// 并发补写只认先写入的那张票，回读时重新核对归属、状态和结果结构。
		latest, err := deps.Approval.GetApproval(t.ID, nil)
		if err != nil || latest.TokenID != t.TokenID || latest.Action != t.Action || latest.Status != model.ApprovalStatusSucceeded {
			out["resultError"] = "审批结果不可用"
			return
		}
		refreshed = projectTransferResult(latest.ResultJSON)
		if refreshed == nil || ticketExpired(refreshed["expiresAt"]) {
			out["resultError"] = "审批结果不可用"
			return
		}
	}
	out["result"] = refreshed
	if t.ResultConsumedAt == nil {
		_ = deps.Approval.MarkResultConsumed(t.ID)
	}
}

// isTransferTicketAction 判断票据动作是否为传输票据签发。
//
// 兼容两种写法：执行器登记用的是工具名 file_issue_transfer_ticket，
// 而历史票据里也出现过带 mcp. 前缀的写法（测试与早期路径造的票），
// 两者指的是同一件事，不该因为前缀让恢复失效。
func isTransferTicketAction(action string) bool {
	return action == "file_issue_transfer_ticket" || action == "mcp.file_issue_transfer_ticket"
}

// ticketExpired 判断结果里的 expiresAt 是否已过期。
//
// 无法解析时按**已过期**处理：宁可重签一张新的（代价只是一次签发），
// 也不把一张可能失效的凭据交给调用方去撞失败。
func ticketExpired(v any) bool {
	switch e := v.(type) {
	case string:
		ts, err := time.Parse(time.RFC3339Nano, e)
		if err != nil {
			return true
		}
		return !time.Now().Before(ts)
	case nil:
		return true
	default:
		return true
	}
}

// reissueTransferTicket 按票据冻结的参数重新签发一张传输票据。
//
// 【为什么必须用调用方**当前**的主体 p，而不是票据上记录的 tokenId 重建】
// Issue 内部会再跑一次 AuthorizeInstanceAction。用当前主体意味着：Token 被吊销、
// scope 被收回、能力被降级之后，重签会当场失败——**批准不等于永久授权**。
// 若改按历史 tokenId 重建，一张在批准后又被收权的 Token 仍能凭旧票不断重签，
// 那就把审批变成了绕过收权的手段。
func reissueTransferTicket(
	deps ToolDeps, p *service.AgentPrincipal, t *model.ApprovalTicket,
) (map[string]any, error) {
	if deps.Transfer == nil {
		return nil, fmt.Errorf("传输票据服务不可用")
	}
	var frozen map[string]any
	if err := json.Unmarshal([]byte(t.PayloadFrozen), &frozen); err != nil {
		return nil, fmt.Errorf("冻结参数损坏")
	}
	id, err := toUint(frozen["id"])
	if err != nil || id == 0 {
		return nil, fmt.Errorf("冻结参数缺少有效实例 id")
	}
	direction, ok := frozen["direction"].(string)
	if !ok || strings.TrimSpace(direction) == "" {
		return nil, fmt.Errorf("冻结参数缺少 direction")
	}
	path, ok := frozen["path"].(string)
	if !ok || strings.TrimSpace(path) == "" {
		return nil, fmt.Errorf("冻结参数缺少 path")
	}
	ticket, expiresAt, ierr := deps.Transfer.Issue(p, id, direction, path)
	if ierr != nil {
		return nil, ierr
	}
	return transferResultFields(ticket, direction, path, expiresAt.Format(time.RFC3339Nano), true), nil
}

// 正常取件与并发补写后的回读共用字段白名单；未识别的结果既不透传也不标记取件。
func projectTransferResult(raw string) map[string]any {
	var fields map[string]any
	if err := json.Unmarshal([]byte(raw), &fields); err != nil {
		return nil
	}
	ticket, _ := fields["ticket"].(string)
	direction, _ := fields["direction"].(string)
	path, _ := fields["path"].(string)
	if strings.TrimSpace(ticket) == "" || strings.TrimSpace(path) == "" ||
		(direction != service.AgentTransferDirectionUpload && direction != service.AgentTransferDirectionDownload) {
		return nil
	}
	expiresAt, _ := fields["expiresAt"].(string)
	reissued, _ := fields["reissued"].(bool)
	return transferResultFields(ticket, direction, path, expiresAt, reissued)
}

// 传输入口是服务端固定契约，不采用存储结果中任意指定的地址。
func transferResultFields(ticket, direction, path, expiresAt string, reissued bool) map[string]any {
	result := map[string]any{
		"ticket":           ticket,
		"direction":        direction,
		"path":             path,
		"expiresAt":        expiresAt,
		"uploadEndpoint":   "PUT /api/v1/agent-transfer/upload?ticket=<ticket>",
		"downloadEndpoint": "GET /api/v1/agent-transfer/download?ticket=<ticket>",
	}
	if reissued {
		result["reissued"] = true
	}
	return result
}

func execApprovalWithdraw(_ context.Context, deps ToolDeps, p *service.AgentPrincipal, _ string, args map[string]any) ToolResult {
	if _, err := service.Authorize(p, service.AgentActionApprovalWithdraw, service.AgentTrustedTarget{}); err != nil {
		return toolForbidden(err)
	}
	t, err := ownApproval(deps, p, args)
	if err != nil {
		return toolErr(err.Error())
	}
	// 先按令牌验归属，再由服务按申请人和待审状态做条件更新。
	withdrawn, err := deps.Approval.Withdraw(t.ID, t.ApplicantUserID)
	if errors.Is(err, service.ErrApprovalNotPending) || errors.Is(err, service.ErrApprovalExpired) {
		// 审批可能抢先完成。重新校验自查权限与令牌归属，只返回状态，不触发执行结果取件。
		if _, authErr := service.Authorize(p, service.AgentActionApprovalGet, service.AgentTrustedTarget{}); authErr != nil {
			return toolErr("状态已变化，仅未过期的待审申请可撤回")
		}
		latest, readErr := ownApproval(deps, p, args)
		if readErr != nil {
			return toolErr(readErr.Error())
		}
		summary := summarizeApproval(latest)
		result := toolOK(map[string]any{"id": latest.ID, "requestId": latest.UUID, "status": summary["status"], "canWithdraw": false,
			"message": fmt.Sprintf("%s，不可撤回。仅未过期的待审申请可撤回。", summary["summary"])})
		result.IsError = true
		return result
	}
	if err != nil {
		return toolErr("撤回审批票据失败")
	}
	return toolOK(summarizeApproval(withdrawn))
}

var approvalSummaries = map[string]string{
	model.ApprovalStatusPending:   "申请已提交，操作尚未执行，等待人工审批",
	model.ApprovalStatusWithdrawn: "申请已撤回",
	model.ApprovalStatusRejected:  "申请已驳回",
	model.ApprovalStatusExpired:   "申请已过期",
	model.ApprovalStatusExecuting: "已批准，正在执行",
	model.ApprovalStatusSucceeded: "执行成功",
	model.ApprovalStatusFailed:    "执行失败",
}

// 自查只允许对账字段，不能让冻结参数、审批意见或领域错误进入工具输出。
func summarizeApproval(t *model.ApprovalTicket) map[string]any {
	status := t.Status
	summary, ok := approvalSummaries[status]
	if !ok {
		status, summary = "unknown", "审批状态未知"
	}
	out := map[string]any{
		"id":         t.ID,
		"requestId":  t.UUID,
		"action":     t.Action,
		"targetType": t.TargetType,
		"targetId":   t.TargetID,
		"status":     status,
		"summary":    summary,
		"createdAt":  t.CreatedAt,
		"expiresAt":  t.ExpiresAt,
	}
	if t.DecidedAt != nil {
		out["decidedAt"] = *t.DecidedAt
	}
	return out
}

// optionalString 取可选字符串参数；类型不对时显式报错（MCP 是契约面，不静默忽略）。
func optionalString(args map[string]any, key string) (string, error) {
	v, ok := args[key]
	if !ok || v == nil {
		return "", nil
	}
	s, ok := v.(string)
	if !ok {
		return "", fmt.Errorf("参数 %s 须为字符串", key)
	}
	return s, nil
}
