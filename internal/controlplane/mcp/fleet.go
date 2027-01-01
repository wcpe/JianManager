package mcp

import (
	"bytes"
	"context"
	"encoding/json"

	"github.com/wcpe/JianManager/internal/controlplane/service"
)

func init() {
	for _, item := range []struct {
		name, action, description string
		props                     map[string]any
		required                  []string
	}{
		{"gitops_fleet_status", service.AgentActionFleetStatus, "读取本人可见的分批位置、节点、各子单运行回执是否有效和 Git 来源修订，不返回文件正文。", map[string]any{"waveId": resourceIDProp("批次编号")}, nil},
		{"gitops_verified_proof", service.AgentActionFleetProof, "获取本人已验收且未回退的 test 或 staging 发布单签名回执。", map[string]any{"orderId": resourceIDProp("已验证单号")}, []string{"orderId"}},
		{"gitops_fleet_prepare", service.AgentActionFleetPrepare, "从固定 Git 提交或上阶段签名回执创建候选。只创建待审单。审批、预约与确认执行在 Web 完成。", map[string]any{
			"targets":        map[string]any{"type": "array", "items": resourceIDProp("实例编号"), "minItems": 1, "maxItems": 32, "uniqueItems": true},
			"size":           map[string]any{"type": "integer", "minimum": 1, "maximum": 10},
			"commit":         stringProp("test 的已同步主线完整提交号"),
			"sourceRevision": resourceIDProp("test 配置源绑定修订"),
			"paths":          map[string]any{"type": "array", "items": stringProp("实例相对路径"), "maxItems": 256},
			"proof":          map[string]any{"type": "object", "description": "受信的上一阶段验收回执"},
			"spread":         map[string]any{"type": "boolean"},
		}, []string{"targets"}},
	} {
		props := item.props
		props["id"] = resourceIDProp("首个授权目标")
		registerToolSpecs(toolSpec{Def: ToolDef{Name: item.name, Description: item.description, InputSchema: map[string]any{
			"type": "object", "properties": props, "required": append([]string{"id"}, item.required...), "additionalProperties": false,
		}}, Action: item.action, Exec: fleetTool})
	}
}
func fleetTool(ctx context.Context, deps ToolDeps, p *service.AgentPrincipal, action string, args map[string]any) ToolResult {
	id, err := requireID(args)
	s := deps.ReleaseDesk
	if err != nil || p == nil || p.ActAsUserID == 0 || deps.Agent == nil || s == nil {
		return toolErr("UNAVAILABLE")
	}
	actor := p.ActAsUserID
	allowed := func(n uint) bool { _, _, err := deps.Agent.AuthorizeInstanceAction(p, action, n); return err == nil }
	if !allowed(id) {
		return toolErr("FORBIDDEN")
	}
	visible := func(w service.WaveDetail) bool {
		if len(w.Orders) == 0 || w.Orders[0].InstanceID != id {
			return false
		}
		for _, o := range w.Orders {
			if !allowed(o.InstanceID) {
				return false
			}
		}
		return true
	}
	switch action {
	case service.AgentActionFleetStatus:
		wid, e := optionalUintArg(args, "waveId")
		if e != nil {
			return toolErr("INVALID_REQUEST")
		}
		v, e := s.SourceView(ctx)
		if e != nil {
			return toolErr("UNAVAILABLE")
		}
		if wid == 0 {
			return toolOK(v)
		}
		w, e := s.Wave(ctx, actor, wid)
		if e != nil || !visible(w) {
			return toolErr("FORBIDDEN")
		}
		rows := make([]map[string]any, 0, len(w.Orders))
		for idx, o := range w.Orders {
			rows = append(rows, map[string]any{"id": o.ID, "target": o.InstanceID, "nodeId": w.Nodes[idx], "state": o.State, "verified": o.State == "verified" && o.VerifiedAt != nil && len(o.Receipt) == 64})
		}
		return toolOK(map[string]any{"waveId": w.ID, "state": w.State, "source": v, "position": w.Position, "runAt": w.RunAt, "orders": rows})
	case service.AgentActionFleetProof:
		n, e := requireUintArg(args, "orderId")
		if e != nil {
			return toolErr("INVALID_REQUEST")
		}
		order, e := s.Detail(ctx, actor, n)
		if e != nil || order.InstanceID != id || order.OwnerID != actor {
			return toolErr("FORBIDDEN")
		}
		if order.WaveID != 0 {
			w, err := s.Wave(ctx, actor, order.WaveID)
			if err != nil {
				return toolErr("FORBIDDEN")
			}
			for _, child := range w.Orders {
				if !allowed(child.InstanceID) {
					return toolErr("FORBIDDEN")
				}
			}
		}
		proof, e := s.ExportProof(ctx, actor, n)
		if e != nil {
			return toolErr("PROOF_UNAVAILABLE")
		}
		return toolOK(proof)
	case service.AgentActionFleetPrepare:
		var req struct {
			ID             uint               `json:"id"`
			Targets        []uint             `json:"targets"`
			Commit         string             `json:"commit"`
			SourceRevision uint64             `json:"sourceRevision"`
			Paths          []string           `json:"paths"`
			Size           int                `json:"size"`
			Spread         bool               `json:"spread"`
			Proof          *service.TestProof `json:"proof"`
		}
		raw, e := json.Marshal(args)
		d := json.NewDecoder(bytes.NewReader(raw))
		d.DisallowUnknownFields()
		if e != nil || len(raw) > 300<<10 || d.Decode(&req) != nil || len(req.Targets) == 0 || len(req.Targets) > 32 || id != req.Targets[0] {
			return toolErr("INVALID_REQUEST")
		}
		for _, n := range req.Targets {
			if !allowed(n) {
				return toolErr("FORBIDDEN")
			}
		}
		kind := "test"
		if req.Proof != nil {
			if len(req.Paths) > 0 || req.Commit != "" || req.SourceRevision != 0 {
				return toolErr("INVALID_REQUEST")
			}
			kind = "promote"
		} else if len(req.Paths) == 0 {
			return toolErr("INVALID_REQUEST")
		}
		const reason = "GitOps rollout request"
		if len(req.Targets) == 1 {
			o, e := s.Request(ctx, actor, service.DeskRequest{Kind: kind, Reason: reason, Target: id, Paths: req.Paths, Commit: req.Commit, SourceRevision: req.SourceRevision, Proof: req.Proof})
			if e != nil {
				return toolErr("REQUEST_BLOCKED")
			}
			return toolOK(map[string]any{"orderId": o.ID, "state": o.State})
		}
		if req.Size == 0 {
			req.Size = 1
		}
		w, e := s.PrepareWave(ctx, actor, service.WaveRequest{Kind: kind, Reason: reason, Targets: req.Targets, Size: req.Size, Spread: req.Spread, Paths: req.Paths, Commit: req.Commit, SourceRevision: req.SourceRevision, Proof: req.Proof})
		if e != nil {
			return toolErr("REQUEST_BLOCKED")
		}
		return toolOK(map[string]any{"waveId": w.ID, "state": w.State, "count": len(w.Orders)})
	}
	return toolErr("UNAVAILABLE")
}
