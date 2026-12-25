package worldbackup

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
)

const (
	stagePrefix = ".world-backup-"
	stageMarker = ".jianmanager-world-backup.lock"
)

var errStageBusy = errors.New("暂存目录仍在使用中")

// 每个任务只占用自己的标记文件，不在目录枚举或数据读写期间独占整个暂存根。
type stagingDir struct {
	parent *os.Root
	root   *os.Root
	name   string
	lock   *os.File
}

func openScratch(path string) (*os.Root, error) {
	// 规范化而不是拒绝别名路径：Windows 运行账户目录常以 8.3 短名出现（如 RUNNER~1），
	// macOS 与 Linux 部署也常把数据盘挂在符号链接后面。逐字节比较会把这些合法部署
	// 一并拒绝；统一以解析后的路径打开，链接混淆就不可能发生，行为在各平台一致。
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || !filepath.IsAbs(resolved) || filepath.Dir(resolved) == resolved {
		return nil, errPath
	}
	info, err := os.Lstat(resolved)
	if err != nil || !info.IsDir() {
		return nil, errPath
	}
	root, err := os.OpenRoot(resolved)
	if err != nil {
		return nil, err
	}
	if actual, err := root.Lstat("."); err != nil || !os.SameFile(info, actual) {
		_ = root.Close()
		return nil, errChanged
	}
	return root, nil
}

func stageOutside(workDir, scratch string) (*stagingDir, error) {
	// 与 openScratch 同理：两端都按解析后的真实路径比较，规避 8.3 短名与链接部署的形态差异。
	resolved, err := filepath.EvalSymlinks(workDir)
	if err != nil || !filepath.IsAbs(resolved) || filepath.Dir(resolved) == resolved {
		return nil, errPath
	}
	resolvedScratch, err := filepath.EvalSymlinks(scratch)
	if err != nil || !filepath.IsAbs(resolvedScratch) {
		return nil, errPath
	}
	if rel, err := filepath.Rel(resolved, resolvedScratch); err == nil && filepath.IsLocal(rel) {
		return nil, errPath
	}
	parent, err := openScratch(scratch)
	if err != nil {
		return nil, err
	}
	name := stagePrefix + uuid.NewString()
	if err := parent.Mkdir(name, 0700); err != nil {
		_ = parent.Close()
		return nil, err
	}
	job, err := lockStage(parent, name, true)
	if err != nil {
		// 尚未开始写数据，至多移除自己刚建的空目录。
		_ = parent.Remove(name)
		_ = parent.Close()
		return nil, err
	}
	return job, nil
}

func lockStage(parent *os.Root, name string, create bool) (*stagingDir, error) {
	info, err := parent.Lstat(name)
	if err != nil {
		return nil, err
	}
	root, err := openChild(parent, name, info)
	if err != nil {
		return nil, err
	}
	job := &stagingDir{parent: parent, name: name, root: root}
	ok := false
	defer func() {
		if !ok {
			job.close()
		}
	}()
	if !create {
		marker, err := root.Lstat(stageMarker)
		if err != nil {
			return nil, err
		}
		if !marker.Mode().IsRegular() || marker.Size() != int64(len(job.signature())) {
			return nil, errPath
		}
	}
	// 非阻塞独占，仅本任务从标记发布到最终清理期间持有。进程退出时由内核释放。
	job.lock, err = tryStageLock(root, create)
	if err != nil {
		return nil, err
	}
	if create {
		if _, err := job.lock.WriteString(job.signature()); err != nil {
			return nil, err
		}
	}
	if !job.owned() {
		return nil, errPath
	}
	ok = true
	return job, nil
}

func (job *stagingDir) signature() string {
	return "jianmanager/world-backup/v1\n" + job.name + "\n"
}

func (job *stagingDir) owned() bool {
	current, err := job.parent.Lstat(job.name)
	if err != nil || !current.IsDir() {
		return false
	}
	if actual, err := job.root.Lstat("."); err != nil || !os.SameFile(current, actual) {
		return false
	}
	marker, err := job.root.Lstat(stageMarker)
	if err != nil || !marker.Mode().IsRegular() || marker.Size() != int64(len(job.signature())) {
		return false
	}
	if info, err := job.lock.Stat(); err != nil || !os.SameFile(marker, info) || !singleLink(job.lock, info) {
		return false
	}
	buf := make([]byte, marker.Size())
	_, err = job.lock.ReadAt(buf, 0)
	return err == nil && string(buf) == job.signature()
}

func (job *stagingDir) close() {
	if job.lock != nil {
		_ = job.lock.Close()
	}
	_ = job.root.Close()
}

// remove 只在已固定的任务目录中递归删除两棵私有子树。遇到被替换的目录、链接或额外文件均保留现场。
func (job *stagingDir) remove() error {
	if !job.owned() {
		return errPath
	}
	entries, err := fs.ReadDir(job.root.FS(), ".")
	if err != nil {
		return err
	}
	for _, item := range entries {
		if item.Name() != stageMarker && (!item.IsDir() || item.Name() != "data" && item.Name() != "tmp") {
			return errPath
		}
	}
	for _, name := range []string{"data", "tmp"} {
		if err := job.root.RemoveAll(name); err != nil {
			return err
		}
	}
	// Windows 在标记句柄打开时拒绝删除。此时私有数据已清理，父目录只允许按空目录移除。
	if err := job.lock.Close(); err != nil {
		return err
	}
	job.lock = nil
	if err := job.root.Remove(stageMarker); err != nil {
		return err
	}
	return job.parent.Remove(job.name)
}

// CleanupOrphans 仅回收可独占且具有匹配标记的世界备份目录。旧版无标记目录需由运维另行核实。
func CleanupOrphans(scratch string) (int, error) {
	parent, err := openScratch(scratch)
	if err != nil {
		return 0, err
	}
	defer parent.Close()
	entries, err := fs.ReadDir(parent.FS(), ".")
	if err != nil {
		return 0, err
	}
	count := 0
	var result error
	for _, e := range entries {
		suffix, ok := strings.CutPrefix(e.Name(), stagePrefix)
		if !ok || !e.IsDir() {
			continue
		}
		if id, err := uuid.Parse(suffix); err != nil || id.Version() != 4 || id.String() != suffix {
			continue
		}
		job, err := lockStage(parent, e.Name(), false)
		if err == nil {
			err = job.remove()
			job.close()
		}
		switch {
		case err == nil:
			count++
		case errors.Is(err, errPath), errors.Is(err, errStageBusy), errors.Is(err, os.ErrNotExist):
			continue
		default:
			result = errors.Join(result, err)
		}
	}
	return count, result
}
