package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"

	"github.com/wcpe/JianManager/internal/controlplane/config"
	"github.com/wcpe/JianManager/internal/controlplane/database"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/platform/dataroot"
	"github.com/wcpe/JianManager/internal/platform/managedsvc"
)

func managedPanelFiles(t *testing.T) (cfg, key, db string) {
	t.Helper()
	work := filepath.Join(t.TempDir(), "面板 目录")
	data := filepath.Join(work, "data")
	require.NoError(t, os.MkdirAll(filepath.Join(data, "etc"), 0700))
	t.Setenv("JIANMANAGER_JMCTL_MANAGED", "1")
	t.Setenv(managedsvc.WorkDirEnv, work)
	t.Setenv(dataroot.EnvVar, data)
	t.Setenv("JIANMANAGER_DATABASE_DRIVER", "")
	t.Setenv("JIANMANAGER_DATABASE_DSN", "")
	t.Setenv("JIANMANAGER_JWT_SECRET", "")
	cfg, key, db = filepath.Join(work, "control-plane.yml"), filepath.Join(data, "etc", "jmctl-jwt.key"), filepath.Join(data, "jianmanager.db")
	require.NoError(t, os.WriteFile(cfg, []byte(fmt.Sprintf("database:\n  driver: sqlite\n  dsn: %q\n", db)), 0600))
	require.NoError(t, os.WriteFile(key, []byte("Imported-session-key-raw+/="), 0600))
	return
}

func TestManagedControlPlaneGRPCAddress(t *testing.T) {
	for _, tc := range []struct{ managed, bind, want string }{
		{"0", "127.0.0.1", ":9100"},
		{"1", "", ":9100"},
		{"1", "127.0.0.1", "127.0.0.1:9100"},
		{"1", "::1", "[::1]:9100"},
		{"1", "localhost", ""},
		{"1", "127.0.0.1:1", ""},
	} {
		t.Setenv("JIANMANAGER_JMCTL_MANAGED", tc.managed)
		t.Setenv("JIANMANAGER_JMCTL_GRPC_BIND", tc.bind)
		got, err := controlPlaneGRPCAddress(9100)
		require.Equal(t, tc.want, got)
		require.Equal(t, tc.want == "", err != nil)
	}
}

func TestManagedControlPlaneImportedJWT(t *testing.T) {
	cfg, key, _ := managedPanelFiles(t)
	for _, secret := range []string{"  Imported-session-key-raw+/=  ", strings.Repeat("a", 64), strings.Repeat("Z", 4096)} {
		require.NoError(t, os.WriteFile(key, []byte(secret), 0600))
		got, err := loadControlPlaneConfig(cfg)
		require.NoError(t, err)
		require.Equal(t, secret, got.JWT.Secret)
		require.Empty(t, os.Getenv("JIANMANAGER_JWT_SECRET"))
	}
	for _, secret := range []string{"", "   ", "dev-secret-change-me", "bad\n", "bad\rkey", "bad\x00key", strings.Repeat("x", 4097)} {
		require.NoError(t, os.WriteFile(key, []byte(secret), 0600))
		_, err := loadControlPlaneConfig(cfg)
		require.Error(t, err)
		require.Empty(t, os.Getenv("JIANMANAGER_JWT_SECRET"))
	}
}

func TestManagedPanelDatabaseMatchesServiceAndAccountCommands(t *testing.T) {
	cfg, _, db := managedPanelFiles(t)
	other := filepath.Join(t.TempDir(), "other.db")
	for _, tc := range []struct{ key, value string }{
		{"JIANMANAGER_DATABASE_DSN", other},
		{"JIANMANAGER_DATABASE_DRIVER", "mysql"},
		{dataroot.EnvVar, t.TempDir()},
	} {
		t.Run(tc.key, func(t *testing.T) {
			t.Setenv(tc.key, tc.value)
			_, err := loadControlPlaneConfig(cfg)
			require.ErrorContains(t, err, "不匹配")
			var out bytes.Buffer
			err = runResetPassword([]string{"-c", cfg, "-list", "--json"}, strings.NewReader(""), &out)
			require.ErrorContains(t, err, "不匹配")
			require.Empty(t, out.String())
			require.NoFileExists(t, other)
			require.NoFileExists(t, db)
		})
	}
	ok, err := loadControlPlaneConfig(cfg)
	require.NoError(t, err)
	require.Equal(t, db, ok.Database.DSN)
	require.NoFileExists(t, db)
	require.NoError(t, os.WriteFile(db, nil, 0600))
	_, err = loadControlPlaneConfig(cfg)
	require.ErrorContains(t, err, "空文件")
	t.Setenv("JIANMANAGER_JMCTL_MANAGED", "0")
	t.Setenv("JIANMANAGER_DATABASE_DSN", other)
	legacy, err := loadControlPlaneConfig(cfg)
	require.NoError(t, err)
	require.Equal(t, other, legacy.Database.DSN)
}

func TestPanelResetPasswordStdinAndLegacy(t *testing.T) {
	cfg, _, path := managedPanelFiles(t)
	db, err := database.New(config.DatabaseConfig{Driver: "sqlite", DSN: path})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	defer sqlDB.Close()
	require.NoError(t, db.AutoMigrate(&model.User{}))
	user := model.User{Username: "recover", Password: "old-digest", Status: model.UserStatusDisabled, AuthVersion: 9}
	require.NoError(t, db.Create(&user).Error)
	var out bytes.Buffer
	run := func(input string, args ...string) string {
		t.Helper()
		out.Reset()
		require.NoError(t, runResetPassword(append([]string{"-c", cfg}, args...), strings.NewReader(input), &out))
		return out.String()
	}
	require.JSONEq(t, "{\"users\":[\"recover\"]}", run("", "-list", "--json"))
	const secret = "  安全 password  "
	require.JSONEq(t, "{\"reset\":true}", run(secret+"\r\n", "-u", "recover", "--password-stdin", "--json"))
	require.NoError(t, db.First(&user, user.ID).Error)
	require.Equal(t, model.UserStatusActive, user.Status)
	require.Equal(t, uint(10), user.AuthVersion)
	require.NoError(t, bcrypt.CompareHashAndPassword([]byte(user.Password), []byte(secret)))

	require.Contains(t, run("", "-list"), "1 个用户: recover")
	require.NotContains(t, run("", "-u", "recover", "-p", "legacy-password"), "legacy-password")
	require.NoError(t, db.First(&user, user.ID).Error)
	require.NoError(t, bcrypt.CompareHashAndPassword([]byte(user.Password), []byte("legacy-password")))
	result := run("", "-u", "recover")
	_, generated, ok := strings.Cut(strings.TrimSpace(result), "新密码: ")
	require.True(t, ok)
	require.Len(t, generated, 16)
	require.NoError(t, db.First(&user, user.ID).Error)
	require.NoError(t, bcrypt.CompareHashAndPassword([]byte(user.Password), []byte(generated)))
}

func TestPanelResetPasswordRejectsInvalidInputBeforeDB(t *testing.T) {
	cfg, _, db := managedPanelFiles(t)
	args := []string{"-c", cfg, "-u", "recover", "--password-stdin"}
	for _, input := range []string{"", "short", "        ", "三字够吗", "invalid\x00pwd", "password\nmore", "password\n\r\n", "password\r", strings.Repeat("x", 73), strings.Repeat("X", 1<<12)} {
		var out bytes.Buffer
		err := runResetPassword(args, strings.NewReader(input), &out)
		require.ErrorContains(t, err, "单行")
		require.Empty(t, out.String())
	}
	for _, extra := range [][]string{{"-p", "test-sensitive"}, {"-p="}, {"-list"}, {"--test-sensitive"}} {
		var out bytes.Buffer
		err := runResetPassword(append(args, extra...), strings.NewReader("test-sensitive"), &out)
		require.Error(t, err)
		require.NotContains(t, err.Error(), "test-sensitive")
		require.Empty(t, out.String())
	}
	var out bytes.Buffer
	require.ErrorContains(t, runResetPassword(args, strings.NewReader("password"), &out), "初始化")
	require.NoFileExists(t, db)
	t.Setenv(dataroot.EnvVar, t.TempDir())
	require.ErrorContains(t, runResetPassword(args, strings.NewReader("password"), &out), "不匹配")
	require.NoFileExists(t, db)
}
