// Package managedsvc 统一前台、systemd 和 Windows SCM 的进程退出路径。
package managedsvc

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
)

const (
	WorkDirEnv     = "JIANMANAGER_JMCTL_WORKDIR"
	serviceEnv     = "JIANMANAGER_JMCTL_SERVICE"
	configExitCode = 78 // systemd 对不可重试的配置或注册错误设置 RestartPreventExitStatus。
)

// ErrRuntime 表示已完成启动后的意外中断，允许服务管理器按恢复策略处理。
var ErrRuntime = errors.New("服务运行中断")

func Enabled() bool {
	return os.Getenv("JIANMANAGER_JMCTL_MANAGED") == "1"
}

// Run 在加载配置之前接收退出请求。组件内部提交的安全停机也走同一个取消路径。
func Run(component func(context.Context, context.CancelFunc) error, closeLog func()) int {
	signals, stopSignals := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stopSignals()
	ctx, cancel := context.WithCancel(signals)
	defer cancel()
	run := func() int {
		// 退出原因也需要落盘，且 SCM 收到 Stopped 时日志应已刷完。
		if closeLog != nil {
			defer closeLog()
		}
		err := component(ctx, cancel)
		if err == nil || (ctx.Err() != nil && errors.Is(err, context.Canceled)) {
			return 0
		}
		slog.Error("组件退出", "error", err)
		if Enabled() && !errors.Is(err, ErrRuntime) {
			return configExitCode
		}
		return 1
	}
	if !Enabled() {
		return run()
	}
	name := os.Getenv(serviceEnv)
	if strings.TrimSpace(name) == "" {
		slog.Error("受管服务缺少服务名")
		return configExitCode
	}
	return dispatch(ctx, cancel, name, func() int {
		if err := prepareDirectory(); err != nil {
			slog.Error("受管服务环境无效", "error", err)
			return configExitCode
		}
		return run()
	})
}

func prepareDirectory() error {
	dir := os.Getenv(WorkDirEnv)
	if !filepath.IsAbs(dir) || !filepath.IsAbs(os.Getenv("JIANMANAGER_DATA_DIR")) {
		return errors.New("受管服务的工作目录和数据目录必须是绝对路径")
	}
	if err := checkRestore(dir); err != nil {
		return err
	}
	// Windows 服务默认从 System32 启动。配置与数据属于稳定目录，不能跟着版本目录切换。
	if err := os.Chdir(dir); err != nil {
		return fmt.Errorf("切换受管工作目录失败: %w", err)
	}
	return nil
}
