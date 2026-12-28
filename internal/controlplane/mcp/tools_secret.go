package mcp

import (
	"github.com/wcpe/JianManager/internal/controlplane/service"
)

// secretToolSpecs 密钥域工具：普通列表只回元数据；一次性揭示需独立权限与审批。
var secretToolSpecs = []toolSpec{
	{
		Def: ToolDef{
			Name:        "secret_metadata_list",
			Description: "列出密钥引用元数据（不含明文、哈希或密文）",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"id":        resourceIDProp("实例 ID（用于范围校验）"),
					"channelId": stringProp("可选：仅列指定受控频道的密钥"),
				},
				"required": []string{"id"},
			},
		},
		Action: service.AgentActionSecretMetadataList,
	},
	{
		Def: ToolDef{
			Name:        "secret_reveal",
			Description: "申请一次性密钥揭示凭据（短 TTL，不含明文；需独立权限与审批/确认）",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"id":               resourceIDProp("实例 ID"),
					"secretRef":        stringProp("受控密钥引用，形如 pull-key/<channelId>/<keyId>"),
					"confirmSecretRef": stringProp("再次输入与 secretRef 完全一致的引用以确认揭示"),
					"reason":           stringProp("揭示原因"),
					"idempotencyKey":   stringProp("同一 Token/实例/密钥请求的幂等键"),
				},
				"required": []string{"id", "secretRef", "confirmSecretRef", "reason", "idempotencyKey"},
			},
		},
		Action: service.AgentActionSecretReveal,
	},
	{
		Def: ToolDef{
			Name:        "secret_reveal_consume",
			Description: "消费一次性密钥揭示凭据（仅原 Token 主体一次成功；明文只返回本次）",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"id":       resourceIDProp("实例 ID"),
					"revealId": stringProp("secret_reveal 返回的一次性揭示凭据"),
				},
				"required": []string{"id", "revealId"},
			},
		},
		Action: service.AgentActionSecretRevealConsume,
	},
}

// callSecretTool 分发密钥域工具；未命中返回 false。
func callSecretTool(deps ToolDeps, p *service.AgentPrincipal, name, action string, args map[string]any) (ToolResult, bool) {
	switch name {
	case "secret_metadata_list":
		return callSecretMetadataList(deps, p, action, args), true
	case "secret_reveal":
		return callSecretReveal(deps, p, action, args), true
	case "secret_reveal_consume":
		return callSecretRevealConsume(deps, p, action, args), true
	default:
		return ToolResult{}, false
	}
}

func callSecretMetadataList(deps ToolDeps, p *service.AgentPrincipal, action string, args map[string]any) ToolResult {
	id, denied := authorizeInstanceTool(deps, p, action, args)
	if denied != nil {
		return *denied
	}
	if deps.Secret == nil {
		return toolErr("密钥服务不可用")
	}
	channelID, err := optionalStringArg(args, "channelId")
	if err != nil {
		return toolErr(err.Error())
	}
	if channelID != "" && !validChannelSlug(channelID) {
		return toolErr("非法频道标识")
	}
	items, lerr := deps.Secret.MetadataList(id, channelID)
	if lerr != nil {
		return toolErr(lerr.Error())
	}
	return toolOK(map[string]any{"items": items})
}

func callSecretReveal(deps ToolDeps, p *service.AgentPrincipal, action string, args map[string]any) ToolResult {
	id, denied := authorizeInstanceTool(deps, p, action, args)
	if denied != nil {
		return *denied
	}
	ref, err := requireStringArg(args, "secretRef")
	if err != nil {
		return toolErr(err.Error())
	}
	if _, _, ok := service.ParseSecretRef(ref); !ok {
		return toolErr(service.ErrSecretRefInvalid.Error())
	}
	confirm, err := optionalStringArg(args, "confirmSecretRef")
	if err != nil {
		return toolErr(err.Error())
	}
	if cerr := requireExactConfirm("confirmSecretRef", ref, confirm); cerr != nil {
		return toolErr(cerr.Error())
	}
	reason, err := requireStringArg(args, "reason")
	if err != nil {
		return toolErr(err.Error())
	}
	idempotencyKey, err := requireStringArg(args, "idempotencyKey")
	if err != nil {
		return toolErr(err.Error())
	}
	if deps.Secret == nil {
		return toolErr("密钥服务不可用")
	}
	result, rerr := deps.Secret.RequestReveal(p, id, ref, reason, idempotencyKey)
	if rerr != nil {
		return toolErr(rerr.Error())
	}
	return toolOK(result)
}

func callSecretRevealConsume(deps ToolDeps, p *service.AgentPrincipal, action string, args map[string]any) ToolResult {
	id, denied := authorizeInstanceTool(deps, p, action, args)
	if denied != nil {
		return *denied
	}
	revealID, err := requireStringArg(args, "revealId")
	if err != nil {
		return toolErr(err.Error())
	}
	if deps.Secret == nil {
		return toolErr("密钥服务不可用")
	}
	result, cerr := deps.Secret.Consume(p, id, revealID)
	if cerr != nil {
		return toolErr(cerr.Error())
	}
	return toolOK(result)
}

func validChannelSlug(v string) bool {
	if len(v) == 0 || len(v) > 64 {
		return false
	}
	for _, c := range v {
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '_') {
			return false
		}
	}
	return true
}
