package testdb

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/controlplane/model"
)

func TestSnapshotsIsolateDataAndSchema(t *testing.T) {
	first := New(t)
	require.NoError(t, first.Create(&model.User{Username: "only-first"}).Error)
	require.NoError(t, first.Exec("CREATE TABLE local_only (id INTEGER)").Error)
	second := New(t)
	var count int64
	require.NoError(t, second.Model(&model.User{}).Where("username = ?", "only-first").Count(&count).Error)
	require.Zero(t, count)
	require.False(t, second.Migrator().HasTable("local_only"))
	require.True(t, first.Migrator().HasTable("local_only"))
	var mode string
	require.NoError(t, second.Raw("PRAGMA journal_mode").Scan(&mode).Error)
	require.Equal(t, "wal", mode)
}
