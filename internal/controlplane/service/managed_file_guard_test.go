package service

import (
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

func managedFileGuardDB(t *testing.T, migrate bool) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	if migrate {
		require.NoError(t, db.AutoMigrate(&model.GitOpsManagedFile{}))
	}
	if sqlDB, err := db.DB(); err == nil {
		t.Cleanup(func() { _ = sqlDB.Close() })
	}
	return db
}

func TestCheckManagedFileWriteBlocksOnlyClaimedPath(t *testing.T) {
	db := managedFileGuardDB(t, true)
	require.NoError(t, db.Create(&model.GitOpsManagedFile{InstanceID: 8, Path: "config/server.properties", Environment: "prod"}).Error)
	require.ErrorIs(t, CheckManagedFileWrite(db, 8, "config/server.properties"), ErrGitOpsManagedFile)
	require.NoError(t, CheckManagedFileWrite(db, 8, "server.properties"))
	require.NoError(t, CheckManagedFileWrite(db, 9, "config/server.properties"))
}

func TestCheckManagedFileRenameBlocksParentAndTargetMoves(t *testing.T) {
	db := managedFileGuardDB(t, true)
	require.NoError(t, db.Create(&model.GitOpsManagedFile{InstanceID: 8, Path: "config/server.properties", Environment: "prod"}).Error)
	require.ErrorIs(t, CheckManagedFileRename(db, 8, "config", "old-config"), ErrGitOpsManagedFile)
	require.ErrorIs(t, CheckManagedFileRename(db, 8, "other", "config/server.properties"), ErrGitOpsManagedFile)
	require.NoError(t, CheckManagedFileRename(db, 8, "other", "unmanaged"))
}

func TestOldDatabaseWithoutManagedTableKeepsLegacyWritesAvailable(t *testing.T) {
	db := managedFileGuardDB(t, false)
	require.NoError(t, CheckManagedFileWrite(db, 8, "config/server.properties"))
	require.NoError(t, CheckManagedFileTreeWrite(db, 8))
}
