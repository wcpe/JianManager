package service

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

func deletedConfigWithHistory(t *testing.T) (*gorm.DB, uint) {
	t.Helper()
	db := newConfigLayerTestDB(t)
	svc := NewConfigFileService(db)
	file, err := svc.Create(ConfigFileInput{Name: "rules.properties", Format: "properties"}, 1)
	require.NoError(t, err)
	group := seedLayerGroup(t, db, "source", nil)
	_, err = svc.SaveLayer(file.ID, SaveLayerInput{ScopeLevel: "group", ScopeID: group.ID, Content: "motd=first\n"}, 1)
	require.NoError(t, err)
	require.NoError(t, svc.Delete(file.ID))
	return db, file.ID
}

func TestConfigTrashConcurrentActions(t *testing.T) {
	for _, scenario := range []string{"restore-wins", "purge-wins", "deleted-again"} {
		t.Run(scenario, func(t *testing.T) {
			db, id := deletedConfigWithHistory(t)
			first := NewConfigFileService(db)
			second := NewConfigFileService(db)
			// 让第一个请求拿到旧记录，再由另一个服务完成变更，最后才恢复第一个请求。
			paused, resume := make(chan struct{}), make(chan struct{})
			done := make(chan error, 1)
			var once atomic.Bool
			require.NoError(t, db.Callback().Query().After("gorm:query").Register("pause_deleted_config_read", func(tx *gorm.DB) {
				if row, ok := tx.Statement.Dest.(*model.ConfigFile); ok && row.ID == id && once.CompareAndSwap(false, true) {
					close(paused)
					select {
					case <-resume:
					case <-time.After(10 * time.Second):
						tx.AddError(errors.New("等待第二个请求超时"))
					}
				}
			}))
			action := first.Purge
			if scenario == "purge-wins" {
				action = first.Restore
			}
			go func() { done <- action(id) }()
			select {
			case <-paused:
			case <-time.After(10 * time.Second):
				t.Fatal("未观察到回收站状态检查")
			}
			var err error
			if scenario == "purge-wins" {
				err = second.Purge(id)
			} else {
				err = second.Restore(id)
				if err == nil && scenario == "deleted-again" {
					second.db = db.Session(&gorm.Session{NowFunc: func() time.Time { return time.Now().Add(time.Second) }})
					err = second.Delete(id)
				}
			}
			close(resume)
			require.NoError(t, err)
			require.ErrorIs(t, <-done, ErrConfigTrashConflict)
			var rows []model.ConfigFile
			require.NoError(t, db.Unscoped().Where("id = ?", id).Find(&rows).Error)
			var versions []model.ConfigLayerVersion
			require.NoError(t, db.Where("config_file_id = ?", id).Find(&versions).Error)
			if scenario == "purge-wins" {
				require.Empty(t, rows)
				require.Empty(t, versions)
			} else {
				require.Len(t, rows, 1)
				require.Equal(t, scenario == "deleted-again", rows[0].DeletedAt.Valid)
				require.Len(t, versions, 1)
				require.Equal(t, "motd=first\n", versions[0].Content)
			}
		})
	}
}

func TestConfigTrashPurgeRollsBackWhenHistoryDeleteFails(t *testing.T) {
	db, id := deletedConfigWithHistory(t)
	failure := errors.New("无法删除历史")
	require.NoError(t, db.Callback().Delete().Before("gorm:delete").Register("fail_version_delete", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Model.(*model.ConfigLayerVersion); ok {
			tx.AddError(failure)
		}
	}))
	svc := NewConfigFileService(db)
	require.ErrorIs(t, svc.Purge(id), failure)
	require.NoError(t, svc.Restore(id))
	heads, err := svc.ListLayerHeads(id)
	require.NoError(t, err)
	require.Len(t, heads, 1)
	require.Error(t, svc.Purge(id))
}
