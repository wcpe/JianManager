package database

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/controlplane/config"
	"github.com/wcpe/JianManager/internal/controlplane/model"
)

func TestReleaseDeskProductionMigrationRestarts(t *testing.T) {
	cfg := config.DatabaseConfig{Driver: "sqlite", DSN: filepath.Join(t.TempDir(), "storage.db")}
	for cycle := 0; cycle < 3; cycle++ {
		func() {
			db, e := New(cfg)
			require.NoError(t, e)
			defer closeDB(t, db)
			require.NoError(t, AutoMigrate(db))
			for _, v := range []any{&model.ReleaseOperation{}, &model.ReleaseWave{}, &model.DeploymentPin{}} {
				require.True(t, db.Migrator().HasTable(v))
			}
			require.True(t, db.Migrator().HasColumn(&model.ReleaseOperation{}, "verified_at"))
			if cycle == 0 {
				require.NoError(t, db.Create(&model.ReleaseOperation{State: "running", Kind: "test", InstanceID: 1}).Error)
			}
			var count int64
			require.NoError(t, db.Model(&model.ReleaseOperation{}).Where("state = ?", "running").Count(&count).Error)
			require.EqualValues(t, 1, count)
		}()
	}
}
