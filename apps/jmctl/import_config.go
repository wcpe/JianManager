package main

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	cpconfig "github.com/wcpe/JianManager/internal/controlplane/config"
	"github.com/wcpe/JianManager/internal/controlplane/sqlitepath"
	"github.com/wcpe/JianManager/internal/worker/register"
	"gopkg.in/yaml.v3"
)

func legacyMap(doc map[string]any, key string) map[string]any {
	m, _ := doc[key].(map[string]any)
	if m == nil {
		m = map[string]any{}
		doc[key] = m
	}
	return m
}

func (c *legacyPart) prepare(root, dest string, req *InstallRequest) error {
	raw := []byte("{}")
	var err error
	if c.Config != "" {
		raw, err = legacyRead(c.Config)
		if err != nil {
			return err
		}
	}
	var doc map[string]any
	if c.Role == "control-plane" {
		doc, err = legacyPanelDocument(raw)
		if err != nil {
			return err
		}
		err = c.prepareCP(root, dest, req, doc)
	} else {
		if yaml.Unmarshal(raw, &doc) != nil || doc == nil {
			return errors.New("无法解析旧配置，请检查 YAML")
		}
		err = c.prepareWorker(root, dest, req, doc, raw)
	}
	if err != nil {
		return err
	}
	if sameJmctlPath(c.work, c.Data) || pathWithinJmctlRoot(c.Data, c.Program) {
		return errors.New("数据根不能包含旧程序或整个工作目录")
	}
	if st, err := os.Stat(c.Data); err != nil || !st.IsDir() {
		return errors.New("无法确认原有数据根，禁止创建空数据目录")
	}
	doc["data_dir"] = filepath.Join(dest, c.relativeData())
	c.config, err = yaml.Marshal(doc)
	if err == nil && c.Role == "control-plane" {
		return validateImportedDatabase(c.config, dest)
	}
	return err
}

func (c *legacyPart) relativeData() string {
	if c.Role == "worker" {
		return filepath.Join("workers", c.Worker, "data")
	}
	return filepath.Join("cp", "data")
}

func (c *legacyPart) prepareCP(root, dest string, req *InstallRequest, doc map[string]any) error {
	if err := validatePanelRoot(dest); err != nil {
		return err
	}
	env, err := legacyEnvironment(filepath.Join(c.work, "service.env"))
	if err != nil {
		return err
	}
	if err := c.applyPanelEnvironment(doc, env); err != nil {
		return err
	}
	// 旧面板先按工作目录打开 SQLite，数据根只决定制品、凭据等文件的位置。
	raw, err := yaml.Marshal(doc)
	if err != nil {
		return errors.New("无法整理旧面板配置")
	}
	cfg, err := cpconfig.ParseYAML(raw)
	if err != nil {
		return errors.New("原面板配置格式不正确")
	}
	if cfg.Server.Port < 1 || cfg.Server.Port > 65535 || cfg.GRPC.Port < 1 || cfg.GRPC.Port > 65535 {
		return errors.New("旧面板监听端口无效")
	}
	parsed, err := sqlitepath.Parse(cfg.Database.DSN)
	if cfg.Database.Driver != "sqlite" || err != nil || parsed.Memory || strings.HasPrefix(cfg.Database.DSN, "file:") {
		return errors.New("仅支持本机 SQLite 普通文件，外部数据库或 URI 需单独迁移")
	}
	// 受管配置固定为普通文件名。旧驱动忽略的 URI 选项不影响定位，不能静默丢弃生效的驱动选项。
	if len(parsed.Query) != 0 {
		return errors.New("原 SQLite 使用自定义驱动选项，请单独迁移并核对配置")
	}
	dataDir := env["JIANMANAGER_DATA_DIR"]
	if dataDir == "" {
		dataDir = "data"
	}
	c.Database, err = c.path(root, parsed.Path)
	if err != nil {
		return err
	}
	// 导入仍只允许部署根内的普通文件。清理路径后的导入候选必须与旧面板实际打开的文件一致。
	loc, err := sqlitepath.Resolve(cfg.Database.DSN, c.work, false)
	if err != nil {
		return errors.New("面板原数据库不存在或为空，禁止初始化新库")
	}
	if st, err := os.Stat(c.Database); err != nil || !os.SameFile(st, loc.File) || st.Size() == 0 {
		return errors.New("面板原数据库不存在或为空，禁止初始化新库")
	}
	c.Data, err = c.path(root, dataDir)
	if err != nil {
		return err
	}
	req.Options.HTTPPort, req.Options.GRPCPort = cfg.Server.Port, cfg.GRPC.Port
	server, grpc := legacyMap(doc, "server"), legacyMap(doc, "grpc")
	server["host"], server["port"], grpc["port"] = cfg.Server.Host, cfg.Server.Port, cfg.GRPC.Port
	db := legacyMap(doc, "database")
	db["driver"], db["dsn"] = "sqlite", filepath.Join(dest, c.relativeData(), "jianmanager.db")
	jwt := legacyMap(doc, "jwt")
	secret := cfg.JWT.Secret
	delete(jwt, "secret")
	c.KeySource = "jwt.secret"
	if env["JIANMANAGER_JWT_SECRET"] != "" {
		secret, c.KeySource = env["JIANMANAGER_JWT_SECRET"], "service.env"
	}
	if secret == "" || secret == "dev-secret-change-me" || secret == "$"+"{JIANMANAGER_JWT_SECRET}" {
		key, err := legacyRead(filepath.Join(c.Data, "etc", "jmctl-jwt.key"))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		secret, c.KeySource = string(key), "jmctl-jwt.key"
		if len(key) == 0 {
			secret, c.KeySource = os.Getenv("JIANMANAGER_JWT_SECRET"), "JIANMANAGER_JWT_SECRET"
		}
	}
	if !validInstallJWTKey([]byte(secret)) || secret == "dev-secret-change-me" || strings.Contains(secret, "$"+"{") {
		return errors.New("缺少原 JWT 密钥，请向本次进程提供原 JIANMANAGER_JWT_SECRET，禁止自动轮换")
	}
	c.secret = []byte(secret)
	if cfg.GRPC.TLS.Enabled {
		tls := legacyMap(grpc, "tls")
		for k, ref := range map[string]*string{"cert_file": &cfg.GRPC.TLS.CertFile, "key_file": &cfg.GRPC.TLS.KeyFile} {
			path, err := c.path(root, *ref)
			if err != nil {
				return err
			}
			*ref = path
			rel := filepath.Join(c.relativeData(), "etc", "import-"+k+".pem")
			c.assets[rel] = path
			tls[k] = filepath.Join(dest, rel)
		}
		if _, err := cfg.GRPC.TLS.ServerOptions(); err != nil {
			return errors.New("旧面板 TLS 证书或私钥不可用")
		}
	}
	return nil
}

func (c *legacyPart) prepareWorker(root, dest string, req *InstallRequest, doc map[string]any, raw []byte) error {
	var cfg installWorkerConfig
	cfg.WS.Port = 9102
	if yaml.Unmarshal(raw, &cfg) != nil {
		return errors.New("原节点配置格式不正确")
	}
	if cfg.DataDir == "" {
		cfg.DataDir = "data"
	}
	var err error
	c.Data, err = c.path(root, cfg.DataDir)
	if err != nil {
		return err
	}
	etc := filepath.Join(c.Data, "etc")
	for _, file := range []string{register.IdentityPath(etc), register.BindingPath(etc)} {
		if _, err := legacyRead(file); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	for _, name := range []string{"jmctl-enroll.token", "jmctl-enroll.token.inflight", "node-binding.json.tmp", "node-identity.json.tmp"} {
		if _, err := os.Lstat(filepath.Join(etc, name)); !errors.Is(err, os.ErrNotExist) {
			return errors.New("原节点注册结果待核对，禁止重复注册")
		}
	}
	id, err := register.LoadIdentity(etc)
	if err != nil || id == nil || id.NodeName == "" || cfg.Name != "" && cfg.Name != id.NodeName {
		return errors.New("原节点身份缺失、损坏或名称不一致，禁止重新注册")
	}
	c.identityHash, _, err = sha256File(register.IdentityPath(etc))
	if err != nil {
		return err
	}
	c.Worker = localImportedName(id.NodeName)
	req.WorkerName, req.Options.WSPort = c.Worker, cfg.WS.Port
	doc["name"] = c.Worker // 仅为本机别名。重连使用原身份文件中的 NodeName。
	delete(doc, "enroll_token")
	doc["enroll_token_file"] = filepath.Join(dest, c.relativeData(), "etc", "jmctl-enroll.token")
	legacyMap(doc, "ws")["port"] = cfg.WS.Port
	endpoint := strings.TrimSpace(cfg.ControlPlane)
	host, port, err := net.SplitHostPort(endpoint)
	n, portErr := strconv.Atoi(port)
	if err != nil || portErr != nil || host == "" || n < 1 || n > 65535 || strings.ContainsAny(host, "/@\\?# \t\r\n") {
		return errors.New("原节点缺少有效面板地址，拒绝猜测绑定")
	}
	if !cfg.GRPC.TLS.Enabled && !net.ParseIP(host).IsLoopback() && !strings.EqualFold(host, "localhost") {
		return errors.New("非回环面板需先配置 gRPC TLS，禁止明文传输原身份")
	}
	if cfg.GRPC.TLS.CAFile != "" {
		cfg.GRPC.TLS.CAFile, err = c.path(root, cfg.GRPC.TLS.CAFile)
		if err != nil {
			return err
		}
		rel := filepath.Join(c.relativeData(), "etc", "import-ca.pem")
		c.assets[rel] = cfg.GRPC.TLS.CAFile
		legacyMap(legacyMap(doc, "grpc"), "tls")["ca_file"] = filepath.Join(dest, rel)
	}
	c.binding, err = register.NewBinding(endpoint, cfg.GRPC.TLS)
	if err != nil {
		return errors.New("无法校验原节点 TLS 信任材料")
	}
	c.binding.BoundAt = time.Time{} // 新绑定时间仅在确认发布时生成。
	bound, err := register.LoadBinding(etc)
	if err != nil {
		return errors.New("原节点绑定文件损坏")
	}
	if bound != nil {
		if bound.ValidateCurrent(endpoint, cfg.GRPC.TLS) != nil || bound.CAFingerprint != c.binding.CAFingerprint {
			return errors.New("原面板绑定或 CA 发生漂移，拒绝导入")
		}
		c.binding, c.ExistingBinding = *bound, true
	}
	c.ControlPlane = c.binding.ControlPlane
	doc["control_plane"] = c.ControlPlane
	if cfg.BotWorker.Binary != "" {
		bin, err := c.path(root, cfg.BotWorker.Binary)
		if err != nil {
			return err
		}
		if err := validateMcbotImage(bin); err != nil {
			return err
		}
		rel := filepath.Join(filepath.Dir(c.relativeData()), "bin", installBinaryName("mcbot"))
		c.assets[rel] = bin
		legacyMap(doc, "bot_worker")["binary"] = filepath.Join(dest, rel)
	}
	if dir, ok := doc["servers_dir"].(string); ok && dir != "" {
		path, err := c.path(root, dir)
		if err != nil || !sameJmctlPath(path, filepath.Join(c.Data, "var", "servers")) {
			return errors.New("自定义 servers_dir 不属于节点标准数据根，需先核对存档位置")
		}
		delete(doc, "servers_dir")
	}
	return nil
}
