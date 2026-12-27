package daemon

import (
	"context"
	"os"
	"os/exec"
	"path"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// ManagementConfig 只描述运维人员期望的托管方式，不参与服务的启动和接管。
type ManagementConfig struct {
	Manager string `mapstructure:"manager"`
	Unit    string `mapstructure:"unit"`
}

// ManagementStatus 只输出诊断所需字段，不向控制面传送原始 cgroup 路径和命令输出。
type ManagementStatus struct {
	Expected, Unit, Source, Check   string
	Active, Sub, Autostart, Restart string
}

// Inspect 按需在 Worker 本机检查自身。查询预算低于节点探活超时，失败不影响探活结果。
func (c ManagementConfig) Inspect(ctx context.Context) ManagementStatus {
	group, err := readOwnCgroupPath()
	if err != nil {
		// 仍可独立展示目标单元的状态，不能据此判断当前进程归属。
		group = ""
	}
	return c.inspect(ctx, group, os.Getpid(), func(ctx context.Context, args ...string) ([]byte, error) {
		if runtime.GOOS != "linux" {
			return nil, os.ErrNotExist
		}
		cmd := exec.CommandContext(ctx, "systemctl", args...)
		cmd.WaitDelay = 200 * time.Millisecond
		return cmd.Output()
	})
}

// 仅允许单个明确的服务名称，拒绝模式、路径、模板占位符和选项。
var serviceName = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.:-]*(@[a-zA-Z0-9_.:-]+)?\.service$`)

func processSource(group string) string {
	if !strings.HasPrefix(group, "/") || path.Clean(group) != group {
		return "unknown"
	}
	leaf := path.Base(group)
	switch {
	case strings.HasSuffix(leaf, ".service"):
		return "service"
	case strings.HasPrefix(group, "/user.slice/") && strings.HasPrefix(leaf, "session-") && strings.HasSuffix(leaf, ".scope"):
		return "session"
	default:
		return "unknown"
	}
}

func (c ManagementConfig) inspect(ctx context.Context, group string, pid int, show func(context.Context, ...string) ([]byte, error)) ManagementStatus {
	result := ManagementStatus{Expected: c.Manager, Source: processSource(group), Check: "unavailable"}
	scope := "--system"
	switch c.Manager {
	case "":
		result.Expected, result.Check = "unconfigured", "unconfigured"
		return result
	case "manual":
		result.Check = "manual"
		return result
	case "systemd-user":
		scope = "--user"
	case "systemd":
	default:
		result.Expected, result.Check = "invalid", "invalid"
		return result
	}
	if len(c.Unit) > 255 || !serviceName.MatchString(c.Unit) {
		result.Check = "invalid"
		return result
	}
	result.Unit = c.Unit
	ctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	out, err := show(ctx, scope, "--no-pager", "--no-ask-password", "show",
		"--property=LoadState,ActiveState,SubState,UnitFileState,Restart,MainPID,ControlGroup", "--", c.Unit)
	if err != nil || ctx.Err() != nil {
		return result
	}
	props := map[string]string{}
	for line := range strings.SplitSeq(string(out), "\n") {
		if key, value, ok := strings.Cut(line, "="); ok {
			props[key] = value
		}
	}
	if props["LoadState"] != "loaded" || props["ActiveState"] == "" {
		return result
	}
	result.Active, result.Sub = props["ActiveState"], props["SubState"]
	result.Autostart, result.Restart = props["UnitFileState"], props["Restart"]
	result.Check = "unverified"
	mainPID, err := strconv.Atoi(props["MainPID"])
	if result.Source == "unknown" || err != nil || mainPID < 0 {
		return result
	}
	// 同名用户单元与系统单元的完整路径不同。主进程与分组互相矛盾时不下结论。
	target := props["ControlGroup"]
	switch {
	case target != "" && target == group:
		result.Check = "matched"
	case mainPID == pid:
		return result
	case strings.HasPrefix(target, "/") && target != "/" && path.Clean(target) == target:
		if !strings.HasPrefix(group, target+"/") {
			result.Check = "mismatch"
		}
	case target == "" && mainPID == 0 && (result.Active == "failed" || result.Active == "inactive") && path.Base(group) != c.Unit:
		// 已停止的服务常无 ControlGroup。仅在本进程确属另一单元或登录会话时提示。
		result.Check = "mismatch"
	}
	return result
}
