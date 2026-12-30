package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func scriptedTUI(lines []string, deployments ...jmctlDeploymentCandidate) (*jmctlTUI, *bytes.Buffer, *[][]string) {
	var output bytes.Buffer
	var calls [][]string
	ui := &jmctlTUI{
		in:  strings.NewReader(strings.Join(lines, "\r\n") + "\r\n"),
		out: &output,
		previewFleet: func(action string, args []string, plan *string) error {
			*plan = "fleet-plan"
			calls = append(calls, append([]string{action}, args...))
			return nil
		},
		discover: func(dirs []string) jmctlDiscoveryResult {
			var result jmctlDiscoveryResult
			for _, c := range deployments {
				if len(dirs) == 0 || sameJmctlPath(c.Root, dirs[0]) {
					result.Candidates = append(result.Candidates, c)
				}
			}
			return result
		},
		run: func(sub string, args []string) error {
			calls = append(calls, append([]string{sub}, args...))
			return nil
		},
	}
	return ui, &output, &calls
}

func TestTUIRequiresTerminal(t *testing.T) {
	in, out, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	defer out.Close()
	null, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer null.Close()
	for _, f := range []*os.File{nil, in, out, null} {
		if isInteractiveTerminal(f) {
			t.Errorf("非交互设备被当作终端 %v", f)
		}
	}
}

func TestTUIInstallModes(t *testing.T) {
	root := filepath.Join(t.TempDir(), "面板 目录")
	tests := []struct {
		mode           string
		lines, want    []string
		embedded       bool
		notice, hidden string
	}{
		{"all", []string{"1", "1", root, "", "8081", "9200", "", "", "", "y"},
			[]string{"all", "--dir", root, "--http-port", "8081", "--grpc-port", "9200", "--cp", "127.0.0.1:9200", "--name", "default", "--apply"},
			true, "full 离线包", "在线下载"},
		{"cp", []string{"2", "制品 目录", "2", root, "", "", "y", "cert.pem", "key.pem", "y"},
			[]string{"cp", "--dir", root, "--source", "制品 目录", "--http-port", "8080", "--grpc-port", "9100", "--grpc-tls", "--grpc-tls-cert-file", "cert.pem", "--grpc-tls-key-file", "key.pem", "--apply"},
			false, "创建管理员", "本机节点标识"},
		{"worker", []string{"1", "3", root, "lobby", "panel.example.com:9100", "9103", "ca.pem", "", "mcbot", "Y"},
			[]string{"worker", "--dir", root, "--cp", "panel.example.com:9100", "--ws-port", "9103", "--grpc-tls", "--grpc-tls-ca-file", "ca.pem", "--grpc-tls-server-name", "panel.example.com", "--mcbot", "mcbot", "--name", "lobby", "--apply"},
			false, "远端面板必须使用 gRPC TLS", "面板 HTTP"},
	}
	for _, tt := range tests {
		t.Run(tt.mode, func(t *testing.T) {
			ui, out, calls := scriptedTUI(tt.lines)
			ui.embedded = tt.embedded
			if got := ui.install(nil, nil); got != root || len(*calls) != 1 || !slices.Equal((*calls)[0], append([]string{"install"}, tt.want...)) {
				t.Fatalf("root=%q calls=%q\n%s", got, *calls, out)
			}
			if !strings.Contains(out.String(), tt.notice) || strings.Contains(out.String(), tt.hidden) {
				t.Fatal(out)
			}
		})
	}
}

func TestTUIFirstLaunchAndResume(t *testing.T) {
	root := filepath.Join(t.TempDir(), "新部署")
	worker := jmctlDiscoveredComponent{Role: "worker", NodeName: "default", Managed: true, InstallPhase: "pending-enrollment"}
	c := jmctlDeploymentCandidate{Root: root, Kind: "managed", Deployment: "main", Managed: true, Components: []jmctlDiscoveredComponent{worker}}
	ui, out, calls := scriptedTUI([]string{"1", "3", root, "", "", "", "", "", "y", "0"})
	ui.discover = func(dirs []string) jmctlDiscoveryResult {
		if len(*calls) > 0 && slices.Equal(dirs, []string{root}) {
			return jmctlDiscoveryResult{Candidates: []jmctlDeploymentCandidate{c}}
		}
		return jmctlDiscoveryResult{}
	}
	if err := ui.start(); err != nil || len(*calls) != 2 || (*calls)[0][0] != "install" || (*calls)[1][0] != "status" || !strings.Contains(out.String(), "接入待注册节点") {
		t.Fatalf("%v %q\n%s", err, *calls, out)
	}
	ui, out, calls = scriptedTUI([]string{"1", "1", "hidden-input", "0"}, c)
	run := ui.run
	ui.run = func(sub string, args []string) error {
		if sub == "worker" {
			buf := make([]byte, len("hidden-input\r\n"))
			if _, err := io.ReadFull(ui.in, buf); err != nil || string(buf) != "hidden-input\r\n" {
				t.Fatalf("下一行已被菜单预读 %v", err)
			}
		}
		return run(sub, args)
	}
	if err := ui.start(); err != nil || len(*calls) != 3 || !slices.Equal((*calls)[1], []string{"worker", "enroll", "--dir", root, "--name", "default"}) ||
		strings.Contains(out.String(), "hidden-input") || strings.Contains(out.String(), "安装向导") || strings.Contains(out.String(), "打开本机面板") {
		t.Fatalf("%v %q\n%s", err, *calls, out)
	}
}

func TestTUIMultipleTargetsAndReadOnly(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	legacy := jmctlDeploymentCandidate{Root: a, Kind: "legacy", Evidence: []string{"worker.yml"}, Conflicts: []string{"旧部署"}}
	c := jmctlDeploymentCandidate{Root: b, Kind: "managed", Managed: true, Components: []jmctlDiscoveredComponent{
		{Role: "worker", NodeName: "a", Managed: true},
		{Role: "worker", NodeName: "b", Managed: true},
	}}
	ui, out, calls := scriptedTUI([]string{"2", "0"}, legacy)
	if err := ui.start(); err != nil || len(*calls) != 3 || !slices.Equal((*calls)[1], []string{"doctor", "--dir", a}) ||
		!strings.Contains(out.String(), "未受管 · 只读") ||
		strings.Contains(out.String(), "添加组件") || strings.Contains(out.String(), "管理节点") {
		t.Fatalf("%v %q\n%s", err, *calls, out)
	}
	ui, out, calls = scriptedTUI([]string{"9", "2", "2", "2", "6", "2", "1", "3"}, legacy, c)
	if err := ui.start(); err != nil || len(*calls) != 5 || !slices.Equal((*calls)[1], []string{"list", "--dir", b, "--worker", "b"}) ||
		!slices.Equal((*calls)[4], []string{"emergency", "--dir", b, "--worker", "a"}) {
		t.Fatalf("%v %q\n%s", err, *calls, out)
	}
}

func TestTUIConfirmsUninstallAndCancelsOnEOF(t *testing.T) {
	root := t.TempDir()
	c := jmctlDeploymentCandidate{Root: root, Kind: "managed", Managed: true, Components: []jmctlDiscoveredComponent{{Role: "control-plane", Managed: true}}}
	ui, out, calls := scriptedTUI([]string{"1", "11", "", "1", "11", "y", "0"}, c)
	if err := ui.start(); err != nil || len(*calls) != 4 || !slices.Equal((*calls)[2], []string{"cp", "uninstall", "--dir", root, "--yes"}) {
		t.Fatalf("%v %q\n%s", err, *calls, out)
	}
	ui, out, calls = scriptedTUI([]string{"1", "2", root, "", "", ""})
	if err := ui.start(); err != nil || len(*calls) != 0 {
		t.Fatalf("EOF 时错误提交 %v %q\n%s", err, *calls, out)
	}
	ui, out, calls = scriptedTUI([]string{"1", "1", "0"}, c)
	run := ui.run
	ui.run = func(sub string, args []string) error {
		if sub == "cp" {
			return errors.New("浏览器不可用")
		}
		return run(sub, args)
	}
	if err := ui.start(); err != nil || len(*calls) != 2 || !strings.Contains(out.String(), "浏览器不可用") {
		t.Fatalf("%v %q\n%s", err, *calls, out)
	}
}

func TestTUIAddWorkerUsesSamePanelAndRestoreKeepsConfiguration(t *testing.T) {
	root := t.TempDir()
	cp := jmctlManifestComponent{Role: "control-plane", Managed: true, ConfigPath: "control-plane.yml"}
	err := os.WriteFile(filepath.Join(root, cp.ConfigPath), []byte("grpc:\n  port: 9200\n  tls:\n    enabled: true\n"), 0600)
	if err != nil {
		t.Fatal(err)
	}
	c := jmctlDeploymentCandidate{Root: root, Managed: true, Kind: "managed", Manifest: &jmctlManifest{Components: []jmctlManifestComponent{cp}},
		Components: []jmctlDiscoveredComponent{{Role: cp.Role, Managed: true}, {Role: "worker", NodeName: "existing", InstallPhase: "detached"}}}
	ui, out, calls := scriptedTUI([]string{"3", "1", "1", "new", "", "", "ca.pem", "panel.example.com", "", "m", "0"}, c)
	want := []string{"install", "worker", "--dir", root, "--cp", "127.0.0.1:9200", "--grpc-tls", "--grpc-tls-ca-file", "ca.pem", "--grpc-tls-server-name", "panel.example.com", "--name", "new", "--no-autostart", "--apply"}
	if err := ui.start(); err != nil || len(*calls) != 3 || !slices.Equal((*calls)[1], want) {
		t.Fatalf("%v %q\n%s", err, *calls, out)
	}
	ui, out, calls = scriptedTUI([]string{"2", "1", "y", "0"}, c)
	want = []string{"install", "worker", "--dir", root, "--name", "existing", "--apply"}
	if err := ui.start(); err != nil || len(*calls) != 3 || !slices.Equal((*calls)[1], want) || !strings.Contains(out.String(), "同版恢复") {
		t.Fatalf("%v %q\n%s", err, *calls, out)
	}
}

func TestTUIRefusesInstallationOverLegacy(t *testing.T) {
	root := t.TempDir()
	ui, out, calls := scriptedTUI([]string{"1", "1", root, "y"}, jmctlDeploymentCandidate{Root: root, Kind: "legacy"})
	if got := ui.install(nil, nil); got != root || len(*calls) != 0 || !strings.Contains(out.String(), "已有部署") {
		t.Fatalf("root=%s %q\n%s", got, *calls, out)
	}
}
