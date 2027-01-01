package database

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/glebarez/sqlite"
	mysql "github.com/go-sql-driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/wcpe/JianManager/internal/controlplane/config"
)

// MigrationTarget 将离线命令绑定到原服务的数据库，禁止隐式套用终端当前目录。
type MigrationTarget struct {
	Config   config.DatabaseConfig
	identity string
	file     os.FileInfo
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
			// Join 会先消去“链接/..”，与 SQLite 逐段跟随目录链接的结果不同。
			// 保留原始层级直到 EvalSymlinks，再对照文件系统实际打开的目标。
			path = workDir + string(filepath.Separator) + path
		}
		original, err := os.Stat(path)
		if err != nil || !original.Mode().IsRegular() || original.Size() == 0 {
			return target, invalid
		}
		path, err = filepath.EvalSymlinks(path)
		if err != nil {
			return target, invalid
		}
		info, err := os.Stat(path)
		if err != nil || !os.SameFile(original, info) {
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
		fileID, err := migrationFileID(path, info)
		if err != nil {
			return target, errors.New("无法确认 SQLite 文件身份")
		}
		identity = path + "\x00" + fileID
	default:
		return target, errors.New("不支持的迁移数据库类型")
	}
	target.Config = cfg
	target.identity = identity
	return target, nil
}

// Open 仅供离线迁移。单连接不走服务启动的 WAL 切换，也不执行配置里可能写入文件的 PRAGMA。
func (target MigrationTarget) Open(apply bool) (*gorm.DB, error) {
	if target.Config.Driver != "sqlite" {
		return New(target.Config)
	}
	file, query, _ := strings.Cut(target.Config.DSN, "?")
	params, err := url.ParseQuery(query)
	if err != nil {
		return nil, err
	}
	if apply && params.Get("mode") == "ro" {
		return nil, errors.New("不能迁移只读数据库")
	}
	params.Del("_pragma")
	params.Del("_txlock")
	params.Del("immutable")
	params.Del("nolock")
	params.Set("_pragma", "busy_timeout(5000)")
	if apply {
		params.Set("_txlock", "immediate")
	} else {
		params.Set("mode", "ro")
	}
	db, err := gorm.Open(sqlite.Open(file+"?"+params.Encode()), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		return nil, err
	}
	pool, err := db.DB()
	if err != nil {
		return nil, err
	}
	pool.SetMaxOpenConns(1)
	return db, nil
}

// Identity 在本次事务内核对实际后端，地址与文件身份只用作确认输入，不向终端输出。
func (target MigrationTarget) Identity(tx *gorm.DB) (string, error) {
	if err := target.Verify(tx); err != nil {
		return "", err
	}
	if target.Config.Driver == "mysql" {
		var host, name string
		var serverID uint64
		if err := tx.Raw("SELECT @@hostname, @@server_id, DATABASE()").Row().Scan(&host, &serverID, &name); err != nil || name == "" {
			return "", errors.New("无法确认 MySQL 服务和数据库身份")
		}
		return fmt.Sprintf("%s\x00%s\x00%d\x00%s", target.identity, host, serverID, name), nil
	}
	return target.identity, nil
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
