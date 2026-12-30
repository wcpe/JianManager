package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/wcpe/JianManager/internal/platform/managedsvc"
)

// 原件和目标都必须是本机已登记的只读快照。恢复中断时不能把中间状态当作新一轮的原件。
type restoreJournal struct {
	Revision int64  `json:"revision"`
	Source   string `json:"source"`
	Before   string `json:"before"`
	Stage    string `json:"stage,omitempty"`
}

// 暂存目录按已登记的恢复前快照派生，绝不直接采用恢复记录中的任意目录。
func (b backupTarget) restoreStage(before backupManifest) string {
	return filepath.Join(b.index, fmt.Sprintf("restore-%x", sha256.Sum256([]byte(before.Directory))))
}

// 拿到部署锁后再检查，防止另一个命令在恢复中断后改写组件或启动服务。
func checkPendingRestore(root string) error {
	_, err := os.Lstat(managedsvc.RestorePath(root))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return fmt.Errorf("%w: 存在未完成的快照恢复，请保持停机并使用原快照执行 restore --from <快照> --yes", errPartial)
}

func (b backupTarget) pendingRestore(source string) (backupManifest, bool, error) {
	path := managedsvc.RestorePath(b.root)
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return backupManifest{}, false, nil
	}
	raw, err := readBackupMetadata(path)
	if err != nil {
		return backupManifest{}, false, err
	}
	var j restoreJournal
	if json.Unmarshal(raw, &j) != nil || j.Revision != b.manifest.Revision ||
		!filepath.IsAbs(j.Source) || !sameJmctlPath(j.Source, source) ||
		!filepath.IsAbs(j.Before) || !sameJmctlPath(filepath.Dir(j.Before), b.index) {
		return backupManifest{}, false, fmt.Errorf("%w: 快照恢复记录与部署或来源不符，请先核对原恢复操作", errPartial)
	}
	before, err := b.readSnapshot(j.Before)
	if err != nil || before.Kind != "before-restore" {
		return backupManifest{}, false, fmt.Errorf("%w: 未能核实恢复前快照，请保持服务停止", errPartial)
	}
	if j.Stage != "" && j.Stage != filepath.Base(b.restoreStage(before)) {
		return backupManifest{}, false, fmt.Errorf("%w: 恢复暂存目录与原快照不符", errPartial)
	}
	return before, true, nil
}

func (b backupTarget) beginRestore(source, before backupManifest) error {
	if err := checkPendingRestore(b.root); err != nil {
		return err
	}
	path := managedsvc.RestorePath(b.root)
	stage := b.restoreStage(before)
	if _, err := os.Lstat(stage); !errors.Is(err, os.ErrNotExist) {
		return errors.New("恢复暂存目录已存在或不可核实")
	}
	raw, err := json.Marshal(restoreJournal{Revision: b.manifest.Revision, Source: source.Directory, Before: before.Directory, Stage: filepath.Base(stage)})
	if err != nil {
		return err
	}
	if err := writeRestoreMarker(path, raw); err != nil {
		return err
	}
	return syncRestoreDir(filepath.Dir(path))
}

func (b backupTarget) finishRestore(before backupManifest) error {
	stage := b.restoreStage(before)
	if _, err := os.Lstat(stage); !errors.Is(err, os.ErrNotExist) {
		if err := checkRestoreStage(stage); err != nil {
			return err
		}
		if err := os.RemoveAll(stage); err != nil {
			return fmt.Errorf("%w: 清理恢复暂存失败: %w", errPartial, err)
		}
	}
	path := managedsvc.RestorePath(b.root)
	if err := os.Remove(path); err != nil {
		return fmt.Errorf("%w: 文件已复核，清理恢复记录失败: %w", errPartial, err)
	}
	return syncRestoreDir(filepath.Dir(path))
}

// 每个文件均由同卷换名原子替换，续办只接受原版和目标版，不能覆盖并发修改。
func checkRestoreProgress(current, before, next map[string]string) error {
	for _, files := range []map[string]string{current, before, next} {
		for rel := range files {
			if current[rel] != before[rel] && current[rel] != next[rel] {
				return fmt.Errorf("%w: 恢复期间文件已变化，拒绝覆盖 %s", errPartial, rel)
			}
		}
	}
	return nil
}
