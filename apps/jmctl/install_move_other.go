//go:build !linux && !windows

package main

import "os"

func publishInstallPath(src, dst string, _ bool) error { return os.Rename(src, dst) }
func syncInstallTree(string) error                     { return nil }
