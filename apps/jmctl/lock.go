package main

import (
	"errors"
	"fmt"
	"path/filepath"
)

func lockDeployment(root string) (func(), error) {
	return lockDeploymentOperation(root, "")
}

func lockDeploymentForRestore(root string) (func(), error) {
	return lockDeploymentOperation(root, "restore")
}

func lockDeploymentForInstall(root string) (func(), error) {
	return lockDeploymentOperation(root, "install")
}

// 部署锁不等待。导入按旧根、目标根依次获取，其他命令只持一把，最长持有至该次操作结束。
// 所有账户均按安装根生成同一内核名称，创建目录前后、变更临时目录后仍互斥，进程退出自动释放。
func lockDeploymentOperation(root, operation string) (func(), error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if err = rejectInstallLinks(abs); err != nil {
		return nil, err
	}
	unlock, err := lockDeploymentName("jianmanager-" + deploymentID(abs))
	if err != nil {
		return nil, fmt.Errorf("%w: 无法获得部署锁，其他操作可能正在进行: %v", errRefused, err)
	}
	if operation != "restore" {
		if err := checkPendingRestore(abs); err != nil {
			unlock()
			return nil, err
		}
	}
	if operation != "install" {
		m, err := loadJmctlManifest(abs)
		if err != nil && !errors.Is(err, errJmctlManifestNotFound) {
			unlock()
			return nil, err
		}
		if m != nil && m.PendingInstall != nil {
			unlock()
			return nil, fmt.Errorf("%w: 请使用原参数和同版制品续办安装", errPartial)
		}
	}
	return unlock, nil
}
