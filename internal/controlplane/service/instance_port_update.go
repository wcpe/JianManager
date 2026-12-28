package service

import (
	"errors"
	"fmt"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

var (
	ErrInvalidInstancePort  = errors.New("实例监听端口无效")
	ErrInstancePortBusy     = errors.New("请等待实例完全停止后再更新端口")
	ErrInstancePortConflict = errors.New("端口已在同节点登记")
)

// updateStoppedPorts 在 Update 已持有实例操作锁的前提下调用。
// 登记更新不改写游戏配置；文件通过原配置版本接口单独变更。
func (s *InstanceService) updateStoppedPorts(inst *model.Instance, f UpdateInstanceFields, updates map[string]any) error {
	if inst.Type != model.InstanceTypeMinecraftJava || inst.Role == model.InstanceRoleBeacon ||
		(f.Type != nil && *f.Type != model.InstanceTypeMinecraftJava) || (f.Role != nil && *f.Role == model.InstanceRoleBeacon) {
		return fmt.Errorf("%w：仅支持 Minecraft Java 实例", ErrInvalidInstancePort)
	}
	if inst.Status != model.InstanceStatusStopped || inst.PID != 0 || inst.RuntimeDriftPID != 0 {
		return ErrInstancePortBusy
	}
	var ports []int
	if f.ServerPort != nil {
		if *f.ServerPort < 1 || *f.ServerPort > 65535 {
			return fmt.Errorf("%w：serverPort 取值 1–65535", ErrInvalidInstancePort)
		}
		updates["server_port"] = *f.ServerPort
		ports = append(ports, *f.ServerPort)
	}
	if f.QueryPort != nil {
		if *f.QueryPort < 0 || *f.QueryPort > 65535 {
			return fmt.Errorf("%w：queryPort 取值 0–65535", ErrInvalidInstancePort)
		}
		updates["query_port"] = *f.QueryPort
		if *f.QueryPort > 0 {
			ports = append(ports, *f.QueryPort)
		}
	}
	// 与创建、克隆、探针补口共用同一分配锁，Worker RPC 留在锁外。
	release := s.lockNodePortAlloc()
	defer release()
	if len(ports) > 0 {
		var count int64
		err := s.db.Model(&model.Instance{}).Where("node_id = ?", inst.NodeID).
			Where("(probe_port IN ? OR rcon_port IN ? OR (id <> ? AND (server_port IN ? OR query_port IN ?)))", ports, ports, inst.ID, ports, ports).
			Count(&count).Error
		if err != nil {
			return fmt.Errorf("校验端口占用失败: %w", err)
		}
		if count > 0 {
			return ErrInstancePortConflict
		}
	}
	// 心跳可能在生命周期锁外纠正状态，写入时再确认一次。
	result := s.db.Model(inst).Where("node_id = ? AND status = ? AND COALESCE(p_id,0) = 0 AND COALESCE(runtime_drift_pid,0) = 0", inst.NodeID, model.InstanceStatusStopped).Updates(updates)
	if result.Error != nil {
		return fmt.Errorf("更新实例端口失败: %w", result.Error)
	}
	if result.RowsAffected != 1 {
		return ErrInstancePortBusy
	}
	return nil
}
