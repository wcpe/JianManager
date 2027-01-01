package main

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	cpconfig "github.com/wcpe/JianManager/internal/controlplane/config"
)

func TestImportDatabaseAndDataDirectoryAreIndependent(t *testing.T) {
	for _, tc := range []struct {
		name, config, override, db string
	}{
		{"default", "{}", "", "data/jianmanager.db"},
		{"yaml", "database:\n  dsn: db/custom.db\n", "", "db/custom.db"},
		{"environment", "database:\n  dsn: db/custom.db\n", "db/explicit.db", "db/explicit.db"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, req := legacyFixture(t, InstallCP)
			legacyWrite(t, root, "configs/control-plane.yaml", tc.config)
			legacyWrite(t, root, "service.env", "JIANMANAGER_JWT_SECRET="+strings.Repeat("a", 33)+"\nJIANMANAGER_DATA_DIR=custom\nJIANMANAGER_DATABASE_DSN="+tc.override)
			t.Setenv("JIANMANAGER_DATABASE_DSN", tc.override)
			t.Setenv("JIANMANAGER_DATA_DIR", "custom")
			effective, err := cpconfig.Load(filepath.Join(root, "configs", "control-plane.yaml"))
			require.NoError(t, err)
			require.Equal(t, tc.db, effective.Database.DSN)
			t.Setenv("JIANMANAGER_DATABASE_DSN", "other.db")
			t.Setenv("JIANMANAGER_DATA_DIR", "other")
			legacyWrite(t, root, tc.db, "selected")
			legacyWrite(t, root, tc.db+"-wal", "selected wal")
			legacyWrite(t, root, "custom/etc/other", "keep")
			for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
				legacyWrite(t, root, "custom/jianmanager.db"+suffix, "unrelated")
			}
			p, err := planLegacyImport(root, req.Destination, req.Source, false)
			require.NoError(t, err)
			require.Equal(t, filepath.Join(root, tc.db), p.Parts[0].Database)
			require.Equal(t, filepath.Join(root, "custom"), p.Parts[0].Data)
			require.NoDirExists(t, req.Destination)
			require.NoError(t, p.execute())
			data := filepath.Join(req.Destination, "cp", "data")
			require.Equal(t, "selected", string(readInstalledFile(t, filepath.Join(data, "jianmanager.db"))))
			require.Equal(t, "selected wal", string(readInstalledFile(t, filepath.Join(data, "jianmanager.db-wal"))))
			require.NoFileExists(t, filepath.Join(data, "jianmanager.db-shm"))
			require.NoFileExists(t, filepath.Join(data, "jianmanager.db-journal"))
			require.Equal(t, "keep", string(readInstalledFile(t, filepath.Join(data, "etc", "other"))))
			for _, dir := range []string{root, filepath.Join(req.Destination, "legacy-backup")} {
				require.Equal(t, "unrelated", string(readInstalledFile(t, filepath.Join(dir, "custom", "jianmanager.db"))))
			}
		})
	}
}

func TestImportServiceEnvironmentPreserved(t *testing.T) {
	for _, k := range []string{"JIANMANAGER_SERVER_PORT", "JIANMANAGER_GRPC_PORT", "JIANMANAGER_LOG_LEVEL", "JIANMANAGER_GRPC_TRUSTED_CIDRS"} {
		t.Setenv(k, "")
	}
	root, req := legacyFixture(t, InstallCP)
	enc := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("x", 32)))
	ws := strings.Repeat("w", 36)
	jwt := strings.Repeat("a", 33)
	legacyWrite(t, root, "service.env", strings.Join([]string{
		"JIANMANAGER_JWT_SECRET=" + jwt,
		"JIANMANAGER_SERVER_PORT=18100",
		"JIANMANAGER_GRPC_PORT=19100",
		"JIANMANAGER_LOG_LEVEL=warn",
		"JIANMANAGER_GRPC_TRUSTED_CIDRS=fd00::/8,fc00::/8",
		"JIANMANAGER_CLIENT_KEY_ENC_SECRET=" + enc,
		"JIANMANAGER_JWT_WS_SECRET=" + ws,
	}, "\n"))
	legacyWrite(t, root, "data/etc/client-key-enc.key", "inactive")
	p, err := planLegacyImport(root, req.Destination, req.Source, false)
	require.NoError(t, err)
	require.Equal(t, 18100, p.request.Options.HTTPPort)
	require.Equal(t, 19100, p.request.Options.GRPCPort)
	preview, err := json.Marshal(p)
	require.NoError(t, err)
	require.NoError(t, p.execute())
	cfgPath := filepath.Join(req.Destination, "cp", "control-plane.yml")
	m, err := loadJmctlManifest(req.Destination)
	require.NoError(t, err)
	require.Len(t, m.Components, 2)
	plan := readInstalledFile(t, filepath.Join(req.Destination, "services", m.Components[1].ServiceName+".json"))
	manifest := readInstalledFile(t, jmctlManifestPath(req.Destination))
	config := readInstalledFile(t, cfgPath)
	cfg, err := cpconfig.Load(cfgPath)
	require.NoError(t, err)
	require.Equal(t, 18100, cfg.Server.Port)
	require.Equal(t, 19100, cfg.GRPC.Port)
	require.Equal(t, "warn", cfg.Log.Level)
	require.Equal(t, []string{"fd00::/8", "fc00::/8"}, cfg.GRPC.TrustedCIDRs)
	for name, value := range map[string]string{"jmctl-jwt.key": jwt, "client-key-enc.key": enc, "ws-token-secret.key": ws} {
		require.NotContains(t, string(preview), value)
		require.NotContains(t, string(config), value)
		require.NotContains(t, string(plan), value)
		require.NotContains(t, string(manifest), value)
		path := filepath.Join(req.Destination, "cp", "data", "etc", name)
		require.Equal(t, value, string(readInstalledFile(t, path)))
		if runtime.GOOS != "windows" {
			stat, err := os.Stat(path)
			require.NoError(t, err)
			require.Zero(t, stat.Mode().Perm()&0077)
		}
	}
}

func TestImportPanelServiceEnvironmentWithoutYAML(t *testing.T) {
	root, req := legacyFixture(t, InstallCP)
	require.NoError(t, os.Remove(filepath.Join(root, "configs", "control-plane.yaml")))
	legacyWrite(t, root, "service.env", "JIANMANAGER_JWT_SECRET="+strings.Repeat("a", 33)+"\nJIANMANAGER_DATABASE_DSN=db/legacy.db\n")
	p, err := planLegacyImport(root, req.Destination, req.Source, false)
	require.NoError(t, err)
	require.Equal(t, filepath.Join(root, "db", "legacy.db"), p.Parts[0].Database)
	require.NoError(t, p.execute())
	require.Equal(t, "db", string(readInstalledFile(t, filepath.Join(req.Destination, "cp", "data", "jianmanager.db"))))
}

func TestImportPanelRefusesMissingPrimaryDatabase(t *testing.T) {
	root, req := legacyFixture(t, InstallCP)
	legacyWrite(t, root, "configs/control-plane.yaml", "{}")
	legacyWrite(t, root, "service.env", "JIANMANAGER_JWT_SECRET="+strings.Repeat("a", 33)+"\nJIANMANAGER_DATA_DIR=custom\n")
	legacyWrite(t, root, "custom/jianmanager.db", "unrelated")
	_, err := planLegacyImport(root, req.Destination, req.Source, false)
	require.ErrorContains(t, err, "原数据库不存在")
	require.NoDirExists(t, req.Destination)
}

func TestImportServiceEnvironmentRefusesLossyOverrides(t *testing.T) {
	for _, item := range []string{
		"JIANMANAGER_CLIENT_SIGN_PRIVKEY=",
		"JIANMANAGER_CLIENT_KEY_ENC_SECRET=",
		"JIANMANAGER_GRPC_PORT=",
		"JIANMANAGER_GRPC_TLS_ENABLED=",
		"JIANMANAGER_GRPC_TRUSTED_CIDRS=",
		"JIANMANAGER_JWT_ACCESS_TTL=",
		"JIANMANAGER_JWT_REFRESH_TTL=",
		"JIANMANAGER_UNKNOWN_SETTING=",
	} {
		t.Run(item, func(t *testing.T) {
			root, req := legacyFixture(t, InstallCP)
			legacyWrite(t, root, "service.env", "JIANMANAGER_JWT_SECRET="+strings.Repeat("a", 33)+"\n"+item+"do-not-print-me")
			_, err := planLegacyImport(root, req.Destination, req.Source, false)
			require.Error(t, err)
			require.NotContains(t, err.Error(), "do-not-print-me")
			require.NoDirExists(t, req.Destination)
			require.NoFileExists(t, filepath.Join(root, legacyMarker))
		})
	}
}

func TestImportConflictingKeySources(t *testing.T) {
	enc := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("y", 32)))
	for _, conflict := range []string{
		"JIANMANAGER_SERVER_DEV_MODE=true",
		"JIANMANAGER_CLIENT_DIST_KEY_ENC_SECRET=" + base64.StdEncoding.EncodeToString([]byte(strings.Repeat("z", 32))),
	} {
		root, req := legacyFixture(t, InstallCP)
		legacyWrite(t, root, "service.env", "JIANMANAGER_JWT_SECRET="+strings.Repeat("a", 33)+"\nJIANMANAGER_CLIENT_KEY_ENC_SECRET="+enc+"\n"+conflict)
		_, err := planLegacyImport(root, req.Destination, req.Source, false)
		require.Error(t, err)
		require.NotContains(t, err.Error(), enc)
		require.NoDirExists(t, req.Destination)
	}
}

func TestImportLegacySQLiteOptions(t *testing.T) {
	root, req := legacyFixture(t, InstallCP)
	for _, dsn := range []string{"file:db/legacy.db?mode=memory", "db/legacy.db?_pragma=foreign_keys(1)", ":memory:"} {
		legacyWrite(t, root, "configs/control-plane.yaml", "database:\n  dsn: '"+dsn+"'\n")
		_, err := planLegacyImport(root, req.Destination, req.Source, false)
		require.Error(t, err)
	}
	legacyWrite(t, root, "configs/control-plane.yaml", "database:\n  dsn: db/legacy.db?mode=memory\n")
	p, err := planLegacyImport(root, req.Destination, req.Source, false)
	require.NoError(t, err)
	require.Equal(t, filepath.Join(root, "db", "legacy.db"), p.Parts[0].Database)
	require.NoError(t, p.execute())
	require.Equal(t, readInstalledFile(t, p.Parts[0].Database), readInstalledFile(t, filepath.Join(req.Destination, "cp", "data", "jianmanager.db")))
}
