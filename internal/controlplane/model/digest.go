package model

import (
	"crypto/sha256"
	"encoding/hex"
)

// IdentityDigest 计算身份原文的 SHA256 小写十六进制摘要。
//
// 用途：分支名、制品版本号等需要按字节精确区分大小写与前导零的身份字段，
// 跨库唯一键不再直接索引原文（varbinary 在 SQLite 落 NUMERIC 亲和会碰撞并有损，
// varchar 在 MySQL 默认排序规则下大小写混同），而是索引本摘要。
// 规范化口径与校验层一致：原文即规范化形（校验已禁首尾空白），不做任何折叠，
// 保证 Beta/beta、001/1 的摘要互不相同。
func IdentityDigest(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}
