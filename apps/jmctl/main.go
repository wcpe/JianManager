// Command jmctl 管理本机面板、节点和独立运行的游戏守护进程。
// 安装、检查更新和升级可访问发行站点。应急控制台始终通过本机 daemon 协议工作。
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/wcpe/JianManager/internal/platform/cliupdate"
	"github.com/wcpe/JianManager/internal/version"
)

func usage() {
	fmt.Fprint(os.Stderr, `jmctl — JianManager 本机安装与管理

  jmctl                                   打开安装向导或管理菜单
  jmctl-full --contents [--json]          核对离线包内的同平台组件
  jmctl pack --file FILE --sha256 HEX [--dir DIR]  校验后启动本地包
  jmctl install [all|cp|worker] [--dir DIR] [--source DIR|--online] [--apply]
    默认安装到当前用户的数据目录。jmctl path 可查看默认路径。
    --scope system|user（Linux 非 root 默认为 user） --grpc-bind IP
    --name NAME --cp HOST:PORT --ws-port N --http-port N --grpc-port N
    --grpc-tls --grpc-tls-cert-file FILE --grpc-tls-key-file FILE
    --grpc-tls-ca-file FILE --grpc-tls-server-name NAME --mcbot FILE
    --no-autostart --version VERSION --base-url URL
    install --wizard 直接进入新用户安装向导，跳过已有服务发现
    --guided 同机 Web 引导（Linux 和 Windows x86-64，默认仅本机，自动配置节点 TLS）
      [--web-bind 私网IP --web-allow 来源CIDR[,CIDR] [--web-alias 本机IP]]
      [--mirror-dir 本地裸仓库 --mirror-repo 组织/仓库] [--test-key-file 晋级公钥文件]
      [--log-package 官方日志组件归档] [--log-port 日志端口]
    网页授权后在安装目录执行 ./jmctl worker enroll --local [--name 节点名]
    未指定来源时，full 使用内嵌制品，轻量版在线取件。--apply 注册服务并启动面板。
  jmctl status|doctor [--dir DIR] [--name NAME] [--json]
  jmctl info|open|users|reset-password [--dir DIR]  本机面板信息与账户维护
  jmctl check-update [--dir DIR] [--source DIR] [--version VERSION]
  jmctl self-update [--check] [--version vX.Y.Z] [--source DIR] [--json]
    仅更新一键安装的独立轻量版，受管部署请用 upgrade。
  jmctl upgrade|update|rollback [cp|worker] [--dir DIR] [--name NAME] [--dry-run]
  jmctl upgrade worker --name NAME --docker-engine-id ID [--bind-only]  核实旧节点的引擎，可仅登记身份
    升级可指定 --source DIR 或 --version VERSION，回滚使用本地保留版本。
  jmctl import --dir OLD [--destination DIR] [--source DIR] [--docker-engine-id ID] [--yes] [--apply]
  jmctl backup [list] [--dir DIR] [--output DIR]    含敏感数据，仅限本机保管
  jmctl restore --from DIR [--dir DIR] [--yes]      停服后校验恢复
  jmctl start|restart|enable|disable [--dir DIR] [--yes --expected-plan HASH]
  jmctl stop --all [--dir DIR] [--yes --expected-plan HASH]  批量操作默认预览
  jmctl logs [cp|worker] [--name NAME] [-f]
  jmctl cp|worker config show|check|set|restore [--dir DIR] [--name NAME]
  jmctl cp|worker install|apply|enable|disable|status|start|stop|restart
    变更前核对 --dir DIR、--name NAME，apply --dry-run 只预览
  jmctl cp open [--dir DIR]
  jmctl worker list [--dir DIR]
  jmctl worker enroll [--dir DIR] [--name NAME] [--token-stdin | --local]
  jmctl worker fix-tls --dir DIR --name NAME --grpc-tls-ca-file FILE
    [--grpc-tls-server-name HOST] [--yes]  预览或修正尚未注册的同机节点 TLS 信任
  jmctl worker stop|restart [--preview --json] [--accept-impact FINGERPRINT]
  jmctl cp|worker logs [--lines N] [-f]
  jmctl cp|worker repair [--source DIR]     同版修复
  jmctl cp|worker uninstall --yes            解除服务并保留数据
  jmctl bot status [--dir DIR --name NAME | --config FILE] [--sha256 HEX] [--json]
  jmctl impact --evidence FILE|- [--json]   仅离线分析，不能授权服务停机

本机应急（支持 --dir DIR --worker NAME、--data-dir DIR 或 --pid-dir DIR）
  jmctl list
  jmctl emergency [--instance UUID]
  jmctl stop|kill UUID                      单个实例，支持唯一前缀
  jmctl server status [--data-dir DIR] [--disk] [--json]
  jmctl --version
`)
}

// newFlagSet 构造子命令的 FlagSet：ContinueOnError + 统一 usage，便于把解析错误返回给 main 统一处理。
func newFlagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.Usage = usage
	return fs
}

var (
	errReported = errors.New("已显示失败详情")
	errContinue = errors.New("需要继续操作")
	errRefused  = errors.New("拒绝变更")
	errPartial  = errors.New("部分完成")
	errUsage    = errors.New("参数无效")
)

func main() { os.Exit(runCLI(os.Args[1:])) }

func runCLI(args []string) int {
	if cliupdate.PrintDistributionID(args, "jmctl", hasEmbeddedSource(), os.Stdout) {
		return 0
	}
	if version.Requested(args) {
		fmt.Println(version.Version)
		return 0
	}
	if len(args) > 0 && args[0] == "--contents" {
		if err := printContents(args[1:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		return 0
	}
	if len(args) == 0 {
		if !isInteractiveTerminal(os.Stdin) || !isInteractiveTerminal(os.Stdout) {
			usage()
			return 2
		}
		run := runJmctlInteractive
		if hasEmbeddedSource() && (portableBuild || strings.HasSuffix(os.Args[0], ".pack")) {
			run = func() error { return runPortable("") }
		}
		if err := run(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		return 0
	}
	sub, args := args[0], args[1:]
	if sub == "--help" || sub == "help" || sub == "-h" {
		usage()
		return 0
	}
	var err error
	legacy := true
	switch sub {
	case "self-update":
		return cliupdate.Command(context.Background(), "jmctl", version.Version, hasEmbeddedSource(), args, os.Stdout, os.Stderr)
	case "list":
		err = runList(args)
	case "emergency":
		err = runEmergency(args)
	case "stop":
		if len(args) > 0 && args[0] == "--all" {
			legacy = false
			err = runFleetCommand(sub, args[1:])
		} else {
			err = runStop(args)
		}
	case "kill":
		err = runKill(args)
	case "server":
		err = runServer(args)
	default:
		legacy = false
		if slices.Contains(args, "--help") || slices.Contains(args, "-h") {
			usage()
			return 0
		}
		err = runManagedCommand(sub, args)
	}
	if err == nil {
		return 0
	}
	code := 1
	if !legacy {
		switch {
		case errors.Is(err, errPartial):
			code = 5
		case errors.Is(err, errRefused), errors.Is(err, ErrServiceNotManaged), errors.Is(err, ErrServicePermission):
			code = 4
		case errors.Is(err, errContinue):
			code = 3
		case errors.Is(err, errUsage):
			code = 2
		}
	}
	if !errors.Is(err, errReported) {
		if !legacy && slices.Contains(args, "--json") {
			_ = printJSONValue(map[string]any{"schemaVersion": 1, "operation": sub, "result": "error", "error": err.Error(), "exitCode": code})
		} else {
			fmt.Fprintln(os.Stderr, "错误:", err)
		}
	}
	return code
}

func runManagedCommand(sub string, args []string) error {
	switch sub {
	case "status", "doctor":
		return runOverview("", args, sub == "doctor")
	case "impact":
		return runJmctlImpact(args)
	case "bot":
		return runJmctlBot(args)
	case "pack":
		return runPack(args)
	case "install":
		if len(args) == 1 && args[0] == "--wizard" {
			return runInstallWizard()
		}
		return runJmctlInstall(args)
	case "path":
		return printInstallPath(args)
	case "start", "restart", "enable", "disable":
		return runFleetCommand(sub, args)
	case "stop":
		if len(args) > 0 && args[0] == "--all" {
			return runFleetCommand(sub, args[1:])
		}
		return errUsage
	case "logs", "config":
		role := "control-plane"
		if len(args) > 0 && (args[0] == "worker" || args[0] == "cp") {
			role, args = args[0], args[1:]
		}
		return runJmctlComponent(role, append([]string{sub}, args...))
	case "open", "info", "users", "reset-password":
		return runJmctlComponent("control-plane", append([]string{sub}, args...))
	case "check-update":
		return runCheckUpdate(args)
	case "upgrade", "update", "rollback":
		return runUpgrade("", sub, args)
	case "import":
		return runImport(args)
	case "backup", "restore":
		return runBackup(sub, args)
	case "repair":
		return runRepair("", args)
	case "cp", "worker":
		return runJmctlComponent(sub, args)
	default:
		return fmt.Errorf("%w，请执行 jmctl --help 查看可用命令", errUsage)
	}
}
