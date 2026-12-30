package main

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/windows"
)

func retiredToolPath(target, digest string) string {
	return target + "." + digest + ".old"
}

// MoveFile 不覆盖已存在的文件。移走、发布和恢复期间都不能覆盖第三方新放入的入口。
func moveTool(from, to string) error {
	src, err := windows.UTF16PtrFromString(from)
	if err != nil {
		return err
	}
	dst, err := windows.UTF16PtrFromString(to)
	if err != nil {
		return err
	}
	return windows.MoveFile(src, dst)
}

// 两次改名之间若进程中断，续办和反向恢复均只接受操作记录中的已知摘要。
func recoverRunningTool(target, beforeSHA, afterSHA string) (string, error) {
	for _, expected := range []string{afterSHA, beforeSHA} {
		old := retiredToolPath(target, expected)
		got, _, err := repairDigest(old)
		if err != nil {
			return "", err
		}
		if got == "" {
			continue
		}
		if expected != got {
			return "", errors.New("中断的 jmctl 旧文件摘要不匹配，拒绝恢复")
		}
		return got, moveTool(old, target)
	}
	return "", nil
}

func publishUpgradeTool(staged, target, beforeSHA string) error {
	err := os.Rename(staged, target)
	if err == nil || !errors.Is(err, windows.ERROR_ACCESS_DENIED) && !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		return err
	}
	return replaceRunningTool(staged, target, beforeSHA)
}

// Windows 不能覆盖正在执行的映像。仅在单次替换受阻后才走可恢复的两次改名。
func replaceRunningTool(staged, target, beforeSHA string) error {
	old := retiredToolPath(target, beforeSHA)
	got, _, err := repairDigest(old)
	if err != nil {
		return err
	}
	if got == beforeSHA {
		// 上次同一版本仍在运行时可能无法立即清理旧映像。
		if err := os.Remove(old); err != nil {
			return err
		}
	}
	if err := moveTool(target, old); err != nil {
		return err
	}
	if err := moveTool(staged, target); err != nil {
		if restoreErr := moveTool(old, target); restoreErr != nil {
			return fmt.Errorf("恢复入口失败，保留原程序 %s: %w", old, errors.Join(err, restoreErr))
		}
		return err
	}
	_ = os.Remove(old)
	return nil
}
