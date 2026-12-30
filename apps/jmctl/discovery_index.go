package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
)

// 索引仅为本机安装账户提供发现线索。与默认安装根并列，避免先安装自选目录后
// 默认目录被认定为非空。按服务范围分开存放，每个根独立原子更新，无需跨部署锁。
type deploymentIndexEntry struct {
	Root  string `json:"installRoot"`
	ID    string `json:"deploymentId"`
	Scope string `json:"serviceScope"`
	Owner string `json:"owner"`
}

func deploymentIndexDir(scope string) (string, error) {
	root, err := defaultInstallRoot()
	if err != nil {
		return "", err
	}
	if scope != "user" && scope != "system" || !validPlatformServiceScope(runtime.GOOS, scope) {
		return "", ErrServiceUnsupported
	}
	dir := filepath.Join(root+"-jmctl", "deployments", scope)
	return dir, rejectInstallLinks(dir)
}

func (e deploymentIndexEntry) filename() string {
	// Linux 上大小写不同的根可能具有相同的部署标识，保留两条记录供冲突检查。
	return fmt.Sprintf("%x.json", sha256.Sum256([]byte(discoveryPathKey(e.Root))))
}

// 文件已发布后索引失败不能撤销安装。显式 --dir 始终跳过索引。
func rememberDeployment(root string) {
	if err := writeDeploymentIndex(root); err != nil {
		fmt.Fprintln(os.Stderr, "本机部署索引未更新，请用 --dir 指定安装目录。")
	}
}

func writeDeploymentIndex(root string) error {
	m, err := loadJmctlManifest(root)
	if err != nil {
		return err
	}
	owner := deploymentIndexOwner()
	if owner == "" || m.DeploymentID != deploymentID(m.InstallRoot) {
		return errJmctlManifestUnsafe
	}
	dir, err := deploymentIndexDir(m.ServiceScope)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(dir), 0700); err != nil {
		return err
	}
	if err = makeInstallPrivateDir(dir); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	if err = checkBackupPrivate(dir); err != nil {
		return err
	}
	e := deploymentIndexEntry{Root: filepath.Clean(m.InstallRoot), ID: m.DeploymentID, Scope: m.ServiceScope, Owner: owner}
	file := filepath.Join(dir, e.filename())
	if err = rejectInstallLinks(file); err != nil {
		return err
	}
	data, err := json.Marshal(e)
	if err != nil {
		return err
	}
	return atomicWrite(file, data, 0600)
}

// 与命令行显式指定目录一样，必须重新读清单并走后续服务归属校验。
// 临时安装已删除、目录改作他用或索引损坏均忽略，查询阶段不创建、修复或清理文件。
func indexedDeploymentRoots() []string {
	owner := deploymentIndexOwner()
	if owner == "" {
		return nil
	}
	var roots []string
	for _, scope := range []string{"system", "user"} {
		dir, err := deploymentIndexDir(scope)
		if err != nil || checkBackupPrivate(dir) != nil {
			continue
		}
		files, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, file := range files {
			if !file.Type().IsRegular() || filepath.Ext(file.Name()) != ".json" {
				continue
			}
			if root := readIndexedRoot(filepath.Join(dir, file.Name()), scope, owner); root != "" {
				roots = append(roots, root)
			}
		}
	}
	return roots
}

func readIndexedRoot(file, scope, owner string) string {
	if rejectInstallLinks(file) != nil {
		return ""
	}
	f, err := os.Open(file)
	if err != nil {
		return ""
	}
	defer f.Close()
	const maxRecordSize = 256 << 10
	data, err := io.ReadAll(io.LimitReader(f, maxRecordSize+1))
	var e deploymentIndexEntry
	if err != nil || len(data) > maxRecordSize || json.Unmarshal(data, &e) != nil || e.Owner != owner || e.Scope != scope ||
		!filepath.IsAbs(e.Root) || filepath.Clean(e.Root) != e.Root || e.filename() != filepath.Base(file) || e.ID != deploymentID(e.Root) {
		return ""
	}
	if runtime.GOOS == "windows" && checkBackupVolume(e.Root) != nil {
		return ""
	}
	m, err := loadJmctlManifest(e.Root)
	if err != nil || m.DeploymentID != e.ID || m.ServiceScope != e.Scope {
		return ""
	}
	return e.Root
}
