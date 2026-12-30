package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
)

type serviceSwitchState struct {
	registrationState
	atTarget, pendingReload bool
}

func (s serviceSwitch) inspect(ctx context.Context, restoring bool) (serviceSwitchState, error) {
	state, err := s.observe(ctx, restoring)
	if err == nil && s.registered && !state.Stopped {
		return state, fmt.Errorf("服务 %s 尚未停止，拒绝切换版本", s.from.ServiceName)
	}
	return state, err
}

// 断电重启后服务可能已经自启。只读识别实际注册，修改注册仍须经 inspect 确认已停。
func (s serviceSwitch) observe(ctx context.Context, restoring bool) (serviceSwitchState, error) {
	var state serviceSwitchState
	if err := ctx.Err(); err != nil {
		return state, err
	}
	if s.from.Platform == "linux" {
		if err := checkUnitFile(s.to, false); err == nil {
			state.atTarget = true
		} else if err := checkUnitFile(s.from, false); err != nil {
			return state, err
		}
	}
	if !s.registered {
		if _, err := queryRegistration(ctx, s.from); !errors.Is(err, ErrServiceTargetUnknown) {
			return state, errors.Join(fmt.Errorf("%w: 无法确认服务仍未注册", ErrServiceNotManaged), err)
		}
		// 没有注册的 Windows 服务只有 JSON 计划，不创建服务也不改变启动策略。
		state.atTarget = state.atTarget || s.from.Platform == "windows"
		return state, nil
	}
	if s.from.Platform == "windows" {
		info, err := readSCMRegistration(s.from.ServiceName)
		if err != nil {
			return state, err
		}
		state.atTarget = info.ImagePath == s.to.scmImagePath()
		if (!state.atTarget && info.ImagePath != s.from.scmImagePath()) || !slices.Equal(info.Environment, s.from.Environment) {
			return state, fmt.Errorf("%w: SCM 路径或环境发生变化", ErrServiceNotManaged)
		}
		state.registrationState = info.registrationState
		if state.atTarget {
			err = checkServicePaths(s.to)
		} else if s.recovering && state.Stopped {
			err = checkDiscardServicePaths(s.from)
		} else {
			err = checkServicePaths(s.from)
		}
		if err != nil {
			return state, err
		}
	} else {
		// 原子发布后、daemon-reload 前退出可留下待重载状态。只有目标单元已落盘或正补偿时才能继续。
		plan := s.from
		if state.atTarget {
			plan = s.to
		}
		var err error
		query := querySystemdRegistration
		if s.recovering && !state.atTarget {
			query = querySystemdDiscardRegistration
		}
		state.registrationState, state.pendingReload, err = query(ctx, plan, state.atTarget || restoring || s.recovering)
		if err != nil {
			return state, err
		}
		if s.recovering && !state.atTarget && !state.Stopped {
			if err := checkServicePaths(plan); err != nil {
				return state, err
			}
		}
	}
	return state, ctx.Err()
}

func (s serviceSwitch) publish(ctx context.Context, state serviceSwitchState) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !state.atTarget && s.from.Platform == "linux" {
		if err := checkUnitFile(s.from, false); err != nil {
			return err
		}
		if err := atomicWrite(s.to.unitPath(), []byte(s.to.SystemdUnit), 0o644); err != nil {
			return fmt.Errorf("发布 systemd 单元失败: %w", err)
		}
	}
	if s.registered && (!state.atTarget || state.pendingReload) {
		var err error
		if s.from.Platform == "windows" {
			_, err = serviceApplyCommand(ctx, "sc.exe", "config", s.from.ServiceName, "binPath=", s.to.scmImagePath())
		} else {
			_, err = serviceApplyCommand(ctx, "systemctl", systemctlArgs(s.from.ServiceScope, "daemon-reload")...)
		}
		if err != nil {
			return fmt.Errorf("切换服务 %s 启动程序失败: %w", s.from.ServiceName, err)
		}
	}
	after, err := s.inspect(ctx, false)
	if err != nil {
		return err
	}
	if !after.atTarget || after.pendingReload || after.AutoStart != state.AutoStart {
		return fmt.Errorf("%w: 未确认服务程序已切换且开机策略未变", ErrServiceNotManaged)
	}
	return nil
}
