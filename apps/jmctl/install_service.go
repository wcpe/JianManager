package main

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
)

// ServiceRegistrationPlan 描述需要权限的服务注册动作，但不会执行注册。
// 写出计划后，管理员可以先审阅最终命令，再决定是否应用。
type ServiceRegistrationPlan struct {
	InstallRoot      string   `json:"installRoot"`
	Platform         string   `json:"platform"`
	ServiceScope     string   `json:"serviceScope,omitempty"`
	Role             string   `json:"role"`
	NodeName         string   `json:"nodeName,omitempty"`
	ServiceName      string   `json:"serviceName"`
	ProgramPath      string   `json:"programPath"`
	WorkingDirectory string   `json:"workingDirectory"`
	Arguments        []string `json:"arguments,omitempty"`
	Environment      []string `json:"environment,omitempty"`
	SCMCommand       []string `json:"scmCommand,omitempty"`
	SCMRestartDelays []int    `json:"scmRestartDelaysSeconds,omitempty"`
	SystemdUnit      string   `json:"systemdUnit,omitempty"`
	AutoStart        bool     `json:"autoStart"`
}

// 服务名同时进入命令参数、文件名和注册表子键，不接受路径、选项或模板单元。
var registrationName = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9_-]{0,127}$")

// BuildServiceRegistrationPlan 生成平台相关的注册元数据，不操作 SCM 或 systemd。
func BuildServiceRegistrationPlan(root string, component jmctlManifestComponent) (ServiceRegistrationPlan, error) {
	return buildServiceRegistrationPlan(root, component, runtime.GOOS)
}

func buildServiceRegistrationPlan(root string, c jmctlManifestComponent, platform string) (ServiceRegistrationPlan, error) {
	var plan ServiceRegistrationPlan
	if !validPlatformServiceScope(platform, c.ServiceScope) {
		return plan, fmt.Errorf("%w: %s 不支持服务范围 %q", ErrServiceUnsupported, platform, c.ServiceScope)
	}
	if strings.TrimSpace(root) == "" {
		return plan, fmt.Errorf("缺少服务安装根")
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return plan, fmt.Errorf("解析服务安装根失败: %w", err)
	}
	dir := "cp"
	name := c.ServiceName
	switch c.Role {
	case "control-plane":
		if c.NodeName != "" {
			return plan, fmt.Errorf("面板服务不能指定 Worker 名称")
		}
		if name == "" {
			name = "jianmanager-cp"
		}
	case "worker":
		if !validWorkerName(c.NodeName) {
			return plan, fmt.Errorf("Worker 名称无效")
		}
		dir = filepath.Join("workers", c.NodeName)
		if name == "" {
			name = "jianmanager-worker-" + c.NodeName
		}
	default:
		return plan, fmt.Errorf("不支持的服务角色 %q", c.Role)
	}
	if !registrationName.MatchString(name) {
		return plan, fmt.Errorf("服务名称无效 %q", name)
	}
	working := filepath.Join(root, dir)
	if c.ConfigPath == "" {
		c.ConfigPath = filepath.Join(dir, c.Role+".yml")
	}
	if c.DataPath == "" {
		c.DataPath = filepath.Join(dir, "data")
	}
	// 不允许一个节点的服务记录指向另一节点的程序、配置或数据。
	paths := []string{c.ProgramPath, c.ConfigPath, c.DataPath}
	for i, rel := range paths {
		path, err := jmctlSafePath(root, rel)
		if err != nil || strings.ContainsAny(path, "\r\n\x00") || (platform == "windows" && strings.ContainsAny(path, "\"|")) {
			return plan, fmt.Errorf("服务路径不安全 %q", rel)
		}
		child, err := filepath.Rel(working, path)
		if err != nil || child == "." || !filepath.IsLocal(child) {
			return plan, fmt.Errorf("服务路径不在组件目录内 %q", rel)
		}
		paths[i] = path
	}
	plan = ServiceRegistrationPlan{
		InstallRoot: root, Platform: platform, Role: c.Role, NodeName: c.NodeName,
		ServiceName: name, ProgramPath: paths[0], WorkingDirectory: working,
		// 两个程序都把首个位置参数当作配置文件，数据根统一走环境变量。
		Arguments: []string{paths[1]},
		Environment: []string{
			"JIANMANAGER_JMCTL_MANAGED=1",
			"JIANMANAGER_JMCTL_SERVICE=" + name,
			"JIANMANAGER_DATA_DIR=" + paths[2],
			"JIANMANAGER_JMCTL_WORKDIR=" + working,
		},
		AutoStart: c.AutoStart,
	}
	if c.Role == "control-plane" && c.GRPCBind != "" {
		if net.ParseIP(c.GRPCBind) == nil {
			return ServiceRegistrationPlan{}, fmt.Errorf("面板 gRPC 绑定地址无效")
		}
		plan.Environment = append(plan.Environment, "JIANMANAGER_JMCTL_GRPC_BIND="+c.GRPCBind)
	}
	switch platform {
	case "windows":
		// 开机策略在环境和恢复规则写入后单独切换，避免中断留下可自启的半成品。
		plan.SCMCommand = []string{"sc.exe", "create", name, "binPath=", plan.scmImagePath(), "start=", "demand"}
		plan.SCMRestartDelays = []int{5, 15, 30}
	case "linux":
		// 历史系统级计划不含此字段，保留其原始序列化形式以便升级时逐字节核验。
		if c.ServiceScope == "user" {
			plan.ServiceScope = "user"
		}
		plan.SystemdUnit = RenderSystemdUnit(plan)
	default:
		return ServiceRegistrationPlan{}, ErrServiceUnsupported
	}
	return plan, nil
}

func (plan ServiceRegistrationPlan) scmImagePath() string {
	return "\"" + strings.Join(append([]string{plan.ProgramPath}, plan.Arguments...), "\" \"") + "\""
}

func (plan ServiceRegistrationPlan) unitPath() string {
	return filepath.Join(plan.InstallRoot, "services", plan.ServiceName+".service")
}

// RenderSystemdUnit 生成可链接的 unit，启动策略由对应管理器的 enable/disable 独立管理。
func RenderSystemdUnit(plan ServiceRegistrationPlan) string {
	// WorkingDirectory 取整行路径，ExecStart 和 Environment 按单词解析。
	// 百分号会展开为 systemd specifier，冒号前缀禁止解析路径中的环境变量。
	literal := func(s string) string { return strings.ReplaceAll(s, "%", "%%") }
	var b strings.Builder
	fmt.Fprintf(&b, "[Unit]\nDescription=JianManager %s\nAfter=network-online.target\nStartLimitIntervalSec=300\nStartLimitBurst=4\n\n[Service]\nType=simple\nWorkingDirectory=%s\nExecStart=:%s", plan.Role, literal(plan.WorkingDirectory), strconv.Quote(literal(plan.ProgramPath)))
	for _, arg := range plan.Arguments {
		fmt.Fprintf(&b, " %s", strconv.Quote(literal(arg)))
	}
	b.WriteByte('\n')
	for _, env := range plan.Environment {
		fmt.Fprintf(&b, "Environment=%s\n", strconv.Quote(literal(env)))
	}
	if plan.Role == "worker" {
		// 只停止 Worker 主进程，保留同一 cgroup 中的实例守护进程。
		b.WriteString("KillMode=process\n")
	}
	target := "multi-user.target"
	if plan.ServiceScope == "user" {
		target = "default.target"
	}
	fmt.Fprintf(&b, "Restart=on-failure\nRestartSec=5\nRestartPreventExitStatus=78\n\n[Install]\nWantedBy=%s\n", target)
	return b.String()
}

// WriteServiceRegistrationPlans 只发布本次新增组件的计划，已链接到 systemd 的文件不得被静默替换。
func WriteServiceRegistrationPlans(root string, components []jmctlManifestComponent) ([]string, error) {
	serviceDir, err := filepath.Abs(filepath.Join(root, "services"))
	if err != nil {
		return nil, err
	}
	if err := rejectInstallLinks(serviceDir); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(serviceDir, 0o755); err != nil {
		return nil, fmt.Errorf("创建服务计划目录失败: %w", err)
	}
	var paths []string
	complete := false
	defer func() {
		if !complete {
			for _, path := range paths {
				_ = os.Remove(path)
			}
		}
	}()
	for _, c := range components {
		if c.Role == "jmctl" {
			continue
		}
		plan, err := BuildServiceRegistrationPlan(root, c)
		if err != nil {
			return nil, err
		}
		data, err := json.MarshalIndent(plan, "", "  ")
		if err != nil {
			return nil, err
		}
		path := filepath.Join(serviceDir, plan.ServiceName+".json")
		if err := writeNewServiceFile(path, append(data, '\n'), 0o600); err != nil {
			return nil, err
		}
		paths = append(paths, path)
		if plan.SystemdUnit != "" {
			if err := writeNewServiceFile(plan.unitPath(), []byte(plan.SystemdUnit), 0o644); err != nil {
				return nil, err
			}
			paths = append(paths, plan.unitPath())
		}
	}
	complete = true
	return paths, nil
}

func writeNewServiceFile(path string, data []byte, mode os.FileMode) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return fmt.Errorf("创建服务计划失败: %w", err)
	}
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(path)
		return fmt.Errorf("写入服务计划失败: %w", err)
	}
	return nil
}
