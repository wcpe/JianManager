package database

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/controlplane/config"
	"github.com/wcpe/JianManager/internal/controlplane/sqlitepath"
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

func TestSQLiteLocationSharedByPanelAndMigration(t *testing.T) {
	for _, tc := range []struct{ name, dsn, source, other string }{
		{"fragment", "file:panel.db#check", "panel.db", "panel.db#check"},
		{"fragment before query", "file:uri.db#v?mode=rw", "uri.db", "uri.db#v"},
		{"query then fragment", "file:mode.db?mode=rw#fragment", "mode.db", "mode.db#fragment"},
		{"literal hash", "file:encoded%23x", "encoded#x", "encoded"},
		{"plain hash", "plain#db", "plain#db", "plain"},
		{"space", "file:one%20two.db", "one two.db", "one%20two.db"},
		{"plain percent", "one%20two.db", "one%20two.db", "one two.db"},
		{"file space", "file:two.db ", "two.db ", "two.db"},
		{"plain space", "plain.db ", "plain.db ", "plain.db"},
		{"leading space", " leading.db", " leading.db", "leading.db"},
		{"encoded separator", "file:data%2Finner.db", "data/inner.db", "data%2Finner.db"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if runtime.GOOS == "windows" && tc.source[len(tc.source)-1] == ' ' {
				t.Skip("Windows 不区分文件名末尾的空格")
			}
			home := t.TempDir()
			t.Chdir(home)
			for _, name := range []string{tc.source, tc.other} {
				db, err := New(config.DatabaseConfig{Driver: "sqlite", DSN: filepath.Join(home, name)})
				require.NoError(t, err)
				require.NoError(t, db.Exec("CREATE TABLE probe (owner TEXT)").Error)
				require.NoError(t, db.Exec("INSERT INTO probe VALUES (?)", name).Error)
				pool, err := db.DB()
				require.NoError(t, err)
				require.NoError(t, pool.Close())
			}
			cfg := config.DatabaseConfig{Driver: "sqlite", DSN: tc.dsn}
			original, err := os.ReadFile(tc.other)
			require.NoError(t, err)
			panel, err := New(cfg)
			require.NoError(t, err)
			var owner string
			require.NoError(t, panel.Raw("SELECT owner FROM probe").Scan(&owner).Error)
			require.Equal(t, tc.source, owner)
			pool, err := panel.DB()
			require.NoError(t, err)
			require.NoError(t, pool.Close())
			t.Chdir(t.TempDir())
			target, err := ResolveMigrationTarget(cfg, home)
			require.NoError(t, err)
			for _, write := range []bool{false, true} {
				db, err := target.Open(write)
				require.NoError(t, err)
				pool, err := db.DB()
				require.NoError(t, err)
				defer pool.Close()
				require.NoError(t, target.Verify(db))
				var selected string
				require.NoError(t, db.Raw("SELECT owner FROM probe").Scan(&selected).Error)
				require.Equal(t, owner, selected)
				if write {
					require.NoError(t, db.Exec("UPDATE probe SET owner='changed'").Error)
				}
			}
			raw, err := os.ReadFile(filepath.Join(home, tc.other))
			require.NoError(t, err)
			require.Equal(t, original, raw)
		})
	}
}

func TestSQLiteLocationParsing(t *testing.T) {
	for _, dsn := range []string{"file:bad%zz", "file:path%00.db", "file://example.invalid/db", "file:db?mode=ro&mode=rw"} {
		_, err := sqlitepath.Parse(dsn)
		require.Error(t, err)
	}
	for _, dsn := range []string{":memory:", "file::memory:?cache=shared", "file:temp?mode=memory#part"} {
		loc, err := sqlitepath.Resolve(dsn, "", true)
		require.NoError(t, err)
		require.True(t, loc.Memory)
		require.True(t, isMemorySQLiteDSN(loc.DSN()))
		_, err = ResolveMigrationTarget(config.DatabaseConfig{Driver: "sqlite", DSN: dsn}, "")
		require.Error(t, err)
	}
	home := t.TempDir()
	t.Chdir(home)
	cfg := config.DatabaseConfig{Driver: "sqlite", DSN: "file:sub%20dir/child%23db?mode=rwc#ignored"}
	db, err := New(cfg)
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	require.NoError(t, pool.Close())
	require.FileExists(t, filepath.Join(home, "sub dir", "child#db"))
	require.NoDirExists(t, filepath.Join(home, "sub%20dir"))
}
