package main

import (
	"context"
	"fmt"
	"path/filepath"
)

// 中断时系统注册和磁盘计划可能分别处于两种版本。以实际受管注册为准，
// 已在目标版本的服务只补写计划并核验健康，不重复启停或重载。
type upgradeSwitchRecovery struct {
	serviceSwitch
	serviceSwitchState
	active   componentTarget
	original []byte
	stop     bool
	expected *fleetObservation
}

func (rt upgradeRuntime) checkInterruptedSwitch(ctx context.Context, t componentTarget, p upgradePending, restore bool) (*upgradeSwitchRecovery, error) {
	src, dst := t.Component, p.Next.component(t)
	if restore {
		src, dst = dst, src
	}
	from, err := managedRegistrationPlan(t.Root, src)
	if err != nil {
		return nil, err
	}
	to, err := managedRegistrationPlan(t.Root, dst)
	if err != nil {
		return nil, err
	}
	if sameJmctlPath(from.ProgramPath, to.ProgramPath) {
		return nil, ErrServiceNotManaged
	}
	s := serviceSwitch{from: from, to: to, registered: true, recovering: restore}
	original, err := readSwitchPlan(from, to)
	if err != nil {
		return nil, err
	}
	state, err := rt.observe(ctx, s)
	if err != nil {
		return nil, err
	}
	if !state.Stopped && state.pendingReload {
		return nil, fmt.Errorf("%w: 正在运行的单元尚未重载，拒绝切换", errRefused)
	}
	if err = verifyExistingBinary(filepath.Join(t.Root, dst.ProgramPath), dst.SHA256); err != nil {
		return nil, err
	}
	active := t
	active.Component = src
	if state.atTarget {
		active.Component = dst
	}
	// 原本手动停止的服务可能保留开机自启。即使注册已在目标版本，也必须恢复原停止意图。
	stop := !state.Stopped && (!state.atTarget || !p.Running)
	return &upgradeSwitchRecovery{serviceSwitch: s, serviceSwitchState: state, active: active, original: original, stop: stop}, nil
}

func (r *upgradeSwitchRecovery) apply(ctx context.Context, rt upgradeRuntime, t componentTarget, p upgradePending, restore bool, accept string) error {
	if err := checkUpgradeManifest(t.Root, t.Manifest); err != nil {
		return err
	}
	observed, err := rt.observe(ctx, r.serviceSwitch)
	if err != nil {
		return err
	}
	if observed != r.serviceSwitchState {
		return fmt.Errorf("%w: 服务注册或运行状态已改变，请重新预览", errRefused)
	}
	if !restore {
		if err := p.verifyEngine(ctx, t); err != nil {
			return err
		}
	}
	if r.stop {
		live, err := rt.running(ctx, r.active)
		if err != nil {
			return err
		}
		if r.expected == nil || *r.expected != live {
			return fmt.Errorf("%w: 当前服务进程或代次已变化，请重新预览", errRefused)
		}
		if restore && p.Running {
			// 已自启的新版本可能先于计划落盘。先对齐计划，再由恢复路径按当前代次停机。
			if err := verifyExistingBinary(r.from.ProgramPath, r.active.Component.SHA256); err != nil {
				return err
			}
			reverse := serviceSwitch{from: r.to, to: r.from, registered: true}
			if err := reverse.publishPlan(r.original); err != nil {
				return err
			}
			return p.checkpoint(t, "recovering")
		}
		if _, err = rt.lifecycle(ctx, r.active, serviceStop, controlFlags{json: true, accept: accept, expected: r.expected}); err != nil {
			return err
		}
		after, err := rt.observe(ctx, r.serviceSwitch)
		if err != nil {
			return err
		}
		if !after.Stopped || after.atTarget != r.atTarget || after.AutoStart != r.AutoStart || after.pendingReload {
			return fmt.Errorf("%w: 未核实自启服务停机及注册状态，请重新预览", errPartial)
		}
		r.serviceSwitchState = after
	}
	if !r.atTarget || r.pendingReload {
		if restore && r.Stopped {
			return p.checkpoint(t, "restoring")
		}
		return nil
	}
	if err := r.publishPlan(r.original); err != nil {
		return err
	}
	if restore {
		return p.checkpoint(t, "restarting")
	}
	return p.checkpoint(t, "verifying")
}
