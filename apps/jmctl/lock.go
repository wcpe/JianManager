package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

func lockDeployment(root string) (func(), error) { return lockDeploymentOperation(root, "") }
func lockDeploymentForRestore(root string) (func(), error) {
	return lockDeploymentOperation(root, "restore")
}

func lockDeploymentOperation(root, operation string) (func(), error) {
	lease, err := acquireDeploymentLease(root, operation)
	if err != nil {
		return nil, err
	}
	return lease.release, nil
}

// 先按绝对路径占名，目录存在后再持有目录本身。导入先旧根、后新根，锁均非阻塞并保持到本次操作结束。
// 还未创建目录的预检不会落盘。安装或导入创建目录后，必须先调用 materialized 才能发布文件。
type deploymentLease struct {
	root            string
	unlockName      func()
	unlockDirectory func()
	directory       os.FileInfo
}

func (l *deploymentLease) release() {
	if l.unlockDirectory != nil {
		l.unlockDirectory()
	}
	l.unlockName()
}

func (l *deploymentLease) materialized(root string) error {
	if l == nil || !sameJmctlPath(l.root, root) {
		return errJmctlManifestUnsafe
	}
	if err := rejectInstallLinks(l.root); err != nil {
		return err
	}
	info, err := os.Lstat(l.root)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errJmctlManifestUnsafe
	}
	if l.directory != nil {
		if !os.SameFile(l.directory, info) {
			return fmt.Errorf("%w: 安装根目录已更换，拒绝继续", errRefused)
		}
		return nil
	}
	unlock, err := lockDeploymentDirectory(l.root, info)
	if err != nil {
		return fmt.Errorf("%w: 无法获得部署目录锁: %v", errRefused, err)
	}
	l.directory, l.unlockDirectory = info, unlock
	return nil
}

func acquireDeploymentLease(root, operation string) (lease *deploymentLease, err error) {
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
	l := &deploymentLease{root: abs, unlockName: unlock}
	defer func() {
		if err != nil {
			l.release()
		}
	}()
	if err = l.materialized(abs); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if operation != "restore" {
		if err = checkPendingRestore(abs); err != nil {
			return nil, err
		}
	}
	if operation != "install" {
		m, readErr := loadJmctlManifest(abs)
		if readErr != nil && !errors.Is(readErr, errJmctlManifestNotFound) {
			return nil, readErr
		}
		if m != nil && m.PendingInstall != nil {
			return nil, fmt.Errorf("%w: 请使用原参数和同版制品续办安装", errPartial)
		}
	}
	return l, nil
}
