package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/wcpe/JianManager/internal/controlplane/database"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/service"
)

// 共享同一密钥的字段只在这里登记。探测、校验和迁移共用清单，包括可恢复的软删除行。
type credentialColumn struct {
	model any
	name  string
}

var credentialColumns = []credentialColumn{
	{&model.ArtifactStorageChannel{}, "access_key_enc"},
	{&model.ArtifactStorageChannel{}, "secret_key_enc"},
	{&model.ClientPullKey{}, "key_enc"},
	{&model.AssistantProvider{}, "credential_enc"},
	{&model.AssistantMCPConnection{}, "auth_enc"},
}

func hasExistingClientKeyCiphertexts(db *gorm.DB) (bool, error) {
	return hasCredentials(db, credentialColumns)
}

func hasCredentials(db *gorm.DB, columns []credentialColumn) (bool, error) {
	for _, col := range columns {
		var id []uint
		if err := db.Unscoped().Model(col.model).Where(col.name+" <> ''").Limit(1).Pluck("id", &id).Error; err != nil {
			return false, fmt.Errorf("检查凭据字段 %s 失败: %w", col.name, err)
		}
		if len(id) > 0 {
			return true, nil
		}
	}
	return false, nil
}

func validateClientKeyCiphertexts(db *gorm.DB, enc *service.KeyEncryptor) error {
	_, err := checkCredentials(db, enc, nil, false)
	return err
}

// 只有显式离线迁移才提供旧开发密钥并允许写入。按主键分批，避免持有游标时写 SQLite。
func checkCredentials(db *gorm.DB, target, legacy *service.KeyEncryptor, apply bool) (int, error) {
	if target == nil {
		return 0, errors.New("缺少目标加密密钥")
	}
	return checkCredentialColumns(db, target, legacy, apply, credentialColumns)
}

func checkCredentialColumns(db *gorm.DB, target, legacy *service.KeyEncryptor, apply bool, columns []credentialColumn) (int, error) {
	count := 0
	for _, col := range columns {
		var last uint
		for {
			var rows []struct {
				ID         uint
				Ciphertext string
			}
			q := db.Unscoped().Model(col.model).Select("id, " + col.name + " AS ciphertext").Where(col.name + " <> ''")
			if last != 0 {
				q = q.Where("id > ?", last)
			}
			if err := q.Order("id").Limit(256).Scan(&rows).Error; err != nil {
				return 0, fmt.Errorf("读取凭据字段 %s 失败: %w", col.name, err)
			}
			for _, row := range rows {
				last = row.ID
				if _, err := target.Decrypt(row.Ciphertext); err == nil {
					continue
				}
				invalid := fmt.Errorf("无法解密凭据字段 %s，记录 %d", col.name, row.ID)
				if legacy == nil {
					return 0, invalid
				}
				plain, err := legacy.Decrypt(row.Ciphertext)
				if err != nil {
					return 0, invalid
				}
				count++
				if !apply {
					continue
				}
				encoded, err := target.Encrypt(plain)
				if err != nil {
					return 0, err
				}
				result := db.Unscoped().Model(col.model).Where("id = ? AND "+col.name+" = ?", row.ID, row.Ciphertext).UpdateColumn(col.name, encoded)
				if result.Error != nil || result.RowsAffected != 1 {
					return 0, fmt.Errorf("凭据字段 %s 写入失败或已变化", col.name)
				}
			}
			if len(rows) < 256 {
				break
			}
		}
	}
	return count, nil
}

// 老库可能尚未创建全部业务表。只检查已存在的列，探测错误必须阻止后续写入。
func existingCredentialColumns(db *gorm.DB) ([]credentialColumn, error) {
	tables, err := db.Migrator().GetTables()
	if err != nil {
		return nil, err
	}
	var cols []credentialColumn
	for _, col := range credentialColumns {
		stmt := &gorm.Statement{DB: db}
		if err := stmt.Parse(col.model); err != nil {
			return nil, err
		}
		for _, table := range tables {
			if !strings.EqualFold(table, stmt.Schema.Table) {
				continue
			}
			names, err := db.Migrator().ColumnTypes(col.model)
			if err != nil {
				return nil, err
			}
			for _, name := range names {
				if strings.EqualFold(name.Name(), col.name) {
					cols = append(cols, col)
					break
				}
			}
			break
		}
	}
	return cols, nil
}

func preflightCredentials(db *gorm.DB, secret string, dev bool, keyFile string) (*service.KeyEncryptor, string, error) {
	cols, err := existingCredentialColumns(db)
	if err != nil {
		return nil, "", fmt.Errorf("读取现有凭据结构失败: %w", err)
	}
	has, err := hasCredentials(db, cols)
	if err != nil {
		return nil, "", err
	}
	enc, source, err := service.ResolveKeyEncryptorWithExistingData(secret, dev, keyFile, has)
	if err != nil {
		if has || strings.TrimSpace(secret) != "" || errors.Is(err, service.ErrInvalidKeyEncSecret) {
			return nil, "", fmt.Errorf("初始化拉取密钥加密器失败，请恢复原密钥或停机备份后执行 migrate-dev-credentials: %w", err)
		}
		return nil, "", nil
	}
	if has {
		if _, err := checkCredentialColumns(db, enc, nil, false, cols); err != nil {
			return nil, "", fmt.Errorf("存量凭据无法解密，请恢复原密钥或停机备份后执行 migrate-dev-credentials: %w", err)
		}
	}
	return enc, source, nil
}

func migrateDevCredentials(db *gorm.DB, secret string, apply bool) (int, error) {
	return migrateCredentialsAt(db, secret, apply, database.MigrationTarget{})
}

func migrateCredentialsAt(db *gorm.DB, secret string, apply bool, dbTarget database.MigrationTarget) (int, error) {
	if strings.TrimSpace(secret) == "" || strings.TrimSpace(secret) == service.DevKeyEncSecretBase64 {
		return 0, errors.New("迁移前必须显式配置独立的生产密钥 JIANMANAGER_CLIENT_KEY_ENC_SECRET")
	}
	target, _, err := service.ResolveKeyEncryptor(secret, false, "")
	if err != nil {
		return 0, err
	}
	legacy, _, err := service.ResolveKeyEncryptor("", true, "")
	if err != nil {
		return 0, err
	}
	var count int
	err = db.Session(&gorm.Session{Logger: logger.Discard}).Transaction(func(tx *gorm.DB) error {
		if err := dbTarget.Verify(tx); err != nil {
			return err
		}
		cols, err := existingCredentialColumns(tx)
		if err != nil || len(cols) == 0 {
			return errors.New("无法确认旧库凭据表")
		}
		n, err := checkCredentialColumns(tx, target, legacy, apply, cols)
		if err != nil {
			return err
		}
		if apply {
			if _, err := checkCredentialColumns(tx, target, nil, false, cols); err != nil {
				return err
			}
		}
		count = n
		return nil
	})
	if err != nil {
		return 0, err
	}
	return count, nil
}

func runCredentialMigration(args []string) error {
	fs := flag.NewFlagSet("migrate-dev-credentials", flag.ContinueOnError)
	configPath := fs.String("config", "", "现有生产配置文件")
	workDir := fs.String("work-dir", "", "原服务绝对工作目录")
	expected := fs.String("target", "", "预检返回的数据库标识")
	apply := fs.Bool("apply", false, "已停机并备份后，事务性迁移旧开发密文")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 || *configPath == "" {
		return errors.New("用法: control-plane migrate-dev-credentials --config FILE [--work-dir DIR] [--apply --target ID]")
	}
	if info, err := os.Stat(*configPath); err != nil || !info.Mode().IsRegular() {
		return errors.New("请指定已有面板配置文件")
	}
	cfg, err := loadControlPlaneConfig(*configPath)
	if err != nil || cfg.Server.DevMode {
		return errors.New("需要有效的生产模式配置")
	}
	target, err := database.ResolveMigrationTarget(cfg.Database, *workDir)
	if err != nil {
		return err
	}
	if (*apply || *expected != "") && *expected != target.ID {
		return errors.New("迁移目标不匹配，请先预检并用 --target 指定同一数据库标识")
	}
	db, err := database.New(target.Config)
	if err != nil {
		return errors.New("无法连接原数据库")
	}
	if conn, err := db.DB(); err == nil {
		defer conn.Close()
	}
	count, err := migrateCredentialsAt(db, cfg.ClientDist.KeyEncSecret, *apply, target)
	if err != nil {
		return err
	}
	if *apply {
		fmt.Printf("已迁移并复核 %d 个凭据字段。请保留生产密钥。\n", count)
	} else {
		fmt.Printf("预检通过，%d 个字段待迁移。停机备份后加 --apply --target %s 执行。\n", count, target.ID)
	}
	return nil
}
