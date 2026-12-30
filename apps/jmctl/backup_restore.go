package main

import (
	"crypto/rand"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/wcpe/JianManager/internal/worker/register"
)

func (b backupTarget) restore(from string, apply bool) ([]backupRecord, []string, error) {
	m, err := b.loadSnapshot(from)
	if err != nil {
		return nil, nil, err
	}
	current, err := b.collect(b.root, "")
	if err != nil {
		return nil, nil, err
	}
	if err := b.checkIdentity(m); err != nil {
		return nil, nil, err
	}
	changes := []string{}
	next := maps.Clone(current)
	for rel, digest := range m.Files {
		if digest != current[rel] {
			next[rel] = digest
			changes = append(changes, "恢复 "+rel)
		}
	}
	// 旧 WAL 或回滚日志会污染恢复后的主库，只处理固定的 SQLite 附属文件。
	const db = "cp/data/jianmanager.db"
	if m.Files[db] == "" && current[db] != "" {
		return nil, nil, errors.New("快照缺少当前面板数据库，拒绝回退到未初始化状态")
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if current[db+suffix] != "" && m.Files[db+suffix] == "" {
			delete(next, db+suffix)
			changes = append(changes, "移走旧附属文件 "+db+suffix)
		}
	}
	slices.Sort(changes)
	records := []backupRecord{m.backupRecord}
	if !apply || len(changes) == 0 {
		return records, changes, b.checkStopped()
	}

	stage := filepath.Join(b.index, "restore-"+rand.Text())
	if err := makeInstallPrivateDir(stage); err != nil {
		return nil, nil, err
	}
	defer os.RemoveAll(stage)
	copied, err := b.collect(m.Directory, stage)
	if err != nil {
		return nil, nil, err
	}
	if !maps.Equal(copied, m.Files) {
		return nil, nil, errors.New("暂存期间快照摘要发生变化")
	}
	before, err := b.capture("", "before-restore")
	if err != nil {
		return nil, nil, fmt.Errorf("无法保留恢复前快照: %w", err)
	}
	if !maps.Equal(before.Files, current) {
		return nil, nil, errors.New("恢复前文件发生变化，请重新预览")
	}
	if err := b.publishRestore(stage, before, next); err != nil {
		return nil, nil, err
	}
	return append(records, before.backupRecord), changes, nil
}

func (b backupTarget) checkIdentity(m backupManifest) error {
	for _, t := range b.services {
		if t.Role != "worker" {
			continue
		}
		old, err := register.LoadIdentity(filepath.Join(componentDataRoot(t), "etc"))
		if err != nil || old == nil {
			continue
		} // 允许从本机登记的快照恢复丢失或损坏的身份。
		id, err := register.LoadIdentity(filepath.Join(m.Directory, t.Component.DataPath, "etc"))
		if err != nil || id == nil || id.NodeUUID != old.NodeUUID {
			return fmt.Errorf("Worker %s 已登记其他节点身份，拒绝覆盖", t.Worker)
		}
	}
	return nil
}

// 所有文件都在安装根内暂存和换名。保留恢复前快照，写入失败时逆序放回已移动的原件。
func (b backupTarget) publishRestore(stage string, before backupManifest, next map[string]string) (err error) {
	root, err := os.OpenRoot(b.root)
	if err != nil {
		return err
	}
	defer root.Close()
	stageRel, err := filepath.Rel(b.root, stage)
	if err != nil || !filepath.IsLocal(stageRel) {
		return errJmctlManifestUnsafe
	}
	if err := b.checkStopped(); err != nil {
		return err
	}
	moved := [][2]string{}
	move := func(src, dst string) error {
		if err := root.Rename(src, dst); err != nil {
			return err
		}
		moved = append(moved, [2]string{src, dst})
		return nil
	}
	defer func() {
		if err == nil || len(moved) == 0 {
			return
		}
		for _, item := range slices.Backward(moved) {
			if rollbackErr := root.Rename(item[1], item[0]); rollbackErr != nil {
				err = fmt.Errorf("%w: 恢复失败，原文件回退未完成，请保持停机并核对 %s: %w", errPartial, before.Directory, errors.Join(err, rollbackErr))
				return
			}
		}
	}()
	all := maps.Clone(before.Files)
	maps.Copy(all, next)
	for _, rel := range slices.Sorted(maps.Keys(all)) {
		if before.Files[rel] == next[rel] {
			continue
		}
		if !validArtifactFile(rel) || strings.Contains(rel, "..") {
			return errJmctlManifestUnsafe
		}
		name := filepath.FromSlash(rel)
		digest, err := copyBackupFile(root, nil, rel)
		if err != nil {
			return err
		}
		if digest != before.Files[rel] {
			return fmt.Errorf("文件已变化，拒绝覆盖 %s", rel)
		}
		if err := root.MkdirAll(filepath.Dir(name), 0700); err != nil {
			return err
		}
		if digest != "" {
			old := filepath.Join(stageRel, "original", name)
			if err := root.MkdirAll(filepath.Dir(old), 0700); err != nil {
				return err
			}
			if err := move(name, old); err != nil {
				return err
			}
		}
		if next[rel] != "" {
			if err := move(filepath.Join(stageRel, name), name); err != nil {
				return err
			}
		}
	}
	if err := b.verifyFiles(b.root, backupManifest{Files: next}); err != nil {
		return err
	}
	return b.checkStopped()
}
