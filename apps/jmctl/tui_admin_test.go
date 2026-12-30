package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTUIKeepsDuplicateDeploymentReadOnlyAfterSelection(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	conflict := jmctlDeploymentCandidate{Deployment: "main", Kind: "conflict", Managed: true}
	first, second := conflict, conflict
	first.Root, second.Root = a, b
	ui, out, calls := scriptedTUI([]string{"1", "1", "2", "0"})
	ui.discover = func(roots []string) jmctlDiscoveryResult {
		if len(roots) > 0 {
			require.Equal(t, []string{a, b}, roots)
		}
		return jmctlDiscoveryResult{Candidates: []jmctlDeploymentCandidate{first, second}}
	}
	require.NoError(t, ui.start())
	require.NotContains(t, out.String(), "添加组件")
	require.NotContains(t, out.String(), "导入旧部署")
	require.Equal(t, []string{"doctor", "--deployment", "main"}, (*calls)[2])
}

func TestTUIUsesPanelBindAndVersionWhenAddingWorker(t *testing.T) {
	root := t.TempDir()
	cp := jmctlManifestComponent{Role: "control-plane", Managed: true, Version: "v1", SourceType: "offline", ConfigPath: "control-plane.yml", GRPCBind: "::"}
	require.NoError(t, os.WriteFile(filepath.Join(root, cp.ConfigPath), []byte("grpc:\n  port: 9200\n"), 0600))
	c := jmctlDeploymentCandidate{Root: root, Kind: "managed", Managed: true,
		Manifest:   &jmctlManifest{Components: []jmctlManifestComponent{cp}},
		Components: []jmctlDiscoveredComponent{{Role: cp.Role, Managed: true}}}
	ui, out, calls := scriptedTUI([]string{"1", "1", "lobby", "", "", "", "", "f"})
	require.Equal(t, root, ui.install(&c, nil))
	require.Contains(t, out.String(), "官方 HTTPS 发行源 · v1")
	require.Equal(t, [][]string{{"install", "worker", "--dir", root, "--cp", "[::1]:9200", "--name", "lobby", "--online"}}, *calls)

	ui, _, calls = scriptedTUI([]string{"1", "1", root, "", "", "[::1]:9201", "", "", "", "f"})
	require.Equal(t, root, ui.install(nil, nil))
	require.Equal(t, "[::1]:9201", (*calls)[0][slices.Index((*calls)[0], "--cp")+1])
	require.Equal(t, "::1", (*calls)[0][slices.Index((*calls)[0], "--grpc-bind")+1])
}

func TestTUIInstallDefaultDirectoryAndFilesOnly(t *testing.T) {
	data := t.TempDir()
	t.Setenv("LOCALAPPDATA", data)
	t.Setenv("XDG_DATA_HOME", data)
	root, err := defaultInstallRoot()
	require.NoError(t, err)
	ui, out, calls := scriptedTUI([]string{"1", "2", "", "", "", "", "f"})
	require.Equal(t, root, ui.install(nil, nil))
	require.Contains(t, out.String(), root)
	require.Contains(t, out.String(), "仅安装了文件")
	require.Equal(t, [][]string{{"install", "cp", "--dir", root, "--http-port", "8080", "--grpc-port", "9100"}}, *calls)
	require.NoDirExists(t, root)

	ui, _, calls = scriptedTUI([]string{"1", "2", "0", "", "", "", "y"})
	require.Empty(t, ui.install(nil, nil))
	require.Empty(t, *calls)
	if runtime.GOOS == "linux" {
		ui, _, calls = scriptedTUI([]string{"1", "2", "", "", "", "", "s", "m"})
		require.Equal(t, root, ui.install(nil, nil))
		scope := "user"
		if defaultServiceScope() == scope {
			scope = "system"
		}
		require.Equal(t, []string{"--scope", scope, "--no-autostart", "--apply"}, (*calls)[0][8:])
	}
}

func TestTUIResumeStepPrecedesHistoricalRunningState(t *testing.T) {
	ui, out, calls := scriptedTUI([]string{"3", "本地包", ""})
	ui.previewUpgrade = func(role, action string, args []string) (upgradeResult, error) {
		return upgradeResult{Fingerprint: "plan", Components: []upgradeComponentResult{{Changed: true, Running: true, ResumeStep: "仅复核已运行的版本"}}}, nil
	}
	ui.changeVersion("upgrade", "", "整套部署", []string{"--dir", t.TempDir()})
	require.Contains(t, out.String(), "仅复核已运行的版本")
	require.NotContains(t, out.String(), "将重启服务")
	require.Empty(t, *calls)
}

func TestTUIAdminTargets(t *testing.T) {
	root := t.TempDir()
	c := jmctlDeploymentCandidate{Root: root, Kind: "managed", Managed: true, Components: []jmctlDiscoveredComponent{
		{Role: "control-plane", Managed: true}, {Role: "worker", NodeName: "lobby", Managed: true},
	}}
	for _, tc := range []struct {
		name string
		keys []string
		want [][]string
	}{
		{"面板信息", []string{"1", "15"}, [][]string{{"cp", "info", "--dir", root}}},
		{"用户列表", []string{"1", "16"}, [][]string{{"cp", "users", "--dir", root}}},
		{"取消重置", []string{"1", "17", "demo", ""}, nil},
		{"节点配置", []string{"2", "14", "1"}, [][]string{{"worker", "config", "show", "--dir", root, "--name", "lobby"}}},
		{"检查配置", []string{"1", "12", "2"}, [][]string{{"cp", "config", "check", "--dir", root}}},
		{"保留原值", []string{"1", "12", "3", "", "", "", ""}, nil},
		{"面板端口", []string{"1", "12", "3", "8088", "9200", "", "", "y"}, [][]string{
			{"cp", "config", "set", "--dir", root, "--http-port", "8088", "--grpc-port", "9200", "--dry-run"},
			{"cp", "config", "set", "--dir", root, "--http-port", "8088", "--grpc-port", "9200"},
		}},
		{"节点端口与日志", []string{"2", "14", "3", "9109", "warn", "text", "y"}, [][]string{
			{"worker", "config", "set", "--dir", root, "--name", "lobby", "--ws-port", "9109", "--log-level", "warn", "--log-format", "text", "--dry-run"},
			{"worker", "config", "set", "--dir", root, "--name", "lobby", "--ws-port", "9109", "--log-level", "warn", "--log-format", "text"},
		}},
		{"取消撤销", []string{"1", "12", "4", ""}, [][]string{{"cp", "config", "restore", "--dir", root, "--dry-run"}}},
		{"注册预览", []string{"2", "9", "y"}, [][]string{
			{"worker", "apply", "--dry-run", "--dir", root, "--name", "lobby"}, {"worker", "apply", "--dir", root, "--name", "lobby"},
		}},
		{"检查更新", []string{"7", "2", "v2"}, [][]string{{"check-update", "--dir", root, "--version", "v2"}}},
		{"备份", []string{"10", "1", "备份目录", "y"}, [][]string{{"backup", "--dir", root, "--output", "备份目录"}}},
		{"列出备份", []string{"10", "2"}, [][]string{{"backup", "list", "--dir", root}}},
		{"确认恢复", []string{"10", "3", "snapshot", "y"}, [][]string{
			{"backup", "list", "--dir", root}, {"restore", "--dir", root, "--from", "snapshot"}, {"restore", "--dir", root, "--from", "snapshot", "--yes"},
		}},
		{"取消恢复", []string{"10", "3", "snapshot", ""}, [][]string{
			{"backup", "list", "--dir", root}, {"restore", "--dir", root, "--from", "snapshot"},
		}},
		{"批量停服", []string{"11", "2", "stop-a stop-b", "y"}, [][]string{
			{"stop", "--dir", root, "--preview"}, {"stop", "--all", "--dir", root, "--expected-plan", "fleet-plan", "--accept-impact", "stop-a", "--accept-impact", "stop-b", "--yes"},
		}},
		{"取消批量启动", []string{"11", "1", ""}, [][]string{{"start", "--dir", root, "--preview"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ui, out, calls := scriptedTUI(tc.keys)
			require.Equal(t, root, ui.manage(c))
			require.Equal(t, append([][]string{{"status", "--dir", root}}, tc.want...), *calls, out.String())
		})
	}
}

func TestTUIResetPasswordLeavesHiddenInputToCommand(t *testing.T) {
	root := t.TempDir()
	ui, out, calls := scriptedTUI([]string{"17", "demo", "y", "hidden-input"})
	ui.component(jmctlDeploymentCandidate{Root: root}, jmctlDiscoveredComponent{Role: "control-plane"})
	require.Equal(t, [][]string{{"cp", "reset-password", "--dir", root, "--user", "demo"}}, *calls)
	unread, err := io.ReadAll(ui.in)
	require.NoError(t, err)
	require.Equal(t, "hidden-input\r\n", string(unread))
	require.NotContains(t, out.String(), "hidden-input")
}

func TestTUIImportRequiresExplicitPreviewAndConsent(t *testing.T) {
	root := t.TempDir()
	legacy := jmctlDeploymentCandidate{Root: root, Kind: "legacy"}
	dst := defaultImportDestination(root)
	for _, tc := range []struct {
		name                  string
		answer                string
		previewErr, commitErr error
		wantCommit, wantNew   bool
	}{
		{"回车取消", "", nil, nil, false, false},
		{"预览受阻", "y", errRefused, nil, false, false},
		{"确认", "y", nil, nil, true, true},
		{"计划变更", "y", nil, errRefused, true, false},
		{"注册需续办", "y", nil, errPartial, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ui, out, calls := scriptedTUI([]string{"4", "", "本地包", "y", tc.answer})
			var previewed, committed bool
			ui.previewImport = func(old, dest, source string, apply bool) (func() error, error) {
				previewed = true
				require.Equal(t, []string{root, dst, "本地包"}, []string{old, dest, source})
				require.True(t, apply)
				return func() error { committed = true; return tc.commitErr }, tc.previewErr
			}
			next := ui.manage(legacy)
			require.True(t, previewed)
			require.Equal(t, tc.wantCommit, committed)
			require.Equal(t, tc.wantNew, next == dst)
			require.Equal(t, [][]string{{"status", "--dir", root}}, *calls)
			if tc.previewErr == nil {
				require.Contains(t, out.String(), "已停用旧服务、计划任务和启动脚本")
			} else {
				require.NotContains(t, out.String(), "已停用旧服务")
			}
		})
	}
	ui, out, _ := scriptedTUI([]string{"4", "0"})
	legacy.Kind = "conflict"
	ui.manage(legacy)
	require.NotContains(t, out.String(), "导入旧部署")
}

func TestTUIImportLocalPreviewAndCommit(t *testing.T) {
	root, req := legacyFixture(t, InstallWorker)
	for _, confirm := range []string{"", "y"} {
		ui, _, _ := scriptedTUI([]string{req.Destination, req.Source, "", confirm})
		ui.previewImport = previewTUIImport
		next := ui.importLegacy(root)
		if confirm == "" {
			require.Equal(t, root, next)
			require.NoDirExists(t, req.Destination)
			continue
		}
		require.Equal(t, req.Destination, next)
		require.FileExists(t, jmctlManifestPath(next))
		require.FileExists(t, filepath.Join(root, "worker.yml"))
	}
}

func TestTUIUpgradeBindsPreviewAndAllImpacts(t *testing.T) {
	root := t.TempDir()
	c := jmctlDeploymentCandidate{Root: root, Kind: "managed", Managed: true}
	ui, out, calls := scriptedTUI([]string{"6", "1", "y"})
	ui.previewUpgrade = func(role, action string, args []string) (upgradeResult, error) {
		require.Empty(t, role)
		require.Equal(t, "upgrade", action)
		require.Equal(t, []string{"--dir", root, "--dry-run"}, args)
		return upgradeResult{Version: "v2", Fingerprint: "plan", Components: []upgradeComponentResult{
			{Role: "worker", NodeName: "a", Running: true, Changed: true, Previous: "v1", Version: "v2", Impact: &impactPreview{Fingerprint: "stop-a", Interruptions: []string{"game-a"}}},
			{Role: "worker", NodeName: "b", Running: true, Changed: true, Previous: "v1", Version: "v2", Impact: &impactPreview{Fingerprint: "stop-b", Interruptions: []string{"game-b"}}},
		}}, nil
	}
	ui.manage(c)
	require.Contains(t, out.String(), "v1 → v2")
	require.Contains(t, out.String(), "game-a")
	require.Contains(t, out.String(), "game-b")
	require.Equal(t, [][]string{{"status", "--dir", root}, {"upgrade", "--dir", root, "--expected-plan", "plan", "--version", "v2", "--accept-impact", "stop-a", "--accept-impact", "stop-b"}}, *calls)
}

func TestTUIVersionChangeRefusesUnconfirmedOrBlockedPlan(t *testing.T) {
	root := t.TempDir()
	for _, tc := range []struct {
		name   string
		keys   []string
		impact *impactPreview
		err    error
	}{
		{"取消", []string{"3", "本地包", ""}, nil, nil},
		{"EOF", []string{"3", "本地包"}, nil, nil},
		{"预览失败", []string{"3", "本地包", "y"}, nil, errors.New("预览失败")},
		{"负载不明", []string{"3", "本地包", "y"}, &impactPreview{Blocked: []string{"负载不明"}}, nil},
		{"缺失指纹", []string{"3", "本地包", "y"}, &impactPreview{}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ui, _, calls := scriptedTUI(tc.keys)
			ui.previewUpgrade = func(role, action string, args []string) (upgradeResult, error) {
				require.Equal(t, []string{"--dir", root, "--source", "本地包", "--dry-run"}, args)
				return upgradeResult{Fingerprint: "plan", Components: []upgradeComponentResult{{Changed: true, Impact: tc.impact}}}, tc.err
			}
			ui.changeVersion("upgrade", "", "整套部署", []string{"--dir", root})
			require.Empty(t, *calls)
		})
	}
	ui, _, calls := scriptedTUI([]string{"16", "y"})
	ui.previewUpgrade = func(role, action string, args []string) (upgradeResult, error) {
		require.Equal(t, "worker", role)
		require.Equal(t, "rollback", action)
		require.Equal(t, []string{"--dir", root, "--name", "lobby", "--dry-run"}, args)
		return upgradeResult{Fingerprint: "plan", Components: []upgradeComponentResult{{Changed: true}}}, nil
	}
	ui.component(jmctlDeploymentCandidate{Root: root}, jmctlDiscoveredComponent{Role: "worker", NodeName: "lobby"})
	require.Equal(t, [][]string{{"rollback", "worker", "--dir", root, "--name", "lobby", "--expected-plan", "plan"}}, *calls)
}
