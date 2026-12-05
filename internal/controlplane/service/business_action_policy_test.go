package service

import (
	"errors"
	"strings"
	"testing"
)

// TestBusinessActionPolicyBuiltin 保证空策略只启用能力目录中的内置动作。
func TestBusinessActionPolicyBuiltin(t *testing.T) {
	empty, err := NewBusinessActionPolicy(nil)
	if err != nil {
		t.Fatalf("构造空策略失败: %v", err)
	}
	for _, policy := range []*BusinessActionPolicy{nil, {}, empty} {
		for action, capability := range serverOpsCapabilities {
			var wantRisk string
			switch capability {
			case AgentCapabilityInstanceRead:
				wantRisk = BusinessActionRiskRead
			case AgentCapabilityInstanceConfigure, AgentCapabilityInstanceCommand, AgentCapabilityInstanceWrite:
				wantRisk = BusinessActionRiskWrite
			case AgentCapabilityInstanceDestructive:
				wantRisk = BusinessActionRiskDestructive
			default:
				t.Fatalf("内置动作 %q 的能力尚未定义风险映射: %q", action, capability)
			}
			// 探针实际将以下动作列为破坏性；所需的 Agent 能力不表示动作风险。
			switch action {
			case "command.execute", "world.create", "plugin.toggle":
				wantRisk = BusinessActionRiskDestructive
			}
			want := BusinessAction{Domain: "serverops", Action: action, Risk: wantRisk}
			if got, err := policy.Resolve(1, "\tserverops ", " "+action+"\n"); err != nil || got != want {
				t.Errorf("内置动作 %q: 得到 %+v, %v，期望 %+v", action, got, err, want)
			}
		}
		// gamerules 是探针实际处理的只读拼写，策略不能将派发名改为目录里的 gamerule.list。
		want := BusinessAction{Domain: "serverops", Action: "gamerules", Risk: BusinessActionRiskRead}
		if got, err := policy.Resolve(1, "serverops", "gamerules"); err != nil || got != want {
			t.Errorf("游戏规则只读动作: 得到 %+v, %v，期望 %+v", got, err, want)
		}
		if _, err := policy.Resolve(0, "serverops", "status"); !errors.Is(err, ErrBusinessActionForbidden) {
			t.Errorf("缺少目标实例不能启用内置动作: %v", err)
		}
		for _, input := range []BusinessAction{
			{Domain: "serverops", Action: "uncatalogued"},
			{Domain: "serverops", Action: "Status"},
			{Domain: "ServerOps", Action: "status"},
			{Domain: "activity", Action: "list"},
			{Domain: " core ", Action: "manifest"},
			{Domain: " jbis ", Action: "tools"},
		} {
			if got, err := policy.Resolve(1, input.Domain, input.Action); !errors.Is(err, ErrBusinessActionForbidden) || got != (BusinessAction{}) {
				t.Errorf("不应启用 %q/%q: 得到 %+v, %v", input.Domain, input.Action, got, err)
			}
		}
	}
}

// TestBusinessActionPolicyThirdPartyExact 验证实例、域、动作都精确匹配，策略不随输入切片改变。
func TestBusinessActionPolicyThirdPartyExact(t *testing.T) {
	rules := []BusinessActionPolicyRule{
		{InstanceID: 1, Domain: " Activity\t", Action: " list ", Risk: " READ "},
		{InstanceID: 1, Domain: "Activity", Action: "update-duration", Risk: BusinessActionRiskWrite},
		{InstanceID: 1, Domain: "Activity", Action: "update-window", Risk: BusinessActionRiskWrite},
		{InstanceID: 2, Domain: "Activity", Action: "list", Risk: BusinessActionRiskWrite},
		{InstanceID: 2, Domain: "Activity", Action: "archive", Risk: BusinessActionRiskDestructive},
	}
	policy, err := NewBusinessActionPolicy(rules)
	if err != nil {
		t.Fatalf("构造策略失败: %v", err)
	}
	rules[0].Risk = BusinessActionRiskDestructive
	for _, tc := range []struct {
		instanceID uint
		domain     string
		action     string
		want       BusinessAction
	}{
		{1, " Activity ", "\tlist\n", BusinessAction{"Activity", "list", BusinessActionRiskRead}},
		{2, "Activity", "list", BusinessAction{"Activity", "list", BusinessActionRiskWrite}},
		{2, "Activity", "archive", BusinessAction{"Activity", "archive", BusinessActionRiskDestructive}},
		{1, "Activity", "update-duration", BusinessAction{"Activity", "update-duration", BusinessActionRiskWrite}},
		{1, "Activity", "update-window", BusinessAction{"Activity", "update-window", BusinessActionRiskWrite}},
		{3, "Activity", "list", BusinessAction{}},
		{1, "activity", "list", BusinessAction{}},
		{1, "Activity", "LIST", BusinessAction{}},
		{1, "Activity", "lis", BusinessAction{}},
		{1, "Activity", "update", BusinessAction{}},
		{1, "Act", "list", BusinessAction{}},
		{1, "Activity", "*", BusinessAction{}},
	} {
		got, err := policy.Resolve(tc.instanceID, tc.domain, tc.action)
		if tc.want == (BusinessAction{}) {
			if got != tc.want || !errors.Is(err, ErrBusinessActionForbidden) {
				t.Errorf("未登记 %d/%q/%q: 得到 %+v, %v", tc.instanceID, tc.domain, tc.action, got, err)
			}
		} else if got != tc.want || err != nil {
			t.Errorf("已登记 %d/%q/%q: 得到 %+v, %v，期望 %+v", tc.instanceID, tc.domain, tc.action, got, err, tc.want)
		}
	}
}

// TestBusinessActionPolicyService 保留缺参语义，并验证服务确实使用注入的策略。
func TestBusinessActionPolicyService(t *testing.T) {
	policy, err := NewBusinessActionPolicy([]BusinessActionPolicyRule{
		{InstanceID: 1, Domain: "activity", Action: "list", Risk: BusinessActionRiskRead},
	})
	if err != nil {
		t.Fatalf("构造策略失败: %v", err)
	}
	svc := NewBusinessService(nil, nil, policy)
	if got, err := svc.ResolveAction(1, " activity ", "list"); err != nil || got.Risk != BusinessActionRiskRead {
		t.Errorf("服务没有使用注入的策略: 得到 %+v, %v", got, err)
	}
	for _, input := range []BusinessAction{{Domain: " ", Action: "list"}, {Domain: "activity", Action: "\t"}} {
		if _, err := svc.ResolveAction(1, input.Domain, input.Action); !errors.Is(err, ErrInvalidBusinessCommand) {
			t.Errorf("缺少域或动作仍应是无效请求: %v", err)
		}
	}
	defaults := NewBusinessService(nil, nil)
	if got, err := defaults.ResolveAction(1, "serverops", "status"); err != nil || got.Risk != BusinessActionRiskRead {
		t.Errorf("未注入策略仍应允许内置查询: 得到 %+v, %v", got, err)
	}
	if _, err := defaults.ResolveAction(1, "activity", "list"); !errors.Is(err, ErrBusinessActionForbidden) {
		t.Errorf("未注入策略不能授权第三方: %v", err)
	}
}

// TestBusinessActionPolicyAuditNameLimit 确保注册后的动作标识能够原样写入审计字段。
func TestBusinessActionPolicyAuditNameLimit(t *testing.T) {
	domain := strings.Repeat("d", 64)
	action := strings.Repeat("查", 64)
	for _, tc := range []struct {
		name, domain, action string
		reject               bool
	}{
		{"64 个字符允许且只修剪首尾空白", " " + domain + "\t", " " + action + "\n", false},
		{"域超过 64 个字符", domain + "d", action, true},
		{"动作超过 64 个字符", domain, action + "查", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			policy, err := NewBusinessActionPolicy([]BusinessActionPolicyRule{
				{InstanceID: 1, Domain: tc.domain, Action: tc.action, Risk: BusinessActionRiskRead},
			})
			if tc.reject {
				if policy != nil || err == nil {
					t.Fatal("无法完整审计的动作不应登记")
				}
				if strings.Contains(err.Error(), tc.domain) || strings.Contains(err.Error(), tc.action) {
					t.Error("配置错误不应回显动作标识")
				}
				return
			}
			if err != nil {
				t.Fatalf("边界长度应可登记: %v", err)
			}
			want := BusinessAction{Domain: domain, Action: action, Risk: BusinessActionRiskRead}
			if got, err := policy.Resolve(1, tc.domain, tc.action); err != nil || got != want {
				t.Error("边界长度的动作应原样精确匹配")
			}
		})
	}
}

// TestBusinessActionPolicyRejectsInvalidRules 要求配置错误使整份策略构造失败，且错误不回显配置原值。
func TestBusinessActionPolicyRejectsInvalidRules(t *testing.T) {
	const redacted = "fixture-private-marker"
	valid := BusinessActionPolicyRule{InstanceID: 1, Domain: "Activity", Action: "list", Risk: BusinessActionRiskRead}
	for _, tc := range []struct {
		name string
		rule BusinessActionPolicyRule
	}{
		{"missing_instance", BusinessActionPolicyRule{Domain: "Activity", Action: "other", Risk: BusinessActionRiskRead}},
		{"missing_domain", BusinessActionPolicyRule{InstanceID: 1, Domain: " ", Action: "other", Risk: BusinessActionRiskRead}},
		{"missing_action", BusinessActionPolicyRule{InstanceID: 1, Domain: "Activity", Action: " ", Risk: BusinessActionRiskRead}},
		{"missing_risk", BusinessActionPolicyRule{InstanceID: 1, Domain: "Activity", Action: "other"}},
		{"invalid_risk", BusinessActionPolicyRule{InstanceID: 1, Domain: "Activity", Action: "other", Risk: redacted}},
		{"case_sensitive_risk", BusinessActionPolicyRule{InstanceID: 1, Domain: "Activity", Action: "other", Risk: "read"}},
		{"domain_glob", BusinessActionPolicyRule{InstanceID: 1, Domain: redacted + "*", Action: "other", Risk: BusinessActionRiskRead}},
		{"action_glob", BusinessActionPolicyRule{InstanceID: 1, Domain: "Activity", Action: "li?t", Risk: BusinessActionRiskRead}},
		{"action_set", BusinessActionPolicyRule{InstanceID: 1, Domain: "Activity", Action: "li[sn]t", Risk: BusinessActionRiskRead}},
		{"action_brace", BusinessActionPolicyRule{InstanceID: 1, Domain: "Activity", Action: "{list,read}", Risk: BusinessActionRiskRead}},
		{"core_domain", BusinessActionPolicyRule{InstanceID: 1, Domain: " core ", Action: "other", Risk: BusinessActionRiskRead}},
		{"jbis_domain", BusinessActionPolicyRule{InstanceID: 1, Domain: "jbis", Action: "other", Risk: BusinessActionRiskRead}},
		{"builtin_override", BusinessActionPolicyRule{InstanceID: 1, Domain: "serverops", Action: "world.unload", Risk: BusinessActionRiskRead}},
		{"builtin_extension", BusinessActionPolicyRule{InstanceID: 1, Domain: "serverops", Action: "other", Risk: BusinessActionRiskRead}},
		{"exact_duplicate", valid},
		{"normalized_conflict", BusinessActionPolicyRule{InstanceID: 1, Domain: " Activity ", Action: " list ", Risk: BusinessActionRiskWrite}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := NewBusinessActionPolicy([]BusinessActionPolicyRule{valid, tc.rule})
			if got != nil || err == nil {
				t.Fatalf("坏规则不能产生可用的部分策略: 得到 %v, %v", got, err)
			}
			if strings.Contains(err.Error(), redacted) {
				t.Error("配置错误不应回显输入原值")
			}
		})
	}
}
