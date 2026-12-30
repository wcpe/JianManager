package managedsvc

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// RestorePath 由恢复工具与服务入口共用。在解除启动保护前，不允许打开半恢复的配置或数据库。
func RestorePath(root string) string {
	return filepath.Join(root, ".jmctl", "restore.json")
}

func checkRestore(work string) error {
	// 由受管服务的稳定工作目录推导安装根，节点名本身也可以叫 cp。
	parent := filepath.Dir(work)
	roots := []string{parent}
	if filepath.Base(parent) == "workers" {
		roots = append(roots, filepath.Dir(parent))
	}
	for _, root := range roots {
		_, err := os.Lstat(RestorePath(root))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("无法核验本机恢复状态: %w", err)
		}
		return errors.New("本机快照恢复尚未完成，请保持停机并用 jmctl 续办恢复")
	}
	return nil
}
