package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"time"
)

// 未注册的组件也有计划文件。停机之前先核对它们，避免停机后才发现不能安全替换。
func preflightUpgradeService(ctx context.Context, root string, c jmctlManifestComponent) (registrationState, error) {
	plan, err := managedRegistrationPlan(root, c)
	if err != nil {
		return registrationState{}, err
	}
	if _, err := readSwitchPlan(plan, plan); err != nil {
		return registrationState{}, err
	}
	if plan.Platform == "linux" {
		if err := checkUnitFile(plan, false); err != nil {
			return registrationState{}, err
		}
	}
	return inspectRegistration(ctx, root, c, queryActivationRegistration)
}

// 调用方持有部署锁，已完成停机和版本目录发布。中断续办时清单和服务可能尚未同时切换。
func switchManagedServiceBinary(ctx context.Context, root string, before, after jmctlManifestComponent, registered bool) error {
	m, err := loadJmctlManifest(root)
	if err != nil {
		return err
	}
	current, ok := findManifestServiceComponent(m, before.Role, before.NodeName)
	if !ok || (!reflect.DeepEqual(current, before) && !reflect.DeepEqual(current, after)) {
		return fmt.Errorf("%w: 组件记录与版本切换计划不符", ErrServiceNotManaged)
	}
	from, err := managedRegistrationPlan(root, before)
	if err != nil {
		return err
	}
	to, err := managedRegistrationPlan(root, after)
	if err != nil {
		return err
	}
	// 只允许改变版本相关字段。服务范围、启动参数、环境和节点身份均继承当前记录。
	expected := before
	expected.ProgramPath, expected.Version, expected.SourceType = after.ProgramPath, after.Version, after.SourceType
	expected.SHA256, expected.EmergencySHA256, expected.PreviousVersion = after.SHA256, after.EmergencySHA256, after.PreviousVersion
	if !reflect.DeepEqual(expected, after) || sameJmctlPath(from.ProgramPath, to.ProgramPath) {
		return fmt.Errorf("%w: 版本切换不能修改服务归属或开机策略", ErrServiceNotManaged)
	}
	// 只在本次已登记的反向切换中允许丢弃损坏的目标。旧版、注册归属和目录仍要完整核实。
	p := m.PendingUpgrade
	original := componentTarget{Root: root, Role: after.Role, Worker: after.NodeName, Component: after}
	recovering := p != nil && p.Phase == "restoring" && p.Role == after.Role && p.Worker == after.NodeName &&
		p.Registered == registered && reflect.DeepEqual(current, after) && reflect.DeepEqual(before, p.Next.component(original))
	for i, c := range []jmctlManifestComponent{before, after} {
		snapshot := *m
		snapshot.Components = []jmctlManifestComponent{c}
		if err := validateUpgradeLayout(from.InstallRoot, &snapshot); err != nil {
			return fmt.Errorf("%w: %w", ErrServiceNotManaged, err)
		}
		if i == 0 && recovering {
			continue
		}
		if err := verifyExistingBinary(filepath.Join(from.InstallRoot, c.ProgramPath), c.SHA256); err != nil {
			return fmt.Errorf("服务程序校验失败: %w", err)
		}
	}
	op, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return serviceSwitch{from: from, to: to, registered: registered, recovering: recovering}.apply(op)
}

type serviceSwitch struct {
	from, to   ServiceRegistrationPlan
	registered bool
	recovering bool
}

func switchPlanPath(plan ServiceRegistrationPlan) string {
	return filepath.Join(plan.InstallRoot, "services", plan.ServiceName+".json")
}

func readSwitchPlan(from, to ServiceRegistrationPlan) ([]byte, error) {
	path := switchPlanPath(from)
	if err := rejectInstallLinks(path); err != nil {
		return nil, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return nil, fmt.Errorf("%w: 服务计划文件异常 %s", ErrServiceNotManaged, path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	// 安装后启停开机策略只更新清单和系统服务，历史计划中的 AutoStart 可能尚未同步。
	for _, plan := range []ServiceRegistrationPlan{from, to} {
		for _, auto := range []bool{true, false} {
			plan.AutoStart = auto
			want, err := json.MarshalIndent(plan, "", "  ")
			if err != nil {
				return nil, err
			}
			if bytes.Equal(data, append(want, '\n')) {
				return data, nil
			}
		}
	}
	return nil, fmt.Errorf("%w: 服务计划与目标组件不符 %s", ErrServiceNotManaged, path)
}

func (s serviceSwitch) apply(ctx context.Context) (opErr error) {
	if s.registered {
		check := checkServicePaths
		if s.recovering {
			check = checkDiscardServicePaths
		}
		if err := check(s.from); err != nil {
			return err
		}
		if err := checkServicePaths(s.to); err != nil {
			return err
		}
	}
	original, err := readSwitchPlan(s.from, s.to)
	if err != nil {
		return err
	}
	state, err := s.inspect(ctx, false)
	if err != nil {
		return err
	}
	if !state.atTarget && !s.recovering {
		defer func() {
			if opErr != nil {
				if err := s.restore(state.AutoStart); err != nil {
					opErr = errors.Join(opErr, fmt.Errorf("请复核服务 %s，恢复失败: %w", s.from.ServiceName, err))
				}
			}
		}()
	}
	if err := s.publish(ctx, state); err != nil {
		return err
	}
	return s.publishPlan(original)
}

func (s serviceSwitch) publishPlan(original []byte) error {
	data, err := json.MarshalIndent(s.to, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	// 最后再提交计划。操作期间出现外部修改时不覆盖，也不将计划当作系统服务的归属证明。
	current, err := readSwitchPlan(s.from, s.to)
	if err != nil {
		return err
	}
	if !bytes.Equal(current, original) {
		return fmt.Errorf("%w: 服务计划在切换期间发生变化", ErrServiceNotManaged)
	}
	if bytes.Equal(current, data) {
		return nil
	}
	return atomicWrite(switchPlanPath(s.to), data, 0o600)
}

// 系统命令超时也可能已经生效。独立限时复查，只有仍属于本次切换且未启动的服务才可还原。
func (s serviceSwitch) restore(auto bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	back := serviceSwitch{from: s.to, to: s.from, registered: s.registered}
	if back.registered {
		if err := checkServicePaths(back.to); err != nil {
			return err
		}
	}
	state, err := back.inspect(ctx, true)
	if err != nil {
		return err
	}
	if state.AutoStart != auto {
		return fmt.Errorf("%w: 服务开机策略发生变化", ErrServiceNotManaged)
	}
	return back.publish(ctx, state)
}
