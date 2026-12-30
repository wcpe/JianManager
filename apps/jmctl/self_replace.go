package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// switchUpgradeTool 由持有部署锁的升级或恢复流程调用。只切换根工具，
// 旧版本的节点应急副本和独立备份由调用方保存，允许切换后中断再执行。
func switchUpgradeTool(root, source, beforeSHA, afterSHA string) error {
	if len(beforeSHA) != sha256.Size*2 || len(afterSHA) != sha256.Size*2 || !isLowerHex(beforeSHA) || !isLowerHex(afterSHA) {
		return errors.New("jmctl 切换需要完整的源和目标 SHA-256")
	}
	name := installBinaryName("jmctl")
	target := filepath.Join(root, name)
	current, _, err := repairDigest(target)
	if err == nil && current == "" {
		current, err = recoverRunningTool(target, beforeSHA, afterSHA)
	}
	if err != nil || current == afterSHA {
		return err
	}
	if current != beforeSHA {
		return errors.New("根目录 jmctl 缺失或摘要已变化，拒绝覆盖")
	}
	stage, err := os.MkdirTemp(root, ".jmctl-switch-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	staged := filepath.Join(stage, name)
	if err := stageInstallBinary(source, staged, afterSHA); err != nil {
		return err
	}
	f, err := os.OpenFile(staged, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	if err := errors.Join(f.Sync(), f.Close()); err != nil {
		return err
	}
	if current, _, err = repairDigest(target); err != nil {
		return err
	}
	if current != beforeSHA {
		return errors.New("切换前根目录 jmctl 摘要已变化")
	}
	if err := publishUpgradeTool(staged, target, beforeSHA); err != nil {
		return fmt.Errorf("替换根目录 jmctl 失败: %w", err)
	}
	return nil
}
