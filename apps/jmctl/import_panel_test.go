package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	cpconfig "github.com/wcpe/JianManager/internal/controlplane/config"
)

func TestImportPanelCanonicalDatabase(t *testing.T) {
	for _, name := range []string{"JIANMANAGER_DATABASE_DSN", "JIANMANAGER_DATABASE_DRIVER", "JIANMANAGER_GRPC_PORT"} {
		t.Setenv(name, "")
	}
	root, req := legacyFixture(t, InstallCP)
	source := filepath.Join(root, "db", "legacy.db")
	cfg := fmt.Sprintf("DataBase:\n  DSN: %q\n  Driver: sqlite\ngRPC:\n  Port: 19100\n", source)
	legacyWrite(t, root, "configs/control-plane.yaml", cfg)
	legacyWrite(t, root, "data/jianmanager.db", "inactive")
	old, err := cpconfig.Load(filepath.Join(root, "configs", "control-plane.yaml"))
	require.NoError(t, err)
	require.Equal(t, source, old.Database.DSN)
	t.Setenv("JIANMANAGER_DATABASE_DSN", "not-the-service.db")
	p, err := planLegacyImport(root, req.Destination, req.Source, false)
	require.NoError(t, err)
	require.Equal(t, source, p.Parts[0].Database)
	require.Equal(t, old.GRPC.Port, p.request.Options.GRPCPort)
	require.NoError(t, p.execute())
	t.Setenv("JIANMANAGER_DATABASE_DSN", "")
	dst := filepath.Join(req.Destination, "cp")
	effective, err := cpconfig.Load(filepath.Join(dst, "control-plane.yml"))
	require.NoError(t, err)
	require.Equal(t, filepath.Join(dst, "data", "jianmanager.db"), effective.Database.DSN)
	require.Equal(t, "db", string(readInstalledFile(t, effective.Database.DSN)))
	require.Equal(t, "inactive", string(readInstalledFile(t, filepath.Join(root, "data", "jianmanager.db"))))
	require.Equal(t, "db", string(readInstalledFile(t, source)))
}

func TestImportPanelAmbiguousDatabaseBlockedBeforeWrite(t *testing.T) {
	root, req := legacyFixture(t, InstallCP)
	legacyWrite(t, root, "data/jianmanager.db", "inactive")
	for _, config := range []string{
		"database:\n  dsn: db/legacy.db\n  dsn: data/jianmanager.db",
		"database:\n  DSN: db/legacy.db\n  dsn: data/jianmanager.db",
		"Database:\n  dsn: db/legacy.db\ndatabase:\n  dsn: data/jianmanager.db",
		"database.dsn: db/legacy.db\ndatabase:\n  dsn: data/jianmanager.db",
		"database:\n  <<: {dsn: db/legacy.db}\n  dsn: data/jianmanager.db",
		"database:\n  dsn: db/legacy.db\n---\ndatabase:\n  dsn: data/jianmanager.db",
	} {
		legacyWrite(t, root, "configs/control-plane.yaml", config)
		_, err := planLegacyImport(root, req.Destination, req.Source, false)
		require.Error(t, err, "必须拒绝重复或有歧义的配置")
		require.NoDirExists(t, req.Destination)
		require.NoFileExists(t, filepath.Join(root, legacyMarker))
	}
}

func TestImportPanelPortUsesRuntimeConversion(t *testing.T) {
	root, req := legacyFixture(t, InstallCP)
	legacyWrite(t, root, "service.env", "JIANMANAGER_JWT_SECRET="+strings.Repeat("a", 33)+"\nJIANMANAGER_SERVER_PORT=010001\nJIANMANAGER_GRPC_PORT=010000")
	t.Setenv("JIANMANAGER_GRPC_PORT", "010000")
	t.Setenv("JIANMANAGER_SERVER_PORT", "010001")
	effective, err := cpconfig.Load(filepath.Join(root, "configs", "control-plane.yaml"))
	require.NoError(t, err)
	t.Setenv("JIANMANAGER_GRPC_PORT", "")
	t.Setenv("JIANMANAGER_SERVER_PORT", "")
	p, err := planLegacyImport(root, req.Destination, req.Source, false)
	require.NoError(t, err)
	require.Equal(t, effective.GRPC.Port, p.request.Options.GRPCPort)
	require.Equal(t, effective.Server.Port, p.request.Options.HTTPPort)
	require.NoError(t, p.execute())
	next, err := cpconfig.Load(filepath.Join(req.Destination, "cp", "control-plane.yml"))
	require.NoError(t, err)
	require.Equal(t, effective.GRPC.Port, next.GRPC.Port)
	require.Equal(t, effective.Server.Port, next.Server.Port)
}

func TestImportRejectsDatabasePathDisagreement(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix 链接与上级目录语义")
	}
	root, req := legacyFixture(t, InstallCP)
	legacyWrite(t, root, "configs/control-plane.yaml", "database:\n  driver: sqlite\n  dsn: pointer/../db/legacy.db\n")
	legacyWrite(t, root, "second/db/legacy.db", "other")
	require.NoError(t, os.Mkdir(filepath.Join(root, "second", "sub"), 0700))
	require.NoError(t, os.Symlink(filepath.Join(root, "second", "sub"), filepath.Join(root, "pointer")))
	_, err := planLegacyImport(root, req.Destination, req.Source, false)
	require.Error(t, err)
	require.NoDirExists(t, req.Destination)
}
