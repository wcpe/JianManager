package version

import "strings"

// Version 是构建期注入的版本号，源码不承载人工维护的版本号。
//
// 版本真值由 Git tag 派生（`scripts/release-metadata.mjs`）：
//   - tag `vX.Y.Z` 指向的提交：裸 `X.Y.Z`；
//   - tag 之后的开发态：`<上个 tag>-dev+g<提交 sha>`；
//   - 尚无任何 tag：`0.0.0-dev+g<提交 sha>`。
//
// 构建管线（`make dist`、发布 workflow）在 go build 时经 -ldflags 注入覆盖此占位值：
// go build -ldflags "-X github.com/wcpe/JianManager/internal/version.Version=0.27.0"
//
// 未注入时（裸 go build / go run）报 Placeholder，表示这是一个不可溯源的本地构建，
// 不会被误认成某个已发布版本。
var Version = Placeholder

// 分发 CLI 的链接值携带完整边界，跨平台制包无需运行目标程序。
// 启动时移除封装，所有运行时版本比较继续使用原始版本。
func init() {
	if value, ok := strings.CutPrefix(Version, "jm-cli["); ok {
		if release, ok := strings.CutSuffix(value, "]"); ok {
			Version = release
		}
	}
}

// Placeholder 是「构建期未注入版本」时的占位值。
//
// 它同时是一个判据：`Version == Placeholder` 表示这个二进制不知道自己是哪个版本。
// 自更新必须据此跳过「可升级」判断——占位值在版本序上低于任何已发布版本，若照常比较，
// 一个本地随手 go build 出来的 CP 会被告知可升级到任意旧发布版。
const Placeholder = "0.0.0-dev"

// Injected 报告版本号是否由构建期注入（即这是否是一个可溯源的构建）。
func Injected() bool {
	return Version != "" && Version != Placeholder
}

// Requested 报告命令行是否请求只输出版本并立即退出。
func Requested(args []string) bool {
	return len(args) > 0 && args[0] == "--version"
}
