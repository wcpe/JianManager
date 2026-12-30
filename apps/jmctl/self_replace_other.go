//go:build !windows

package main

import "os"

func recoverRunningTool(_, _, _ string) (string, error) { return "", nil }

func publishUpgradeTool(staged, target, _ string) error {
	return os.Rename(staged, target)
}
