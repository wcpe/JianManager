package main

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/wcpe/JianManager/internal/localipc"
)

// 端点、握手与服务使用同一个组件数据根。Worker 以本机名称寻址，注册前也可查询。
func callComponentIPC(ctx context.Context, target componentTarget, pid int, generation uint64, action string, payload any, out any) (uint64, error) {
	dataRoot, err := filepath.Abs(componentDataRoot(target))
	if err != nil {
		return 0, fmt.Errorf("解析组件数据目录: %w", err)
	}
	identity := localipc.Identity{
		DeploymentID: localipc.DeploymentIDForRoot(dataRoot),
		Role:         localipc.Role(target.Role),
		Generation:   generation,
	}
	switch identity.Role {
	case localipc.RoleWorker:
		if !validWorkerName(target.Worker) {
			return 0, fmt.Errorf("本机管理需要有效的 Worker 名称")
		}
		identity.NodeID = target.Worker
	case localipc.RoleControlPlane:
	default:
		return 0, fmt.Errorf("未知本机管理角色 %q", target.Role)
	}
	return localipc.Call(ctx, dataRoot, identity, pid, action, payload, out)
}
