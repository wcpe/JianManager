package mcp

import (
	"github.com/wcpe/JianManager/internal/controlplane/privateaccess"
	"github.com/wcpe/JianManager/internal/controlplane/service"
	"slices"
)

// DeferredAllowed is evaluated after the approval queue has released its
// lock, immediately before starting the adapter or taking over a proposal.
func DeferredAllowed(m *privateaccess.Manager, user, token uint, env, tool string) bool {
	if m == nil || m.MCPMode() == "" {
		return m.AllowsWrite(user, token, env)
	}
	action, ok := toolActionByName(tool)
	return ok && m.AllowsWrite(user, token, env) && policyAllows(m, action)
}

func policyAllows(p *privateaccess.Manager, action string) bool {
	if p == nil {
		return action != service.AgentActionOpsAdvance
	}
	mode := p.MCPMode()
	if action == service.AgentActionOpsAdvance && mode != privateaccess.Controlled {
		return false
	}
	if mode == "" {
		return true
	}
	if slices.ContainsFunc(p.Policy().BlockedTools, func(name string) bool { a, exists := toolActionByName(name); return exists && a == action }) {
		return false
	}
	if p.BlockEgress() || mode == privateaccess.Summary {
		return action == service.AgentActionMaintenanceStatus || action == service.AgentActionReleaseStatus || action == service.AgentActionGetInstanceMetrics
	}
	d, ok := service.DescribeAgentAction(action)
	policy := p.Policy()
	if policy.DenySensitive && d.OutputClass == "sensitive" {
		return false
	}

	if d.OutputClass == "credential" && action != service.AgentActionTestLeaseAcquire && action != service.AgentActionTestLeaseRecover {
		return false
	}
	return ok && (mode == privateaccess.Controlled || mode == privateaccess.ReadOnly && d.IsReadOnly())
}

type AccessTool struct {
	Page        string `json:"page"`
	Capability  string `json:"capability"`
	Restriction string `json:"restriction,omitempty"`
	Handoff     string `json:"handoff,omitempty"`
	Description string `json:"description"`

	Name      string `json:"name"`
	Operation string `json:"operation"`
	Scope     string `json:"scope"`
	Approval  string `json:"approval"`
	Risk      string `json:"risk"`
	Output    string `json:"output"`
	Allowed   bool   `json:"allowed"`
}

// PolicyCatalog is an administrative inventory. Client discovery additionally
// requires the principal's capability and resource grants.
func PolicyCatalog(manager *privateaccess.Manager, devTopology bool) []AccessTool {
	rows := make([]AccessTool, 0, len(allToolSpecs))
	for _, spec := range allToolSpecs {
		d, ok := service.DescribeAgentAction(spec.Action)
		if !ok {
			continue
		}
		enabled := policyAllows(manager, spec.Action)
		if manager != nil && len(manager.Policy().Frozen) > 0 && spec.Action == service.AgentActionOpsAdvance {
			enabled = false
		}
		if spec.Action == service.AgentActionGitOpsTopologyPreview || spec.Action == service.AgentActionGitOpsTopologyApply {
			enabled = enabled && devTopology
		}
		r := AccessTool{Name: spec.Def.Name, Page: operationPages[spec.Def.Name], Capability: d.V2Capability, Operation: d.Operation, Scope: d.ResourceType, Approval: d.ApprovalMode, Risk: d.RiskLevel, Output: d.OutputClass, Allowed: enabled, Description: d.Summary}
		if !enabled {
			r.Restriction = "policy"
		}
		switch r.Name {
		case "archive_request", "operations_request", "maintenance_propose", "gitops_release_propose", "gitops_fleet_prepare", "service_window_request":
			r.Handoff = "request"
		case "operations_advance":
			r.Handoff = "delegated"
		}
		rows = append(rows, r)
	}
	return rows
}

// Unknown or composite write targets are deliberately held while any
// environment is frozen. Never infer an environment from client input.
func principalToolAllowed(deps ToolDeps, p *service.AgentPrincipal, action string, args map[string]any, discover bool) bool {
	if action == service.AgentActionNodeMcbotUpload && (deps.Node == nil || !deps.Node.McbotImportEnabled() || p == nil || p.TokenID == 0 || p.PolicyVersion != service.AgentPolicyVersionV2) {
		return false
	}
	m := deps.PrivateAccess
	if p == nil || !policyAllows(m, action) || m.Paused(p.ActAsUserID, p.TokenID) {
		return false
	}
	if m == nil || len(m.Policy().Frozen) == 0 {
		return true
	}
	d, ok := service.DescribeAgentAction(action)
	if !ok {
		return false
	}
	if d.IsReadOnly() {
		return true
	}
	if d.ResourceType != service.AgentResourceInstance || deps.Agent == nil {
		return false
	}
	switch action {
	case service.AgentActionInstanceStop, service.AgentActionInstanceStart, service.AgentActionInstanceRestart,
		service.AgentActionMaintenancePropose, service.AgentActionReleasePropose,
		service.AgentActionFileWriteText, service.AgentActionFileRename, service.AgentActionFileRollback, service.AgentActionFileDelete:
	default:
		return false
	}
	if discover {
		return true
	}
	id, e := requireID(args)
	if e != nil {
		return false
	}
	_, i, e := deps.Agent.AuthorizeInstanceAction(p, action, id)
	if e != nil || i == nil {
		return false
	}
	return m.AllowsWrite(p.ActAsUserID, p.TokenID, service.AgentEnvironment(i))
}
