// Package mcbotartifact 定义控制面与节点共同遵循的机器人制品界限。
package mcbotartifact

import (
	"encoding/hex"
	"strings"
)

const (
	MaxBytes   = 96 << 20
	ChunkBytes = 64 << 10
)

// Valid 检查节点在接收第一帧时可独立验证的边界。
func Valid(version, digest string, size int64) bool {
	return size > 0 && size <= MaxBytes && ValidIdentity(version, digest)
}

// ValidIdentity 要求使用规范的小写摘要，制品名只由该摘要派生。
func ValidIdentity(version, digest string) bool {
	if len(digest) != 64 || strings.ToLower(digest) != digest || len(version) < 2 || len(version) > 96 || version[0] != 'v' {
		return false
	}
	if _, err := hex.DecodeString(digest); err != nil {
		return false
	}
	for _, r := range version[1:] {
		if (r < '0' || r > '9') && (r < 'a' || r > 'z') && r != '.' && r != '-' && r != '+' {
			return false
		}
	}
	return true
}
