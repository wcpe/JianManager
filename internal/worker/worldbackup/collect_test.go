package worldbackup

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestWorldBackupLargeFileStageIsIndependent(t *testing.T) {
	f := setup(t)
	name := "自定义/region/a.mca"
	original := bytes.Repeat([]byte("region"), 256<<10)
	f.write(name, string(original))
	root, err := os.OpenRoot(f.scratch)
	require.NoError(t, err)
	defer root.Close()
	before, err := collect(t.Context(), f.req, f.dir, root)
	require.NoError(t, err)
	source, err := os.Stat(filepath.Join(f.dir, name))
	require.NoError(t, err)
	staged, err := root.Stat(filepath.FromSlash(name))
	require.NoError(t, err)
	require.False(t, os.SameFile(source, staged))
	f.write(name, "changed")
	data, err := root.ReadFile(filepath.FromSlash(name))
	require.NoError(t, err)
	require.True(t, bytes.Equal(original, data))
	after, err := collect(t.Context(), f.req, f.scratch, nil)
	require.NoError(t, err)
	require.Equal(t, before.content, after.content)
}
