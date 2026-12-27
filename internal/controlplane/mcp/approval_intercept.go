package mcp

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/service"
)

// 审批拦截的 MCP 侧接线。
//
// 放在 mcp 包而不是 service 包，是因为它需要 `p *service.AgentPrincipal` 与
// 工具名→action 的映射，而这两样只有 mcp 包有；判定逻辑本身在
// `service.ApprovalService.InterceptForApproval`，本文件只负责「收集上下文 + 转成 ToolResult」。

// init 把工具名→action 解析器注入 service 包。
//
// 为什么用注入：`mcp` 已 import `service`，反向 import 会成环。
// 注入也顺带明确了「工具目录的真源是 mcp 包」这件事——
// service 侧不应自己维护一份工具名列表，否则两份迟早漂移。
func init() {
	service.SetApprovalToolActionResolver(toolActionByName)
}

// interceptApproval 判定并（必要时）拦截一次 MCP 工具调用。
//
// 返回 (blocked, result)：blocked=true 时调用方**必须直接返回 result**，
// 不得继续执行工具——这是「零副作用」的落点。
func interceptApproval(
	ctx context.Context, deps ToolDeps, p *service.AgentPrincipal,
	name, action string, args map[string]any,
) (bool, ToolResult) {
	// 仅工具单测旁路拦截，验证工具自身的最终授权与确认。
	if approvalInterceptBypass {
		return false, ToolResult{}
	}

	operation := service.ActionOperationOf(name)
	req, classifyErr := service.ClassifyApprovalRequirement(name, isWriteOperation(operation))
	if classifyErr != nil {
		return true, toolErr(classifyErr.Error())
	}
	if !req.Required {
		// 不需审：交给既有路径（精确确认 / 低风险可逆）。
		return false, ToolResult{}
	}

	if !deps.DevMode && deps.Approval == nil {
		return true, toolErr("审批服务未装配，该高危操作已被拒绝（失败关闭）")
	}

	// 开发模式只跳过出票。危险操作与批准回放共用授权、目标解析及确认校验，
	// 通过后仍走原工具的最终守卫；尤其不能把快照或确认字段当作实例编号。
	validator := service.ApprovalAdapterDeps{
		Agent: deps.Agent, Instance: deps.Instance, Node: deps.Node, File: deps.File, Snapshot: deps.Snapshot,
	}
	confirmed, err := validator.CheckApprovalConfirmation(p, action, args)
	if err != nil {
		return true, toolForbidden(err)
	}
	if deps.DevMode {
		return false, ToolResult{}
	}

	var targetType, targetID string
	var evidence map[string]any
	if confirmed != nil {
		// 批准回放必须能重建令牌或委托身份，不得以批准人替代申请人。
		if p.TokenID == 0 && p.ActAsUserID == 0 {
			return true, toolForbidden(service.ErrAgentForbidden)
		}
		targetType, targetID, evidence = confirmed.TargetType, confirmed.TargetID, confirmed.Evidence
	} else if needsTarget(name) {
		targetType, targetID = toolTargetByName(name, args)
		id, ok := approvalTargetID(name, args)
		if !ok {
			return true, toolErr("缺少有效的目标 id 参数（未提交审批）")
		}
		if _, authErr := service.Authorize(p, action, targetForApproval(deps, action, id)); authErr != nil {
			return true, toolForbidden(authErr)
		}
		// 批量工具的目标是多个：只校「代表 id」等于给越权开了口子。
		//
		// 具体风险：票据里存的是完整 args（含全部 ids），而执行器
		// （approval_adapters.go）逐台调 Instance.Start/Stop 且**不再校验 scope**。
		// 若只校首个 id，Agent 拿 scope={3} 提交 ids=[3,999] 就能出票，
		// 批准人以为只停一个，实际停两个——正是上面那段注释要堵的事
		// （「批准人不该被安排成提权的最后一步」）。
		//
		// 因此这里对**每一个**目标 id 都过一遍授权；任一个不过就整体拒绝、不出票。
		// 与 execInstanceBatch 的「逐一过 scope，任一越界整体拒绝」保持同一语义，
		// 避免出现「工具自己拦了但审批先放了」的两套标准。
		for _, tid := range approvalTargetIDs(name, args) {
			if _, authErr := service.Authorize(p, action, targetForApproval(deps, action, tid)); authErr != nil {
				return true, toolForbidden(authErr)
			}
		}
		evidence = service.CaptureTargetSnapshot(deps.Instance, deps.Node, targetType, targetID)
	}

	// 申请人：优先取 principal 自带的“代表哪个用户”（助手委托身份），
	// 其次才回退到 Token 归属（Agent Token 场景）。
	//
	// 【为何不能只靠 TokenID】助手派生的 principal 没有 Token（不为人类用户签发
	// jmat_），TokenID 恒为 0 → tokenOwnerUserID 直接返回 0 → 票据 applicant_user_id=0。
	// 后果不是“显示不好看”，而是实质错误：
	//   ① 幂等部分唯一索引含 applicant_user_id，于是**不同用户**经助手触发的
	//      同 action + 同目标 + 同参数写操作会互相命中同一张票并被回读；
	//   ② own.* 接口按 applicant 过滤，真申请人看不到自己的申请，也无法 withdraw。
	applicantUserID := p.ActAsUserID
	if applicantUserID == 0 {
		applicantUserID = tokenOwnerUserID(deps, p.TokenID)
	}
	// tokenID 只在真有 Token 时落库；助手场景留空，避免造出“Token 0”这种假引用。
	tokenID := ""
	if p.TokenID != 0 {
		tokenID = fmt.Sprintf("%d", p.TokenID)
	}

	res := deps.Approval.InterceptForApproval(service.ApprovalInterceptParams{
		ToolName:        name,
		Action:          action,
		Operation:       operation,
		TargetType:      targetType,
		TargetID:        targetID,
		Payload:         args,
		Evidence:        evidence,
		ApplicantUserID: applicantUserID,
		ApplicantKind:   model.ApprovalApplicantAgent,
		TokenID:         tokenID,
		// 委托身份（助手链）必须拿到真实用户：拿不到就是 principal 派生 bug，
		// 宁可直接拒绝也别落一张无主票。真实 Token 链允许归属未知。
		RequireApplicant: p.ActAsUserID != 0,
	})
	if !res.Blocked {
		return false, ToolResult{}
	}
	if res.Err != nil {
		return true, toolErr(res.Message)
	}
	return true, awaitingApproval(p, name, req.Reason, res)
}

func toolApprovalPolicy(name, mode, reason string, devMode bool) map[string]any {
	return map[string]any{"scope": "jianmanager.mcp", "tool": name, "mode": mode, "devMode": devMode, "reason": reason}
}

// awaitingApproval 只给原令牌列出当前可发现且可调用的操作。列表不带待审过滤，以便看到最终执行结果。
func awaitingApproval(p *service.AgentPrincipal, name, reason string, res service.ApprovalInterceptResult) ToolResult {
	steps := map[string]map[string]any{}
	message := res.Message + "本次适用 JianManager MCP 人工审批策略（server.dev_mode=false），仅针对当前工具，不改变外部服务的审批规则。"
	if _, ok := approvalTokenScope(p); ok {
		for _, spec := range approvalToolSpecs {
			if _, err := service.CanDiscover(p, spec.Action); err != nil {
				continue
			}
			if _, err := service.Authorize(p, spec.Action, service.AgentTrustedTarget{}); err != nil {
				continue
			}
			args := map[string]any{"id": res.TicketID}
			switch spec.Action {
			case service.AgentActionApprovalGet:
				message += fmt.Sprintf("用 approval_get({\"id\":%d}) 查询本票。", res.TicketID)
			case service.AgentActionApprovalList:
				args = map[string]any{}
				message += "用 approval_list({}) 查看本令牌的申请。"
			case service.AgentActionApprovalWithdraw:
				message += fmt.Sprintf("仅本令牌可在票据待审且未过期时用 approval_withdraw({\"id\":%d}) 撤回。", res.TicketID)
			default:
				continue
			}
			steps[spec.Def.Name] = args
		}
	}
	_, canWithdraw := steps["approval_withdraw"]
	if len(steps) == 0 {
		message += "当前调用身份无法使用票据自查工具，请由申请人或有查阅权限的人员在审批中心凭票号核对。"
	}
	if !canWithdraw {
		message += "当前客户端不可撤回。"
	}
	return toolOK(map[string]any{
		"status": "awaiting_approval", "requestId": res.RequestID, "ticketId": res.TicketID, "message": message,
		"executed": false, "expiresAt": res.ExpiresAt, "policy": toolApprovalPolicy(name, "manual", reason, false),
		"nextSteps": steps, "canWithdraw": canWithdraw,
	})
}

// isWriteOperation 操作类型是否为写/破坏性。
func isWriteOperation(op string) bool {
	return op == service.AgentOperationWrite || op == service.AgentOperationDestructive
}

// approvalInterceptBypass 仅供测试置位（见 interceptApproval 内的说明）。
var approvalInterceptBypass bool

// targetForApproval 按 action 的资源类型构造授权目标。
//
// 只填 id：本层无法把 uuid 解析成实例归属（那需要查库），
// 因此这里做的是「同类型 id 的 scope 判定」这一层；更精确的归属解析
// 由工具内部与执行器负责。
// targetForApproval 按 action 的资源类型构造**用于授权判定**的可信目标。
//
// 实例类必须带上 NodeID，否则 V2 的「节点 scope 继承实例」永远判不出来：
// principalCanAccessInstance 只在 `nodeID != 0` 时才会去匹配 ScopedNodeIDs，
// 拿不到归属就只剩「实例 id 显式在 scope 里」这一条路 —— 于是给节点签发的
// V2 Token 会对该节点上的每个实例都被判越权，所有实例类高危 action 的审批申请
// 在出票前就被拒绝（表现为笼统的「能力/scope 不足」）。
//
// 归属由 `ResolveInstanceTarget` 从库里解析（与工具内部授权用的是同一条解析路径），
// 解析失败时退回只带 InstanceID：宁可多判一次越权，也不把未知归属当成有权限。
// targetForApproval 按 action 的资源类型解析**用于授权判定**的可信目标。
//
// ## 为什么必须按类型分派（而不是「非 node 一律当实例」）
//
// `id` 参数的语义随工具而变：实例类工具是实例 id，**Bot 类工具是 Bot 的 id**。
// 此前这里把非 node 的目标一律传给 `ResolveInstanceTarget`，于是 Bot 类动作
// （`bot_send_command` 等）拿 Bot id 去查实例：
//   - 该 id 恰好也存在同名实例时**碰巧通过**——正是这一点让缺陷长期没暴露
//     （测试与演示环境里 bot.id 与 instance.id 常常都是 1）；
//   - 不同时解析失败，回退成 `{InstanceID: botID}`，再被判越权，对外只剩
//     笼统的「能力/scope 不足」。平台管理员在自己完全可访问的实例上发一条 Bot 命令
//     也会被拒，而错误信息完全不指向真实原因。
func targetForApproval(deps ToolDeps, action string, id uint) service.AgentTrustedTarget {
	d, ok := service.DescribeAgentAction(action)
	if !ok {
		return service.AgentTrustedTarget{}
	}
	switch d.ResourceType {
	case service.AgentResourceNode:
		// 节点类：目标就是节点 id。
		return service.AgentTrustedTarget{NodeID: id}
	case service.AgentResourceBot, service.AgentResourceBotRun:
		// Bot 类：从 Bot 记录解析它所属的实例与节点。
		if deps.Agent != nil {
			if target, _, err := deps.Agent.ResolveBotTarget(id); err == nil {
				return target
			}
		}
		// 解析不出来就**不给任何可用目标**（空目标在下游必然被判越权）。
		// 不能退化成 `{InstanceID: id}`——那等于把 bot id 当实例 id 蒙一次。
		return service.AgentTrustedTarget{}
	default:
		if deps.Agent != nil {
			if target, _, err := deps.Agent.ResolveInstanceTarget(id); err == nil {
				return target
			}
		}
		return service.AgentTrustedTarget{InstanceID: id}
	}
}

// needsTarget 该工具是否需要 `id` 参数。
//
// 依据 catalog 的 ResourceType：`none` 表示无资源目标（如 whoami），
// 其余（instance / node）都需要 id。与 `toolTargetByName` 用同一份元数据，
// 不另写一套判断——两处漂移会出现「拦截时认为需要 id、工具自己不认」的错配。
func needsTarget(name string) bool {
	action, ok := toolActionByName(name)
	if !ok {
		return false
	}
	d, ok := service.DescribeAgentAction(action)
	if !ok {
		return false
	}
	return d.ResourceType != service.AgentResourceNone && d.ResourceType != ""
}

// tokenOwnerUserID 查 Token 归属用户（审批申请人）。
//
// 查不到时返回 0：审批仍会落票，但申请人显示为「未知」——
// 这比「因为查不到归属就放行」安全得多。
func tokenOwnerUserID(deps ToolDeps, tokenID uint) uint {
	if deps.Agent == nil || tokenID == 0 {
		return 0
	}
	return deps.Agent.TokenOwnerUserID(tokenID)
}

// DangerousToolNames 返回「按名字看起来会造成不可逆后果」的写类工具名（升序）。
//
// 用途只有一个：**测试用它来比对审批登记表**（`TestRegistryCoversAllDangerousTools`）。
// 这样新增一个 `xxx_delete` / `xxx_rollback` 工具时，如果没进审批名单，
// 测试会红——把「漏登记」从运行期静默放行，变成 CI 阶段的确定性失败。
//
// 判据是**名字词根**而不是完整列表：手写完整列表会随新工具漂移，
// 而这正是要防的事。词根覆盖不到的（如 `send_command` 的语义）由显式白名单补。
func DangerousToolNames() []string {
	roots := []string{
		"delete", "remove", "destroy", "purge", "rollback", "restore", "kill",
		"upgrade", "downgrade", "provision", "send_command", "transfer",
		"write", "issue", "update_config", "archive", "permanent_delete",
		// 聚合型写操作（新增）：这些名字不含传统危险词根，但效果等价于批量停服。
		// 词根匹配天生对「语义危险但命名温和」的工具失效——补词根是让门禁能继续
		// 抓到**未来**同类工具，而不只是给已发现的三个补名单。
		"drain", "batch", "maintenance",
	}
	var out []string
	for _, spec := range allToolSpecs {
		name := spec.Def.Name
		for _, root := range roots {
			if strings.Contains(name, root) {
				out = append(out, name)
				break
			}
		}
	}
	sort.Strings(out)
	return out
}

// WithApprovalBypassForTest 在测试中临时绕过审批拦截（返回恢复函数）。
//
// 只在 `_test.go` 里被调用；生产代码无法触达（未导出给 mcp 包外，
// 且没有任何 HTTP/工具入口能改变它）。
func WithApprovalBypassForTest(t interface{ Cleanup(func()) }) func() {
	prev := approvalInterceptBypass
	approvalInterceptBypass = true
	restore := func() { approvalInterceptBypass = prev }
	t.Cleanup(restore)
	return restore
}

// approvalTargetID 只从请求取代表编号。快照编号可用于流水，不能直接作为实例授权目标。
func approvalTargetID(name string, args map[string]any) (uint, bool) {
	ids := approvalTargetIDs(name, args)
	if len(ids) == 0 {
		return 0, false
	}
	return ids[0], true
}

// approvalTargetIDs 返回**全部**需受 scope 校验的目标 id（主体在前）。
//
// 与 approvalTargetID 的关系：前者是「一个代表 id」（票据目标、流水记录用它），
// 本函数是「所有要校验的 id」（授权用它）。两者不能混：
//   - 票据/流水只需要一个目标用于展示与幂等键；
//   - 授权必须覆盖全集，否则批量工具只校首台就能绕过（详见调用处注释）。
//
// 非批量工具恒返回单元素（或空），因此单目标工具的授权行为与以前完全一致。
func approvalTargetIDs(name string, args map[string]any) []uint {
	if args == nil {
		return nil
	}
	// 流水不查库，只能采信快照参数本身；其它编号及确认要素都不是目标。
	if name == "instance_snapshot_rollback" {
		id, err := requireUintArg(args, "snapshotId")
		if err != nil {
			return nil
		}
		return []uint{id}
	}
	// instance_batch 的资源目标语义是整个 ids 数组。必须在通用标量 id 解析之前处理：
	// MCP 调用方可以附加 schema 未声明的 id 字段，若先取它就能用 scope 内 id 掩盖 ids 中的越权目标。
	// 数组必须完整、非空、正整数且无重复；审批出票前不替调用方静默修正目标列表。
	if name == "instance_batch" {
		ids, err := toUintSlice(args["ids"])
		if err != nil || len(ids) == 0 {
			return nil
		}
		seen := make(map[uint]struct{}, len(ids))
		for _, id := range ids {
			if id == 0 {
				return nil
			}
			if _, ok := seen[id]; ok {
				return nil
			}
			seen[id] = struct{}{}
		}
		return ids
	}
	// 标量 id：绝大多数非批量工具走这条。
	if id, err := toUint(args["id"]); err == nil && id != 0 {
		return []uint{id}
	}
	spec, ok := findToolSpec(name)
	if !ok {
		return nil
	}
	// 按 schema 属性名稳定取值（map 遍历无序，排序后取，保证同一请求结果确定）。
	names := make([]string, 0, 4)
	if props, ok := spec.Def.InputSchema["properties"].(map[string]any); ok {
		for k := range props {
			lower := strings.ToLower(k)
			if lower == "id" || !strings.HasSuffix(lower, "id") {
				continue
			}
			names = append(names, k)
		}
	}
	sort.Strings(names)
	for _, k := range names {
		if id, err := toUint(args[k]); err == nil && id != 0 {
			return []uint{id}
		}
	}
	return nil
}
