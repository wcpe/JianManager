package mcp

import (
	"context"
	"maps"
	"strings"

	"github.com/wcpe/JianManager/internal/controlplane/service"
)

type leaseRecoveryContextKey struct{}

func init() {
	for _, spec := range []struct{ action, description string }{
		{service.AgentActionTestLeaseStatus, "查看测试区占用、预计剩余秒数和管理员回收入口，不返回凭证。"},
		{service.AgentActionTestLeaseAcquire, "申请测试区独占租约。可由任务私有客户端通过 X-JM-Test-Lease-Recovery 请求头绑定一次性恢复凭证。保管仅返回一次的 leaseKey，不要写入日志、聊天或仓库。"},
		{service.AgentActionTestLeaseRecover, "按原实例、范围和 leaseId 恢复一次。客户端须注入申请时的任务私有请求头，禁止在聊天或参数中提供凭证。成功后旧编号和密钥失效，不延长到期时间。无法证明归属时查 test_lease_status 等待或请管理员回收。"},
		{service.AgentActionTestLeaseRenew, "在到期前续租。使用最初的实例和范围。"},
		{service.AgentActionTestLeaseRelease, "结束测试后立即释放租约。使用最初的实例和范围。"},
	} {
		props := map[string]any{"id": resourceIDProp("目标实例 ID，范围由控制面解析"), "namespaceWide": map[string]any{"type": "boolean", "description": "覆盖同一命名空间的全部测试区，用于共享入口和拓扑发布"}}
		required := []string{"id"}
		if spec.action == service.AgentActionTestLeaseAcquire || spec.action == service.AgentActionTestLeaseRenew {
			props["ttlSeconds"] = map[string]any{"type": "integer", "minimum": 60, "maximum": 7200, "default": 1800}
		}
		if spec.action == service.AgentActionTestLeaseRecover {
			props["leaseId"] = map[string]any{"type": "string", "format": "uuid", "description": "原租约公开编号"}
			required = append(required, "leaseId")
		}
		if spec.action == service.AgentActionTestLeaseRelease || spec.action == service.AgentActionTestLeaseRenew {
			props["leaseKey"] = leaseKeyProp()
			required = append(required, "leaseKey")
		}
		registerToolSpecs(toolSpec{Def: ToolDef{Name: strings.TrimPrefix(spec.action, "agent."), Description: spec.description,
			InputSchema: map[string]any{"type": "object", "properties": props, "required": required, "additionalProperties": false}}, Action: spec.action, Exec: execTestLease})
	}
}

func leaseKeyProp() map[string]any {
	return map[string]any{"type": "string", "writeOnly": true, "description": "test/dev 写操作需先用 test_lease_acquire 申请。仅传当前会话的租约凭证。"}
}

func leaseToolSchema(def ToolDef) ToolDef {
	if !leaseGuarded(def.Name) {
		return def
	}
	def.InputSchema = maps.Clone(def.InputSchema)
	props := maps.Clone(def.InputSchema["properties"].(map[string]any))
	props["leaseKey"] = leaseKeyProp()
	def.InputSchema["properties"] = props
	return def
}

func execTestLease(ctx context.Context, deps ToolDeps, p *service.AgentPrincipal, action string, args map[string]any) ToolResult {
	if deps.TestLeases == nil {
		return toolErr("TEST_LEASE_UNAVAILABLE")
	}
	op := strings.TrimPrefix(action, "agent.test_lease_")
	id, err := requireID(args)
	if err != nil {
		return toolErr("TEST_LEASE_INVALID_INPUT")
	}
	in := service.TestLeaseInput{ID: id}
	if op == "acquire" || op == "recover" {
		in.RecoveryKey, _ = ctx.Value(leaseRecoveryContextKey{}).(string)
	}
	for k, value := range args {
		switch k {
		case "id":
		case "namespaceWide":
			wide, ok := value.(bool)
			if !ok {
				return toolErr("TEST_LEASE_INVALID_INPUT")
			}
			in.NamespaceWide = wide
		case "ttlSeconds":
			ttl, err := toUint(value)
			if err != nil || ttl < 60 || ttl > 7200 || (op != "acquire" && op != "renew") {
				return toolErr("TEST_LEASE_INVALID_INPUT")
			}
			in.TTLSeconds = int(ttl)
		case "leaseId":
			if op != "recover" {
				return toolErr("TEST_LEASE_INVALID_INPUT")
			}
			in.LeaseID, _ = value.(string)
		case "leaseKey":
			if op != "renew" && op != "release" {
				return toolErr("TEST_LEASE_INVALID_INPUT")
			}
			in.Key, _ = value.(string)
		default:
			return toolErr("TEST_LEASE_INVALID_INPUT")
		}
	}
	out, err := deps.TestLeases.Manage(ctx, p, op, in)
	if err != nil {
		return toolErr(service.TestLeaseMessage(err))
	}
	return toolOK(out)
}

// 仅列影响实例、文件、代理注册或共享拓扑的操作。实例分组等纯管理元数据不占区。
func leaseGuarded(name string) bool {
	switch name {
	case "operations_advance", "instance_start", "instance_stop", "instance_restart", "instance_kill", "instance_batch",
		"instance_delete", "instance_update_config", "instance_update_tags", "instance_clone", "instance_rebuild",
		"instance_binary_upgrade", "instance_binary_rollback", "instance_send_command", "instance_snapshot_create", "instance_snapshot_rollback",
		"registration_create", "registration_delete", "file_write_text", "file_rename", "file_chmod", "file_delete", "file_rollback",
		"file_issue_transfer_ticket", "config_write_text", "config_write_fields", "config_rollback", "plugin_deploy_from_asset",
		"plugin_toggle", "plugin_delete", "probe_proxy_enroll", "probe_diagnose", "gitops_topology_apply":
		return true
	}
	return false
}

func beginToolLease(ctx context.Context, deps ToolDeps, p *service.AgentPrincipal, name, action string, args map[string]any, key string) (*service.TestLeaseClaim, error) {
	s := deps.TestLeases
	if s == nil {
		return nil, nil
	}
	if name == "node_drain" {
		id, err := requireID(args)
		if err != nil {
			return nil, service.ErrTestLeaseInput
		}
		return nil, s.CheckDrain(ctx, p, id)
	}
	if !leaseGuarded(name) {
		return nil, nil
	}
	switch name {
	case "gitops_topology_apply":
		id, err := requireUintArg(args, "manifestId")
		if err != nil || !deps.DevMode || deps.DevTopology == nil {
			return nil, service.ErrAgentForbidden
		}
		ns, _ := args["namespace"].(string)
		return s.BeginTopology(ctx, p, id, ns, key)
	case "probe_diagnose":
		tool, _ := args["tool"].(string)
		switch tool {
		case "server_status", "thread_top", "thread_dump", "thread_deadlocks", "diagnostic_bundle", "plugin_list",
			"plugin_cpu", "log_tail", "log_search", "player_lookup", "flamegraph_view", "arthas_task_status", "arthas_task_output":
			return nil, nil
		}
	case "file_issue_transfer_ticket":
		if args["direction"] == service.AgentTransferDirectionDownload {
			return nil, nil
		}
	}
	var ids []uint
	switch name {
	case "operations_advance":
		oid, a := requireUintArg(args, "operationId")
		id, b := requireID(args)
		if a != nil || b != nil || p == nil || p.TokenID == 0 || deps.ReleaseDesk == nil {
			return nil, service.ErrTestLeaseInput
		}
		v, e := deps.ReleaseDesk.OperationScope(ctx, p.ActAsUserID, oid)
		if e != nil || v.TargetID != id || v.AgentToken != p.TokenID || !v.Delegated || v.OwnerID != p.ActAsUserID {
			return nil, service.ErrAgentForbidden
		}
		for _, m := range v.Members {
			ids = append(ids, m.ID)
		}
	case "instance_snapshot_rollback":
		sid, err := requireUintArg(args, "snapshotId")
		if err != nil || deps.Snapshot == nil {
			return nil, service.ErrTestLeaseInput
		}
		snap, err := deps.Snapshot.GetByID(sid)
		if err != nil {
			return nil, service.ErrAgentForbidden
		}
		ids = []uint{snap.InstanceID}
	case "instance_batch":
		ids = approvalTargetIDs(name, args)
	default:
		id, err := requireID(args)
		if err != nil {
			return nil, service.ErrTestLeaseInput
		}
		ids = []uint{id}
		if name == "registration_create" {
			backend, err := requireUintArg(args, "backendId")
			if err != nil {
				return nil, service.ErrTestLeaseInput
			}
			ids = append(ids, backend)
		}
	}
	return s.Begin(ctx, p, action, ids, key)
}
