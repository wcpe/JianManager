// Package gitopsconfig 统一控制面和节点对可管理配置的路径、正文与限额判据。
package gitopsconfig

import (
	"errors"
	"io/fs"
	"path"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// Revision 是双方共同执行的实例允许清单版本。
	Revision = 1
	// MaxFileBytes 是单个配置的完整正文上限。
	MaxFileBytes = 512 << 10
	// MaxFiles 是一次采集的文件数上限。
	MaxFiles = 256
	// MaxBytes 是一次采集的总正文上限。
	MaxBytes = 4 << 20
	// MaxDepth 按目录段计数，包含配置根目录。
	MaxDepth = 8
	// Velocity 只允许在显式指定的代理采样中读取。
	Velocity = "velocity.toml"
	// Properties 是默认采集的根文件。
	Properties = "server.properties"
	// Directory 是唯一允许遍历的根目录。
	Directory = "config"
)

var (
	// ErrTooLarge 表示不能完整读取受管文件。
	ErrTooLarge = errors.New("配置超限")
	// ErrInvalidText 表示正文不是合法的配置文本。
	ErrInvalidText = errors.New("不是配置文本")
	// ErrSensitive 表示正文含未批准的引用或凭据。
	ErrSensitive = errors.New("禁止采集敏感内容")

	deviceName    = regexp.MustCompile(`(?i)^(con|prn|aux|nul|com[1-9]|lpt[1-9])(\.|$)`)
	sensitivePath = regexp.MustCompile(`(?i)credential|secret|passwd|password|token|private[-_]?key|api[-_]?key|id_(rsa|ed25519|ecdsa)|keystore|truststore`)
	// ValueReference 是工作区脱敏与配置正文验证共同接受的占位符。
	ValueReference = regexp.MustCompile(`\$\{JM_GITOPS_VALUE_[A-Z0-9_]{1,239}\}`)
	sensitiveValue = regexp.MustCompile(`(?i)(password|passwd|pwd|secret|token|(?:private|api|access)[._-]?key|credentials?|authorization)["']?[ \t]*[:=][ \t]*["']?[^ \t\r\n"'#;,}\]]|-----BEGIN [A-Z ]*PRIVATE KEY-----`)
)

// ValidPath 使用跨平台仓库路径规则，绝不将分隔符、设备名或隐含目录规范化成其他目标。
func ValidPath(name string) bool {
	if len(name) > 1024 || !fs.ValidPath(name) || strings.ContainsAny(name, `\:*?"<>|`) || strings.IndexFunc(name, unicode.IsControl) >= 0 || sensitivePath.MatchString(name) {
		return false
	}
	lower := strings.ToLower(name)
	switch path.Ext(lower) {
	case ".properties", ".yml", ".yaml", ".toml", ".json", ".conf", ".txt", ".ini":
	default:
		return false
	}
	for part := range strings.SplitSeq(lower, "/") {
		if len(part) > 255 || strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".") || strings.TrimSpace(part) != part || deviceName.MatchString(part) || strings.HasPrefix(part, "world_") || strings.HasPrefix(part, "world-") {
			return false
		}
		switch part {
		case "world", "worlds", "backup", "backups", "region", "entities", "poi", "playerdata", "players", "stats", "advancements",
			"ops.json", "whitelist.json", "usercache.json", "banned-players.json", "banned-ips.json", "keys", "ssh":
			return false
		}
	}
	return true
}

// SamplePath 将仓库路径进一步收窄为允许从运行实例读取的配置路径。
func SamplePath(name string) bool {
	if name == Properties || name == Velocity {
		return true
	}
	return strings.HasPrefix(name, Directory+"/") && strings.Count(name, "/") <= MaxDepth && ValidPath(name) && !strings.Contains(strings.ToLower(name), "/logs/")
}

// ValidateText 仅接受专属配置占位符，不解析环境变量，也不把正文片段带入错误。
func ValidateText(content string) error {
	if len(content) > MaxFileBytes {
		return ErrTooLarge
	}
	if !utf8.ValidString(content) {
		return ErrInvalidText
	}
	for _, ch := range content {
		if unicode.IsControl(ch) && ch != '\t' && ch != '\n' && ch != '\r' {
			return ErrInvalidText
		}
	}
	rest := content
	if strings.Contains(content, "${") {
		rest = ValueReference.ReplaceAllString(content, "")
	}
	// 所有受限赋值都有分隔符；大段纯文本无需逐字尝试凭据正则。
	possibleAssignment := strings.ContainsAny(rest, ":=") || strings.Contains(rest, "-----")
	if strings.Contains(rest, "${") || strings.Contains(rest, "JM_GITOPS_") || (possibleAssignment && sensitiveValue.MatchString(rest)) {
		return ErrSensitive
	}
	return nil
}

// ValidateSampleText 对实例文件额外识别可直接使用的凭据片段。
func ValidateSampleText(content string) error {
	if err := ValidateText(content); err != nil {
		return err
	}
	lower := strings.ToLower(content)
	for _, marker := range []string{"aws_access_key_id", "github_pat_", "ghp_", "bearer "} {
		if strings.Contains(lower, marker) {
			return ErrSensitive
		}
	}
	return nil
}
