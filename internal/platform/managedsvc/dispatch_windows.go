//go:build windows

package managedsvc

import (
	"context"
	"log/slog"
	"os"
	"time"

	"golang.org/x/sys/windows/svc"
)

func dispatch(ctx context.Context, cancel context.CancelFunc, name string, run func() int) int {
	service, err := svc.IsWindowsService()
	if err != nil {
		slog.Error("检测 Windows 服务身份失败", "error", err)
		return 1
	}
	if !service {
		return run()
	}
	// 无控制台的 SCM 进程可能没有有效的标准输出句柄。进程日志采用 MultiWriter，
	// 第一个输出端失败会阻断文件写入，因此仅补齐缺失的标准流。
	for _, output := range []**os.File{&os.Stdout, &os.Stderr} {
		if _, err := (*output).Stat(); err != nil {
			stream, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
			if err != nil {
				return 1
			}
			defer stream.Close()
			*output = stream
		}
	}
	handler := &serviceHandler{ctx: ctx, cancel: cancel, run: run}
	if err := svc.Run(name, handler); err != nil {
		slog.Error("连接 Windows 服务控制管理器失败", "error", err)
		return 1
	}
	// svc.Run 在 Execute 返回后向 SCM 报告 Stopped 及退出码。
	return 0
}

type serviceHandler struct {
	ctx    context.Context
	cancel context.CancelFunc
	run    func() int
}

func (h *serviceHandler) Execute(_ []string, requests <-chan svc.ChangeRequest, changes chan<- svc.Status) (bool, uint32) {
	changes <- svc.Status{State: svc.StartPending, WaitHint: 10000}
	done := make(chan int, 1)
	go func() { done <- h.run() }()

	// Running 表示进程已经接收控制命令。等面板注册也必须能停，应用就绪另由 IPC 证明。
	current := svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	changes <- current
	stopping := h.ctx.Done()
	var progress <-chan time.Time
	for {
		select {
		case request, ok := <-requests:
			if !ok {
				requests = nil
				h.cancel()
				continue
			}
			switch request.Cmd {
			case svc.Interrogate:
				changes <- current
			case svc.Stop, svc.Shutdown:
				h.cancel()
			}
		case <-stopping:
			stopping = nil
			current = svc.Status{State: svc.StopPending, WaitHint: 15000, CheckPoint: 1}
			changes <- current
			ticker := time.NewTicker(5 * time.Second)
			defer ticker.Stop()
			progress = ticker.C
		case <-progress:
			current.CheckPoint++
			changes <- current
		case code := <-done:
			if current.State != svc.StopPending {
				changes <- svc.Status{State: svc.StopPending, WaitHint: 15000, CheckPoint: 1}
			}
			return code != 0, uint32(code)
		}
	}
}
