package embed

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

// TestInstallScripts_NonEmpty 内嵌的一键安装脚本不得为空（一键安装依赖 CP 托管脚本）。
//
// 空字节会让 CP 的 /install-worker.sh 回 503 INSTALL_SCRIPT_UNAVAILABLE，
// 一键命令 `curl <cp>/install-worker.sh | sh` 直接失败。
func TestInstallScripts_NonEmpty(t *testing.T) {
	if len(InstallWorkerScriptSh()) == 0 {
		t.Fatal("内嵌 install-worker.sh 为空")
	}
	if len(InstallWorkerScriptPs1()) == 0 {
		t.Fatal("内嵌 install-worker.ps1 为空")
	}
}

// TestInstallWorkerScript_KillModeProcess 守护 worker systemd 单元含 KillMode=process。
//
// daemon wrapper 必须在 Worker 重启后存活：缺此则 systemd 默认
// control-group 会连坐 SIGKILL cgroup 内经 setsid 脱离的 wrapper，游戏服随之被杀、
// 命中「清理残留」而非「接管重连」。
//
// 这条断言原本住在 internal/controlplane/embed/install_scripts_test.go，随「嵌入包搬到
// scripts/embed、脚本合并为一份」一起被删——但被删掉的是副本一致性守护（无副本后无对象），
// 这一条是**内容守护**，对象（脚本本身）还在，不能一并消失。故迁到新家。
func TestInstallWorkerScript_KillModeProcess(t *testing.T) {
	body := InstallWorkerScriptSh()
	// 光有这一串不够——必须在 [Service] 段里且是配置行（不是注释），
	// 否则 systemd 根本不认。脚本里恰好有 `# KillMode=process：…` 的注释行，
	// 单用 bytes.Contains 会被它蒙混过关，所以按段+非注释行判定。
	svc := serviceSection(body)
	if svc == nil {
		t.Fatal("install-worker.sh 里找不到 [Service] 段")
	}
	if hasConfigLine(svc, "KillMode=process") {
		return
	}
	// 区分两种失败形态，让排查方向不同：写错位置 vs 压根没写。
	if hasConfigLine(body, "KillMode=process") {
		t.Fatal("KillMode=process 写在 [Service] 段外（写在段外 systemd 不生效）")
	}
	t.Fatal("install-worker.sh 缺少 KillMode=process（daemon wrapper 需逃过 systemd cgroup 连坐）")
}

// TestInstallWorkerScript_JmctlShaExtract 运行脚本里真实的 want_sha 提取管线,
// 验证它能从 CP 下发的紧凑 manifest(c.JSON 无空格输出)逐条目取到 sha256。
//
// 回归对象:旧管线用 awk 假设美化格式 `"file": "x"`,对紧凑 JSON 输出 want_sha 恒空,
// 导致安装脚本静默跳过 sha256 校验与同版本比对。
func TestInstallWorkerScript_JmctlShaExtract(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("提取管线依赖 POSIX sh/tr/grep,Windows 无对应执行环境")
	}
	// 从内嵌脚本里抽出整段 want_sha="$(...)" 赋值,原样执行——
	// 测的是脚本真实管线而非其复制品,改坏立即被测出。
	scriptBody := InstallWorkerScriptSh()
	m := regexp.MustCompile(`(?s)want_sha="\$\(.*?\)"`).Find(scriptBody)
	if len(m) == 0 {
		t.Fatal("install-worker.sh 里找不到 want_sha 提取管线")
	}
	const shaLinux = "aabbccddee001122334455667788990011223344556677889900112233445566"
	const shaWin = "ffeeddccbbaa99887766554433221100ffeeddccbbaa99887766554433221100"
	manifest := fmt.Sprintf(
		`{"version":"v0","assets":[`+
			`{"os":"linux","arch":"amd64","file":"jmctl-linux-amd64","sha256":"%s","size":1},`+
			`{"os":"windows","arch":"amd64","file":"jmctl-windows-amd64.exe","sha256":"%s","size":1}]}`,
		shaLinux, shaWin)
	for _, tc := range []struct {
		file, want string
	}{
		{"jmctl-linux-amd64", shaLinux},
		{"jmctl-windows-amd64.exe", shaWin},
		{"jmctl-darwin-arm64", ""}, // 无此条目:取空而非串台
	} {
		snippet := fmt.Sprintf("manifest='%s'; jmctl_file='%s'; %s; printf '%%s' \"$want_sha\"",
			manifest, tc.file, m)
		out, err := exec.Command("sh", "-c", snippet).Output()
		if err != nil {
			t.Fatalf("%s: 管线执行失败: %v", tc.file, err)
		}
		if got := strings.TrimSpace(string(out)); got != tc.want {
			t.Fatalf("%s: want_sha = %q,期望 %q", tc.file, got, tc.want)
		}
	}
}

// 使用隔离的用户目录与服务命令替身，验证服务进程实际得到的配置。
func TestInstallWorkerScript_TLS(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("需要 POSIX shell")
	}
	dir := t.TempDir()
	writeCommand := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	writeCommand("loginctl", "printf 'yes\\n'")
	writeCommand("systemctl", "exit 0")
	writeCommand("jianmanager-worker", `printf 'TLS=%s;%s;%s\n' "$JIANMANAGER_GRPC_TLS_ENABLED" "$JIANMANAGER_GRPC_TLS_CA_FILE" "$JIANMANAGER_GRPC_TLS_SERVER_NAME"`)
	run := func(extra ...string) string {
		t.Helper()
		args := []string{"-s", "--", "--install-dir", dir, "--control-plane", "cp:9100", "--skip-download", "--no-jmctl"}
		cmd := exec.Command("sh", append(args, extra...)...)
		cmd.Dir = dir
		cmd.Stdin = bytes.NewReader(InstallWorkerScriptSh())
		cmd.Env = []string{"HOME=" + dir, "PATH=" + dir + ":" + os.Getenv("PATH"), "JIANMANAGER_ENROLL_TOKEN=jmet_setup",
			"JIANMANAGER_GRPC_TLS_ENABLED=true", "JIANMANAGER_GRPC_TLS_CA_FILE=/test/root 100%.pem", "JIANMANAGER_GRPC_TLS_SERVER_NAME=env.example"}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("模拟安装失败 %v，输出 %s", err, out)
		}
		return string(out)
	}
	run("--service", "--service-scope", "user", "--service-name", "test-worker")
	unit, err := os.ReadFile(filepath.Join(dir, ".config/systemd/user/test-worker.service"))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range []string{"ENABLED=true", "CA_FILE=/test/root 100%%.pem", "SERVER_NAME=env.example"} {
		if !hasConfigLine(serviceSection(unit), `Environment="JIANMANAGER_GRPC_TLS_`+entry+`"`) {
			t.Errorf("服务缺少 TLS 环境配置 %q", entry)
		}
	}
	// 控制面地址必须写正式键 JIANMANAGER_CONTROL_PLANE_GRPC（运行期 BindEnv 正式键优先；
	// 写旧别名会与 DEPLOY.md 相反，两键并存且值不同时造成首次安装与重启后地址漂移）。
	if !hasConfigLine(serviceSection(unit), "Environment=JIANMANAGER_CONTROL_PLANE_GRPC=cp:9100") {
		t.Error("服务缺少正式键环境配置 Environment=JIANMANAGER_CONTROL_PLANE_GRPC=cp:9100")
	}
	if hasConfigLine(serviceSection(unit), "Environment=JIANMANAGER_CONTROL_PLANE=") {
		t.Error("服务不应再写旧别名 Environment=JIANMANAGER_CONTROL_PLANE=")
	}
	out := run("--grpc-tls", "--grpc-tls-ca-file", "/etc/ca bundle.pem", "--grpc-tls-server-name", "cp.example")
	if !strings.Contains(out, "TLS=true;/etc/ca bundle.pem;cp.example") {
		t.Fatalf("前台启动未使用显式 TLS 参数，输出 %s", out)
	}
}

func TestInstallWorkerPowerShell_TLS(t *testing.T) {
	body := string(InstallWorkerScriptPs1())
	for _, arg := range []string{"$GrpcTls", "$GrpcTlsCAFile", "$GrpcTlsServerName"} {
		if !strings.Contains(body, arg) {
			t.Errorf("安装脚本缺少参数 %s", arg)
		}
	}
	for _, suffix := range []string{"ENABLED", "CA_FILE", "SERVER_NAME"} {
		if !strings.Contains(body, "JIANMANAGER_GRPC_TLS_"+suffix) {
			t.Errorf("服务环境缺少 TLS 参数 %s", suffix)
		}
	}
	// 控制面地址写正式键、不再写旧别名（与 install-worker.sh 同口径）。
	if !strings.Contains(body, "JIANMANAGER_CONTROL_PLANE_GRPC=") {
		t.Error("服务环境缺少正式键 JIANMANAGER_CONTROL_PLANE_GRPC")
	}
	if strings.Contains(body, `"JIANMANAGER_CONTROL_PLANE=$ControlPlane"`) {
		t.Error("服务环境不应再写旧别名 JIANMANAGER_CONTROL_PLANE")
	}
}

// hasConfigLine 报告块里是否存在以 prefix 开头的**配置行**（跳过空行与 # 注释行）。
func hasConfigLine(block []byte, prefix string) bool {
	for _, line := range bytes.Split(block, []byte("\n")) {
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) == 0 || trimmed[0] == '#' {
			continue
		}
		if bytes.HasPrefix(trimmed, []byte(prefix)) {
			return true
		}
	}
	return false
}

// serviceSection 返回 [Service] 到下一个段头（`[Xxx]`）之间的内容，找不到则 nil。
func serviceSection(body []byte) []byte {
	const head = "[Service]"
	i := bytes.Index(body, []byte(head))
	if i < 0 {
		return nil
	}
	rest := body[i+len(head):]
	// 段头形如行首 '[' …… ']'
	for off := 0; off < len(rest); {
		nl := bytes.IndexByte(rest[off:], '\n')
		if nl < 0 {
			return rest
		}
		line := rest[off : off+nl+1]
		if trimmed := bytes.TrimSpace(line); len(trimmed) > 0 && trimmed[0] == '[' {
			return rest[:off]
		}
		off += nl + 1
	}
	return rest
}
