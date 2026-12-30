package main

import (
	"fmt"
	"strings"
)

// SQLite DSN 的查询和片段分隔符不能作为本机面板的普通路径输入。
// 在发布任何文件之前拒绝，避免安装或导入成功后面板无法启动。
func validatePanelRoot(root string) error {
	if strings.ContainsAny(root, "?#") {
		return fmt.Errorf("%w: 面板安装目录不能包含 ? 或 #，请使用其他目录", errRefused)
	}
	return nil
}
