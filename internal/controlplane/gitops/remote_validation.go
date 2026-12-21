package gitops

import (
	"io/fs"
	"path"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	maxRemoteFileSize = 512 << 10
	maxRemoteFiles    = 256
	maxRemoteBytes    = 4 << 20
)

var (
	remoteDeviceName     = regexp.MustCompile(`(?i)^(con|prn|aux|nul|com[1-9]|lpt[1-9])(\.|$)`)
	remoteSensitivePath  = regexp.MustCompile(`(?i)credential|secret|passwd|password|token|private[-_]?key|api[-_]?key|id_(rsa|ed25519|ecdsa)|keystore|truststore`)
	remoteValueReference = regexp.MustCompile(`\$\{JM_GITOPS_VALUE_[A-Z0-9_]{1,239}\}`)
	remoteSensitiveValue = regexp.MustCompile(`(?i)(password|passwd|pwd|secret|token|(?:private|api|access)[._-]?key|credentials?|authorization)["']?[ \t]*[:=][ \t]*["']?[^ \t\r\n"'#;,}\]]|-----BEGIN [A-Z ]*PRIVATE KEY-----`)
)

// ValidRemotePath 使用跨平台的仓库路径规则，允许清单之外的内容绝不进入工作区。
func ValidRemotePath(name string) bool {
	if len(name) > 1024 || !fs.ValidPath(name) || strings.ContainsAny(name, `\:*?"<>|`) ||
		strings.IndexFunc(name, unicode.IsControl) >= 0 || remoteSensitivePath.MatchString(name) {
		return false
	}
	lower := strings.ToLower(name)
	switch path.Ext(lower) {
	case ".properties", ".yml", ".yaml", ".toml", ".json", ".conf", ".txt", ".ini":
	default:
		return false
	}
	for part := range strings.SplitSeq(lower, "/") {
		if len(part) > 255 || strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".") || strings.TrimSpace(part) != part ||
			remoteDeviceName.MatchString(part) || strings.HasPrefix(part, "world_") || strings.HasPrefix(part, "world-") {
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

// ValidateRemoteText 仅允许专属配置占位符；不解析环境变量，也不把正文片段带入错误。
func ValidateRemoteText(content string) error {
	if len(content) > maxRemoteFileSize {
		return ErrPayloadTooLarge
	}
	if !utf8.ValidString(content) {
		return ErrInvalidPath
	}
	for _, ch := range content {
		if unicode.IsControl(ch) && ch != '\t' && ch != '\n' && ch != '\r' {
			return ErrInvalidPath
		}
	}
	// 先消去已批准的占位符，剩余的插值、越用途引用和非空敏感赋值均拒绝。
	rest := remoteValueReference.ReplaceAllString(content, "")
	if strings.Contains(rest, "${") || strings.Contains(rest, "JM_GITOPS_") || remoteSensitiveValue.MatchString(rest) {
		return ErrInvalidReference
	}
	return nil
}
