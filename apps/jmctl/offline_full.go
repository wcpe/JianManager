//go:build jmctl_full

package main

import _ "embed"

// scripts/jmctl-package 通过 go build -overlay 提供本平台临时 ZIP。
// 轻量版及 CP 内嵌的 jmctl 不使用 jmctl_full 标签。
//
//go:embed offline.zip
var offlineZip string

func init() {
	embeddedSource = &offlineZip
}
