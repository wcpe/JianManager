package service

import (
	"errors"
	"strings"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

var ErrProductionConfirmation = errors.New("正式服维护需要独立复核和人工确认，请使用 GitOps 发布工作台")

// Do not let a second, conflicting tag conceal the production tag. Old prod
// installations can predate the namespace tags.
func productionInstance(i *model.Instance) bool {
	if i == nil {
		return false
	}
	name := strings.ToLower(strings.TrimSpace(i.Name))
	if name == "prod" || strings.HasPrefix(name, "prod-") || strings.HasPrefix(name, "prod_") {
		return true
	}
	for _, tag := range model.ParseTags(i.Tags) {
		key, v, ok := strings.Cut(strings.ToLower(strings.TrimSpace(tag)), ":")
		if ok && (key == "environment" || key == "namespace" || key == "env") && (strings.TrimSpace(v) == "prod" || strings.TrimSpace(v) == "production") {
			return true
		}
	}
	return false
}

func deskEnvironment(i *model.Instance) string {
	var env, ns string
	for _, tag := range model.ParseTags(i.Tags) {
		k, v, _ := strings.Cut(tag, ":")
		switch k {
		case "environment":
			if env != "" {
				return ""
			}
			env = v
		case "namespace":
			if ns != "" {
				return ""
			}
			ns = v
		}
	}
	if ns != env || (env != "prod" && env != "test" && env != "dev") || productionInstance(i) != (env == "prod") {
		return ""
	}
	return env
}

// A production installation also protects imports that do not have tags yet.
func (d *Deployment) protects(i *model.Instance) bool {
	return d != nil && d.Role == ProductionPlane || productionInstance(i)
}
func (s *InstanceService) protects(i *model.Instance) bool {
	return s != nil && s.deployment.protects(i) || productionInstance(i)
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
