package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestBackupSQLiteSource(t *testing.T) {
	const db = "cp/data/jianmanager.db"
	b := newBackupFixture(t)
	// 首次启动之前并没有主库或附属文件，仍能备份与预览配置。
	empty, err := b.capture("", "backup")
	require.NoError(t, err)
	_, _, err = b.restore(empty.Directory, false)
	require.NoError(t, err)
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		t.Run("truncated"+suffix, func(t *testing.T) {
			b := newBackupFixture(t)
			writeBackupFixture(t, b.root, db, "current")
			good, err := b.capture("", "backup")
			require.NoError(t, err)
			if suffix == "" {
				writeBackupFixture(t, b.root, db, "")
			} else {
				require.NoError(t, os.Remove(filepath.Join(b.root, db)))
				writeBackupFixture(t, b.root, db+suffix, "standalone")
			}
			_, err = b.capture("", "backup")
			require.ErrorContains(t, err, "SQLite")
			// 可保全受损的现场，但这种 before-restore 不能作为下一轮恢复来源。
			records, _, err := b.restore(good.Directory, true)
			require.NoError(t, err)
			require.Len(t, records, 2)
			original := records[1].Directory
			require.FileExists(t, filepath.Join(original, db+suffix))
			for _, apply := range []bool{false, true} {
				_, _, err = b.restore(original, apply)
				require.ErrorContains(t, err, "SQLite")
			}
			checkRepairBytes(t, filepath.Join(b.root, db), "current")
		})
	}
}
