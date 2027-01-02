package main

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/wcpe/JianManager/internal/platform/grpctransport"
	"github.com/wcpe/JianManager/internal/platform/logasset"
	"github.com/wcpe/JianManager/internal/platform/managedsvc"
	"github.com/wcpe/JianManager/internal/worker/register"
)

type guidedOptions struct {
	Bind, Allow, Alias, MirrorDir, MirrorRepo, PublicKeyFile, LogPackage string
	LogPort                                                              int
}
type localFirstRun struct {
	Worker     string `yaml:"worker"`
	Networks   string `yaml:"networks"`
	Alias      string `yaml:"alias,omitempty"`
	Device     string `yaml:"device,omitempty"`
	MirrorDir  string `yaml:"mirror_dir,omitempty"`
	MirrorRepo string `yaml:"mirror_repo,omitempty"`
}
type guidedLog struct {
	Package  string `yaml:"package_path"`
	Username string `yaml:"username"`
	Password string `yaml:"password"`
	Port     int    `yaml:"hot_port"`
}
type guidedFlags struct {
	enabled bool
	guidedOptions
}

func bindGuidedFlags(fs *flag.FlagSet) *guidedFlags {
	g := new(guidedFlags)
	fs.BoolVar(&g.enabled, "guided", false, "授权本机 Worker 的同机安装")
	bindTargetValue(fs, "web-bind", "面板地址", &g.Bind)
	bindTargetValue(fs, "web-allow", "浏览器来源范围", &g.Allow)
	bindTargetValue(fs, "web-alias", "额外本机入口", &g.Alias)
	bindTargetValue(fs, "mirror-dir", "裸仓库目录", &g.MirrorDir)
	bindTargetValue(fs, "mirror-repo", "组织/仓库", &g.MirrorRepo)
	bindTargetValue(fs, "test-key-file", "晋级验收公钥", &g.PublicKeyFile)
	bindTargetValue(fs, "log-package", "批准的日志组件归档", &g.LogPackage)
	fs.IntVar(&g.LogPort, "log-port", 0, "节点本机日志端口")
	return g
}
func (g *guidedFlags) apply(o *installCLIArgs) error {
	if !g.enabled {
		if g.guidedOptions != (guidedOptions{}) {
			return errors.New("同机引导参数需要 --guided")
		}
		return nil
	}
	if !supportsGuided() || o.mode != InstallAll || o.tls != (TLSInstallOptions{}) || o.options.GRPCBind != "" && o.options.GRPCBind != "127.0.0.1" {
		return errors.New("--guided 适用于 Linux 和 Windows x86-64 的同机完整安装，自动配置本机 gRPC TLS，无需指定外部节点或证书")
	}
	if g.Bind == "" {
		g.Bind = "127.0.0.1"
	}
	if g.Allow == "" && g.Bind == "127.0.0.1" {
		g.Allow = "127.0.0.1/32"
	}
	if g.LogPort == 0 {
		g.LogPort = 9428
	}
	if g.LogPort < 1 || g.LogPort > 65535 {
		return errors.New("日志端口无效")
	}
	if _, err := g.web(); err != nil {
		return err
	}
	for _, s := range []*string{&g.LogPackage, &g.MirrorDir, &g.PublicKeyFile} {
		if *s == "" {
			continue
		}
		abs, e := filepath.Abs(*s)
		if e != nil || rejectInstallLinks(abs) != nil {
			return errors.New("安装输入必须使用无链接的本地路径")
		}
		*s = abs
	}
	if (g.MirrorDir == "") != (g.MirrorRepo == "") || g.MirrorRepo != "" && !regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,37}[A-Za-z0-9])?/[A-Za-z0-9._-]{1,100}$`).MatchString(g.MirrorRepo) || strings.HasSuffix(g.MirrorRepo, "/.") || strings.HasSuffix(g.MirrorRepo, "/..") {
		return errors.New("请同时提供裸仓库和组织/仓库名称，或同时跳过")
	}
	o.options.Guided = &g.guidedOptions
	o.options.GRPCBind = "127.0.0.1"
	return nil
}

func (g guidedOptions) web() (*localFirstRun, error) {
	host, err := netip.ParseAddr(g.Bind)
	if err != nil || !host.Is4() || (!host.IsPrivate() && g.Bind != "127.0.0.1") {
		return nil, errors.New("面板需绑定本机私网 IPv4 或回环地址")
	}
	result := &localFirstRun{Alias: g.Alias, MirrorRepo: g.MirrorRepo, MirrorDir: g.MirrorDir}
	if host.IsLoopback() {
		if g.Allow != "127.0.0.1/32" || g.Alias != "" {
			return nil, errors.New("回环入口不允许额外来源或别名")
		}
		result.Networks = g.Allow
		return result, nil
	}
	result.Networks, err = validatedSources(g.Bind, g.Allow)
	if err != nil {
		return nil, err
	}
	if _, err = localDevice(host); err != nil {
		return nil, err
	}
	if g.Alias != "" {
		a, e := netip.ParseAddr(g.Alias)
		if e != nil || !a.Is4() || !a.IsGlobalUnicast() || a == host {
			return nil, errors.New("额外入口必须是另一块本机 IPv4 地址")
		}
		result.Device, err = localDevice(a)
	}
	return result, err
}

func localDevice(host netip.Addr) (string, error) {
	list, e := net.Interfaces()
	if e != nil {
		return "", e
	}
	for _, it := range list {
		if it.Flags&net.FlagUp == 0 {
			continue
		}
		addresses, _ := it.Addrs()
		for _, a := range addresses {
			n, err := netip.ParsePrefix(a.String())
			if err == nil && n.Addr() == host {
				return it.Name, nil
			}
		}
	}
	return "", errors.New("选择的地址不在已启用的本机网卡上")
}
func checkGuidedPorts(o InstallOptions) error {
	ports := []int{o.HTTPPort, o.GRPCPort, o.WSPort, o.Guided.LogPort}
	used := map[int]bool{}
	for i, port := range ports {
		if port == 0 {
			port = []int{8080, 9100, 9102}[i]
		}
		if used[port] {
			return errors.New("面板、节点与日志端口不能重复")
		}
		used[port] = true
		hosts := []string{"127.0.0.1"}
		if i == 0 {
			hosts = []string{o.Guided.Bind}
			if o.Guided.Alias != "" {
				hosts = append(hosts, o.Guided.Alias)
			}
		}
		for _, host := range hosts {
			l, e := net.Listen("tcp4", net.JoinHostPort(host, strconv.Itoa(port)))
			if e != nil {
				return fmt.Errorf("端口 %d 无法监听，请改用其他端口", port)
			}
			_ = l.Close()
		}
	}
	return nil
}

// Only public fingerprints enter install.json. The extra private copy exists
// while the install journal needs to reconstruct an interrupted staging plan.
type guidedMaterial struct {
	Certificate, Key []byte
	Password         string
}

func newGuidedMaterial() (*guidedMaterial, error) {
	k, e := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if e != nil {
		return nil, e
	}
	serial, e := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if e != nil {
		return nil, e
	}
	now := time.Now()
	leaf := &x509.Certificate{SerialNumber: serial, NotBefore: now.Add(-5 * time.Minute), NotAfter: now.AddDate(3, 0, 0), IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, BasicConstraintsValid: true}
	der, e := x509.CreateCertificate(rand.Reader, leaf, leaf, &k.PublicKey, k)
	if e != nil {
		return nil, e
	}
	key, e := x509.MarshalPKCS8PrivateKey(k)
	if e != nil {
		return nil, e
	}
	var secret [32]byte
	if _, e = rand.Read(secret[:]); e != nil {
		return nil, e
	}
	return &guidedMaterial{pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key}), hex.EncodeToString(secret[:])}, nil
}
func materialPath(root, plan string) (string, error) {
	if len(plan) != 64 || !isLowerHex(plan) {
		return "", errJmctlManifestUnsafe
	}
	return filepath.Join(root, initialInstallPrefix(plan)+"0"), nil
}
func storeGuidedMaterial(root, plan string, m *guidedMaterial) error {
	path, e := materialPath(root, plan)
	if e != nil {
		return e
	}
	raw, e := json.Marshal(m)
	if e != nil {
		return e
	}
	defer clear(raw)
	if existing, err := privateInput(path, 8192); err == nil {
		defer clear(existing)
		if bytes.Equal(existing, raw) {
			return nil
		}
		return errJmctlManifestUnsafe
	}
	return writeGuidedSecret(path, raw)
}
func removeGuidedMaterial(root, plan string) error {
	path, e := materialPath(root, plan)
	if e != nil {
		return e
	}
	return os.Remove(path)
}
func privateInput(path string, max int64) ([]byte, error) {
	info, e := os.Lstat(path)
	if e != nil || rejectInstallLinks(path) != nil || !info.Mode().IsRegular() || !managedsvc.PrivateInput(path, info) || info.Size() > max {
		return nil, errors.New("本机私有文件不存在或权限错误")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	current, err := f.Stat()
	if err != nil || !os.SameFile(info, current) || checkBackupHandle(f, current) != nil {
		return nil, errJmctlManifestUnsafe
	}
	raw, err := io.ReadAll(io.LimitReader(f, max+1))
	if int64(len(raw)) > max {
		return nil, errJmctlManifestUnsafe
	}
	return raw, err
}
func loadGuidedMaterial(p *InstallPlan) (*guidedMaterial, error) {
	var plan string
	if p.snapshot == nil {
		// An interrupted first checkpoint may have persisted the keys before the manifest.
		// checkInitialRoot still verifies the complete reconstructed plan fingerprint.
		entries, err := os.ReadDir(p.Root)
		if err != nil && !os.IsNotExist(err) {
			return nil, err
		}
		for _, entry := range entries {
			name := entry.Name()
			if strings.HasPrefix(name, ".install-init-") && strings.HasSuffix(name, "-0") {
				if plan != "" {
					return nil, errJmctlManifestUnsafe
				}
				plan = strings.TrimSuffix(strings.TrimPrefix(name, ".install-init-"), "-0")
			}
		}
		if plan == "" {
			return newGuidedMaterial()
		}
	} else {
		if p.snapshot.PendingInstall == nil {
			return nil, errJmctlManifestUnsafe
		}
		plan = p.snapshot.PendingInstall.Plan
	}
	f, e := materialPath(p.Root, plan)
	if e != nil {
		return nil, e
	}
	raw, e := privateInput(f, 8192)
	if e != nil {
		return nil, e
	}
	defer clear(raw)
	m := new(guidedMaterial)
	if json.Unmarshal(raw, m) != nil || len(m.Password) != 64 || !isLowerHex(m.Password) {
		return nil, errJmctlManifestUnsafe
	}
	if _, e = tls.X509KeyPair(m.Certificate, m.Key); e != nil {
		return nil, errJmctlManifestUnsafe
	}
	return m, nil
}

var embeddedLogs []byte

func (s *installSettings) resolveGuided(p *InstallPlan, cp, worker bool) error {
	g := p.Request.Options.Guided
	if p.Request.Mode != InstallAll || s.grpcBind != "127.0.0.1" || p.Request.Options.TLS != (TLSInstallOptions{}) {
		return errors.New("引导安装需要同机模式")
	}
	web, e := g.web()
	if e != nil {
		return e
	}
	web.Worker = s.worker.Name
	pub := ""
	if g.PublicKeyFile != "" {
		info, err := os.Stat(g.PublicKeyFile)
		if err != nil || !info.Mode().IsRegular() || info.Size() > 1024 {
			return errors.New("请提供晋级验收公钥文件")
		}
		v, e := os.ReadFile(g.PublicKeyFile)
		if e != nil {
			return errors.New("无法读取晋级验收公钥")
		}
		pub = strings.TrimSpace(string(v))
		data, e := base64.StdEncoding.Strict().DecodeString(pub)
		if e != nil || len(data) != 32 {
			return errors.New("晋级公钥应为 Base64 编码的 32 字节公钥")
		}
	}
	if cp || worker {
		if !cp || !worker || s.cp.FirstRun == nil || *s.cp.FirstRun != *web || s.cp.Server.Deployment != "production" || s.cp.Server.Host != g.Bind || s.cp.Server.TestVerifyKey != pub || s.worker.LogVL == nil || s.worker.LogVL.Port != g.LogPort || !s.cp.GRPC.TLS.Enabled || !s.worker.GRPC.TLS.Enabled {
			return errors.New("已有部署的设置与引导参数不同，不能通过重装修改")
		}
		return s.resolveTLS(p, true, true)
	}
	if e = checkGuidedMirror(g); e != nil {
		return e
	}
	pkg, ok := logasset.Approved(runtime.GOOS, runtime.GOARCH)
	if !ok {
		return errors.New("当前平台没有受支持的本机日志组件")
	}
	s.logPackage = embeddedLogs
	if g.LogPackage != "" {
		info, err := os.Stat(g.LogPackage)
		if err != nil || !info.Mode().IsRegular() || info.Size() > 128<<20 {
			return errors.New("请提供有效的日志组件安装文件")
		}
		s.logPackage, e = os.ReadFile(g.LogPackage)
		if e != nil {
			return e
		}
	}
	if len(s.logPackage) == 0 {
		return fmt.Errorf("请使用含日志组件的 full 单文件，或通过 --log-package 提供 %s", pkg.FileName)
	}
	if fmt.Sprintf("%x", sha256.Sum256(s.logPackage)) != pkg.PackageSHA256 {
		return errors.New("日志组件摘要不符合批准版本")
	}
	m, e := loadGuidedMaterial(p)
	if e != nil {
		return e
	}
	s.bootstrap = m
	etc := filepath.Join(s.cp.DataDir, "etc")
	cert := filepath.Join(etc, "local.crt")
	s.cp.FirstRun = web
	s.cp.Server.Deployment = "production"
	s.cp.Server.TestVerifyKey = pub
	s.cp.Server.Host = g.Bind
	s.cp.GRPC.TLS = grpctransport.ServerTLS{Enabled: true, CertFile: cert, KeyFile: filepath.Join(etc, "local.key")}
	s.worker.ControlPlane = net.JoinHostPort("127.0.0.1", strconv.Itoa(s.cp.GRPC.Port))
	s.worker.GRPC.TLS = grpctransport.ClientTLS{Enabled: true, CAFile: cert, ServerName: "127.0.0.1"}
	s.binding = register.Binding{TLSEnabled: true, ControlPlane: s.worker.ControlPlane, ServerName: "127.0.0.1", CAFingerprint: fmt.Sprintf("%x", sha256.Sum256(m.Certificate))}
	s.worker.LogVL = &guidedLog{filepath.Join(s.worker.DataDir, "etc", logArchiveName()), "local", m.Password, g.LogPort}
	return nil
}

func validatedSources(bind, allow string) (string, error) {
	host, e := netip.ParseAddr(bind)
	if e != nil || !host.Is4() || !host.IsPrivate() {
		return "", errors.New("需要私网地址")
	}
	cidrs := strings.Split(allow, ",")
	includes := false
	for i, v := range cidrs {
		cidrs[i] = strings.TrimSpace(v)
		n, e := netip.ParsePrefix(cidrs[i])
		if e != nil || !privatePrefix(n) {
			return "", errors.New("请用 --web-allow 指定对齐的私网 CIDR，多个来源用逗号分隔")
		}
		includes = includes || n.Contains(host)
	}
	if !includes {
		cidrs = append(cidrs, bind+"/32")
	}
	if len(cidrs) > 32 {
		return "", errors.New("允许范围含本机最多 32 段")
	}
	return strings.Join(cidrs, ","), nil
}

func supportsGuided() bool {
	_, ok := logasset.Approved(runtime.GOOS, runtime.GOARCH)
	return ok
}
func logArchiveName() string {
	if runtime.GOOS == "windows" {
		return "log-store.zip"
	}
	return "log-store.tar.gz"
}
func localCLI() string {
	if runtime.GOOS == "windows" {
		return `.\jmctl.exe`
	}
	return "./jmctl"
}
