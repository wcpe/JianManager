package service

import (
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// TestOAuthGrantRevocationMigratesLegacyRows 覆盖授权族列上线前的旧撤销表：
// 新增 session_id 必须是可空列，旧行按 user+client 维持撤销语义，启动迁移不得失败。
func TestOAuthGrantRevocationMigratesLegacyRows(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.Exec(`CREATE TABLE oauth_grant_revocations (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		user_id INTEGER NOT NULL,
		client_id varchar(64) NOT NULL,
		created_at datetime,
		updated_at datetime
	)`).Error)
	require.NoError(t, db.Exec(`INSERT INTO oauth_grant_revocations (user_id, client_id, created_at, updated_at)
		VALUES (7, 'legacy-client', CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)`).Error)

	require.NoError(t, db.AutoMigrate(&model.OAuthGrantRevocation{}))

	revoked, err := oauthGrantRevoked(db, 7, "legacy-client", "new-session")
	require.NoError(t, err)
	require.True(t, revoked, "旧版 user+client 级撤销记录迁移后仍必须生效")
	revoked, err = oauthGrantRevoked(db, 7, "other-client", "new-session")
	require.NoError(t, err)
	require.False(t, revoked)
}
