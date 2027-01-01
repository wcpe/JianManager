// Command jm 是 JianManager 的命令行客户端（由 jmagent 重构而来，兼容别名保留一个版本周期）。
//
// 定位对齐 GitHub CLI：
//   - `jm api` 一条命令覆盖 CP 全部 HTTP 路由，不做子命令逐个映射
//   - 少量高频命令作为糖（instance / node / list / whoami）
//   - `jm auth` 走设备授权（RFC 8628），令牌存系统钥匙串
//   - `jm config` 管理多个 CP 主机
//
// jm 经 CP HTTPS 和用户令牌远程运维。独立命令更新不读取面板凭据。
// jmctl 管理本机部署，应急控制台仅连本地 daemon。
//
// 依赖约束：只用标准库 + internal/platform/*，不链 gRPC/DB/service（见 spec 第 3.6 节）。
package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/wcpe/JianManager/internal/platform/cliupdate"
	"github.com/wcpe/JianManager/internal/version"
)

// progName 返回展示用程序名：按 argv[0] 识别 jm / jmagent。
// jmagent 作为兼容别名保留一个版本周期，便于既有脚本平滑迁移。
func progName() string {
	base := filepath.Base(os.Args[0])
	base = strings.TrimSuffix(base, ".exe")
	switch base {
	case "jm", "jmagent":
		return base
	default:
		return "jm"
	}
}

// usage 打印命令总览到 stderr。
//
// 顶层只列「有什么」，不解释「怎么用」：细节在 `jm <命令> --help`。
// 一屏放得下是硬要求——帮助太长时用户反而找不到要用的那条。
func usage() {
	n := progName()
	fmt.Fprintf(os.Stderr, `%s — JianManager 命令行客户端（经 CP HTTPS + 用户令牌）

用法:
  %s api <METHOD> <PATH>                调用任意 CP 接口
  %s auth login|status|logout           设备授权登录 / 查看状态 / 登出
  %s config set-url|get-url|list        管理多个 CP 主机
  %s skill install                      安装 Agent 运维知识到宿主
  %s doctor                             诊断环境（版本 / 路径 / 钥匙串 / 配置）
  %s self-update [--check]              更新一键安装的独立命令（别名 upgrade）
  %s token create|list                  签发 Agent 令牌并打印 MCP 配置

  高频命令:
  %s whoami                             当前身份
  %s list nodes|instances               列出节点 / 实例
  %s instance status|start|stop <id>    实例操作
  %s node maintenance enter|leave <id>  节点维护模式

全局选项:
  --url <url>      临时指定 CP 基址     --token <t>    临时指定令牌
  --output text|json                    --version      显示版本号

环境变量:
  JM_URL / JM_TOKEN                     优先级低于对应命令行选项

运行 %s <命令> --help 查看该命令的全部选项。
`, n, n, n, n, n, n, n, n, n, n, n, n, n)
}

// subcommandUsage 返回子命令专属的帮助正文；未知子命令返回空串。
//
// 为什么不复用顶层 usage：`jm api --help` 要看到的是 api 的参数说明（--data/--query 等），
// 把整页总览再打一遍等于没说。与 `gh <cmd> --help` 的行为对齐。
func subcommandUsage(sub string) string {
	switch sub {
	case "api":
		return `用法: jm api <METHOD> <PATH> [选项]

直接调用 CP 任意 HTTP 路由，不做子命令映射（对齐 gh api）。

参数:
  <METHOD>          GET / POST / PUT / PATCH / DELETE（省略则默认 GET）
  <PATH>            CP 路由路径，如 api/v1/instances（可省略前导斜杠）

选项:
  --data, -d <v>    请求体：@文件路径、- 表示 stdin、其它按字面量 JSON
  --query, -q k=v   查询参数，可重复

示例:
  jm api GET api/v1/instances
  jm api POST api/v1/instances -d @payload.json
  jm api GET api/v1/instances -q page=2 -q size=20
  echo '{"name":"x"}' | jm api POST api/v1/instances -d -

Git Bash / MSYS2 注意:
  带前导斜杠的路径（/api/v1/x）会被 shell 改写成 C:/Program Files/Git/api/v1/x，
  请求随即打到前端兜底路由、拿回一坨 HTML。**省略前导斜杠**即可避免：
      jm api GET api/v1/instances      ← 推荐
      jm api GET //api/v1/instances    ← 也可（等价于单斜杠）
      jm api GET http://host/api/v1/instances   ← 完整 URL 亦可
`
	case "auth":
		return `用法: jm auth <子命令>

  login [--host <url>]   设备授权登录（RFC 8628）：先在浏览器确认，再取回令牌
  status                 查看当前登录状态与主机
  logout                 登出：清除本地钥匙串条目，并吊销远端令牌

说明:
  - 令牌存系统钥匙串，不落盘明文；无钥匙串时报错并提示改用 JM_TOKEN
  - login 的 --host 等价于同时设置该次的 CP 地址
`
	case "config":
		return `用法: jm config <子命令>

  set-url <url>   添加或更新一个 CP 主机，并设为默认
  get-url         打印当前生效的 CP 地址
  list            列出已配置的全部主机
  use <host>      切换默认主机
  remove <host>   删除某个主机配置

说明:
  - 地址优先级：--url > JM_URL > 默认主机 > 内置默认
`
	case "self-update", "upgrade":
		return `用法: jm self-update [--version vX.Y.Z] [--source DIR] [--check] [--json]

仅更新一键安装的独立 jm，默认使用最新正式版。--check 只检查，不替换程序。
--source 指向包含 checksums.txt 和制品的本地目录，须同时指定 --version。
`
	case "doctor":
		return `用法: jm doctor

一次列出当前环境的关键信息，用于排查「装的是哪份、为什么连不上」：

  - 版本、平台、可执行文件的真实路径（会解析符号链接）
  - 按路径推断的安装渠道（npm / pnpm / 手动 / 本地构建）
  - 配置文件位置、已配置主机数、当前主机与登录用户
  - 令牌来源与系统钥匙串可用性
  - 环境变量覆盖（JM_URL / JM_TOKEN，优先级高于配置文件）

本命令只读：不移动、不删除、不写任何文件，也不发起网络请求。

独立安装脚本提供的 jm 可用 jm self-update 更新。包管理器安装的版本请用原渠道升级。

选项:
  --output json    以 JSON 输出，便于脚本消费
`
	case "skill":
		return `用法: jm skill <子命令>

  install [选项]   把 Agent 运维知识（SKILL.md + references）装进宿主 skills 目录
  list             列出内置知识文件清单

install 选项:
  --host <name>    目标宿主：claude / codex / cursor / kiro / copilot / agents
                   / narrafork / vantaloom
                   可重复或逗号分隔；缺省在终端里列出来让你选
  --scope <s>      user（默认，装给本机）| project（装进当前仓库，随仓库分发）
  --dir <path>     直接指定安装目录（覆盖 --host / --scope 的路径推导）
  --project <dir>  指定项目根，配合 --scope project；缺省用当前目录
  --from <dir>     从本地目录取内容，而非经 CP 静态路由（离线/开发用）
  --dry-run        只打印将写入的位置，不实际落盘

说明:
  - 内容来源默认是 CP 的匿名路由 GET /api/v1/skill/<path>，无需登录
  - 每个宿主都装到 <skills>/jianmanager/ 子目录，避免与其它技能混淆
  - 两个自带技能库的应用各有原生目录：narrafork 用 .narrafork/skills，
    vantaloom 用 .vantaloom/skills（其运行时只扫这个原生约定）
`
	case "whoami":
		return `用法: jm whoami

显示当前令牌对应的身份：用户名、角色、策略版本与已授予的能力。

等价于 jm api GET /api/v1/auth/me，但输出经整理更易读。
`
	case "list":
		return `用法: jm list <资源>

  nodes                   列出 Token scope 内的节点
  instances [--node <id>] 列出实例，可按节点过滤
`
	case "instance":
		return `用法: jm instance <子命令> <id>

  status <id>            查看实例状态
  metrics <id>           查看实例指标
  start|stop|restart <id> 控制实例生命周期
`
	case "node":
		return `用法: jm node <子命令> <id>

  maintenance enter|leave <id>   进入/退出维护模式
`
	}
	return ""
}

// wantsHelp 判定参数里是否请求了帮助（只看第一个非全局参数位置，避免把
// `--data --help` 这类字面量误判成求助）。
func wantsHelp(args []string) bool {
	for _, a := range args {
		switch a {
		case "-h", "--help", "help":
			return true
		}
	}
	return false
}

// printSubcommandUsage 打印子命令帮助；顶层总览在末尾附一行指引。
func printSubcommandUsage(sub string) {
	fmt.Fprintln(os.Stderr, subcommandUsage(sub))
	fmt.Fprintf(os.Stderr, "运行 `%s --help` 查看全部命令。\n", progName())
}

// isContainerCommand 判定子命令是否只是「分发容器」（自身无直接动作）。
//
// 只对这些命令把裸执行导向帮助：`jm auth`/`jm config` 这类没有默认行为，
// 而 `jm list`、`jm whoami` 裸执行有确定语义（列全部 / 查自己），改掉会破坏用法。
func isContainerCommand(sub string) bool {
	switch sub {
	case "auth", "config", "skill":
		return true
	}
	return false
}

// 本地升级允许和其他 jm 命令一样在命令前后指定输出格式。只跳过已知的
// 输出选项，避免把 --token、--url 或 API 请求的参数当作升级命令。
func standaloneArgs(args []string) ([]string, bool) {
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--output" || args[i] == "-o":
			i++
		case strings.HasPrefix(args[i], "--output="):
		case args[i] == "self-update" || args[i] == "upgrade":
			return append(args[:i:i], args[i+1:]...), true
		default:
			return nil, false
		}
	}
	return nil, false
}

func main() {
	if cliupdate.PrintDistributionID(os.Args[1:], "jm", false, os.Stdout) {
		return
	}
	// 版本先于一切解析：`--version` 不带其它参数也要能出结果，
	// 否则装了哪个版本只能靠文件名猜（发行包正是靠它做烟测）。
	if version.Requested(os.Args[1:]) {
		fmt.Println(version.Version)
		return
	}

	// 本机升级独立于面板登录和配置，损坏或缺失账号配置也能执行。
	if args, ok := standaloneArgs(os.Args[1:]); ok {
		os.Exit(cliupdate.Command(context.Background(), "jm", version.Version, false, args, os.Stdout, os.Stderr))
	}
	cfg, args, err := parseGlobalArgs(os.Args[1:])
	if err != nil {
		fmt.Fprintf(os.Stderr, "错误: %v\n\n", err)
		usage()
		os.Exit(2)
	}
	if len(args) == 0 {
		usage()
		os.Exit(2)
	}

	sub := args[0]
	rest := args[1:]

	if sub == "-h" || sub == "--help" || sub == "help" {
		usage()
		return
	}

	// 子命令帮助必须在分发前拦下：各 runX 会先做 requireLogin/requireURL，
	// 否则 `jm api --help` 会因「尚未登录」而看不到用法——这恰恰是最需要 help 的时刻。
	// 容器型子命令（auth/config/skill）裸执行同样落到帮助：只给一行用法、还冠以
	// 「错误:」前缀，对一个「想看看怎么用」的人来说是误导。
	if subcommandUsage(sub) != "" && (wantsHelp(rest) || (len(rest) == 0 && isContainerCommand(sub))) {
		printSubcommandUsage(sub)
		return
	}

	var runErr error
	switch sub {
	case "api":
		runErr = runAPI(cfg, rest)
	case "auth":
		runErr = runAuth(cfg, rest)
	case "config":
		runErr = runConfig(cfg, rest)
	case "doctor":
		runErr = runDoctor(cfg, rest)
	case "skill":
		runErr = runSkill(cfg, rest)
	case "token":
		runErr = runToken(cfg, rest)
	case "whoami":
		runErr = runWhoami(newClient(cfg), cfg, rest)
	case "list":
		runErr = runList(newClient(cfg), cfg, rest)
	case "instance":
		runErr = runInstance(newClient(cfg), cfg, rest)
	case "node":
		runErr = runNode(newClient(cfg), cfg, rest)
	default:
		fmt.Fprintf(os.Stderr, "未知子命令: %s\n\n", sub)
		usage()
		os.Exit(2)
	}

	if runErr != nil {
		if ae, ok := asAPIError(runErr); ok {
			fmt.Fprintf(os.Stderr, "错误: %s\n", ae.Message)
			os.Exit(1)
		}
		fmt.Fprintf(os.Stderr, "错误: %v\n", runErr)
		os.Exit(1)
	}
}
