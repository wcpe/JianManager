package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/wcpe/JianManager/internal/localipc"
	"github.com/wcpe/JianManager/internal/platform/managedsvc"
	"github.com/wcpe/JianManager/internal/worker/register"
)

// 既有身份和本地面板绑定已核实，先开放受控停机，再等待面板重连。
// 初次注册则须等身份和绑定持久化成功，不能让管理通道提前报告注册成功。
func (h *workerLocalManagementHandler) registerWithManagement(ctx context.Context, root, etcDir, tokenFile string, cfg register.Config, binding register.Binding) (*register.Result, *localipc.Server, error) {
	start := func(nodeUUID string) (*localipc.Server, error) {
		h.nodeUUID = nodeUUID
		localID := filepath.Base(os.Getenv(managedsvc.WorkDirEnv))
		server, address, err := localipc.Start(ctx, root, root, localipc.RoleWorker, localID, h.generation, h.Handle)
		if err != nil {
			return nil, fmt.Errorf("启动 Worker 本机管理通道失败: %w", err)
		}
		slog.Info("Worker 本机管理通道就绪", "address", address)
		return server, nil
	}

	var server *localipc.Server
	var err error
	if cfg.NodeUUID != "" {
		server, err = start(cfg.NodeUUID)
		if err != nil {
			return nil, nil, err
		}
	}
	result, err := registerManagedWorker(ctx, etcDir, tokenFile, cfg, binding)
	if err != nil {
		if server != nil {
			_ = server.Close()
		}
		return nil, nil, err
	}
	if server == nil {
		server, err = start(result.NodeUUID)
		if err != nil {
			return nil, nil, err
		}
	}
	return result, server, nil
}
