package database

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	mysql "github.com/go-sql-driver/mysql"
	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/config"
)

// MigrationTarget 将离线命令绑定到原服务的数据库，禁止隐式套用终端当前目录。
type MigrationTarget struct {
	Config config.DatabaseConfig
	ID     string
	file   os.FileInfo
}

func ResolveMigrationTarget(cfg config.DatabaseConfig, workDir string) (MigrationTarget, error) {
	var target MigrationTarget
	var identity string
	switch cfg.Driver {
	case "mysql":
		parsed, err := mysql.ParseDSN(cfg.DSN)
		if err != nil || parsed.DBName == "" {
			return target, errors.New("需要已有的 MySQL 数据库")
		}
		identity = parsed.Net + "\x00" + parsed.Addr + "\x00" + parsed.DBName
	case "sqlite":
		invalid := errors.New("需要已有的 SQLite 数据库")
		dsn := strings.TrimSpace(cfg.DSN)
		if isMemorySQLiteDSN(dsn) {
			return target, invalid
		}
		path := sqliteFilePath(dsn)
		if strings.HasPrefix(dsn, "file:") {
			var err error
			path, err = url.PathUnescape(path)
			if err != nil || strings.ContainsRune(path, 0) {
				return target, invalid
			}
			if os.PathSeparator == '\\' && len(path) > 3 && path[0] == '/' && path[2] == ':' {
				path = path[1:]
			}
		}
		if !filepath.IsAbs(path) {
			if !filepath.IsAbs(workDir) || filepath.VolumeName(path) != "" {
				return target, errors.New("相对数据库路径必须用 --work-dir 指定原服务的绝对工作目录")
			}
			path = filepath.Join(workDir, path)
		}
		path, err := filepath.EvalSymlinks(path)
		if err != nil {
			return target, invalid
		}
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			return target, invalid
		}
		_, query, _ := strings.Cut(dsn, "?")
		params, err := url.ParseQuery(query)
		if err != nil {
			return target, invalid
		}
		switch params.Get("mode") {
		case "", "rw", "rwc":
			params.Set("mode", "rw")
		case "ro":
		default:
			return target, invalid
		}
		// 使用现有文件，禁止驱动在路径被移除后创建空库。
		cfg.DSN = "file:" + (&url.URL{Path: filepath.ToSlash(path)}).EscapedPath() + "?" + params.Encode()
		target.file = info
		identity = path
	default:
		return target, errors.New("不支持的迁移数据库类型")
	}
	target.Config = cfg
	target.ID = fmt.Sprintf("%s-%x", cfg.Driver, sha256.Sum256([]byte(identity)))[:len(cfg.Driver)+17]
	return target, nil
}

// Verify 在实际使用的事务连接上核对打开的文件，避免路径别名和驱动解释分歧。
func (target MigrationTarget) Verify(tx *gorm.DB) error {
	if target.file == nil {
		return nil
	}
	var databases []struct{ Name, File string }
	if err := tx.Raw("PRAGMA database_list").Scan(&databases).Error; err != nil {
		return errors.New("无法验证已打开的数据库")
	}
	for _, db := range databases {
		if db.Name == "main" {
			info, err := os.Stat(db.File)
			if err == nil && os.SameFile(target.file, info) {
				return nil
			}
		}
	}
	return errors.New("连接的数据库与预检目标不一致")
}
