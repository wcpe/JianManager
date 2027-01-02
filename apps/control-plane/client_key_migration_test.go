package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	mysqlDriver "github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/config"
	"github.com/wcpe/JianManager/internal/controlplane/database"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/service"
)

func credentialTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "test.db")), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { pool.Close() })
	require.NoError(t, db.AutoMigrate(&model.ArtifactStorageChannel{}, &model.ClientPullKey{}, &model.AssistantProvider{}, &model.AssistantMCPConnection{}))
	return db
}

func testProductionKey(t *testing.T) (string, *service.KeyEncryptor) {
	t.Helper()
	raw := make([]byte, 32)
	_, err := rand.Read(raw)
	require.NoError(t, err)
	key := base64.StdEncoding.EncodeToString(raw)
	enc, _, err := service.ResolveKeyEncryptor(key, false, "")
	require.NoError(t, err)
	return key, enc
}

func migrateDevCredentials(db *gorm.DB, secret string, apply bool) (int, error) {
	keys, err := prepareMigrationKeys(secret)
	if err != nil {
		return 0, err
	}
	target := database.MigrationTarget{}
	n, token, err := keys.migrate(db, target, false, "")
	if err != nil || !apply {
		return n, err
	}
	n, _, err = keys.migrate(db, target, true, token)
	return n, err
}

func TestCredentialUpgradeFromDev(t *testing.T) {
	for _, col := range credentialColumns {
		t.Run(col.name, func(t *testing.T) {
			db := credentialTestDB(t)
			has, err := hasExistingClientKeyCiphertexts(db)
			require.NoError(t, err)
			require.False(t, has)
			key, target := testProductionKey(t)
			dev, _, err := service.ResolveKeyEncryptor("", true, "")
			require.NoError(t, err)
			old, err := dev.Encrypt("old data")
			require.NoError(t, err)
			// 创建与目标列对应的实际模型行，保留其它列的非空约束和默认值。
			row := map[string]any{"access_key_enc": &model.ArtifactStorageChannel{}, "secret_key_enc": &model.ArtifactStorageChannel{}, "key_enc": &model.ClientPullKey{}, "credential_enc": &model.AssistantProvider{}, "auth_enc": &model.AssistantMCPConnection{}}[col.name]
			require.NoError(t, db.Create(row).Error)
			require.NoError(t, db.Model(row).UpdateColumn(col.name, old).Error)
			has, err = hasExistingClientKeyCiphertexts(db)
			require.NoError(t, err)
			require.True(t, has)
			require.Error(t, validateClientKeyCiphertexts(db, target))
			require.NoError(t, validateClientKeyCiphertexts(db, dev))
			n, err := migrateDevCredentials(db, key, false)
			require.NoError(t, err)
			require.Equal(t, 1, n)
			require.NoError(t, validateClientKeyCiphertexts(db, dev))
			n, err = migrateDevCredentials(db, key, true)
			require.NoError(t, err)
			require.Equal(t, 1, n)
			n, err = migrateDevCredentials(db, key, true)
			require.NoError(t, err)
			require.Zero(t, n)
			restart, _, err := service.ResolveKeyEncryptorWithExistingData(key, false, filepath.Join(t.TempDir(), "absent"), true)
			require.NoError(t, err)
			require.NoError(t, validateClientKeyCiphertexts(db, restart))
			var saved []string
			require.NoError(t, db.Model(col.model).Pluck(col.name, &saved).Error)
			require.Len(t, saved, 1)
			value, err := restart.Decrypt(saved[0])
			require.NoError(t, err)
			require.Equal(t, "old data", value)
		})
	}
}

func TestMixedCredentialsRollback(t *testing.T) {
	db := credentialTestDB(t)
	dev, _, err := service.ResolveKeyEncryptor("", true, "")
	require.NoError(t, err)
	old, err := dev.Encrypt("prior")
	require.NoError(t, err)
	require.NoError(t, db.Create(&model.ClientPullKey{KeyEnc: old}).Error)
	_, other := testProductionKey(t)
	unknown, err := other.Encrypt("unrelated")
	require.NoError(t, err)
	require.NoError(t, db.Create(&model.AssistantMCPConnection{AuthEnc: unknown}).Error)
	key, _ := testProductionKey(t)
	for _, k := range []string{"", service.DevKeyEncSecretBase64, key} {
		_, err := migrateDevCredentials(db, k, true)
		require.Error(t, err)
		require.NotContains(t, err.Error(), unknown)
		var stored model.ClientPullKey
		require.NoError(t, db.First(&stored).Error)
		require.Equal(t, old, stored.KeyEnc)
	}
}

func TestMigrationNeverGuessesWorkingDirectory(t *testing.T) {
	home, other := t.TempDir(), t.TempDir()
	t.Chdir(other)
	cfg := filepath.Join(home, "panel.yml")
	require.NoError(t, os.WriteFile(cfg, []byte("server:\n  dev_mode: false\ndatabase:\n  driver: sqlite\n  dsn: data.db\n"), 0600))
	key, _ := testProductionKey(t)
	t.Setenv("JIANMANAGER_CLIENT_KEY_ENC_SECRET", key)
	t.Setenv("JIANMANAGER_SERVER_DEV_MODE", "false")
	t.Setenv("JIANMANAGER_DATABASE_DRIVER", "sqlite")
	t.Setenv("JIANMANAGER_DATABASE_DSN", "data.db")
	require.NoError(t, os.WriteFile("data.db", []byte("other"), 0600))
	err := runCredentialMigration([]string{"--config", cfg, "--apply"})
	require.ErrorContains(t, err, "--work-dir")
	for _, dir := range []string{home, other} {
		db, err := gorm.Open(sqlite.Open(filepath.Join(dir, "old data.db")), &gorm.Config{})
		require.NoError(t, err)
		for _, col := range credentialColumns {
			require.NoError(t, db.AutoMigrate(col.model))
		}
		pool, err := db.DB()
		require.NoError(t, err)
		require.NoError(t, pool.Close())
	}
	path := filepath.ToSlash(filepath.Join(home, "old data.db"))
	for _, dsn := range []string{path, "file:" + path, path + "?_pragma=busy_timeout(3000)", "file:" + strings.ReplaceAll(path, " ", "%20") + "?mode=rw"} {
		t.Setenv("JIANMANAGER_DATABASE_DSN", dsn)
		require.NoError(t, runCredentialMigration([]string{"--config", cfg}), dsn)
	}
	t.Setenv("JIANMANAGER_DATABASE_DSN", "old data.db")
	args := []string{"--config", cfg, "--work-dir", home}
	require.NoError(t, runCredentialMigration(args))
	require.ErrorContains(t, runCredentialMigration(append(args, "--apply", "--target", "different")), "目标")
}

func TestCredentialPreflightBeforeRecovery(t *testing.T) {
	if cfg := os.Getenv("JM_TEST_PANEL_PREFLIGHT"); cfg != "" {
		os.Args = []string{"control-plane", cfg}
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		defer closePlatformLogger()
		require.ErrorContains(t, runControlPlane(ctx, cancel), "存量凭据无法解密")
		return
	}
	// 模拟尚无其他凭据表的旧库，错误密钥不能触发 schema 变更和任务恢复。
	home := t.TempDir()
	t.Chdir(home)
	file := filepath.Join(home, "legacy.db")
	db, err := gorm.Open(sqlite.Open(file), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.AssistantMCPConnection{}, &model.Task{}))
	key, enc := testProductionKey(t)
	cipher, err := enc.Encrypt("test")
	require.NoError(t, err)
	require.NoError(t, db.Create(&model.AssistantMCPConnection{AuthEnc: cipher}).Error)
	require.NoError(t, db.Create(&model.Task{TaskID: "pending-import", Kind: model.TaskKindImport, State: model.TaskStateRunning}).Error)
	pool, err := db.DB()
	require.NoError(t, err)
	require.NoError(t, pool.Close())
	cfg := filepath.Join(home, "config.yml")
	require.NoError(t, os.WriteFile(cfg, []byte("server:\n  dev_mode: false\ndatabase:\n  driver: sqlite\n"), 0600))
	wrong, _ := testProductionKey(t)
	t.Setenv("JIANMANAGER_CLIENT_KEY_ENC_SECRET", wrong)
	t.Setenv("JIANMANAGER_DATABASE_DSN", file)
	t.Setenv("JIANMANAGER_DATABASE_DRIVER", "sqlite")
	t.Setenv("JIANMANAGER_DATA_DIR", home)
	t.Setenv("JIANMANAGER_SERVER_DEV_MODE", "false")
	t.Setenv("JIANMANAGER_JWT_SECRET", key)
	exe, err := os.Executable()
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	child := exec.CommandContext(ctx, exe, "-test.run=^TestCredentialPreflightBeforeRecovery$")
	child.Env = append(os.Environ(), "JM_TEST_PANEL_PREFLIGHT="+cfg)
	require.NoError(t, child.Run())
	db, err = gorm.Open(sqlite.Open(file), &gorm.Config{})
	require.NoError(t, err)
	pool, err = db.DB()
	require.NoError(t, err)
	defer pool.Close()
	require.False(t, db.Migrator().HasTable(&model.Instance{}))
	var task model.Task
	require.NoError(t, db.First(&task).Error)
	require.Equal(t, model.TaskStateRunning, task.State)
	_, _, err = preflightCredentials(db, key, false, "")
	require.NoError(t, err)
}

func TestMigrationVerifiesOpenedDatabase(t *testing.T) {
	db := credentialTestDB(t)
	dir := t.TempDir()
	file := filepath.Join(dir, "old.db")
	require.NoError(t, os.WriteFile(file, []byte("other"), 0600))
	cfg := config.DatabaseConfig{Driver: "sqlite", DSN: file}
	target, err := database.ResolveMigrationTarget(cfg, "")
	require.NoError(t, err)
	require.ErrorContains(t, target.Verify(db), "目标")
	for _, dsn := range []string{":memory:", "file:mem?mode=memory", filepath.Join(dir, "missing.db")} {
		cfg.DSN = dsn
		_, err = database.ResolveMigrationTarget(cfg, dir)
		require.Error(t, err)
	}
}

// 仅在显式分配的本机测试库上执行。要求新建空表，绝不复用已有的凭据表。
func TestCredentialMigrationMySQLStorage(t *testing.T) {
	dsn := os.Getenv("JIANMANAGER_TEST_MYSQL_CREDENTIAL_DSN")
	if dsn == "" {
		t.Skip("需要隔离 MySQL 测试库")
	}
	cfg, err := mysqlDriver.ParseDSN(dsn)
	require.NoError(t, err)
	require.Equal(t, "unix", cfg.Net)
	require.True(t, filepath.IsAbs(cfg.Addr) && strings.Contains(dsn, "unix("+cfg.Addr+")/"))
	require.True(t, strings.HasPrefix(cfg.DBName, "jm_migration_test_"))
	target, err := database.ResolveMigrationTarget(config.DatabaseConfig{Driver: "mysql", DSN: dsn}, "")
	require.NoError(t, err)
	db, err := target.Open(true)
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	defer pool.Close()
	require.NoError(t, db.Exec("CREATE TABLE client_pull_keys (id BIGINT UNSIGNED PRIMARY KEY, key_enc TEXT) ENGINE=MyISAM").Error)
	key, _ := testProductionKey(t)
	keys, err := prepareMigrationKeys(key)
	require.NoError(t, err)
	cipher, err := keys.legacy.Encrypt("example")
	require.NoError(t, err)
	require.NoError(t, db.Exec("INSERT INTO client_pull_keys VALUES (1,?)", cipher).Error)
	_, _, err = keys.migrate(db, target, false, "")
	require.ErrorContains(t, err, "事务")
	require.NoError(t, db.Exec("ALTER TABLE client_pull_keys ENGINE=InnoDB").Error)
	n, token, err := keys.migrate(db, target, false, "")
	require.NoError(t, err)
	require.Equal(t, 1, n)
	require.NoError(t, db.Exec("ALTER TABLE client_pull_keys ENGINE=MyISAM").Error)
	_, _, err = keys.migrate(db, target, true, token)
	require.ErrorContains(t, err, "事务")
	require.NoError(t, db.Exec("ALTER TABLE client_pull_keys ENGINE=InnoDB").Error)
	n, _, err = keys.migrate(db, target, true, token)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	n, _, err = keys.migrate(db, target, false, "")
	require.NoError(t, err)
	require.Zero(t, n)
}
