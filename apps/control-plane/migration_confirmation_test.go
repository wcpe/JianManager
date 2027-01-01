package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/service"
)

func TestMigrationConfirmation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "panel.db")
	cfg := filepath.Join(dir, "panel.yml")
	require.NoError(t, os.WriteFile(cfg, []byte("server:\n  dev_mode: false\ndatabase:\n  driver: sqlite\n"), 0600))
	t.Setenv("JIANMANAGER_SERVER_DEV_MODE", "false")
	t.Setenv("JIANMANAGER_DATABASE_DRIVER", "sqlite")
	t.Setenv("JIANMANAGER_DATABASE_DSN", path)
	key, _ := testProductionKey(t)
	t.Setenv("JIANMANAGER_CLIENT_KEY_ENC_SECRET", key)
	dev, _, err := service.ResolveKeyEncryptor("", true, "")
	require.NoError(t, err)
	open := func(fn func(*gorm.DB)) {
		db, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
		require.NoError(t, err)
		conn, err := db.DB()
		require.NoError(t, err)
		defer conn.Close()
		fn(db)
	}
	sealed := func(s string) string { v, err := dev.Encrypt(s); require.NoError(t, err); return v }
	open(func(db *gorm.DB) {
		require.NoError(t, db.AutoMigrate(&model.AssistantMCPConnection{}))
		require.NoError(t, db.Create(&model.AssistantMCPConnection{AuthEnc: sealed("prior")}).Error)
	})
	args := []string{"--config", cfg}
	preview := func() string {
		var output bytes.Buffer
		require.NoError(t, runCredentialMigrationTo(args, &output))
		require.NotContains(t, output.String(), key)
		_, tok, ok := strings.Cut(output.String(), "--target ")
		require.True(t, ok)
		return strings.Fields(tok)[0]
	}
	apply := func(tok string) error { return runCredentialMigration(append(args, "--apply", "--target", tok)) }
	read := func() []byte { raw, e := os.ReadFile(path); require.NoError(t, e); return raw }
	initial := read()
	token := preview()
	require.Equal(t, initial, read(), "预检不得改变原库或切换 WAL")
	other, _ := testProductionKey(t)
	t.Setenv("JIANMANAGER_CLIENT_KEY_ENC_SECRET", other)
	require.ErrorContains(t, apply(token), "目标")
	require.Equal(t, initial, read())
	t.Setenv("JIANMANAGER_CLIENT_KEY_ENC_SECRET", "invalid")
	require.Error(t, runCredentialMigration(args))
	require.Equal(t, initial, read())
	t.Setenv("JIANMANAGER_CLIENT_KEY_ENC_SECRET", key)
	require.NoError(t, os.Rename(path, path+".saved"))
	require.NoError(t, os.WriteFile(path, initial, 0600))
	require.ErrorContains(t, apply(token), "目标", "新文件即使内容相同也须重新确认")
	require.Equal(t, initial, read())
	token = preview()
	open(func(db *gorm.DB) {
		require.NoError(t, db.Exec("UPDATE assistant_mcp_connections SET auth_enc = ?", sealed("replacement")).Error)
	})
	changed := read()
	require.ErrorContains(t, apply(token), "目标")
	require.Equal(t, changed, read(), "同数量不同密文不可提交")
	token = preview()
	open(func(db *gorm.DB) {
		require.NoError(t, db.Create(&model.AssistantMCPConnection{Slug: "second", AuthEnc: sealed("second")}).Error)
	})
	changed = read()
	require.ErrorContains(t, apply(token), "目标")
	require.Equal(t, changed, read())
	open(func(db *gorm.DB) {
		require.NoError(t, db.Exec("CREATE TRIGGER reject_second BEFORE UPDATE ON assistant_mcp_connections WHEN OLD.slug = 'second' BEGIN SELECT RAISE(ABORT, 'fixture'); END").Error)
	})
	token = preview()
	require.Error(t, apply(token))
	open(func(db *gorm.DB) {
		var original model.AssistantMCPConnection
		require.NoError(t, db.First(&original).Error)
		_, err := dev.Decrypt(original.AuthEnc)
		require.NoError(t, err, "前一行也要回滚")
		require.NoError(t, db.Exec("DROP TRIGGER reject_second").Error)
	})
	token = preview()
	require.NoError(t, apply(token))
	require.ErrorContains(t, apply(token), "目标", "迁移后旧预检失效")
	require.NoError(t, apply(preview()))
	enc, _, err := service.ResolveKeyEncryptor(key, false, "")
	require.NoError(t, err)
	open(func(db *gorm.DB) {
		var row model.AssistantMCPConnection
		require.NoError(t, db.First(&row).Error)
		plain, err := enc.Decrypt(row.AuthEnc)
		require.NoError(t, err)
		require.Equal(t, "replacement", plain)
	})
}
