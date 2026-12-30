package managedsvc

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"github.com/wcpe/JianManager/internal/platform/mcbotimage"
)

// ValidateBotBinary 只供受管节点启动和按需拉起分片前调用。不能依赖上次登记时的文件和权限。
func ValidateBotBinary(path string) error {
	work := os.Getenv(WorkDirEnv)
	name := "mcbot"
	if runtime.GOOS == "windows" {
		name += ".exe"
		if len(filepath.VolumeName(work)) != 2 {
			return errors.New("受管节点 mcbot 必须位于本机目录")
		}
	}
	if !filepath.IsAbs(work) || filepath.Clean(work) != work || filepath.Base(filepath.Dir(work)) != "workers" ||
		path != filepath.Join(work, "bin", name) {
		return errors.New("受管节点 mcbot 路径不符")
	}
	root := filepath.Dir(filepath.Dir(work))
	check := botPathChecker()
	var inspect func(string, bool) error
	inspect = func(current string, ancestor bool) error {
		if parent := filepath.Dir(current); parent != current {
			if err := inspect(parent, ancestor || current == root); err != nil {
				return err
			}
		}
		want := os.ModeDir
		if current == path {
			want = 0
		}
		info, err := os.Lstat(current)
		if err != nil || info.Mode().Type() != want || !check(current, info, ancestor) {
			return fmt.Errorf("受管节点 mcbot 程序或父目录不可信: %s", current)
		}
		return nil
	}
	if err := inspect(path, false); err != nil {
		return err
	}
	return mcbotimage.Validate(path)
}
