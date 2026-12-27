package daemon

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestWorkerManagementEvidence(t *testing.T) {
	const unit = "example-worker.service"
	const session = "/user.slice/user-1000.slice/session-2.scope"
	const group = "/system.slice/" + unit
	const userGroup = "/user.slice/user-1000.slice/user@1000.service/app.slice/" + unit
	const failed = "LoadState=loaded\nActiveState=failed\nSubState=failed\nUnitFileState=enabled\nRestart=on-failure\nMainPID=0\nControlGroup=\n"
	const active = "LoadState=loaded\nActiveState=active\nSubState=running\nUnitFileState=disabled\nRestart=always\nMainPID=51\nControlGroup="
	for _, tc := range []struct {
		name, manager, unit, cgroup, properties, source, check string
	}{
		{"手工进程与失败的单元并存", "systemd", unit, session, failed, "session", "mismatch"},
		{"其他服务组内运行", "systemd", unit, "/system.slice/ssh.service", failed, "service", "mismatch"},
		{"正常系统服务", "systemd", unit, group, active + group, "service", "matched"},
		{"正常用户服务", "systemd-user", unit, userGroup, active + userGroup, "service", "matched"},
		{"同名单元分属不同管理器", "systemd", unit, userGroup, active + group, "service", "mismatch"},
		{"同名单元缺乏反证", "systemd", unit, group, failed, "service", "unverified"},
		{"无本机归属证据", "systemd", unit, "", failed, "unknown", "unverified"},
		{"容器根目录", "systemd", unit, "/", failed, "unknown", "unverified"},
		{"未知作用域", "systemd", unit, "/machine.slice/container.scope", failed, "unknown", "unverified"},
		{"目标不存在", "systemd", unit, session, "LoadState=not-found\nActiveState=inactive", "session", "unavailable"},
		{"不完整读数", "systemd", unit, session, "LoadState=loaded", "session", "unavailable"},
		{"查询权限不足", "systemd", unit, session, "denied", "session", "unavailable"},
		{"无服务管理器", "systemd", unit, session, "absent", "session", "unavailable"},
		{"选择手工运行", "manual", unit, session, "", "session", "manual"},
		{"未设置目标", "", "", group, "", "service", "unconfigured"},
		{"未声明管理器", "", unit, session, "", "session", "unconfigured"},
		{"缺少单元", "systemd", "", session, "", "session", "invalid"},
		{"不接受服务模式匹配", "systemd", "*.service", session, "", "session", "invalid"},
		{"不接受额外选项", "systemd", "--help.service", session, "", "session", "invalid"},
		{"不接受路径", "systemd", "a/b.service", session, "", "session", "invalid"},
		{"未知管理器", "unsupported", unit, session, "", "session", "invalid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			called := 0
			show := func(ctx context.Context, args ...string) ([]byte, error) {
				called++
				deadline, ok := ctx.Deadline()
				require.True(t, ok)
				require.LessOrEqual(t, time.Until(deadline), 2*time.Second)
				scope := "--system"
				if tc.manager == "systemd-user" {
					scope = "--user"
				}
				require.Equal(t, []string{scope, "--no-pager", "--no-ask-password", "show", "--property=LoadState,ActiveState,SubState,UnitFileState,Restart,MainPID,ControlGroup", "--", unit}, args)
				if tc.properties == "denied" {
					return []byte(failed), os.ErrPermission
				}
				if tc.properties == "absent" {
					return nil, errors.New("systemd 不可用")
				}
				return []byte(tc.properties), nil
			}
			cfg := ManagementConfig{Manager: tc.manager, Unit: tc.unit}
			got := cfg.inspect(t.Context(), tc.cgroup, 42, show)
			require.Equal(t, tc.source, got.Source)
			require.Equal(t, tc.check, got.Check)
			if tc.properties == "" {
				require.Zero(t, called)
				require.Empty(t, got.Unit)
			} else {
				require.Equal(t, 1, called)
			}
			if tc.properties == failed {
				require.Equal(t, "failed", got.Active)
				require.Equal(t, "enabled", got.Autostart)
				require.Equal(t, "on-failure", got.Restart)
			}
			if strings.HasPrefix(tc.properties, active) {
				require.Equal(t, "disabled", got.Autostart)
			}
			if got.Check == "unavailable" {
				require.Empty(t, got.Active)
			}
		})
	}
}

func TestWorkerManagementDoesNotContradictMainPID(t *testing.T) {
	cfg := ManagementConfig{Manager: "systemd", Unit: "example-worker.service"}
	got := cfg.inspect(t.Context(), "/user.slice/user-1000.slice/session-2.scope", 42, func(context.Context, ...string) ([]byte, error) {
		return []byte("LoadState=loaded\nActiveState=active\nControlGroup=/system.slice/example-worker.service\nMainPID=42"), nil
	})
	require.Equal(t, "unverified", got.Check)
}

func TestWorkerManagementCanceledQueryCannotReportMismatch(t *testing.T) {
	cfg := ManagementConfig{Manager: "systemd", Unit: "example-worker.service"}
	ctx, cancel := context.WithCancel(t.Context())
	got := cfg.inspect(ctx, "/user.slice/user-1000.slice/session-2.scope", 42, func(context.Context, ...string) ([]byte, error) {
		cancel()
		return []byte("LoadState=loaded\nActiveState=failed\nMainPID=0"), nil
	})
	require.Equal(t, "unavailable", got.Check)
	require.Empty(t, got.Active)
	require.Equal(t, "session", got.Source)
	// 默认诊断不依赖宿主是否安装 systemd。
	require.Equal(t, "unconfigured", (ManagementConfig{}).Inspect(t.Context()).Check)
}
