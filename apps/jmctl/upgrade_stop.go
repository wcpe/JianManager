package main

import (
	"context"
	"fmt"
	"time"
)

const unconfirmedStopWarning = "上次面板停机请求可能已排队，原服务仍可能延迟退出。请核实系统服务与面板状态，至少等待 45 秒后用 rollback --dry-run 重新预览，再用 rollback --expected-plan 确认仅解除待办。"

func observeUpgradeProcess(ctx context.Context, t componentTarget) (fleetObservation, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	unit := serviceTarget{Name: t.Role, Unit: t.Component.ServiceName, Scope: t.Component.ServiceScope, Managed: true}
	state, err := queryManagedService(ctx, unit)
	if err != nil {
		return fleetObservation{}, err
	}
	if !state.Running {
		return fleetObservation{}, fmt.Errorf("%w: 服务已停止，请重新预览", errRefused)
	}
	return observeFleetService(ctx, t, state)
}

// 一次完整服务超时窗口后，仍必须由操作者显式复核相同进程的计划。
// 解除待办不宣称撤销已提交的系统请求，迟到退出风险通过部分完成结果保留。
func (rt upgradeRuntime) confirmRunningPanel(ctx context.Context, t componentTarget, p upgradePending, expected string) error {
	last := t.Manifest.LastOperation
	if last == nil || last.ID != p.ID || last.UpdatedAt.IsZero() || time.Since(last.UpdatedAt) < 45*time.Second || expected == "" {
		return fmt.Errorf("%w: %s", errPartial, unconfirmedStopWarning)
	}
	if _, err := rt.healthy(ctx, t, ""); err != nil {
		return err
	}
	live, err := rt.running(ctx, t)
	if err != nil {
		return err
	}
	if p.UnconfirmedStop == nil || live != *p.UnconfirmedStop {
		return fmt.Errorf("%w: 面板运行代次已变化，请重新核对", errRefused)
	}
	if err := p.checkpoint(t, "recovered"); err != nil {
		return err
	}
	return fmt.Errorf("%w: 已按确认解除待办，未补发停机请求。面板仍可能延迟退出，请继续核对运行状态", errPartial)
}
