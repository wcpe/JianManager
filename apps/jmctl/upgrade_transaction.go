package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

type upgradeRuntime struct {
	inspect       func(context.Context, string, jmctlManifestComponent) (registrationState, error)
	switchService func(context.Context, string, jmctlManifestComponent, jmctlManifestComponent, bool) error
	lifecycle     func(context.Context, componentTarget, serviceAction, controlFlags) (any, error)
	healthy       func(context.Context, componentTarget, string) (string, error)
}

func systemUpgradeRuntime() upgradeRuntime {
	return upgradeRuntime{preflightUpgradeService, switchManagedServiceBinary, executeLifecycle, upgradeHealthy}
}

func upgradeHealthy(ctx context.Context, t componentTarget, expectedNode string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	unit := serviceTarget{Name: t.Role, Unit: t.Component.ServiceName, Managed: true, Scope: t.Component.ServiceScope}
	service, err := queryManagedService(ctx, unit)
	if err != nil {
		return "", err
	}
	if !service.Running || service.PID <= 0 {
		return "", errors.New("未核实服务主进程")
	}
	var status overviewStatus
	gen, err := callComponentIPC(ctx, t, service.PID, 0, "status", nil, &status)
	if err != nil {
		return "", err
	}
	if gen == 0 || status.Role != t.Role || status.Ready == nil || !*status.Ready ||
		strings.TrimPrefix(status.Version, "v") != strings.TrimPrefix(t.Component.Version, "v") {
		return "", errors.New("运行版本、角色或就绪检查未通过")
	}
	if t.Role == "worker" && (status.IdentitySaved == nil || !*status.IdentitySaved || status.NodeUUID == "" ||
		expectedNode != "" && expectedNode != status.NodeUUID || status.TunnelOnline == nil || !*status.TunnelOnline) {
		return "", errors.New("Worker 身份或隧道重连检查未通过")
	}
	return status.NodeUUID, nil
}

// 一次只允许一个组件处于切换过程中。清单中的当前制品保持为旧版本，
// 新服务通过就绪检查后才与清除待办、记录回退点一起原子提交。
type upgradePending struct {
	ID         string          `json:"id"`
	Action     string          `json:"action"`
	Phase      string          `json:"phase"`
	Role       string          `json:"role"`
	Worker     string          `json:"worker,omitempty"`
	Next       upgradeRevision `json:"next"`
	Registered bool            `json:"registered"`
	Running    bool            `json:"running"`
	NodeUUID   string          `json:"nodeUuid,omitempty"`
	ConfigSHA  string          `json:"configSha256,omitempty"`
}

func (p upgradePending) checkpoint(t componentTarget, phase string) error {
	if err := checkUpgradeManifest(t.Root, t.Manifest); err != nil {
		return err
	}
	m := *t.Manifest
	now := time.Now().UTC()
	started := now
	if m.LastOperation != nil && m.LastOperation.ID == p.ID {
		started = m.LastOperation.StartedAt
	}
	m.LastOperation = &jmctlManifestOperation{ID: p.ID, Kind: p.Action, Phase: phase, Version: p.Next.Version, SourceType: p.Next.SourceType, StartedAt: started, UpdatedAt: now}
	m.Revision++
	p.Phase = phase
	m.PendingUpgrade = &p
	switch phase {
	case "complete":
		m.PendingUpgrade = nil
		m.Components = slices.Clone(m.Components)
		for i, c := range m.Components {
			if c.Role != t.Role || c.NodeName != t.Worker {
				continue
			}
			after := p.Next.component(t)
			after.PreviousVersion = nil
			if p.Action == "upgrade" {
				previous := upgradeRecord(c, p.ID)
				if t.Role == "worker" {
					tool, _ := findManifestServiceComponent(t.Manifest, "jmctl", "")
					previous.EmergencySHA256 = upgradeEmergencySHA(c, tool)
				}
				after.PreviousVersion = &previous
			}
			m.Components[i] = after
		}
	case "recovered", "cancelled":
		m.PendingUpgrade = nil
	}
	if err := writeJmctlManifest(t.Root, &m); err != nil {
		return err
	}
	*t.Manifest = m
	return nil
}

func (rt upgradeRuntime) apply(ctx context.Context, change upgradeChange, action, id string) error {
	t := change.target
	p := upgradePending{ID: id, Action: action, Role: t.Role, Worker: t.Worker, Next: change.next, Registered: change.Registered,
		Running: change.Running, ConfigSHA: change.configSHA, NodeUUID: change.nodeUUID}
	accept := ""
	if change.Impact != nil {
		accept = change.Impact.Fingerprint
	}
	if err := p.precheck(ctx, rt, t); err != nil {
		return err
	}
	if err := p.checkpoint(t, "stopping"); err != nil {
		return err
	}
	return rt.advance(ctx, t, accept)
}

func (p upgradePending) precheck(ctx context.Context, rt upgradeRuntime, t componentTarget) error {
	if err := p.verifyFiles(t); err != nil {
		return err
	}
	if t.Role == "jmctl" {
		return verifyExistingBinary(filepath.Join(t.Root, t.Component.ProgramPath), t.Component.SHA256)
	}
	state, err := rt.inspect(ctx, t.Root, t.Component)
	if p.Registered && err != nil {
		return err
	}
	if !p.Registered && !errors.Is(err, ErrServiceTargetUnknown) || p.Registered && state.Stopped == p.Running {
		return fmt.Errorf("%w: 服务注册或运行状态已变化", errRefused)
	}
	if !p.Running {
		return checkUpgradeWorkerStopped(t)
	}
	return nil
}

func (p upgradePending) verifyFiles(t componentTarget) error {
	if err := p.Next.validate(t.Role); err != nil {
		return err
	}
	backup, err := upgradeBackup(t.Root, p.ID)
	if err != nil {
		return err
	}
	if err = verifyExistingBinary(filepath.Join(backup, t.Component.ProgramPath), t.Component.SHA256); err != nil {
		return err
	}
	if t.Role == "jmctl" {
		return verifyExistingBinary(filepath.Join(backup, "next", t.Component.ProgramPath), p.Next.SHA256)
	}
	if err = verifyExistingBinary(componentConfigPath(t), p.ConfigSHA); err != nil {
		return err
	}
	if exists, err := existingUpgradeDirectory(t, p.Next); err != nil || !exists {
		return errors.New("版本目录不存在或摘要不符")
	}
	tool, _ := findManifestServiceComponent(t.Manifest, "jmctl", "")
	return verifyUpgradeCurrent(t, upgradeEmergencySHA(t.Component, tool))
}

func (p upgradePending) switchBinary(ctx context.Context, rt upgradeRuntime, t componentTarget, restore bool) error {
	if err := checkUpgradeManifest(t.Root, t.Manifest); err != nil {
		return err
	}
	from, to := t.Component, p.Next.component(t)
	if restore {
		from, to = to, from
	}
	if t.Role == "jmctl" {
		backup, err := upgradeBackup(t.Root, p.ID)
		if err != nil {
			return err
		}
		if !restore {
			backup = filepath.Join(backup, "next")
		}
		return switchUpgradeTool(t.Root, filepath.Join(backup, to.ProgramPath), from.SHA256, to.SHA256)
	}
	if err := checkUpgradeWorkerStopped(t); err != nil {
		return err
	}
	return rt.switchService(ctx, t.Root, from, to, p.Registered)
}

func (rt upgradeRuntime) advance(ctx context.Context, t componentTarget, accept string) error {
	p := *t.Manifest.PendingUpgrade
	if p.Phase == "stopping" {
		if p.Running {
			if _, err := rt.lifecycle(ctx, t, serviceStop, controlFlags{json: true, accept: accept}); err != nil {
				// 已提交但结果未知时保留记录，不能重发停机请求。
				if errors.Is(err, errPartial) {
					return err
				}
				return errors.Join(err, p.checkpoint(t, "cancelled"))
			}
		}
		if err := p.checkpoint(t, "switching"); err != nil {
			return err
		}
		p = *t.Manifest.PendingUpgrade
	}
	if p.Phase == "switching" {
		if err := p.verifyFiles(t); err != nil {
			return rt.compensate(t, err)
		}
		if err := p.switchBinary(ctx, rt, t, false); err != nil {
			return rt.compensate(t, err)
		}
		if err := p.checkpoint(t, "verifying"); err != nil {
			return rt.compensate(t, err)
		}
		p = *t.Manifest.PendingUpgrade
	}
	if p.Phase != "verifying" {
		return fmt.Errorf("%w: 未知版本切换阶段", errRefused)
	}
	current := t
	current.Component = p.Next.component(t)
	if err := rt.verifyActive(ctx, current, p); err != nil {
		return rt.compensate(t, err)
	}
	if err := p.checkpoint(t, "complete"); err != nil {
		return rt.compensate(t, err)
	}
	return nil
}

func (rt upgradeRuntime) verifyActive(ctx context.Context, t componentTarget, p upgradePending) error {
	if err := verifyExistingBinary(filepath.Join(t.Root, t.Component.ProgramPath), t.Component.SHA256); err != nil {
		return err
	}
	if t.Role == "jmctl" {
		return nil
	}
	state, err := rt.inspect(ctx, t.Root, t.Component)
	if !p.Registered {
		if errors.Is(err, ErrServiceTargetUnknown) {
			return nil
		}
		return fmt.Errorf("%w: 无法确认组件仍未注册", errRefused)
	}
	if err != nil {
		return err
	}
	if !p.Running {
		if !state.Stopped {
			return fmt.Errorf("%w: 已停止的服务被外部启动", errRefused)
		}
		return nil
	}
	if state.Stopped {
		if _, err = rt.lifecycle(ctx, t, serviceStart, controlFlags{json: true}); err != nil {
			return err
		}
	}
	_, err = rt.healthy(ctx, t, p.NodeUUID)
	return err
}

// 健康检查失败时先通过新服务的正常停机协议退出。影响不明或需要额外确认时保留待办，
// 不向 Worker 直接发送停止命令，也不恢复或改写配置及业务数据库。
func (rt upgradeRuntime) compensate(t componentTarget, cause error) error {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	if err := rt.restore(ctx, t, ""); err != nil {
		return fmt.Errorf("%w: %v，恢复未完成，请核对后运行 rollback: %w", errPartial, cause, err)
	}
	return fmt.Errorf("本组件已恢复原程序: %w", cause)
}

func (rt upgradeRuntime) restore(ctx context.Context, t componentTarget, accept string) error {
	p := *t.Manifest.PendingUpgrade
	if (p.Phase == "verifying" || p.Phase == "recovering") && p.Running {
		if err := p.checkpoint(t, "recovering"); err != nil {
			return err
		}
		current := t
		current.Component = p.Next.component(t)
		state, err := rt.inspect(ctx, t.Root, current.Component)
		if err != nil {
			return err
		}
		if !state.Stopped {
			if _, err = rt.lifecycle(ctx, current, serviceStop, controlFlags{json: true, accept: accept}); err != nil {
				return err
			}
		}
	}
	if p.Phase != "restarting" {
		if p.Phase != "stopping" {
			if err := p.checkpoint(t, "restoring"); err != nil {
				return err
			}
			if err := p.switchBinary(ctx, rt, t, true); err != nil {
				return err
			}
		}
		if err := p.checkpoint(t, "restarting"); err != nil {
			return err
		}
	}
	if err := rt.verifyActive(ctx, t, p); err != nil {
		return err
	}
	return p.checkpoint(t, "recovered")
}

// 断电后只续办当前组件，不隐式下载最新版本或跨入下一批。复核时只信任清单内的
// 角色、固定版本及摘要，所有恢复路径从安装布局和受限的备份编号重新推导。
func (rt upgradeRuntime) resume(ctx context.Context, o upgradeOptions, targets []componentTarget) (upgradeResult, error) {
	var result upgradeResult
	m := targets[0].Manifest
	p := *m.PendingUpgrade
	i := slices.IndexFunc(targets, func(t componentTarget) bool { return t.Role == p.Role && t.Worker == p.Worker })
	if i < 0 || p.Action != "upgrade" && p.Action != "rollback" || p.Action == "rollback" && o.action != "rollback" ||
		p.Running && !p.Registered || p.Role == "jmctl" && p.Registered ||
		o.version != "" && strings.TrimPrefix(o.version, "v") != strings.TrimPrefix(p.Next.Version, "v") {
		return result, fmt.Errorf("%w: 请先核对并续办 %s %s %s", errRefused, p.Action, p.Role, p.Worker)
	}
	t := targets[i]
	if _, err := upgradeBackup(t.Root, p.ID); err != nil {
		return result, err
	}
	if err := p.Next.validate(t.Role); err != nil {
		return result, err
	}
	restore := p.Phase == "restoring" || p.Phase == "restarting" || p.Phase == "recovering" || o.action == "rollback" && p.Action == "upgrade"
	next := p.Next
	if restore {
		next = upgradeRecord(t.Component, "")
	}
	change := upgradeChange{target: t, upgradeComponentResult: upgradeComponentResult{
		Role: p.Role, NodeName: p.Worker, Previous: t.Component.Version, Version: next.Version, SHA256: next.SHA256,
		EmergencySHA256: next.EmergencySHA256, Changed: true, Registered: p.Registered, Running: p.Running,
	}}
	switch p.Phase {
	case "stopping", "switching", "verifying", "recovering", "restoring", "restarting":
	default:
		return result, fmt.Errorf("%w: 无法识别的待办阶段", errRefused)
	}
	if !restore {
		if err := p.verifyFiles(t); err != nil {
			return result, err
		}
	}
	if p.Running && (p.Phase == "stopping" && !restore || (p.Phase == "verifying" || p.Phase == "recovering") && restore) {
		active := t
		if restore {
			active.Component = p.Next.component(t)
		}
		state, err := rt.inspect(ctx, t.Root, active.Component)
		if err != nil {
			return result, err
		}
		if p.Phase == "stopping" {
			// 不能判断停机请求是否已提交。仅在系统确认旧服务已退出时续办。
			if !state.Stopped {
				return result, fmt.Errorf("%w: 上次停机未核实，请检查状态后运行 rollback 恢复", errPartial)
			}
		} else if !state.Stopped && t.Role == "worker" {
			value, err := rt.lifecycle(ctx, active, serviceStop, controlFlags{json: true, preview: true})
			if err != nil {
				return result, err
			}
			impact, ok := value.(impactPreview)
			if !ok {
				return result, errRefused
			}
			change.Impact = &impact
		}
	}
	result = upgradeResult{SchemaVersion: 1, Operation: o.action, Target: t.Root, Version: next.Version, Revision: m.Revision,
		Components: []upgradeComponentResult{change.upgradeComponentResult}, BackupID: p.ID,
		Warning: upgradeWarning + " 本次只处理上次中断的组件，完成后请再次核对其他组件。"}
	if err := o.verifyPlan(&result); err != nil || o.dryRun {
		return result, err
	}
	if err := o.confirmImpacts([]upgradeChange{change}); err != nil {
		return result, err
	}
	if restore {
		accept := ""
		if change.Impact != nil {
			accept = change.Impact.Fingerprint
		}
		return result, rt.restore(ctx, t, accept)
	}
	if p.Phase == "stopping" {
		if err := p.checkpoint(t, "switching"); err != nil {
			return result, err
		}
	}
	return result, rt.advance(ctx, t, "")
}
