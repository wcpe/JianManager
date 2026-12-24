package database

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/controlplane/config"
	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// TestWorldBackupMigration 逐轮关闭连接再迁移，验证原有归档和新任务状态都可继续读取。
func TestWorldBackupMigration(t *testing.T) {
	for _, old := range []bool{false, true} {
		name := "empty"
		if old {
			name = "legacy"
		}
		t.Run(name, func(t *testing.T) {
			cfg := config.DatabaseConfig{Driver: "sqlite", DSN: filepath.Join(t.TempDir(), "world.db")}
			if old {
				db, err := New(cfg)
				require.NoError(t, err)
				require.NoError(t, db.AutoMigrate(&model.BackupStorage{}, &model.Backup{}))
				require.NoError(t, db.Create(&model.Backup{InstanceID: 9, Name: "legacy", Status: model.BackupStatusCompleted, FilePath: "var/backups/legacy.tar.gz", Checksum: "unchanged"}).Error)
				sql, err := db.DB()
				require.NoError(t, err)
				require.NoError(t, sql.Close())
			}
			due := time.Date(2030, 4, 5, 6, 7, 8, 0, time.UTC)
			for cycle := 1; cycle <= 3; cycle++ {
				db, err := New(cfg)
				require.NoError(t, err)
				require.NoError(t, AutoMigrate(db))
				require.True(t, db.Migrator().HasIndex(&model.WorldBackupRun{}, "idx_world_backup_instance_time"))
				if cycle == 1 {
					require.NoError(t, db.Create(&model.WorldBackupPolicy{InstanceID: 9, Revision: 4, Enabled: true, StorageID: 2, NextRunAt: &due, WorldDirs: []string{"main", "custom"}, PluginDirs: []string{"plugins/X/data"}, PasswordEnv: "JM_WORLD_BACKUP_TEST", IntervalMinutes: 30}).Error)
					require.NoError(t, db.Create(&model.WorldBackupRun{InstanceID: 9, RunID: "run", TaskID: "task", Revision: 4, State: "succeeded", SnapshotID: "snapshot", AddedBytes: 123}).Error)
				}
				var p model.WorldBackupPolicy
				var run model.WorldBackupRun
				require.NoError(t, db.First(&p, 9).Error)
				require.NoError(t, db.Where("run_id = ?", "run").First(&run).Error)
				require.Equal(t, 4, p.Revision)
				require.True(t, p.NextRunAt.Equal(due))
				require.Equal(t, []string{"main", "custom"}, p.WorldDirs)
				require.Equal(t, []string{"plugins/X/data"}, p.PluginDirs)
				require.Equal(t, "snapshot", run.SnapshotID)
				require.Equal(t, int64(123), run.AddedBytes)
				if old {
					var archived model.Backup
					require.NoError(t, db.Where("name = ?", "legacy").First(&archived).Error)
					require.Equal(t, "unchanged", archived.Checksum)
					require.Equal(t, "var/backups/legacy.tar.gz", archived.FilePath)
				}
				t.Logf("第 %d 轮，策略修订 %d，下次到期 %s，快照 %s，新增 %d 字节", cycle, p.Revision, p.NextRunAt, run.SnapshotID, run.AddedBytes)
				sql, err := db.DB()
				require.NoError(t, err)
				require.NoError(t, sql.Close())
			}
		})
	}
}
