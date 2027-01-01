package service

import (
	"encoding/json"
	"errors"
	"strings"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

var ErrProductionConfirmation = errors.New("正式服维护需要独立复核和人工确认，请使用 GitOps 发布工作台")

// 配置路径与路由空间不能被展示名或自由标签改变。对旧别名也做冲突检查。
type targetLabels struct {
	environment, namespace, alias string
	conflict, production          bool
}

func classifyTarget(i *model.Instance) targetLabels {
	var l targetLabels
	if i == nil {
		return l
	}
	var tags []string
	if raw := strings.TrimSpace(i.Tags); raw != "" && json.Unmarshal([]byte(raw), &tags) != nil {
		l.conflict = true
		return l
	}
	for _, raw := range tags {
		key, value, ok := strings.Cut(strings.TrimSpace(raw), ":")
		if !ok {
			continue
		}
		var field *string
		k := strings.ToLower(strings.TrimSpace(key))
		switch k {
		case "environment":
			field = &l.environment
		case "namespace":
			field = &l.namespace
		case "env":
			field = &l.alias
		case "deployment", "purpose":
			l.conflict = true
			continue
		default:
			continue
		}
		v := strings.TrimSpace(value)
		if strings.EqualFold(v, "prod") || strings.EqualFold(v, "production") {
			l.production = true
		}
		if k != key || v == "" || v != value || v != strings.ToLower(v) || *field != "" {
			l.conflict = true
		}
		*field = v
	}
	if l.environment != "" && l.alias != "" && l.alias != l.environment ||
		l.namespace != "" && l.environment != "" && l.namespace != l.environment ||
		l.namespace != "" && l.alias != "" && l.namespace != l.alias {
		l.conflict = true
	}
	return l
}

func productionInstance(i *model.Instance) bool { return classifyTarget(i).production }

func deskEnvironment(i *model.Instance) string {
	l := classifyTarget(i)
	if l.conflict || l.environment != l.namespace {
		return ""
	}
	switch l.environment {
	case "test", "dev", "prod", "staging":
		return l.environment
	}
	return ""
}

// 演练用途只由开发面板启动配置授予，普通标签和改名都不能改变用途。
func (d *Deployment) simulated(i *model.Instance) bool {
	if d == nil || d.Role != DevelopmentPlane || i == nil || i.UUID == "" {
		return false
	}
	_, ok := d.simulations[i.UUID]
	return ok && deskEnvironment(i) == "prod"
}

func (d *Deployment) protects(i *model.Instance) bool {
	labels := classifyTarget(i)
	return d != nil && d.Role == ProductionPlane || labels.conflict || labels.production && !d.simulated(i) || labels.environment == "staging" || labels.namespace == "staging" || labels.alias == "staging"
}

func (s *InstanceService) protects(i *model.Instance) bool {
	if s == nil {
		return (*Deployment)(nil).protects(i)
	}
	return s.deployment.protects(i)
}

func (s *InstanceService) labelInstance(i *model.Instance) {
	l := classifyTarget(i)
	env := l.environment
	if env == "" {
		env = l.alias
	}
	out := &model.InstanceLabels{Environment: env, Namespace: l.namespace, Conflict: l.conflict, Purpose: "unbound"}
	d := s.deployment
	if d != nil {
		out.Deployment = d.Role
	}
	switch {
	case l.conflict:
		out.Purpose = "conflict"
	case d.simulated(i):
		out.Purpose = "simulation"
	case env == "staging" && !l.production:
		out.Purpose = "development"
	case d.protects(i):
		out.Purpose = "production"
	case env != "":
		out.Purpose = "development"
	}
	i.Labels = out
}

func (s *InstanceService) labelInstances(rows []model.Instance) {
	for j := range rows {
		s.labelInstance(&rows[j])
	}
}

func productionCommand(cmd string) bool {
	if strings.ContainsAny(cmd, "\r\n\x00") {
		return true
	}
	for _, v := range strings.Fields(strings.ToLower(cmd)) {
		cmd := strings.TrimLeft(v, "/")
		if i := strings.LastIndexByte(cmd, ':'); i >= 0 {
			cmd = cmd[i+1:]
		}
		switch cmd {
		case "restart", "stop", "end", "shutdown", "reboot", "reload", "rl":
			return true
		}
	}
	return false
}

// AgentEnvironment returns only a consistent server-side environment.
func AgentEnvironment(i *model.Instance) string {
	if i == nil {
		return ""
	}
	return deskEnvironment(i)
}
