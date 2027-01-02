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
		{"legacy memory", "plain%23.db?mode=memory", "plain%23.db", "plain#.db"},
		{"legacy readonly", "legacy.db?mode=ro&immutable=1", "legacy.db", "other.db"},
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

func TestSQLiteLocationLegacyDriverOptions(t *testing.T) {
	t.Chdir(t.TempDir())
	cfg := config.DatabaseConfig{Driver: "sqlite", DSN: "demo.db?mode=rw&immutable=1&_pragma=foreign_keys(1)&_txlock=immediate&_time_format=sqlite"}
	loc, err := sqlitepath.Parse(cfg.DSN)
	require.NoError(t, err)
	require.Equal(t, "immediate", loc.Query.Get("_txlock"))
	require.Equal(t, "sqlite", loc.Query.Get("_time_format"))
	require.Equal(t, "foreign_keys(1)", loc.Query.Get("_pragma"))
	require.False(t, loc.Query.Has("immutable"))
	for i, query := range []string{"CREATE TABLE probe (value TEXT)", "INSERT INTO probe VALUES ('kept')", "SELECT * FROM probe"} {
		db, err := New(cfg)
		require.NoError(t, err)
		pool, err := db.DB()
		require.NoError(t, err)
		if i == 2 {
			var value string
			require.NoError(t, db.Raw(query).Scan(&value).Error)
			require.Equal(t, "kept", value)
		} else {
			require.NoError(t, db.Exec(query).Error)
		}
		require.NoError(t, pool.Close())
		cfg.DSN = "demo.db?mode=memory"
	}
	require.FileExists(t, "demo.db")
	cfg.DSN = "file:missing.db?mode=rw"
	_, err = New(cfg)
	require.Error(t, err)
	require.NoFileExists(t, "missing.db")
}

func TestAnonymousSQLiteMemoryURI(t *testing.T) {
	for _, dsn := range []string{"file:?mode=memory", "file:?mode=memory&cache=shared"} {
		t.Run(dsn, func(t *testing.T) {
			cfg := config.DatabaseConfig{Driver: "sqlite", DSN: dsn}
			db, err := New(cfg)
			require.NoError(t, err)
			pool, err := db.DB()
			require.NoError(t, err)
			defer pool.Close()
			require.NoError(t, db.Exec("CREATE TABLE sample (value TEXT)").Error)
			var mode string
			require.NoError(t, db.Raw("PRAGMA journal_mode").Scan(&mode).Error)
			require.Equal(t, "memory", mode)
			_, err = ResolveMigrationTarget(cfg, "")
			require.Error(t, err)
		})
	}
}

func TestMigrationReservesSQLiteWriterWithTimeFormat(t *testing.T) {
	t.Chdir(t.TempDir())
	cfg := config.DatabaseConfig{Driver: "sqlite", DSN: "store.db"}
	db, err := New(cfg)
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	defer pool.Close()
	require.NoError(t, db.Exec("CREATE TABLE example (id INTEGER)").Error)
	cfg.DSN += "?_time_format=sqlite"
	dir, err := os.Getwd()
	require.NoError(t, err)
	target, err := ResolveMigrationTarget(cfg, dir)
	require.NoError(t, err)
	migration, err := target.Open(true)
	require.NoError(t, err)
	single, err := migration.DB()
	require.NoError(t, err)
	defer single.Close()
	tx := migration.Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	conn, err := pool.Conn(t.Context())
	require.NoError(t, err)
	defer conn.Close()
	_, err = conn.ExecContext(t.Context(), "PRAGMA busy_timeout=0")
	require.NoError(t, err)
	_, err = conn.ExecContext(t.Context(), "BEGIN IMMEDIATE")
	if err == nil {
		_, _ = conn.ExecContext(t.Context(), "ROLLBACK")
	}
	require.ErrorContains(t, err, "SQLITE_BUSY")
}
