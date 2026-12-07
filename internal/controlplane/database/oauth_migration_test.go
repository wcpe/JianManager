package database

import (
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// TestMigrateOAuthGrantRevocationFamilies 覆盖授权族列上线前的升级路径：
// 旧 user+client 级撤销必须精确落到当时已存在的授权链，不能变成永久拉黑重新授权。
func TestMigrateOAuthGrantRevocationFamilies(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.Exec(`CREATE TABLE oauth_authorization_codes (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		code varchar(128) NOT NULL,
		client_id varchar(64) NOT NULL,
		user_id INTEGER NOT NULL,
		redirect_uri varchar(512) NOT NULL,
		code_challenge varchar(128),
		code_challenge_method varchar(16),
		scope varchar(255),
		resource varchar(255),
		expires_at datetime NOT NULL,
		used numeric NOT NULL DEFAULT false,
		created_at datetime
	)`).Error)
	require.NoError(t, db.Exec(`CREATE TABLE oauth_refresh_tokens (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		token_hash varchar(64) NOT NULL,
		client_id varchar(64) NOT NULL,
		user_id INTEGER NOT NULL,
		scope varchar(255),
		resource varchar(255),
		expires_at datetime NOT NULL,
		revoked numeric NOT NULL DEFAULT false,
		created_at datetime,
		replaced_by INTEGER
	)`).Error)
	require.NoError(t, db.Exec(`CREATE TABLE oauth_grant_revocations (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		user_id INTEGER NOT NULL,
		client_id varchar(64) NOT NULL,
		created_at datetime,
		updated_at datetime
	)`).Error)
	expires := time.Now().Add(time.Hour)
	require.NoError(t, db.Exec(`INSERT INTO oauth_authorization_codes
		(code, client_id, user_id, redirect_uri, scope, resource, expires_at, used, created_at)
		VALUES ('legacy-code', 'client-a', 7, 'myapp://callback', 'mcp:read', 'resource', ?, false, CURRENT_TIMESTAMP)`, expires).Error)
	require.NoError(t, db.Exec(`INSERT INTO oauth_refresh_tokens
		(token_hash, client_id, user_id, scope, resource, expires_at, revoked, created_at)
		VALUES ('legacy-hash', 'client-a', 7, 'mcp:read', 'resource', ?, false, CURRENT_TIMESTAMP)`, expires).Error)
	require.NoError(t, db.Exec(`CREATE UNIQUE INDEX idx_oauth_grant_revocation_user_client
		ON oauth_grant_revocations (user_id, client_id)`).Error)
	require.NoError(t, db.Exec(`INSERT INTO oauth_grant_revocations (user_id, client_id, created_at, updated_at)
		VALUES (7, 'client-a', CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)`).Error)

	require.NoError(t, db.AutoMigrate(&model.OAuthAuthorizationCode{}, &model.OAuthRefreshToken{}, &model.OAuthGrantRevocation{}))
	require.NoError(t, migrateOAuthGrantRevocationFamilies(db))
	require.NoError(t, migrateOAuthGrantRevocationFamilies(db), "迁移必须可随每次启动幂等重跑")

	var code model.OAuthAuthorizationCode
	require.NoError(t, db.Where("code = ?", "legacy-code").First(&code).Error)
	require.NotEmpty(t, code.SessionID, "遗留授权码必须回填授权族")
	var refresh model.OAuthRefreshToken
	require.NoError(t, db.Where("token_hash = ?", "legacy-hash").First(&refresh).Error)
	require.NotEmpty(t, refresh.SessionID, "遗留刷新令牌必须回填授权族")

	var broad int64
	require.NoError(t, db.Model(&model.OAuthGrantRevocation{}).
		Where("user_id = ? AND client_id = ? AND (session_id IS NULL OR session_id = '')", 7, "client-a").
		Count(&broad).Error)
	require.Zero(t, broad, "旧 user+client 级撤销不得保留为永久黑名单")

	var revokedSessions []string
	require.NoError(t, db.Model(&model.OAuthGrantRevocation{}).
		Where("user_id = ? AND client_id = ?", 7, "client-a").
		Pluck("session_id", &revokedSessions).Error)
	require.ElementsMatch(t, []string{code.SessionID, refresh.SessionID}, revokedSessions,
		"撤销必须覆盖迁移时已存在的授权码族与刷新链")

	var unrelated int64
	require.NoError(t, db.Model(&model.OAuthGrantRevocation{}).
		Where("user_id = ? AND client_id = ? AND session_id = ?", 7, "client-a", "new-authorization-session").
		Count(&unrelated).Error)
	require.Zero(t, unrelated, "迁移不得阻断同一客户端后续重新授权的新授权族")

	var oldIndex int64
	require.NoError(t, db.Raw(`SELECT COUNT(*) FROM sqlite_master
		WHERE type = 'index' AND name = 'idx_oauth_grant_revocation_user_client'`).Scan(&oldIndex).Error)
	require.Zero(t, oldIndex, "旧 user+client 唯一索引必须退役，否则族级撤销无法写入多行")
}
