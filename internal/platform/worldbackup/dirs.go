// Package worldbackup 统一策略提交和节点执行时使用的目录规则。
package worldbackup

import (
	"errors"
	"io/fs"
	"strings"
	"unicode"
)

// RepositoryDir 用于将每个实例的加密仓库与通用备份隔离。
const RepositoryDir = "world-backups"

// ValidateDirs 在两端拒绝歧义路径。磁盘上的链接和世界标记由节点另行检查。
func ValidateDirs(worldDirs, pluginDirs []string) error {
	if len(worldDirs) == 0 || len(worldDirs)+len(pluginDirs) > 128 {
		return errors.New("至少选择一个世界，目录总数不得超过 128")
	}
	seen := make(map[string]bool)
	for i, group := range [][]string{worldDirs, pluginDirs} {
		for _, dir := range group {
			if !fs.ValidPath(dir) || dir == "." || strings.ContainsAny(dir, `\:*?[]`) || strings.IndexFunc(dir, unicode.IsControl) >= 0 {
				return errors.New("备份目录必须是明确的相对路径")
			}
			parts := strings.Split(dir, "/")
			for _, part := range parts {
				if strings.TrimSpace(part) != part {
					return errors.New("目录名首尾不能有空白")
				}
			}
			if i == 0 && strings.EqualFold(parts[0], "plugins") {
				return errors.New("插件数据不能作为世界目录")
			}
			if i == 1 && (parts[0] != "plugins" || len(parts) < 3) {
				return errors.New("插件数据需指定到插件下的持久目录")
			}
			// 配置可以分派到大小写不敏感的文件系统，按完整路径段判定交叠。
			key := strings.ToLower(dir) + "/"
			for prior := range seen {
				if strings.HasPrefix(key, prior) || strings.HasPrefix(prior, key) {
					return errors.New("备份目录不能重复或相互嵌套")
				}
			}
			seen[key] = true
		}
	}
	return nil
}
