package worldbackup

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestValidateDirs(t *testing.T) {
	require.Equal(t, "world-backups", RepositoryDir)
	require.NoError(t, ValidateDirs([]string{"生存 1", "worlds/自定义", "worlds/自定义2"}, []string{"plugins/My Plugin/data/users", "plugins/My Plugin/database"}))
	dirs := make([]string, 128)
	for i := range dirs {
		dirs[i] = fmt.Sprintf("world-%d", i)
	}
	require.NoError(t, ValidateDirs(dirs, nil))
	require.Error(t, ValidateDirs(dirs, []string{"plugins/C/data"}))
	require.Error(t, ValidateDirs(nil, []string{"plugins/C/data"}))
	for _, dir := range []string{"", ".", "..", "../a", "a/../b", "a/.", "/world", "C:/x", `a\b`, "x:y", "a/b/", "a//b", "*", "?", "wo[rl]d", "x\x00x", "bad\nname", " x", "world /sub", "plugins", "PLUGINS/a/data"} {
		require.Error(t, ValidateDirs([]string{dir}, nil), "%q", dir)
	}
	for _, dir := range []string{"plugins", "plugins/B", "plugins/B/", "plugins/B/../c", "plugins/a/*", "mods/A/data", "Plugins/A/data", "world/c/d"} {
		require.Error(t, ValidateDirs([]string{"world"}, []string{dir}), "%q", dir)
	}
	for _, dirs := range [][]string{{"world", "world"}, {"world", "World"}, {"world", "world/data"}, {"a/b", "A"}} {
		require.Error(t, ValidateDirs(dirs, nil))
	}
	require.Error(t, ValidateDirs([]string{"world"}, []string{"plugins/C/data", "plugins/c/data/users"}))
}
