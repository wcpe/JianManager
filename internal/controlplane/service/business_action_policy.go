package service

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// 审计模型的 Domain 和 Verb 均为 varchar(64)，授权标识必须能完整存入。
const businessActionAuditNameLimit = 64

// ErrBusinessActionForbidden 表示通用业务通道没有可信的动作授权依据。
var ErrBusinessActionForbidden = errors.New("业务动作未获服务端策略授权")

// BusinessActionPolicyRule 是控制面启动时批准的单实例第三方业务动作。
type BusinessActionPolicyRule struct {
	InstanceID uint   `yaml:"instance_id" mapstructure:"instance_id"`
	Domain     string `yaml:"domain" mapstructure:"domain"`
	Action     string `yaml:"action" mapstructure:"action"`
	Risk       string `yaml:"risk" mapstructure:"risk"`
}

// BusinessAction 是用于鉴权、审计和派发的规范化动作及其可信风险。
type BusinessAction struct {
	Domain string
	Action string
	Risk   string
}

type businessActionPolicyKey struct {
	instanceID     uint
	domain, action string
}

// BusinessActionPolicy 是控制面只读授权策略，不依赖探针连接或 manifest。
// 零值及 nil 均只识别已知的内置业务动作。
type BusinessActionPolicy struct {
	rules map[businessActionPolicyKey]BusinessAction
}

// NewBusinessActionPolicy 校验并复制启动规则；任何错误均拒绝整份配置。
func NewBusinessActionPolicy(rules []BusinessActionPolicyRule) (*BusinessActionPolicy, error) {
	policy := &BusinessActionPolicy{rules: make(map[businessActionPolicyKey]BusinessAction, len(rules))}
	for i, rule := range rules {
		action := BusinessAction{
			Domain: strings.TrimSpace(rule.Domain),
			Action: strings.TrimSpace(rule.Action),
			Risk:   strings.TrimSpace(rule.Risk),
		}
		if rule.InstanceID == 0 {
			return nil, fmt.Errorf("第 %d 条规则的 instance_id 必须为正整数", i+1)
		}
		switch action.Domain {
		case "core", "jbis", "serverops":
			return nil, fmt.Errorf("第 %d 条规则不可登记保留域或内置域", i+1)
		}
		if !validBusinessActionPolicyName(action.Domain) || !validBusinessActionPolicyName(action.Action) {
			return nil, fmt.Errorf("第 %d 条规则的 domain 和 action 必须是非空且不超过 %d 个字符的精确标识", i+1, businessActionAuditNameLimit)
		}
		switch action.Risk {
		case BusinessActionRiskRead, BusinessActionRiskWrite, BusinessActionRiskDestructive:
		default:
			return nil, fmt.Errorf("第 %d 条规则的 risk 必须为 READ、WRITE 或 DESTRUCTIVE", i+1)
		}
		key := businessActionPolicyKey{instanceID: rule.InstanceID, domain: action.Domain, action: action.Action}
		if _, exists := policy.rules[key]; exists {
			return nil, fmt.Errorf("第 %d 条规则与先前规则的实例、域和动作重复", i+1)
		}
		policy.rules[key] = action
	}
	return policy, nil
}

func validBusinessActionPolicyName(name string) bool {
	return name != "" && utf8.RuneCountInString(name) <= businessActionAuditNameLimit &&
		!strings.ContainsAny(name, `*?[]{}\`) && strings.IndexFunc(name, unicode.IsControl) == -1
}

// Resolve 只修剪首尾空白，并对指定实例查找精确动作；未匹配不能降级为读。
func (p *BusinessActionPolicy) Resolve(instanceID uint, domain, action string) (BusinessAction, error) {
	domain, action = strings.TrimSpace(domain), strings.TrimSpace(action)
	if domain == "" || action == "" {
		return BusinessAction{}, ErrInvalidBusinessCommand
	}
	if instanceID == 0 {
		return BusinessAction{}, ErrBusinessActionForbidden
	}
	switch domain {
	case "core", "jbis":
		return BusinessAction{}, ErrBusinessActionForbidden
	case "serverops":
		if risk := serverOpsActionRisk(action); risk != "" {
			return BusinessAction{Domain: domain, Action: action, Risk: risk}, nil
		}
	default:
		if p != nil {
			key := businessActionPolicyKey{instanceID: instanceID, domain: domain, action: action}
			if resolved, ok := p.rules[key]; ok {
				return resolved, nil
			}
		}
	}
	return BusinessAction{}, ErrBusinessActionForbidden
}

// ResolveAction 供业务入口校验动作；未显式配置策略时仍识别已知内置动作。
func (s *BusinessService) ResolveAction(instanceID uint, domain, action string) (BusinessAction, error) {
	return s.actionPolicy.Resolve(instanceID, domain, action)
}

func serverOpsActionRisk(action string) string {
	catalogAction := action
	if action == "gamerules" {
		// 探针 ServerOpsBusinessProvider 将 gamerules 派往只读查询；这里只复用风险，不改派发名或 Agent 能力。
		catalogAction = "gamerule.list"
	}
	capability, known := serverOpsCapabilities[catalogAction]
	if !known {
		return ""
	}
	// 探针 ServerOpsBusinessProvider 明确把这三项列为破坏性；不能用 Agent 的能力等级降低风险。
	switch action {
	case "command.execute", "world.create", "plugin.toggle":
		return BusinessActionRiskDestructive
	}
	switch capability {
	case AgentCapabilityInstanceRead:
		return BusinessActionRiskRead
	case AgentCapabilityInstanceConfigure, AgentCapabilityInstanceCommand, AgentCapabilityInstanceWrite:
		return BusinessActionRiskWrite
	case AgentCapabilityInstanceDestructive:
		return BusinessActionRiskDestructive
	default:
		return ""
	}
}
