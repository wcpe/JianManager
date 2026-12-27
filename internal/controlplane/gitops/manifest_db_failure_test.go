package gitops

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCollectSecretReferencesFailsClosedOnDatabaseError(t *testing.T) {
	db := testDB(t)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	require.NoError(t, sqlDB.Close())
	refs, err := collectSecretReferences(db, "prod", []uint{1})
	require.Error(t, err)
	require.Nil(t, refs)
}
