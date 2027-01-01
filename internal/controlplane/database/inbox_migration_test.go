package database

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/controlplane/config"
	"github.com/wcpe/JianManager/internal/controlplane/model"
)

func TestInboxMigrationThreeStarts(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		name := "empty"
		if legacy {
			name = "existing"
		}
		t.Run(name, func(t *testing.T) {
			cfg := config.DatabaseConfig{Driver: "sqlite", DSN: filepath.Join(t.TempDir(), "storage.db")}
			for round := 1; round <= 3; round++ {
				func() {
					db, err := New(cfg)
					require.NoError(t, err)
					defer closeDB(t, db)
					if round == 1 && legacy {
						require.NoError(t, db.Exec("CREATE TABLE notifications (id integer primary key, user_id integer not null, title text not null, task_id text, read_at datetime)").Error)
						require.NoError(t, db.Exec("INSERT INTO notifications (user_id,title,task_id) VALUES (7,'first','old'),(7,'duplicate','old')").Error)
						require.NoError(t, db.Exec("CREATE TABLE tasks (id integer primary key, task_id text not null, kind text not null, state text not null)").Error)
						require.NoError(t, db.Exec("INSERT INTO tasks (task_id,kind,state) VALUES ('old','backup_create','succeeded')").Error)
					}
					require.NoError(t, AutoMigrate(db))
					require.True(t, db.Migrator().HasColumn(&model.Task{}, "approval_id"))
					require.True(t, db.Migrator().HasIndex(&model.Notification{}, "DeliveryKey"))
					if round == 1 {
						require.NoError(t, db.Create(&model.InboxPreference{UserID: 7, MuteTasks: true}).Error)
						require.NoError(t, db.Create(&model.InboxMark{UserID: 7, ItemKey: "message-1", Version: "example", Archived: true}).Error)
						require.NoError(t, db.Create(&model.AlertReader{UserID: 7, EventID: 1, ReadAt: time.Now()}).Error)
					}
					for _, row := range []any{&model.InboxPreference{}, &model.InboxMark{}, &model.AlertReader{}} {
						var n int64
						require.NoError(t, db.Model(row).Where("user_id = ?", 7).Count(&n).Error)
						require.EqualValues(t, 1, n)
					}
					if legacy {
						var records []model.Notification
						require.NoError(t, db.Where("task_id = ?", "old").Find(&records).Error)
						require.Len(t, records, 2)
						require.Nil(t, records[0].DeliveryKey)
						var task model.Task
						require.NoError(t, db.Where("task_id = ?", "old").Take(&task).Error)
						require.Equal(t, model.TaskStateSucceeded, task.State)
					}
					t.Logf("启动 %d 通过", round)
				}()
			}
		})
	}
}
