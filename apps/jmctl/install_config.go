package main

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/wcpe/JianManager/internal/platform/grpctransport"
	"github.com/wcpe/JianManager/internal/worker/register"
	"gopkg.in/yaml.v3"
)

type InstallOptions struct {
	Guided                     *guidedOptions `json:"guided,omitempty"`
	Scope                      string
	GRPCBind                   string
	TLS                        TLSInstallOptions
	HTTPPort, GRPCPort, WSPort int
	MCBot                      string
	NoAutostart                bool
}

// 只读写由安装器确定的字段，既有配置保留原文件，不经结构体回写。
type installCPConfig struct {
	FirstRun *localFirstRun `yaml:"first_run,omitempty" json:",omitempty"`
	DataDir  string         `yaml:"data_dir"`
	Server   struct {
		Host          string
		Port          int
		Deployment    string `yaml:"deployment,omitempty" json:",omitempty"`
		TestVerifyKey string `yaml:"test_verify_key,omitempty" json:",omitempty"`
	}
	GRPC struct {
		Port int
		TLS  grpctransport.ServerTLS
	}
	Database struct {
		Driver string
		DSN    string
	}
}

type installWorkerConfig struct {
	LogVL           *guidedLog `yaml:"log_vl,omitempty" json:",omitempty"`
	Name            string
	ControlPlane    string `yaml:"control_plane"`
	DataDir         string `yaml:"data_dir"`
	EnrollTokenFile string `yaml:"enroll_token_file"`
	GRPC            struct{ TLS grpctransport.ClientTLS }
	WS              struct{ Port int }
	BotWorker       struct{ Binary string } `yaml:"bot_worker,omitempty"`
}

type installSettings struct {
	bootstrap            *guidedMaterial
	logPackage           []byte
	cp                   installCPConfig
	grpcBind             string
	worker               installWorkerConfig
	binding              register.Binding
	botSource, botDigest string
	hasIdentity          bool
}

func readInstallConfig(root string, c jmctlManifestComponent, dst any) error {
	path, err := jmctlSafePath(root, c.ConfigPath)
	if err != nil {
		return err
	}
	if err := rejectInstallLinks(path); err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("组件配置不是普通文件: %s", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := yaml.Unmarshal(data, dst); err != nil {
		return fmt.Errorf("无法解析组件配置 %s", path)
	}
	return nil
}

func (s *installSettings) resolve(p *InstallPlan, m *jmctlManifest) error {
	opts := p.Request.Options
	if opts.GRPCBind != "" {
		ip := net.ParseIP(opts.GRPCBind)
		if ip == nil || p.Request.Mode == InstallWorker {
			return errors.New("只能在安装面板时指定有效的 gRPC 监听 IP")
		}
		s.grpcBind = ip.String()
	}
	for _, port := range []int{opts.HTTPPort, opts.GRPCPort, opts.WSPort} {
		if port < 0 || port > 65535 {
			return errors.New("端口必须在 1 到 65535 之间")
		}
	}
	occupied := map[int]bool{}
	var hadCP, hadWorker bool
	for _, c := range m.Components {
		switch c.Role {
		case "control-plane":
			if s.grpcBind != "" && s.grpcBind != c.GRPCBind {
				return errors.New("面板 gRPC 监听地址与安装参数不一致，禁止通过续装修改配置")
			}
			s.grpcBind = c.GRPCBind
			if err := readInstallConfig(p.Root, c, &s.cp); err != nil {
				return err
			}
			hadCP = true
		case "worker":
			var cfg installWorkerConfig
			if err := readInstallConfig(p.Root, c, &cfg); err != nil {
				return err
			}
			if p.Request.Mode != InstallCP && c.NodeName == p.Request.WorkerName {
				s.worker = cfg
				hadWorker = true
			} else {
				occupied[cfg.WS.Port] = true
			}
		}
	}
	if !hadCP {
		s.cp.Server.Host = "127.0.0.1"
		s.cp.Server.Port = opts.HTTPPort
		if s.cp.Server.Port == 0 {
			s.cp.Server.Port = 8080
		}
		s.cp.GRPC.Port = opts.GRPCPort
		if s.cp.GRPC.Port == 0 {
			s.cp.GRPC.Port = 9100
		}
		s.cp.DataDir = filepath.Join(p.Root, "cp", "data")
		s.cp.Database.Driver = "sqlite"
		s.cp.Database.DSN = filepath.Join(s.cp.DataDir, "jianmanager.db")
	} else if opts.HTTPPort != 0 && opts.HTTPPort != s.cp.Server.Port || opts.GRPCPort != 0 && opts.GRPCPort != s.cp.GRPC.Port {
		return errors.New("既有面板端口与安装参数不一致，禁止通过续装修改配置")
	}
	if hadCP || p.Request.Mode != InstallWorker {
		for _, port := range []int{s.cp.Server.Port, s.cp.GRPC.Port} {
			if port < 1 || port > 65535 || occupied[port] {
				return fmt.Errorf("面板端口无效或与同根组件冲突: %d", port)
			}
			occupied[port] = true
		}
	}
	if p.Request.Mode != InstallCP {
		if !hadWorker {
			s.worker.Name = p.Request.WorkerName
			s.worker.DataDir = filepath.Join(p.Root, "workers", s.worker.Name, "data")
			etc := filepath.Join(s.worker.DataDir, "etc")
			s.worker.EnrollTokenFile = filepath.Join(etc, "jmctl-enroll.token")
			s.worker.WS.Port = opts.WSPort
			if s.worker.WS.Port == 0 {
				s.worker.WS.Port = 9102
				for occupied[s.worker.WS.Port] {
					s.worker.WS.Port++
				}
			}
		} else if opts.WSPort != 0 && opts.WSPort != s.worker.WS.Port {
			return errors.New("已有 Worker 的 WS 端口与安装参数不一致")
		}
		if s.worker.WS.Port < 1 || s.worker.WS.Port > 65535 || occupied[s.worker.WS.Port] {
			return fmt.Errorf("WS 端口无效或与同根组件冲突: %d", s.worker.WS.Port)
		}
	}
	if opts.Guided != nil {
		if err := s.resolveGuided(p, hadCP, hadWorker); err != nil {
			return err
		}
	} else if err := s.resolveTLS(p, hadCP, hadWorker); err != nil {
		return err
	}
	return s.resolveBot(opts.MCBot, p.Request.Mode, hadWorker)
}

func (s *installSettings) resolveTLS(p *InstallPlan, hadCP, hadWorker bool) error {
	t := p.Request.Options.TLS
	for _, ptr := range []*string{&t.CertFile, &t.KeyFile, &t.CAFile} {
		if *ptr == "" {
			continue
		}
		abs, err := filepath.Abs(strings.TrimSpace(*ptr))
		if err != nil {
			return err
		}
		*ptr = abs
	}
	installCP := p.Request.Mode != InstallWorker
	installWorker := p.Request.Mode != InstallCP
	var localHost string
	if hadCP && installCP && t.CertFile == "" && t.KeyFile == "" {
		t.CertFile, t.KeyFile = s.cp.GRPC.TLS.CertFile, s.cp.GRPC.TLS.KeyFile
		t.Enabled = t.Enabled || s.cp.GRPC.TLS.Enabled
	}
	if installWorker {
		if hadWorker {
			old := s.worker.GRPC.TLS
			if t.ControlPlane == "" {
				t.ControlPlane = s.worker.ControlPlane
			}
			if t.CAFile == "" {
				t.CAFile = old.CAFile
			}
			if t.ServerName == "" {
				t.ServerName = old.ServerName
			}
			t.Enabled = t.Enabled || old.Enabled
		}
		if t.ControlPlane == "" {
			host := s.grpcBind
			switch host {
			case "", "0.0.0.0":
				host = "127.0.0.1"
			case "::":
				host = "::1"
			}
			t.ControlPlane = net.JoinHostPort(host, strconv.Itoa(s.cp.GRPC.Port))
		}
		host, port, err := net.SplitHostPort(strings.ToLower(strings.TrimSpace(t.ControlPlane)))
		number, portErr := strconv.Atoi(port)
		if err != nil || portErr != nil || number < 1 || number > 65535 || host == "" || strings.ContainsAny(host, "/@\\?# \t\r\n") {
			return errors.New("Worker 的面板目标必须为 gRPC 主机名或 IP 和端口")
		}
		t.ControlPlane = net.JoinHostPort(host, strconv.Itoa(number))
		// 显式填写本机地址与省略 --cp 使用相同的 TLS 规则。其他端口可能属于另一套部署。
		if hadCP || installCP {
			localHost, err = localPanelHost(t.ControlPlane, s.grpcBind, s.cp.GRPC.Port)
			if err != nil {
				return err
			}
			if localHost != "" {
				t.Enabled = t.Enabled || s.cp.GRPC.TLS.Enabled
			}
		}
		if host != "localhost" && !net.ParseIP(host).IsLoopback() && !t.Enabled && t.CAFile == "" && t.ServerName == "" && t.CertFile == "" {
			return errors.New("非回环面板地址必须启用 gRPC TLS")
		}
	}
	if !installCP && (t.CertFile != "" || t.KeyFile != "") {
		return errors.New("Worker 安装不能指定面板证书或私钥")
	}
	tls, err := ValidateTLSInstall(t, installCP)
	if err != nil {
		return err
	}
	if installCP {
		server := grpctransport.ServerTLS{Enabled: tls.Enabled, CertFile: tls.CertFile, KeyFile: tls.KeyFile}
		if hadCP && server != s.cp.GRPC.TLS {
			return errors.New("面板 TLS 配置不符，拒绝替换现有配置")
		}
		s.cp.GRPC.TLS = server
	}
	if installWorker {
		client := grpctransport.ClientTLS{Enabled: tls.Enabled, CAFile: tls.CAFile, ServerName: tls.ServerName}
		if hadWorker && (client != s.worker.GRPC.TLS || t.ControlPlane != s.worker.ControlPlane) {
			return errors.New("已有节点与面板地址或 TLS 参数不符，拒绝重新绑定")
		}
		s.worker.ControlPlane, s.worker.GRPC.TLS = t.ControlPlane, client
		if localHost != "" {
			if err := checkLocalPanelTLS(p.Root, localHost, s.cp, s.worker); err != nil {
				return err
			}
		}
		if tls.Binding != nil {
			s.binding = *tls.Binding
		} else {
			s.binding, err = register.NewBinding(t.ControlPlane, client)
		}
	}
	return err
}

func (s *installSettings) resolveBot(path string, mode InstallMode, existing bool) error {
	target := filepath.Join(filepath.Dir(s.worker.DataDir), "bin", installBinaryName("mcbot"))
	if path == "" {
		if existing && s.worker.BotWorker.Binary != "" {
			if !sameJmctlPath(target, s.worker.BotWorker.Binary) {
				return errors.New("已有 mcbot 配置不属于受管目录")
			}
			if err := rejectInstallLinks(target); err != nil {
				return err
			}
			return validateMcbotImage(target)
		}
		return nil
	}
	if mode == InstallCP {
		return errors.New("mcbot 需要安装 Worker")
	}
	src, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	if err := rejectInstallLinks(src); err != nil {
		return err
	}
	s.botSource = src
	s.botDigest, err = digestMcbotImage(src)
	if err != nil {
		return err
	}
	if existing {
		if target != s.worker.BotWorker.Binary {
			return errors.New("续装不允许更改 mcbot 配置")
		}
		return verifyExistingBinary(target, s.botDigest)
	}
	s.worker.BotWorker.Binary = target
	return nil
}

func (s *installSettings) configure(c *jmctlManifestComponent) {
	if c.Role == "control-plane" {
		c.GRPCBind = s.grpcBind
	}
	if c.Role != "worker" {
		return
	}
	c.ControlPlaneAddress = s.binding.ControlPlane
	c.TLSMode = "plaintext"
	if s.binding.TLSEnabled {
		c.TLSMode = "tls"
	}
	c.TLSServerName = s.binding.ServerName
	c.TLSMaterialFingerprint = s.binding.CAFingerprint
}

// validateInstallWorkerBinding 在交付一次性凭据前再次检查目标及 CA 指纹。
func validateInstallWorkerBinding(c jmctlManifestComponent, cfg installWorkerConfig) error {
	current, err := register.NewBinding(cfg.ControlPlane, cfg.GRPC.TLS)
	if err != nil {
		return err
	}
	mode := "plaintext"
	if current.TLSEnabled {
		mode = "tls"
	}
	if cfg.Name != c.NodeName || current.ControlPlane != c.ControlPlaneAddress || current.ServerName != c.TLSServerName ||
		mode != c.TLSMode || current.CAFingerprint != c.TLSMaterialFingerprint {
		return errors.New("节点面板绑定与安装记录不一致")
	}
	return nil
}

func verifyExistingBinary(path, digest string) error {
	if err := rejectInstallLinks(path); err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("已安装程序缺失，请先修复: %s", path)
	}
	got, _, err := sha256File(path)
	if err != nil || got != digest {
		return fmt.Errorf("已安装程序摘要不符，请先修复: %s", path)
	}
	return nil
}

// 导入的会话密钥沿用原始字节。新装仍生成 32 字节随机值并编码为十六进制。
func validInstallJWTKey(data []byte) bool {
	return len(data) <= 4096 && len(bytes.TrimSpace(data)) > 0 && !bytes.ContainsAny(data, "\x00\r\n")
}

// 同版续办复核旧路径和凭据文件，禁止补写或替换秘密。
func (s *installSettings) reuse(p *InstallPlan, c *jmctlManifestComponent) error {
	program := filepath.Join(p.Root, c.ProgramPath)
	if err := verifyExistingBinary(program, c.SHA256); err != nil {
		return err
	}
	if c.Role == "jmctl" {
		return nil
	}
	data := filepath.Join(p.Root, c.DataPath)
	etc := filepath.Join(data, "etc")
	if err := rejectInstallLinks(etc); err != nil {
		return err
	}
	if info, err := os.Stat(etc); err != nil || !info.IsDir() {
		return errors.New("已有数据或凭据目录缺失，停止续装")
	}
	if c.Role == "control-plane" {
		db := filepath.Join(data, "jianmanager.db")
		if s.cp.DataDir != data || s.cp.Database.Driver != "sqlite" || s.cp.Database.DSN != db {
			return errors.New("面板数据根或原数据库路径不一致，拒绝接管")
		}
		if err := rejectInstallLinks(db); err != nil {
			return err
		}
		key := filepath.Join(etc, "jmctl-jwt.key")
		info, err := os.Lstat(key)
		if err != nil || !info.Mode().IsRegular() || isInstallLink(info) || info.Size() < 1 || info.Size() > 4096 ||
			(runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0) {
			return errors.New("面板原有私钥缺失或权限不安全，禁止重新生成")
		}
		secret, err := os.ReadFile(key)
		defer clear(secret)
		if err != nil || !validInstallJWTKey(secret) {
			return errors.New("面板原有私钥格式无效，禁止重新生成")
		}
		return nil
	}
	emergency := filepath.Join(filepath.Dir(program), "bin", installBinaryName("jmctl"))
	if err := verifyExistingBinary(emergency, p.Artifacts[0].Entry.SHA256); err != nil {
		return err
	}
	if s.worker.DataDir != data || s.worker.Name != c.NodeName || s.worker.EnrollTokenFile != filepath.Join(etc, "jmctl-enroll.token") {
		return errors.New("节点名称、凭据或数据路径不一致，拒绝接管")
	}
	if err := rejectInstallLinks(s.worker.EnrollTokenFile); err != nil {
		return err
	}
	if err := validateInstallWorkerBinding(*c, s.worker); err != nil {
		return err
	}
	if err := rejectInstallLinks(register.BindingPath(etc)); err != nil {
		return err
	}
	bound, err := register.LoadBinding(etc)
	if err != nil {
		return err
	}
	if bound != nil {
		if err := bound.ValidateCurrent(s.worker.ControlPlane, s.worker.GRPC.TLS); err != nil {
			return err
		}
	}
	info, err := os.Lstat(register.IdentityPath(etc))
	if errors.Is(err, os.ErrNotExist) {
		if bound != nil || c.InstallPhase == "enrolled" {
			return errors.New("已有节点身份缺失，请先核对")
		}
		return nil
	}
	if err != nil || !info.Mode().IsRegular() || isInstallLink(info) || info.Size() == 0 || bound == nil {
		return errors.New("已有节点身份或绑定状态异常，请先核对")
	}
	s.hasIdentity = true
	return nil
}

func (s *installSettings) planConfig(files map[string]installFile, c jmctlManifestComponent) error {
	var config any
	switch c.Role {
	case "control-plane":
		config = s.cp
		if s.bootstrap != nil {
			etc := filepath.Join(c.DataPath, "etc")
			files[filepath.Join(etc, "local.crt")] = installContent(s.bootstrap.Certificate, 0600)
			files[filepath.Join(etc, "local.key")] = installContent(s.bootstrap.Key, 0600)
		}
		files[filepath.Join(c.DataPath, "etc", "jmctl-jwt.key")] = installFile{mode: 0600, secret: true}
	case "worker":
		config = s.worker
		if s.bootstrap != nil {
			files[filepath.Join(c.DataPath, "etc", logArchiveName())] = installContent(s.logPackage, 0600)
		}
		if s.botSource != "" {
			target := filepath.Join(filepath.Dir(c.ConfigPath), "bin", installBinaryName("mcbot"))
			files[target] = installFile{source: s.botSource, digest: s.botDigest}
		}
	default:
		return errors.New("未知组件配置")
	}
	data, err := yaml.Marshal(config)
	if err != nil {
		return err
	}
	files[filepath.FromSlash(c.ConfigPath)] = installContent(data, 0600)
	return nil
}
