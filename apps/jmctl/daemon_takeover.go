package main

import (
	"fmt"
	"strings"
)

// 由旧节点的停机预检和新节点的接管回执各自提供。禁止把缺少字段当作空载。
type daemonIdentity struct {
	InstanceUUID string `json:"instanceUuid"`
	WrapperPID   int    `json:"wrapperPid"`
	JavaPID      int    `json:"javaPid"`
	Generation   string `json:"generation"`
}

func validateDaemonIdentities(values []daemonIdentity) error {
	if values == nil {
		return fmt.Errorf("%w: 缺少守护实例清单", errRefused)
	}
	instances := make(map[string]bool, len(values))
	pids := make(map[int]bool, 2*len(values))
	for _, item := range values {
		if strings.TrimSpace(item.InstanceUUID) == "" || strings.TrimSpace(item.Generation) == "" ||
			item.WrapperPID <= 0 || item.JavaPID <= 0 || item.WrapperPID == item.JavaPID ||
			instances[item.InstanceUUID] || pids[item.WrapperPID] || pids[item.JavaPID] {
			return fmt.Errorf("%w: 守护实例身份、进程或运行代次缺失或重复", errRefused)
		}
		instances[item.InstanceUUID] = true
		pids[item.WrapperPID], pids[item.JavaPID] = true, true
	}
	return nil
}

// 原有实例须逐个匹配。不能用当前目录里恰好没有活动 PID 文件证明切换期间无实例丢失。
func validateDaemonTakeover(expected []daemonIdentity, actual *overviewTakeover) error {
	if validateDaemonIdentities(expected) != nil || actual == nil || actual.Unknown ||
		len(actual.Pending) != 0 || len(actual.Failed) != 0 || validateDaemonIdentities(actual.Daemons) != nil ||
		len(actual.Recovered) != len(actual.Daemons) {
		return fmt.Errorf("%w: 守护实例接管回执不完整，请核对节点状态和日志", errPartial)
	}
	confirmed := make(map[string]daemonIdentity, len(actual.Daemons))
	for _, item := range actual.Daemons {
		confirmed[item.InstanceUUID] = item
	}
	for _, item := range expected {
		if confirmed[item.InstanceUUID] != item {
			return fmt.Errorf("%w: 守护实例 %q 未接管或进程代次已变化，请核对实例状态", errPartial, item.InstanceUUID)
		}
	}
	for _, id := range actual.Recovered {
		if _, ok := confirmed[id]; !ok {
			return fmt.Errorf("%w: 守护实例接管清单与进程回执不一致", errPartial)
		}
		delete(confirmed, id)
	}
	return nil
}

func (p impactPreview) verifyRestart(state liveComponent) error {
	if !state.Ready || !state.IdentitySaved || p.nodeUUID == "" || p.nodeUUID != state.NodeUUID ||
		state.generation == 0 || state.generation == p.generation {
		return fmt.Errorf("%w: 重启后节点身份或运行代次未核实，请检查服务", errPartial)
	}
	return validateDaemonTakeover(p.Daemons, state.Takeover)
}
