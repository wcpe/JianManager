package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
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
	r, err := executeLifecycle(ctx, t, "uninstall", o)
	if err != nil || o.preview {
		return r, err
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
