package service

import (
	"errors"
	"fmt"
	"strings"

	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// ErrGitOpsManagedFile 表示旧入口不能覆盖已明确接管的实例文件。
var ErrGitOpsManagedFile = errors.New("Git 受管文件禁止通过旧入口写入")

// CheckManagedFileWrite 在实际 Worker 写入前检查精确文件路径。
// 旧库尚未迁移受管表时视为能力未启用；其它数据库故障必须返回，不能静默放行。
func CheckManagedFileWrite(db *gorm.DB, instanceID uint, path string) error {
	if db == nil || instanceID == 0 || strings.TrimSpace(path) == "" {
		return nil
	}
	var count int64
	if err := db.Model(&model.GitOpsManagedFile{}).Where("instance_id = ? AND path = ?", instanceID, path).Count(&count).Error; err != nil {
		if managedFileTableMissing(err) {
			return nil
		}
		return fmt.Errorf("检查 Git 受管文件失败: %w", err)
	}
	if count != 0 {
		return ErrGitOpsManagedFile
	}
	return nil
}

// CheckManagedFileRename 同时检查源路径、父目录和目标路径，防止通过目录移动绕过接管。
func CheckManagedFileRename(db *gorm.DB, instanceID uint, oldPath, newPath string) error {
	paths, err := managedFilePaths(db, instanceID)
	if err != nil {
		return err
	}
	for _, path := range paths {
		if managedPathCovers(oldPath, path) || managedPathCovers(newPath, path) {
			return ErrGitOpsManagedFile
		}
	}
	return nil
}

// CheckManagedFileTreeWrite 在整目录恢复或覆盖前检查是否存在任何受管文件。
func CheckManagedFileTreeWrite(db *gorm.DB, instanceID uint) error {
	if db == nil || instanceID == 0 {
		return nil
	}
	var count int64
	if err := db.Model(&model.GitOpsManagedFile{}).Where("instance_id = ?", instanceID).Count(&count).Error; err != nil {
		if managedFileTableMissing(err) {
			return nil
		}
		return fmt.Errorf("检查 Git 受管文件失败: %w", err)
	}
	if count != 0 {
		return ErrGitOpsManagedFile
	}
	return nil
}

func managedFilePaths(db *gorm.DB, instanceID uint) ([]string, error) {
	if db == nil || instanceID == 0 {
		return nil, nil
	}
	var paths []string
	if err := db.Model(&model.GitOpsManagedFile{}).Where("instance_id = ?", instanceID).Pluck("path", &paths).Error; err != nil {
		if managedFileTableMissing(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("查询 Git 受管文件失败: %w", err)
	}
	return paths, nil
}

func managedPathCovers(parent, target string) bool {
	parent = strings.Trim(parent, "/")
	target = strings.Trim(target, "/")
	return parent != "" && (parent == target || strings.HasPrefix(target, parent+"/"))
}

func managedFileTableMissing(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "no such table") || strings.Contains(message, "doesn't exist") || strings.Contains(message, "1146")
}
