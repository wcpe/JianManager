//go:build !windows

package main

import "os"

func makeInstallPrivateDir(path string) error {
	return os.Mkdir(path, 0o700)
}

func isInstallLink(info os.FileInfo) bool {
	return info.Mode()&os.ModeSymlink != 0
}
