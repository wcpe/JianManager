package main

import (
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
	b.restoreFiles = m.Files
	b.restoreDirectory = m.Directory
	if err := b.checkStopped(); err != nil {
		return nil, nil, err
	}
	current, err := b.collect(b.root, "")
	if err != nil {
		return nil, nil, err
	}
	if err := b.checkIdentity(m); err != nil {
		return nil, nil, err
	}
	before, resuming, err := b.pendingRestore(m.Directory)
	if err != nil {
		return nil, nil, err
	}
	original := current
	if resuming {
		original = before.Files
	}
	changes := []string{}
	next := maps.Clone(original)
	for rel, digest := range m.Files {
		next[rel] = digest
		if digest != current[rel] {
			changes = append(changes, "恢复 "+rel)
		}
	}
	// 旧 WAL 或回滚日志会污染恢复后的主库，只处理固定的 SQLite 附属文件。
	const db = "cp/data/jianmanager.db"
	if m.Files[db] == "" && original[db] != "" {
		return nil, nil, errors.New("快照缺少当前面板数据库，拒绝回退到未初始化状态")
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if m.Files[db+suffix] == "" {
			delete(next, db+suffix)
		}
		if current[db+suffix] != "" && m.Files[db+suffix] == "" {
			changes = append(changes, "移走旧附属文件 "+db+suffix)
		}
	}
	if resuming {
		if err := checkRestoreProgress(current, original, next); err != nil {
			return nil, nil, err
		}
		changes = append(changes, "续办未完成的快照恢复")
	}
	slices.Sort(changes)
	records := []backupRecord{m.backupRecord}
	if !apply || len(changes) == 0 {
		return records, changes, b.checkStopped()
	}

	if !resuming {
		before, err = b.capture("", "before-restore")
		if err != nil {
			return nil, nil, fmt.Errorf("无法保留恢复前快照: %w", err)
		}
		if !maps.Equal(before.Files, current) {
			return nil, nil, errors.New("恢复前文件发生变化，请重新预览")
		}
		if err := b.beginRestore(m, before); err != nil {
			return nil, nil, err
		}
	}
	stage := b.restoreStage(before)
	if maps.Equal(current, next) {
		// 强退可能恰好发生在最后一次换名之后。只做复核和清理，不再分配任何暂存空间。
		if err := b.verifyFiles(b.root, backupManifest{Files: next}); err != nil {
			return nil, nil, err
		}
		if err := b.checkStopped(); err != nil {
			return nil, nil, err
		}
	} else {
		err = stageRestoreChanges(stage, m, current)
		if err == nil {
			err = b.publishRestore(stage, before, next)
		}
	}
	if err != nil {
		if b.verifyFiles(b.root, before) != nil || b.checkStopped() != nil {
			return nil, nil, fmt.Errorf("%w: 恢复未完成，请保持停机并用原快照续办: %w", errPartial, err)
		}
		return nil, nil, errors.Join(err, b.finishRestore(before))
	}
	if err := b.finishRestore(before); err != nil {
		return nil, nil, err
	}
	return append(records, before.backupRecord), changes, nil
}

func checkRestoreStage(path string) error {
	if _, err := localSnapshotPath(path); err != nil {
		return err
	}
	if err := checkBackupPrivate(path); err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() || isInstallLink(info) {
		return errJmctlManifestUnsafe
	}
	return nil
}

// 只暂存确实需要替换的文件。中断留下的完整文件原地复用，部分写入的只重建该文件。
func stageRestoreChanges(stage string, snapshot backupManifest, current map[string]string) error {
	if _, err := os.Lstat(stage); errors.Is(err, os.ErrNotExist) {
		if err := makeInstallPrivateDir(stage); err != nil {
			return err
		}
	}
	if err := checkRestoreStage(stage); err != nil {
		return err
	}
	src, err := os.OpenRoot(snapshot.Directory)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := os.OpenRoot(stage)
	if err != nil {
		return err
	}
	defer dst.Close()
	for rel, digest := range snapshot.Files {
		if current[rel] == digest {
			continue
		}
		if !validArtifactFile(rel) || strings.Contains(rel, "..") {
			return errJmctlManifestUnsafe
		}
		have, err := copyBackupFile(dst, nil, rel)
		if err != nil {
			return err
		}
		if have == digest {
			continue
		}
		if have != "" {
			if err := dst.Remove(filepath.FromSlash(rel)); err != nil {
				return err
			}
		}
		got, err := copySnapshotFile(src, dst, rel)
		if err != nil {
			return err
		}
		if got != digest {
			return errors.New("暂存期间快照摘要发生变化")
		}
	}
	return nil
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

// 恢复时始终保留原快照。正常错误尽力放回原件，强退后按记录重新验证文件集合并续办。
func (b backupTarget) publishRestore(stage string, before backupManifest, next map[string]string) error {
	current, err := b.collect(b.root, "")
	if err != nil {
		return err
	}
	if err := checkRestoreProgress(current, before.Files, next); err != nil {
		return err
	}
	if err := b.replaceRestoreFiles(stage, current, next); err != nil {
		if rollbackErr := b.revertRestore(stage, before, next); rollbackErr != nil {
			return fmt.Errorf("%w: 原文件回退未完成，请保持停机并核对 %s: %w", errPartial, before.Directory, errors.Join(err, rollbackErr))
		}
		return err
	}
	return nil
}

func (b backupTarget) revertRestore(stage string, before backupManifest, next map[string]string) error {
	current, err := b.collect(b.root, "")
	if err != nil {
		return err
	}
	if maps.Equal(current, before.Files) {
		return nil
	}
	if err := checkRestoreProgress(current, before.Files, next); err != nil {
		return err
	}
	rollback := filepath.Join(stage, "original")
	if err := stageRestoreChanges(rollback, before, current); err != nil {
		return err
	}
	return b.replaceRestoreFiles(rollback, current, before.Files)
}

func (b backupTarget) replaceRestoreFiles(stage string, current, next map[string]string) error {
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
	all := maps.Clone(current)
	maps.Copy(all, next)
	for _, rel := range slices.Sorted(maps.Keys(all)) {
		if current[rel] == next[rel] {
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
		if digest != current[rel] {
			return fmt.Errorf("文件已变化，拒绝覆盖 %s", rel)
		}
		if next[rel] != "" {
			if err := b.ensureRestorePrivateDir(rel); err != nil {
				return err
			}
		}
		if err := root.MkdirAll(filepath.Dir(name), 0700); err != nil {
			return err
		}
		if next[rel] == "" {
			if err := root.Remove(name); err != nil {
				return err
			}
		} else if err := root.Rename(filepath.Join(stageRel, name), name); err != nil {
			return err
		}
		if err := syncRestoreDir(filepath.Join(b.root, filepath.Dir(name))); err != nil {
			return err
		}
	}
	if err := b.verifyFiles(b.root, backupManifest{Files: next}); err != nil {
		return err
	}
	return b.checkStopped()
}

// Windows 的 MkdirAll 不会隔离继承权限，恢复凭据前必须按安装时的方式创建私有目录。
func (b backupTarget) ensureRestorePrivateDir(rel string) error {
	for _, t := range b.services {
		if !strings.HasPrefix(rel, t.Component.DataPath+"/etc/") {
			continue
		}
		etc := filepath.Join(componentDataRoot(t), "etc")
		if _, err := os.Lstat(etc); errors.Is(err, os.ErrNotExist) {
			if b.restoreFiles[rel] == "" {
				return errors.New("快照没有登记待补回的私有文件")
			}
			if err := makeInstallPrivateDir(etc); err != nil {
				return err
			}
			if err := syncRestoreDir(filepath.Dir(etc)); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		return checkBackupPrivate(etc)
	}
	return nil
}
