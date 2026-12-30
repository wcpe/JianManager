package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	workerprocess "github.com/wcpe/JianManager/internal/worker/process"
)

func updateComponentPhase(t componentTarget, phase string, managed bool) error {
	m, err := loadJmctlManifest(t.Root)
	if err != nil {
		return err
	}
	if m.Revision != t.Manifest.Revision || m.DeploymentID != t.Manifest.DeploymentID {
		return fmt.Errorf("%w: 安装记录有变更，请重新查询", errRefused)
	}
	for i := range m.Components {
		c := &m.Components[i]
		if c.Role != t.Role || c.NodeName != t.Worker {
			continue
		}
		if c.InstallPhase == phase && c.Managed == managed {
			return nil
		}
		c.InstallPhase = phase
		c.Managed = managed
		if !managed {
			c.AutoStart = false
		}
		m.Revision++
		if err = writeJmctlManifest(t.Root, m); err != nil {
			return fmt.Errorf("%w: 写入组件状态失败: %v", errPartial, err)
		}
		return nil
	}
	return ErrServiceNotManaged
}

// 不移除程序和版本目录，存活 wrapper 仍可能依赖它们。
func uninstallComponent(ctx context.Context, t componentTarget, o controlFlags) (any, error) {
	if !o.yes && !o.preview {
		return nil, fmt.Errorf("%w: 确认解除指定服务并保留数据请加 --yes", errRefused)
	}
	if t.Role == "worker" {
		if err := checkWorkerDependents(t); err != nil {
			return nil, err
		}
	}
	if _, err := registeredServiceState(ctx, t.Root, t.Component); err != nil {
		if !errors.Is(err, ErrServiceTargetUnknown) {
			return nil, err
		}
		return detachUnregistered(ctx, t, o)
	}
	r, err := executeLifecycle(ctx, t, "uninstall", o)
	if err != nil {
		return r, err
	}
	if state, ok := r.(serviceStatus); ok && !state.Running && t.Role == "worker" {
		// 服务已停，无法取得本代 IPC 回执。异常退出时外部容器仍可能存活。
		if err := checkUpgradeWorkerStopped(t); err != nil {
			return nil, err
		}
		if err := verifyOfflineWorker(ctx, componentDataRoot(t)); err != nil {
			return nil, fmt.Errorf("%w: 无法解除节点托管: %v", errRefused, err)
		}
	}
	if o.preview {
		return r, nil
	}
	if t.Role == "worker" {
		if err := checkWorkerDependents(t); err != nil {
			return nil, err
		}
	}
	if _, err = ApplyManagedService(ctx, ServiceApplyRequest{Root: t.Root, Role: t.Role, Worker: t.Worker, Action: ServiceApplyActionRemove}); err != nil {
		return nil, err
	}
	if err = updateComponentPhase(t, "detached", false); err != nil {
		return nil, err
	}
	return "服务已解除托管，原程序、配置、身份、数据库和实例目录已保留", nil
}

// 只安装了文件，或服务注销后尚未来得及落清单。该分支只查询系统服务，不改变注册或运行状态。
func detachUnregistered(ctx context.Context, t componentTarget, o controlFlags) (any, error) {
	if err := validateStableLayout(t.Root, t.Manifest); err != nil {
		return nil, fmt.Errorf("%w: %v", errRefused, err)
	}
	if err := checkUpgradeWorkerStopped(t); err != nil {
		return nil, err
	}
	if err := checkComponentProcessesOffline(filepath.Dir(componentConfigPath(t))); err != nil {
		return nil, fmt.Errorf("%w: %v", errRefused, err)
	}
	if t.Role == "worker" {
		if err := verifyOfflineWorker(ctx, componentDataRoot(t)); err != nil {
			return nil, fmt.Errorf("%w: 无法解除节点托管: %v", errRefused, err)
		}
	}
	if o.preview {
		return serviceStatus{Name: t.Role, Unit: t.Component.ServiceName, Source: "manifest", Note: "服务未注册，仅解除清单托管"}, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if t.Role == "worker" {
		if err := checkWorkerDependents(t); err != nil {
			return nil, err
		}
	}
	// 扫描进程期间外部管理器可能重新登记了同名服务，只接受明确不存在。
	if _, err := registeredServiceState(ctx, t.Root, t.Component); !errors.Is(err, ErrServiceTargetUnknown) {
		if err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("%w: 服务已重新登记，请重新核对", errRefused)
	}
	if err := updateComponentPhase(t, "detached", false); err != nil {
		return nil, err
	}
	return "未注册的组件已解除托管，程序、配置和数据均已保留", nil
}

// 注销后重试时已无本机管理端点。仅核对本机证据，不能把宿主进程列表为空当成容器已退出。
func verifyOfflineWorker(ctx context.Context, data string) error {
	dir := filepath.Join(data, "var", "servers")
	if err := rejectInstallLinks(dir); err != nil {
		return err
	}
	path := filepath.Join(dir, workerprocess.InstanceIndexFilename)
	if info, err := os.Lstat(path); err == nil {
		if !info.Mode().IsRegular() || isInstallLink(info) || info.Size() > 8<<20 {
			return errors.New("实例清单不可信，请先检查节点状态")
		}
		if err := checkOfflineIndex(path, true); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	return workerprocess.VerifyOfflineDocker(ctx, dir)
}

func checkWorkerDependents(t componentTarget) error {
	dir := filepath.Join(componentDataRoot(t), "var", "servers")
	if err := rejectInstallLinks(dir); err != nil {
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("%w: 无法核对实例目录", errRefused)
	}
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".pid") || strings.HasSuffix(entry.Name(), ".adopted") {
			return fmt.Errorf("%w: 仍有实例进程记录，请先在面板或应急终端核对", errRefused)
		}
	}
	return nil
}
