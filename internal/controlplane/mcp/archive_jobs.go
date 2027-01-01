package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"

	"github.com/wcpe/JianManager/internal/controlplane/service"
)

func init() {
	for _, entry := range []struct{ name, action string }{{"archive_status", service.AgentActionArchiveStatus}, {"archive_preview", service.AgentActionArchivePreview}, {"archive_request", service.AgentActionArchiveRequest}} {
		d, _ := service.DescribeAgentAction(entry.action)
		props := map[string]any{"archiveId": resourceIDProp("本人已注销的退役单号")}
		required := []string{"archiveId"}
		if entry.action != service.AgentActionArchiveStatus {
			props["kind"] = map[string]any{"type": "string", "enum": []string{"copy", "verify", "rebuild"}}
			props["source"] = resourceIDProp("持有已验证归档的节点编号")
			props["destination"] = resourceIDProp("复制时填目标节点，其余与来源相同")
			props["name"] = stringProp("重建后的新测试实例名")
			props["jdkId"] = resourceIDProp("重建时选定的目标节点 JDK")
			props["reason"] = stringProp("变更原因")
			required = append(required, "kind", "source", "destination", "reason")
			if entry.action == service.AgentActionArchiveRequest {
				props["digest"] = stringProp("预检摘要")
				required = append(required, "digest")
			}
		}
		registerToolSpecs(toolSpec{Def: ToolDef{Name: entry.name, Description: d.Summary, InputSchema: map[string]any{"type": "object", "properties": props, "required": required, "additionalProperties": false}}, Action: entry.action, Exec: archiveTool})
	}
}
func archiveTool(ctx context.Context, deps ToolDeps, p *service.AgentPrincipal, action string, args map[string]any) ToolResult {
	s := deps.ReleaseDesk
	if s == nil || deps.Agent == nil || p == nil || p.TokenID == 0 || p.ActAsUserID == 0 {
		return toolErr("FORBIDDEN")
	}
	var in service.ArchiveInput
	raw, _ := json.Marshal(args)
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&in) != nil || in.ArchiveID == 0 || in.Acknowledge || in.Confirmation != "" || in.Revision != 0 {
		return toolErr("INVALID_REQUEST")
	}
	actor := p.ActAsUserID
	allowed := func(n uint) bool { _, e := deps.Agent.AuthorizeNodeAction(p, action, n); return n > 0 && e == nil }
	locations, e := s.ArchiveLocations(ctx, actor, in.ArchiveID)
	if e != nil || len(locations) == 0 {
		return toolErr("FORBIDDEN")
	}
	for _, n := range locations {
		if !allowed(n) {
			return toolErr("FORBIDDEN")
		}
	}
	project := func(v service.ArchiveJobView) map[string]any {
		return map[string]any{"id": v.ID, "archiveId": v.ArchiveID, "kind": v.Kind, "state": v.State, "source": v.Source, "destination": v.Destination, "revision": v.Revision, "files": v.Files, "instanceId": v.InstanceID}
	}
	if action == service.AgentActionArchiveStatus {
		if len(args) != 1 {
			return toolErr("INVALID_REQUEST")
		}
		jobs, err := s.ArchiveJobs(ctx, actor)
		if err != nil {
			return toolErr("UNAVAILABLE")
		}
		rows := []map[string]any{}
		for _, j := range jobs {
			if j.OwnerID == actor && j.ArchiveID == in.ArchiveID && allowed(j.Source) && allowed(j.Destination) {
				rows = append(rows, project(j))
			}
		}
		return toolOK(map[string]any{"locations": locations, "jobs": rows})
	}
	if !allowed(in.Source) || !allowed(in.Destination) || !slices.Contains([]string{"verify", "copy", "rebuild"}, in.Kind) {
		return toolErr("FORBIDDEN")
	}
	in.TokenID = p.TokenID
	v, err := s.PlanArchive(ctx, actor, in, action == service.AgentActionArchiveRequest)
	if err != nil {
		return toolErr("ARCHIVE_BLOCKED")
	}
	out := project(v)
	out["digest"] = v.Digest
	return toolOK(out)
}
