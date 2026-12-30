package main

import (
	"errors"
	"os"
	"path/filepath"
)

var importDatabaseSuffixes = [...]string{"", "-wal", "-shm", "-journal"}

// SQLite 可以放在数据根之外。检查节点会复制的全部路径以及文件句柄，
// 避免主库或附属文件通过另一名称进入节点目录。
func checkImportDatabaseSeparation(db string, worker *legacyPart) error {
	for _, suffix := range importDatabaseSuffixes {
		path := db + suffix
		if pathWithinJmctlRoot(worker.Data, path) || pathWithinJmctlRoot(filepath.Join(worker.work, "logs"), path) {
			return errors.New("面板数据库或附属文件位于节点复制范围内")
		}
		for _, asset := range worker.assets {
			if sameJmctlPath(asset, path) {
				return errors.New("面板数据库或附属文件与节点依赖路径重叠")
			}
		}
		info, err := os.Lstat(path)
		if suffix != "" && errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || !info.Mode().IsRegular() || isInstallLink(info) {
			return errors.New("面板数据库或附属文件状态异常")
		}
		f, err := os.Open(path)
		if err != nil {
			return errors.New("无法核对面板数据库或附属文件")
		}
		current, err := f.Stat()
		valid := err == nil && os.SameFile(info, current) && checkBackupHandle(f, current) == nil
		if f.Close() != nil || !valid {
			return errors.New("面板数据库或附属文件存在硬链接、被占用或无法核验")
		}
	}
	return nil
}
