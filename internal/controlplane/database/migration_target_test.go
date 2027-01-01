package database

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/controlplane/config"
)

// 目录链接后面的上级目录由文件系统解释。把对照库也放在字面路径上，防止选错库仍报告成功。
func TestMigrationMatchesPanelAcrossDirectoryLink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("此用例验证 Unix 文件系统的目录链接语义")
	}
	a, b := t.TempDir(), t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(b, "sub"), 0700))
	require.NoError(t, os.Symlink(filepath.Join(b, "sub"), filepath.Join(a, "pointer")))
	t.Chdir(a)
	for _, dir := range []string{a, b} {
		db, err := New(config.DatabaseConfig{Driver: "sqlite", DSN: filepath.Join(dir, "app.db")})
		require.NoError(t, err)
		require.NoError(t, db.Exec("CREATE TABLE probe (owner TEXT)").Error)
		require.NoError(t, db.Exec("INSERT INTO probe VALUES (?)", dir).Error)
		pool, err := db.DB()
		require.NoError(t, err)
		require.NoError(t, pool.Close())
	}
	for _, dsn := range []string{"pointer/../app.db", "file:pointer/../app.db?mode=rw", a + "/pointer/../app.db", "file:" + a + "/pointer/../app.db"} {
		t.Run(dsn, func(t *testing.T) {
			cfg := config.DatabaseConfig{Driver: "sqlite", DSN: dsn}
			panel, err := New(cfg)
			require.NoError(t, err)
			var owner string
			require.NoError(t, panel.Raw("SELECT owner FROM probe").Scan(&owner).Error)
			require.Equal(t, b, owner)
			pool, err := panel.DB()
			require.NoError(t, err)
			require.NoError(t, pool.Close())
			t.Chdir(b)
			target, err := ResolveMigrationTarget(cfg, a)
			require.NoError(t, err)
			for _, write := range []bool{false, true} {
				db, err := target.Open(write)
				require.NoError(t, err)
				sqlDB, err := db.DB()
				require.NoError(t, err)
				var actual string
				require.NoError(t, db.Raw("SELECT owner FROM probe").Scan(&actual).Error)
				require.NoError(t, sqlDB.Close())
				require.Equal(t, owner, actual)
			}
		})
	}
}
