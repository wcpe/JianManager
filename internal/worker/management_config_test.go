package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestWorkerManagementConfig(t *testing.T) {
	file := filepath.Join(t.TempDir(), "worker.yml")
	t.Setenv("JIANMANAGER_MANAGEMENT_MANAGER", "")
	t.Setenv("JIANMANAGER_MANAGEMENT_UNIT", "")
	cfg, err := Load(file)
	require.NoError(t, err)
	require.Empty(t, cfg.Management.Manager)
	require.Empty(t, cfg.Management.Unit)
	require.NoError(t, os.WriteFile(file, []byte("management:\n  manager: systemd\n  unit: example.service\n"), 0600))
	cfg, err = Load(file)
	require.NoError(t, err)
	require.Equal(t, "systemd", cfg.Management.Manager)
	require.Equal(t, "example.service", cfg.Management.Unit)
	t.Setenv("JIANMANAGER_MANAGEMENT_MANAGER", "systemd-user")
	t.Setenv("JIANMANAGER_MANAGEMENT_UNIT", "custom.service")
	cfg, err = Load(file)
	require.NoError(t, err)
	require.Equal(t, "systemd-user", cfg.Management.Manager)
	require.Equal(t, "custom.service", cfg.Management.Unit)
}
