package config

import (
	"github.com/stretchr/testify/require"
	"path/filepath"
	"testing"
)

func TestMcbotImportDirectoryOptIn(t *testing.T) {
	cfg, err := ParseYAML([]byte("{}\n"))
	require.NoError(t, err)
	require.Empty(t, cfg.McbotImportDir)
	dir := t.TempDir()
	cfg, err = ParseYAML([]byte("mcbot_import_dir: '" + filepath.ToSlash(dir) + "'\n"))
	require.NoError(t, err)
	require.Equal(t, filepath.ToSlash(dir), cfg.McbotImportDir)
}
