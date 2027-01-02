package gitopsconfig

import (
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"strconv"
	"strings"
)

// BackendSettings 是能通过游戏状态查询独立核对的值。公告只保留摘要。
type BackendSettings struct {
	Semantic string `json:"semantic"`
	Max      int32  `json:"max"`
	MOTD     string `json:"motd,omitempty"`
}

// PlainMOTD 仅处理不会发生转义、样式转换或组件展开的单行纯文本。
func PlainMOTD(value string) string {
	if value == "" || len(value) > 256 || strings.TrimSpace(value) != value {
		return ""
	}
	for _, c := range value {
		if c < ' ' || c > '~' || c == '\\' {
			return ""
		}
	}
	hash := sha256.Sum256([]byte(value))
	return hex.EncodeToString(hash[:])
}

func ReadBackendSettings(text string) (BackendSettings, bool) {
	var s BackendSettings
	fields, ok := propertiesMap(text)
	if !ok || strings.ContainsRune(text, '\f') || fields["enable-status"] == "false" {
		return s, false
	}
	n, err := strconv.ParseInt(fields["max-players"], 10, 32)
	if err != nil || n <= 0 || strconv.FormatInt(n, 10) != fields["max-players"] {
		return s, false
	}
	s = BackendSettings{Semantic: SemanticDigest(Properties, text), Max: int32(n), MOTD: PlainMOTD(fields["motd"])}
	return s, s.Semantic != ""
}

// BackendChange 排除无关改动。服务端启动改写时间戳和键序不改变语义。
func BackendChange(before, after string, allowEqual bool) (BackendSettings, bool) {
	old, a := ReadBackendSettings(before)
	next, b := ReadBackendSettings(after)
	if !a || !b || (!allowEqual && old.Semantic == next.Semantic) {
		return BackendSettings{}, false
	}
	left, _ := propertiesMap(before)
	right, _ := propertiesMap(after)
	oldText, had := left["motd"]
	newText, has := right["motd"]
	if (had != has || oldText != newText) && next.MOTD == "" {
		return BackendSettings{}, false
	}
	for _, k := range []string{"motd", "max-players"} {
		delete(left, k)
		delete(right, k)
	}
	return next, maps.Equal(left, right)
}

const (
	PaperGlobal   = "config/paper-global.yml"
	PaperDefaults = "config/paper-world-defaults.yml"
)

// BackendCompanion 只允许在原始清单内关联这两项后端配置。
func BackendCompanion(path string) bool {
	return path == PaperGlobal || path == PaperDefaults
}
