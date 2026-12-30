//go:build !linux

package main

// 高权限 systemd 路径校验只在 Linux 执行。
func validateServicePaths(ServiceRegistrationPlan) error { return nil }
