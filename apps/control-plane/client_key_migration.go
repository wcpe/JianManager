package main

import (
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io"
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
	return checkCredentialColumns(db, target, legacy, apply, credentialColumns, nil)
}

func checkCredentialColumns(db *gorm.DB, target, legacy *service.KeyEncryptor, apply bool, columns []credentialColumn, snapshot io.Writer) (int, error) {
	count := 0
	for _, col := range columns {
		if snapshot != nil {
			fmt.Fprintf(snapshot, "column:%s\n", col.name)
		}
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
				if snapshot != nil {
					fmt.Fprintf(snapshot, "row:%d:%d:%s\n", row.ID, len(row.Ciphertext), row.Ciphertext)
				}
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
		if _, err := checkCredentialColumns(db, enc, nil, false, cols, nil); err != nil {
			return nil, "", fmt.Errorf("存量凭据无法解密，请恢复原密钥或停机备份后执行 migrate-dev-credentials: %w", err)
		}
	}
	return enc, source, nil
}

type migrationKeys struct {
	target, legacy *service.KeyEncryptor
	confirmation   []byte
}

func prepareMigrationKeys(secret string) (migrationKeys, error) {
	var keys migrationKeys
	if strings.TrimSpace(secret) == "" || strings.TrimSpace(secret) == service.DevKeyEncSecretBase64 {
		return keys, errors.New("迁移前必须显式配置独立的生产密钥 JIANMANAGER_CLIENT_KEY_ENC_SECRET")
	}
	target, _, err := service.ResolveKeyEncryptor(secret, false, "")
	if err != nil {
		return keys, err
	}
	legacy, _, err := service.ResolveKeyEncryptor("", true, "")
	if err != nil {
		return keys, err
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(secret))
	if err != nil {
		return keys, err
	}
	// 与读写凭据使用的密钥分离。终端只显示绑定本次快照的确认值。
	confirm, err := hkdf.Key(sha256.New, raw, nil, "jianmanager/migrate-dev-credentials/v1", 32)
	if err != nil {
		return keys, err
	}
	return migrationKeys{target, legacy, confirm}, nil
}

// 老库可能仍使用 MyISAM。即使事务能正常开始，非事务表也无法回滚已经写入的行。
// 预检和实际写入都在读取凭据后核对，确保本事务已持有这些表的元数据锁。
func requireTransactionalCredentials(tx *gorm.DB, columns []credentialColumn) error {
	checked := make(map[string]bool)
	for _, col := range columns {
		stmt := &gorm.Statement{DB: tx}
		if err := stmt.Parse(col.model); err != nil {
			return err
		}
		table := stmt.Schema.Table
		if checked[table] {
			continue
		}
		var support []string
		err := tx.Raw(`SELECT e.TRANSACTIONS FROM information_schema.TABLES t
   JOIN information_schema.ENGINES e ON e.ENGINE = t.ENGINE
   WHERE t.TABLE_SCHEMA = DATABASE() AND t.TABLE_NAME = ?`, table).Scan(&support).Error
		if err != nil || len(support) != 1 || support[0] != "YES" {
			return fmt.Errorf("无法确认 MySQL 凭据表 %s 支持事务，未执行迁移", table)
		}
		checked[table] = true
	}
	return nil
}

func (keys migrationKeys) migrate(db *gorm.DB, dbTarget database.MigrationTarget, apply bool, expected string) (int, string, error) {
	var count int
	var token string
	opts := &sql.TxOptions{ReadOnly: !apply}
	if dbTarget.Config.Driver == "mysql" && apply {
		opts.Isolation = sql.LevelSerializable
	}
	err := db.Session(&gorm.Session{Logger: logger.Discard}).Transaction(func(tx *gorm.DB) error {
		identity, err := dbTarget.Identity(tx)
		if err != nil {
			return err
		}
		cols, err := existingCredentialColumns(tx)
		if err != nil || len(cols) == 0 {
			return errors.New("无法确认旧库凭据表")
		}
		mac := hmac.New(sha256.New, keys.confirmation)
		fmt.Fprintf(mac, "%s:%d:%s\n", tx.Dialector.Name(), len(identity), identity)
		// 写事务先复核完整、有序的快照，匹配之前不更新任何一行。
		n, err := checkCredentialColumns(tx, keys.target, keys.legacy, false, cols, mac)
		if err != nil {
			return err
		}
		if dbTarget.Config.Driver == "mysql" {
			if err := requireTransactionalCredentials(tx, cols); err != nil {
				return err
			}
		}
		token = fmt.Sprintf("%s-%x", tx.Dialector.Name(), mac.Sum(nil))
		if (apply || expected != "") && !hmac.Equal([]byte(token), []byte(expected)) {
			return errors.New("迁移目标、凭据或密钥已变化，请重新预检并用 --target 确认")
		}
		if apply && n > 0 {
			written, err := checkCredentialColumns(tx, keys.target, keys.legacy, true, cols, nil)
			if err != nil {
				return err
			}
			if written != n {
				return errors.New("迁移期间待处理记录已变化")
			}
			if _, err := checkCredentialColumns(tx, keys.target, nil, false, cols, nil); err != nil {
				return err
			}
			if err := dbTarget.Verify(tx); err != nil {
				return err
			}
		}
		count = n
		return nil
	}, opts)
	if err != nil {
		return 0, "", err
	}
	return count, token, nil
}

func runCredentialMigration(args []string) error { return runCredentialMigrationTo(args, os.Stdout) }

func runCredentialMigrationTo(args []string, out io.Writer) error {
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
	if *apply && *expected == "" {
		return errors.New("请先预检迁移目标，再用 --target 确认")
	}
	keys, err := prepareMigrationKeys(cfg.ClientDist.KeyEncSecret)
	if err != nil {
		return err
	}
	db, err := target.Open(*apply)
	if err != nil {
		return errors.New("无法连接原数据库")
	}
	if conn, err := db.DB(); err == nil {
		defer conn.Close()
	}
	count, token, err := keys.migrate(db, target, *apply, *expected)
	if err != nil {
		return err
	}
	if *apply {
		fmt.Fprintf(out, "已迁移并复核 %d 个凭据字段。请保留生产密钥。\n", count)
	} else {
		fmt.Fprintf(out, "预检通过，%d 个字段待迁移。停机备份后加 --apply --target %s 执行。\n", count, token)
	}
	return nil
}
