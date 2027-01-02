package config

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/viper"

	"github.com/wcpe/JianManager/internal/platform/grpctransport"
	"github.com/wcpe/JianManager/internal/platform/httpclient"
	"github.com/wcpe/JianManager/internal/platform/rollog"
)

// LogLevelVar 是 Control Plane 日志器的动态级别持有者。
//
// 进程启动时 initLogger 用它构造 slog handler，使日志级别可在运行时切换
// （平台设置写入 log.level 后调用 SetLogLevel 即时生效，无需重启）。
var LogLevelVar = new(slog.LevelVar)

// ParseLogLevel 把日志级别文本解析为 slog.Level。
// 取值：debug | info | warn | error；无法识别时回退 info。
func ParseLogLevel(level string) slog.Level {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "debug":
		return slog.LevelDebug
	case "warn":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

// SetLogLevel 运行时切换 Control Plane 日志级别。
// 因为 LogLevelVar 已注入到当前 slog handler，调用后立即影响后续日志输出。
func SetLogLevel(level string) {
	LogLevelVar.Set(ParseLogLevel(level))
}

// ValidLogLevel 报告日志级别文本是否在允许枚举内。
func ValidLogLevel(level string) bool {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "debug", "info", "warn", "error":
		return true
	}
	return false
}

// Config 是 Control Plane 的完整配置。
type FirstRunConfig struct {
	Worker     string `mapstructure:"worker"`
	Networks   string `mapstructure:"networks"`
	Alias      string `mapstructure:"alias"`
	Device     string `mapstructure:"device"`
	MirrorDir  string `mapstructure:"mirror_dir"`
	MirrorRepo string `mapstructure:"mirror_repo"`
}
type Config struct {
	FirstRun    FirstRunConfig    `mapstructure:"first_run"`
	Server      ServerConfig      `mapstructure:"server"`
	GRPC        GRPCConfig        `mapstructure:"grpc"`
	Database    DatabaseConfig    `mapstructure:"database"`
	JWT         JWTConfig         `mapstructure:"jwt"`
	OAuth       OAuthConfig       `mapstructure:"oauth"`
	Log         LogConfig         `mapstructure:"log"`
	FileVersion FileVersionConfig `mapstructure:"file_version"`
	ClientDist  ClientDistConfig  `mapstructure:"client_dist"`
	Enroll      EnrollConfig      `mapstructure:"enroll"`
	Update      UpdateConfig      `mapstructure:"update"`
	// Proxy CP 出站代理配置：自更新 feed/二进制、服务端 jar 等
	// 出站下载经此代理。url 留空=直连（沿用环境变量代理）。与各 Worker 各自独立配置。
	Proxy httpclient.Config `mapstructure:"proxy"`
	// ArtifactDownloadHosts 控制面外部制品、更新源主机白名单。
	ArtifactDownloadHosts []string `mapstructure:"artifact_download_hosts"`
	// McbotImportDir 是只读的预置制品目录，留空关闭导入。
	McbotImportDir string `mapstructure:"mcbot_import_dir"`
	// Beacon 与 Beacon 区服配置中心的可选协同。
	Beacon BeaconConfig `mapstructure:"beacon"`
	// Binary 通用二进制运行时搭建。
	Binary BinaryConfig `mapstructure:"binary"`
	// LogExport 联邦日志导出物化预算（导出闸的服务端上限）。
	LogExport LogExportConfig `mapstructure:"log_export"`
	// BusinessCursor 业务事件位点账本。零值走默认：保留 7 天。
	BusinessCursor BusinessCursorConfig `mapstructure:"business_cursor"`
	// BusinessActionPolicy 只接受启动 YAML 中的精确规则，默认不登记第三方动作。
	BusinessActionPolicy []BusinessActionPolicyRule `yaml:"business_action_policy" mapstructure:"-"`
}

// BusinessActionPolicyRule 是启动配置中的单实例动作条目；策略语义由服务层校验。
type BusinessActionPolicyRule struct {
	InstanceID uint   `yaml:"instance_id" mapstructure:"instance_id"`
	Domain     string `yaml:"domain" mapstructure:"domain"`
	Action     string `yaml:"action" mapstructure:"action"`
	Risk       string `yaml:"risk" mapstructure:"risk"`
}

// BusinessCursorConfig 业务事件位点账本的运维参数。
//
// 为什么放在配置文件而不是 platform_settings：本表是纯运维参数（保留期 / 队列容量），
// 不面向业务台，也不该出现在平台的运行时设置页；yaml 与环境变量（JIANMANAGER_BUSINESS_CURSOR_*）
// 已足够，且免去前端设置页新增分区的联动。
type BusinessCursorConfig struct {
	// RetentionDays 位点保留天数。默认 7。<=0 表示按默认处理，不做「永不裁剪」。
	RetentionDays int `mapstructure:"retention_days"`
	// QueueSize 异步写入队列容量。默认 10000。<=0 取默认。
	QueueSize int `mapstructure:"queue_size"`
	// BatchSize 单批落库条数。默认 500。<=0 取默认。
	BatchSize int `mapstructure:"batch_size"`
	// Enabled 是否启用位点账本写入。默认 true；关闭后投递路径完全不变，只是不记账。
	Enabled bool `mapstructure:"enabled"`
}

// 联邦日志导出物化预算的默认值（导出闸）。
//
// 与 logcoord.DefaultExportRows / DefaultExportBytes 必须一致：此处是配置层的
// 默认值来源，logcoord 侧是零值兜底来源，二者取值相同才不会出现
// 「配置说 10000、实际按别的数执行」的漂移。不直接引用 logcoord 常量是因为
// config ← service ← logcoord 的依赖方向（反向引用会成环）。
const (
	// DefaultLogExportRows 单次导出默认行数上限。
	DefaultLogExportRows = 10_000
	// DefaultLogExportBytes 单次导出默认累计字节上限（64MiB）。
	DefaultLogExportBytes = 64 << 20
)

// LogExportConfig 联邦日志导出（`POST /logs/federation/export`）的物化预算上限。
// 为什么需要可配：导出是「单次请求逐页读全量并在 CP 内存里物化 NDJSON」的操作，
// 上限原本是编译期常量（10000 行 / 64MiB），而前端导出又刻意不传 limit
// （apps/control-plane-web/src/api/logFederation.ts 删除分页参数）——
// 于是「数据超 10000 行」的用户**没有任何途径**拿到文件，只能看到笼统的
// 「导出未通过完整性校验」。默认值与常量一字不差，零配置行为不变；
// 需要导出更大范围的部署显式调大即可。
//
// 上限语义是**上限而非目标**：请求参数只能在其内收紧，放宽只经本配置。
type LogExportConfig struct {
	// MaxRows 单次导出行数上限。默认 10000；<=0 视为未配置（回退默认）。
	MaxRows int `mapstructure:"max_rows"`
	// MaxBytes 单次导出累计字节上限。默认 67108864（64MiB）；0 视为未配置（回退默认）。
	MaxBytes uint64 `mapstructure:"max_bytes"`
}

// BinaryConfig 是通用二进制搭建的配置。
type BinaryConfig struct {
	// NodeFileRoots 是 kind=node_file 来源的受控放行根（节点上的绝对路径列表）。
	//
	// 默认**空集**＝一律拒绝该来源：node_file 让 CP 指示 Worker 读取节点本地文件，
	// 不设限即等于「可读节点任意文件的通道」。运维显式声明放行目录（如 /opt/binaries）
	// 后才启用；需要放行集外的文件时，正规做法是先上传到制品库再以 kind=asset 为来源
	//（既安全，又自动获得 sha256 校验）。
	NodeFileRoots []string `mapstructure:"node_file_roots"`
}

// BeaconConfig 是 JianManager ↔ Beacon 可选协同配置（推送拉取）。
//
// **可选协同，绝非依赖**：三个字段全部可选，endpoint 留空即整体跳过协同
// （推送不发起、拉取端点返回未配置提示），未部署 Beacon 时本平台全部功能不受影响。
type BeaconConfig struct {
	// 默认审批人与申请人分离。非生产首次发布可逐单声明平台管理员自审授权。
	TopologyAdminReviews []TopologyAdminReview `mapstructure:"topology-admin-reviews"`
	// 环境级拓扑发布单独授权，不复用 Agent 或实例推送密钥。
	TopologyNamespaces []string `mapstructure:"topology-namespaces"`
	TopologyToken      string   `mapstructure:"topology-token" json:"-"`
	// Endpoint Beacon 基址（如 http://beacon.internal:8090），不带路径与尾斜杠。
	// 留空 = 不启用协同（默认）。
	Endpoint string `mapstructure:"endpoint"`
	// Token 管理面凭据（X-Beacon-Api-Key / Authorization: Bearer 二选一发送）。
	// 敏感信息：经 ${ENV_VAR} 引用、不硬编码（config-files 规范）。
	Token string `mapstructure:"token"`
	// Namespace 推送目标 Beacon 环境 code（如 prod/test）机器注册必须携带——
	// Beacon 要据此解析归属才能落 server 行与身份，缺省即无从绑定。
	// 留空时推送在后台被跳过并留痕（不盲推被拒）。单环境配置项，不做多环境映射。
	Namespace string `mapstructure:"namespace"`
	// PushEnabled 是否启用拓扑变更推送。默认 false，且 endpoint 为空时无效。
	PushEnabled bool `mapstructure:"push-enabled"`
	// PullEnabled 是否允许从 Beacon 拉取拓扑。默认 false。
	// 注意：即便为 true，拉取也**只由手动触发**（不自动建树）。
	PullEnabled bool `mapstructure:"pull-enabled"`
}

// UpdateConfig 面板自更新（CP/Worker 二进制在线升级）配置（GitHub 源）。
// 全部可选、有合理默认；github_repo 与 feed_url 均空表示「未配置更新源」，检查更新返回未配置提示而非报错。
type UpdateConfig struct {
	// GitHubRepo owner/repo；非空即启用 GitHub Releases 源（权威来源）。
	// 默认 wcpe/JianManager（项目官方仓库），开箱即可在线升级。
	GitHubRepo string `mapstructure:"github_repo"`
	// Channel GitHub 源渠道：stable（默认，取 /releases/latest 最新正式）| prerelease（取 latest 滚动预发布）。
	Channel string `mapstructure:"channel"`
	// GitHubToken 可选 GitHub API token；非空时请求带 Authorization 提升限流额度（匿名 60 次/时）。
	// 经 ${ENV_VAR} 引用、不硬编码（config-files 规范）。
	GitHubToken string `mapstructure:"github_token"`
	// FeedURL release feed JSON 地址（可选回退）：github_repo 为空且 feed_url 非空时走原 feed 路径。
	// 含私有源凭据时经 ${ENV_VAR} 引用、不硬编码（config-files 规范）。
	FeedURL string `mapstructure:"feed_url"`
	// BinaryBaseURL 私有二进制基址（可选兜底）：无 feed 时按 <base>/<component>-<os>-<arch> 约定拼下载地址。
	BinaryBaseURL string `mapstructure:"binary_base_url"`
	// AllowInsecure 是否允许 http 下载源（默认仅 https，避免二进制被中间人篡改）。本地/内网自测可开。
	AllowInsecure bool `mapstructure:"allow_insecure"`
}

// EnrollConfig 节点 enrollment 一键安装配置。
// 用于拼装面板「添加节点」展示的一键安装命令；全部可选、有合理默认。
type EnrollConfig struct {
	// AdvertiseGRPC 对外公布的 CP gRPC 地址（host:port），写入 Worker 一键命令的 --control-plane。
	// 留空则由签发请求的 Host 推断 host、配合 grpc.port 拼装（适配大多数同机/反代场景）。
	AdvertiseGRPC string `mapstructure:"advertise_grpc"`
	// ScriptBaseURL 安装脚本的下载基址（如 https://cp.example.com）。留空则用签发请求的 scheme://Host。
	// 一键命令据此拼 <base>/install-worker.sh 与 <base>/install-worker.ps1。
	ScriptBaseURL string `mapstructure:"script_base_url"`
	// BinaryURL Worker 二进制下载基址/地址，写入一键命令的 --download-url。
	// 默认空表示由CP-local Worker 资产端点签发短期下载 URL；内网/私有源可覆盖。
	BinaryURL string `mapstructure:"binary_url"`
}

// ClientDistConfig 客户端分发（OTA）签名配置。
type ClientDistConfig struct {
	// SignPrivKey 客户端 manifest 签名私钥（base64 of PKCS#8 DER, Ed25519）。
	// 敏感信息：生产须经环境变量 JIANMANAGER_CLIENT_SIGN_PRIVKEY 注入、不入库（config-files 规范）。
	// 生产态（dev_mode=false）未注入即 fail-closed 拒绝启动；仅 dev_mode=true 回退内置开发密钥
	// （service.DevSignPrivateKeyPKCS8Base64，零配置开发用），裁决见 service.ResolveManifestSigner。
	SignPrivKey string `mapstructure:"sign_priv_key"`
	// SignKeyID 签名公钥版本标识（轮换用，默认 k1，须与客户端内置公钥 keyId 一致）。
	SignKeyID string `mapstructure:"sign_key_id"`
	// KeyEncSecret 拉取密钥可逆加密密钥（base64 of 32 字节，AES-256-GCM）。
	// 敏感信息：经环境变量 JIANMANAGER_CLIENT_KEY_ENC_SECRET 注入、不入库（config-files 规范）。
	// 未配置时优雅降级：dev_mode=true 回退内置 dev 密钥；生产未配则不写 KeyEnc、密钥不可查看（不阻断建密钥）。
	KeyEncSecret string `mapstructure:"key_enc_secret"`
}

// ServerConfig HTTP 服务器配置。
type ServerConfig struct {
	Deployment string `mapstructure:"deployment"`
	// 仅显式开发面板可把已绑定 prod 路由的特定实例登记为演练用途。
	SimulatedProdInstances []string `mapstructure:"simulated_prod_instances"`
	TestVerifyKey          string   `mapstructure:"test_verify_key"`
	Host                   string   `mapstructure:"host"`
	Port                   int      `mapstructure:"port"`
	DevMode                bool     `mapstructure:"dev_mode"`
}

// GRPCConfig gRPC 服务器配置。
type GRPCConfig struct {
	BindHost     string                  `mapstructure:"bind_host"`
	Port         int                     `mapstructure:"port"`
	TLS          grpctransport.ServerTLS `mapstructure:"tls"`
	TrustedCIDRs []string                `mapstructure:"trusted_cidrs"`
}

// DatabaseConfig 数据库配置。
type DatabaseConfig struct {
	Driver string `mapstructure:"driver"`
	DSN    string `mapstructure:"dsn"`
}

// OAuthConfig OAuth 2.1 授权服务器配置。
type OAuthConfig struct {
	// IssuerURL 对外固定的授权服务器 issuer（如 https://cp.example.com），不带尾斜杠。
	// 留空时开发态回退 http://localhost:<server.port>；生产反代部署必须显式配置，
	// 不能按请求 Host 动态推导，否则 Host 头会污染令牌 iss 与发现元数据。
	IssuerURL string `mapstructure:"issuer_url"`
}

// JWTConfig JWT 认证配置。
type JWTConfig struct {
	Secret     string        `mapstructure:"secret"`
	AccessTTL  time.Duration `mapstructure:"access_ttl"`
	RefreshTTL time.Duration `mapstructure:"refresh_ttl"`
	// WSSecret CP↔Worker WS 令牌密钥显式配置：只签终端/插件桥令牌，
	// 与签用户会话的 Secret 隔离。留空时生产态自动生成并持久化到数据根、dev 回退开发值；
	// 显式配置亦是存量部署过渡逃生口（可设旧 jwt.secret 值兼容未升级 Worker）。
	// 环境变量 JIANMANAGER_JWT_WS_SECRET。
	WSSecret string `mapstructure:"ws_secret"`
}

const defaultJWTSecret = "dev-secret-change-me"

// ValidateJWTSecret 校验用户会话签名密钥。生产环境禁止使用源码公开的开发默认值或空值。
func ValidateJWTSecret(secret string, devMode bool) error {
	if devMode {
		return nil
	}
	if strings.TrimSpace(secret) == "" || secret == defaultJWTSecret {
		return errors.New("生产环境必须通过 jwt.secret 或 JIANMANAGER_JWT_SECRET 配置非默认 JWT 密钥")
	}
	return nil
}

// ValidateBeaconConfig 校验 Beacon 协同配置。
// 原则是「明确 opt-in 就 fail-fast」：未启用推送的部署零影响；一旦显式开启 push-enabled，
// 缺失的必需项（endpoint / namespace）在启动期就报错，而不是留到每次拓扑变更时
// 产生一堆看不出原因的 fail 审计（真机排障成本高）。
//
// 未校验 pull-enabled：拉取失败会直接反馈给发起人（手动触发、同步返回错误），
// 不需要启动期拦截。
func ValidateBeaconConfig(c BeaconConfig) error {
	if err := validateTopologyAdminReviews(c); err != nil {
		return err
	}
	if len(c.TopologyNamespaces) > 0 {
		if c.PushEnabled {
			return errors.New("启用 GitOps 拓扑发布前必须关闭旧版单命名空间 beacon.push-enabled")
		}
		if strings.TrimSpace(c.Endpoint) == "" || strings.TrimSpace(c.TopologyToken) == "" {
			return errors.New("启用拓扑发布需要 Beacon 地址和独立管理密钥")
		}
		for _, ns := range c.TopologyNamespaces {
			if strings.TrimSpace(ns) == "" || ns != strings.TrimSpace(ns) || ns == "*" {
				return errors.New("拓扑发布需要显式指定命名空间")
			}
		}
	}
	if !c.PushEnabled {
		return nil
	}
	if strings.TrimSpace(c.Endpoint) == "" {
		return errors.New("启用 beacon.push-enabled 时必须配置 beacon.endpoint（推送目标基址）")
	}
	if strings.TrimSpace(c.Namespace) == "" {
		return errors.New("启用 beacon.push-enabled 时必须配置 beacon.namespace（Beacon 环境的 namespace code，如 prod）")
	}
	return nil
}

// ValidateLogExportConfig 校验导出物化预算配置（导出闸）。
//
// 与 ValidateBeaconConfig 同一原则「明确 opt-in 才校验」：默认值（10000 / 64MiB）
// 直接放行，零配置部署不受影响；显式写下的非法值一律启动期报错，
// 而不是静默回退默认——否则运维以为调大了，实际导出仍在 10000 行处被拒，
// 排查成本远高于一次启动失败。
//
// 只有 <=0 / 0 是「未配置」语义（mapstructure 缺省即零值，无法与显式写 0 区分），
// 故零值放行并按默认处理；负数是显式的错误输入，必须拦。
func ValidateLogExportConfig(c LogExportConfig) error {
	if c.MaxRows < 0 {
		return fmt.Errorf("log_export.max_rows 不能为负数（当前 %d）：留空或 0 表示使用默认 10000", c.MaxRows)
	}
	if c.MaxRows > 0 && c.MaxRows < 100 {
		return fmt.Errorf("log_export.max_rows 过小（当前 %d，最小 100）：过小的上限会让绝大多数导出都无法完成", c.MaxRows)
	}
	return nil
}

// LogConfig 日志配置。
type LogConfig struct {
	Level  string `mapstructure:"level"`
	Format string `mapstructure:"format"`

	// 以下四项只看「进程自身日志文件」的轮转与保留（internal/platform/rollog），
	// 与实例日志 / VictoriaLogs 无关。零值一律回退内置默认，老配置不需要改。
	//
	// 为何现在才暴露：此前它们硬编码为编译期常量（1 GiB / 5 份 / 无天数），
	// 要改就得重新编译——运维面对「磁盘被日志吃满」时唯一手段是等下一个版本。

	// MaxSizeMB 单个日志文件触发轮转的大小（MB）。
	MaxSizeMB int `mapstructure:"max_size_mb"`
	// MaxBackups 轮转档保留份数（含未压缩与已压缩）。负值 = 不限。
	MaxBackups int `mapstructure:"max_backups"`
	// MaxAgeDays 轮转档保留天数。负值 = 关闭按天保留。
	MaxAgeDays int `mapstructure:"max_age_days"`
	// Compress 是否对轮转档做 gzip。默认 true；显式写 false 才关。
	//
	// 用指针是因为布尔零值 false 与「未配置」无法区分：
	// 只有 *bool 才能表达「没写就开、写了 false 才关」。
	Compress *bool `mapstructure:"compress"`
}

// Retention 把 YAML 里的日志保留旋钮转成 rollog 的保留策略。
//
// 零值语义（与 rollog 一致）：尺寸/份数/天数零值 → 回退内置默认；天数负值 → 关闭按天保留；
// 份数负值 → 不限；Compress 未配置（nil）→ 开。
func (c LogConfig) Retention() rollog.Retention {
	r := rollog.DefaultRetention()
	if c.MaxSizeMB > 0 {
		r.MaxSizeBytes = int64(c.MaxSizeMB) << 20
	}
	if c.MaxBackups != 0 {
		r.MaxBackups = c.MaxBackups
	}
	if c.MaxAgeDays != 0 {
		r.MaxAgeDays = c.MaxAgeDays
	}
	if c.Compress != nil {
		r.Compress = *c.Compress
	}
	return r
}

// 说明（2026-10-29）：这里曾有 LogStoreConfig / LogCutoverStoreConfig 与
// DefaultLogCutover* 常量，用于配置「CP 本地 logs 表的入库、归档与保留」与
// 的入库切换。整套已随 `logs` 表一并删除：
//
//   - 实例日志 → Worker 的受管 VictoriaLogs，CP 只做授权与联邦查询；
//   - 平台（CP 自身）日志 → 自轮转文件（internal/platform/rollog），
//     面板读尾部（/api/v1/diagnostics/log）。
//
// 注意不要把这套删除误读成「日志落盘完全不可配」：**存哪个文件**仍由进程
// 按数据根自行决定（不暴露），而**留多少、存多久、压不压** 已在 LogConfig
// 里开放（2026-11-07），因为那是磁盘保护的运维旋钮，不是部署布局。

// FileVersionConfig 通用文件版本配置。
type FileVersionConfig struct {
	// MaxPerFile 单文件保留的版本上限；超出时删除最旧版本。<=0 表示不限制。
	MaxPerFile int `mapstructure:"max_per_file"`
	// MaxSizeBytes 单文件触发快照的大小上限；超过此值跳过版本快照，避免大文件（如世界存档）撑爆 DB。<=0 表示不限制。
	MaxSizeBytes int64 `mapstructure:"max_size_bytes"`
}

const businessActionPolicyConfigKey = "business_action_policy"

// 在 Viper 折叠键名及弱类型转换之前解码授权配置，避免模糊字段与非整数实例 ID 被接受。
type businessActionConfigRegistry struct {
	viper.DecoderRegistry
	rules []BusinessActionPolicyRule
}

type businessActionConfigDecoder struct {
	viper.Decoder
	registry *businessActionConfigRegistry
	yaml     bool
}

func (r *businessActionConfigRegistry) Decoder(format string) (viper.Decoder, error) {
	decoder, err := r.DecoderRegistry.Decoder(format)
	if err != nil {
		return nil, err
	}
	return businessActionConfigDecoder{Decoder: decoder, registry: r, yaml: format == "yaml" || format == "yml"}, nil
}

func (d businessActionConfigDecoder) Decode(src []byte, values map[string]any) error {
	if err := d.Decoder.Decode(src, values); err != nil {
		if d.yaml {
			// YAML 解码错误可能包含配置原值，不直接写到启动日志。
			return errors.New("YAML 配置格式无效")
		}
		return err
	}
	for key, raw := range values {
		if !strings.EqualFold(key, businessActionPolicyConfigKey) {
			continue
		}
		if key != businessActionPolicyConfigKey || !d.yaml {
			return errors.New("需在启动 YAML 中使用精确的 business_action_policy 键")
		}
		rules, err := decodeBusinessActionConfigRules(raw)
		if err != nil {
			return err
		}
		d.registry.rules = rules
		delete(values, key) // 策略只取启动文件，不参与 Viper 环境变量覆盖。
	}
	return nil
}

func decodeBusinessActionConfigRules(raw any) ([]BusinessActionPolicyRule, error) {
	rows, ok := raw.([]any)
	if !ok {
		return nil, errors.New("business_action_policy 必须为规则列表")
	}
	rules := make([]BusinessActionPolicyRule, 0, len(rows))
	for i, rawRow := range rows {
		row, ok := rawRow.(map[string]any)
		if !ok || len(row) != 4 {
			return nil, fmt.Errorf("business_action_policy 第 %d 条规则必须恰含 instance_id、domain、action、risk", i+1)
		}
		var id uint
		switch n := row["instance_id"].(type) {
		case int:
			if n > 0 {
				id = uint(n)
			}
		case uint64:
			if uint64(uint(n)) == n {
				id = uint(n)
			}
		}
		if id == 0 {
			return nil, fmt.Errorf("business_action_policy 第 %d 条规则的 instance_id 必须为正整数", i+1)
		}
		domain, domainOK := row["domain"].(string)
		action, actionOK := row["action"].(string)
		risk, riskOK := row["risk"].(string)
		if !domainOK || !actionOK || !riskOK {
			return nil, fmt.Errorf("business_action_policy 第 %d 条规则的 domain、action、risk 必须为字符串", i+1)
		}
		rules = append(rules, BusinessActionPolicyRule{InstanceID: id, Domain: domain, Action: action, Risk: risk})
	}
	return rules, nil
}

// Load 从文件和环境变量加载配置。
func Load(path string) (*Config, error) {
	return loadConfigWith(func(v *viper.Viper) error {
		// 配置文件：.yml 优先、找不到回退 .yaml。viper 默认搜索按 SupportedExts 顺序
		// （yaml 先于 yml），无法据此让 .yml 优先；故显式按 [.yml, .yaml] 在搜索目录探测，命中即 SetConfigFile。
		// 两者同为 YAML 格式，SetConfigType 固定 yaml 保证解析正确。
		if path != "" {
			v.SetConfigFile(path)
		} else {
			v.SetConfigName("control-plane")
			v.SetConfigType("yaml")
			v.AddConfigPath(".")
			v.AddConfigPath("configs")
			if found := findConfigFile("control-plane", ".", "configs"); found != "" {
				v.SetConfigFile(found)
			}
		}
		return v.ReadInConfig()
	})
}

// ParseYAML 用面板的默认值和解码器检查独立 YAML。导入器已将原服务环境覆盖写入文档，
// 此处禁止再读取当前进程的环境，以免把本机其他面板的设置带入目标部署。
func ParseYAML(data []byte) (*Config, error) {
	return decodeConfig(func(v *viper.Viper) error {
		v.SetConfigType("yaml")
		return v.ReadConfig(bytes.NewReader(data))
	}, false)
}

func loadConfigWith(readConfig func(*viper.Viper) error) (*Config, error) {
	return decodeConfig(readConfig, true)
}

func decodeConfig(readConfig func(*viper.Viper) error, useEnvironment bool) (*Config, error) {
	policyConfig := &businessActionConfigRegistry{DecoderRegistry: viper.NewCodecRegistry()}
	v := viper.NewWithOptions(viper.WithDecoderRegistry(policyConfig))

	// 默认值
	v.SetDefault("server.host", "0.0.0.0")
	v.SetDefault("server.port", 8080)
	v.SetDefault("server.dev_mode", false)
	v.SetDefault("server.deployment", "")
	v.SetDefault("server.simulated_prod_instances", []string{})
	v.SetDefault("server.test_verify_key", "")
	v.SetDefault("grpc.bind_host", "")
	v.SetDefault("grpc.port", 9100)
	v.SetDefault("grpc.tls.enabled", false)
	v.SetDefault("grpc.tls.cert_file", "")
	v.SetDefault("grpc.tls.key_file", "")
	v.SetDefault("grpc.trusted_cidrs", []string{})
	v.SetDefault("database.driver", "sqlite")
	v.SetDefault("database.dsn", "data/jianmanager.db")
	v.SetDefault("jwt.secret", defaultJWTSecret)
	v.SetDefault("jwt.access_ttl", "15m")
	v.SetDefault("jwt.refresh_ttl", "168h")
	// OAuth issuer 默认空：main 在 dev 下回退 localhost；生产应显式配置。
	v.SetDefault("oauth.issuer_url", "")
	// CP↔Worker WS 令牌密钥：默认空 = 生产 autogen 持久化 / dev 回退。
	v.SetDefault("jwt.ws_secret", "")
	v.SetDefault("log.level", "info")
	v.SetDefault("log.format", "json")
	// 文件版本：默认每文件保留 20 个版本，单文件 ≤5MiB 才快照。
	v.SetDefault("file_version.max_per_file", 20)
	v.SetDefault("file_version.max_size_bytes", 5*1024*1024)
	// 客户端分发签名：私钥默认空（main 回退内置开发密钥）；keyId 默认 k1。
	v.SetDefault("client_dist.sign_priv_key", "")
	v.SetDefault("client_dist.sign_key_id", "k1")
	// 拉取密钥可逆加密密钥：默认空（dev 回退内置密钥；生产未配则密钥不可查看，不阻断）。
	v.SetDefault("client_dist.key_enc_secret", "")
	// 节点 enrollment 一键安装：CP 地址/脚本基址默认空，由签发请求 Host 推断。
	// 二进制源默认空，由CP-local Worker 资产端点签发短期下载 URL；私有源经 enroll.binary_url 覆盖。
	v.SetDefault("enroll.advertise_grpc", "")
	v.SetDefault("enroll.script_base_url", "")
	v.SetDefault("enroll.binary_url", "")
	// 面板自更新：默认读 GitHub Releases 源，开箱即可在线升级。
	// github_repo 默认官方仓库、channel 默认 stable（取最新正式 release）；token 默认空（匿名 60 次/时够手动用）。
	// feed_url/binary_base_url 为可选回退（github_repo 空且 feed_url 非空时走原 feed 路径）；仅允许 https。
	v.SetDefault("update.github_repo", "wcpe/JianManager")
	v.SetDefault("update.channel", "stable")
	v.SetDefault("update.github_token", "")
	v.SetDefault("update.feed_url", "")
	v.SetDefault("update.binary_base_url", "")
	v.SetDefault("update.allow_insecure", false)
	// 出站代理：默认空（直连/沿用环境变量代理），不破坏现状。
	v.SetDefault("proxy.url", "")
	v.SetDefault("proxy.no_proxy", "")
	v.SetDefault("artifact_download_hosts", []string{})
	// Beacon 可选协同：默认全关——未配置 endpoint 即整体跳过，
	// 未部署 Beacon 时本平台全部功能正常、无任何报错。
	v.SetDefault("beacon.topology-namespaces", []string{})
	v.SetDefault("beacon.topology-token", "")
	v.SetDefault("beacon.endpoint", "")
	v.SetDefault("beacon.token", "")
	v.SetDefault("beacon.namespace", "")
	v.SetDefault("beacon.push-enabled", false)
	v.SetDefault("beacon.pull-enabled", false)
	// 通用二进制搭建：node_file 放行根默认空集＝该来源关闭（默认安全的关闭态）。
	v.SetDefault("binary.node_file_roots", []string{})
	// 联邦日志导出物化预算：默认与修复前的编译期常量一字不差（行为不变），
	// 仅「数据超 10000 行必然导出失败」的部署才需要显式调大。
	v.SetDefault("log_export.max_rows", DefaultLogExportRows)
	v.SetDefault("log_export.max_bytes", DefaultLogExportBytes)
	// 业务事件位点账本：默认开启、保留 7 天、队列 10000、批量 500。
	// 与 ADR 给出的默认值一字不差；env 侧对应 JIANMANAGER_BUSINESS_CURSOR_*。
	v.SetDefault("business_cursor.enabled", true)
	v.SetDefault("business_cursor.retention_days", 7)
	v.SetDefault("business_cursor.queue_size", 10_000)
	v.SetDefault("business_cursor.batch_size", 500)
	if useEnvironment {
		if err := bindEnvironment(v); err != nil {
			return nil, err
		}
	}
	if err := readConfig(v); err != nil {
		var notFound viper.ConfigFileNotFoundError
		if !errors.As(err, &notFound) {
			return nil, fmt.Errorf("读取配置文件失败: %w", err)
		}
	}

	var cfg Config
	if err := v.Unmarshal(&cfg); err != nil {
		return nil, err
	}
	if len(cfg.Server.SimulatedProdInstances) > 0 && cfg.Server.Deployment != "development" {
		return nil, fmt.Errorf("模拟生产实例需要显式配置开发面板")
	}
	cfg.BusinessActionPolicy = policyConfig.rules
	if _, err := grpctransport.ParseTrustedCIDRs(cfg.GRPC.TrustedCIDRs); err != nil {
		return nil, err
	}

	return &cfg, nil
}

func bindEnvironment(v *viper.Viper) error {
	// 显式绑定任务约定的私钥环境变量名（敏感信息经 env 注入、不入库，config-files 规范）。
	if err := v.BindEnv("client_dist.sign_priv_key", "JIANMANAGER_CLIENT_SIGN_PRIVKEY"); err != nil {
		return fmt.Errorf("绑定客户端签名私钥环境变量失败: %w", err)
	}
	// 拉取密钥可逆加密密钥：同惯例经 env 注入、不入库。
	if err := v.BindEnv("client_dist.key_enc_secret", "JIANMANAGER_CLIENT_KEY_ENC_SECRET"); err != nil {
		return fmt.Errorf("绑定客户端密钥加密环境变量失败: %w", err)
	}
	for key, env := range map[string]string{
		"beacon.topology-token":      "JIANMANAGER_BEACON_TOPOLOGY_TOKEN",
		"beacon.topology-namespaces": "JIANMANAGER_BEACON_TOPOLOGY_NAMESPACES",
		"server.deployment":          "JIANMANAGER_SERVER_DEPLOYMENT",
		"mcbot_import_dir":           "JIANMANAGER_MCBOT_IMPORT_DIR",
		"server.test_verify_key":     "JIANMANAGER_TEST_VERIFY_KEY",
		"grpc.bind_host":             "JIANMANAGER_GRPC_BIND_HOST",
		"grpc.tls.enabled":           "JIANMANAGER_GRPC_TLS_ENABLED",
		"grpc.tls.cert_file":         "JIANMANAGER_GRPC_TLS_CERT_FILE",
		"grpc.tls.key_file":          "JIANMANAGER_GRPC_TLS_KEY_FILE",
	} {
		if err := v.BindEnv(key, env); err != nil {
			return fmt.Errorf("绑定 %s 失败: %w", env, err)
		}
	}
	if raw := os.Getenv("JIANMANAGER_GRPC_TRUSTED_CIDRS"); raw != "" {
		v.Set("grpc.trusted_cidrs", strings.Split(raw, ","))
	}

	// 环境变量
	v.SetEnvPrefix("JIANMANAGER")
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	v.AutomaticEnv()
	return nil
}

// findConfigFile 在给定目录中按 .yml 优先、.yaml 兼容回退的顺序查找 <name>.<ext> 配置文件。
// 返回首个存在的文件路径；都不存在时返回空串（交回 viper 的名字搜索 + 默认值，零配置仍可启动）。
func findConfigFile(name string, dirs ...string) string {
	for _, dir := range dirs {
		for _, ext := range []string{"yml", "yaml"} {
			p := filepath.Join(dir, name+"."+ext)
			if st, err := os.Stat(p); err == nil && !st.IsDir() {
				return p
			}
		}
	}
	return ""
}
