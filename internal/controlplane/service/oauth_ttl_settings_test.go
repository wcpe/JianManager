package service

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// TestOAuthTTLSettings 三个 OAuth 有效期可经平台设置覆盖，只影响新签发，落库即时生效。
func TestOAuthTTLSettings(t *testing.T) {
	db := newApprovalTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.OAuthClient{}, &model.OAuthAuthorizationCode{}, &model.OAuthRefreshToken{}, &model.PlatformSetting{}))
	svc := NewOAuthService(db, "master-secret", "http://localhost:8080")
	settings := NewSettingsService(db, nil)
	require.NoError(t, settings.Update(map[string]string{
		SettingKeyOAuthAccessTTL:  "2h",
		SettingKeyOAuthRefreshTTL: "7h",
	}))

	svc.SetSettingsReader(settings)
	require.Equal(t, 2*time.Hour, svc.accessTokenTTL())
	require.Equal(t, 7*time.Hour, svc.refreshTokenTTL())
	require.Equal(t, OAuthAuthorizationCodeTTL, svc.authCodeTTL(), "未覆盖的授权码沿用默认 60s")

	// 未注入 settings 时回落常量默认。
	svc2 := NewOAuthService(db, "master-secret", "http://localhost:8080")
	require.Equal(t, OAuthAccessTokenTTL, svc2.accessTokenTTL())
}

// TestApprovalTTLSetting 审批票据有效期可经平台设置覆盖，写入非法值时回落 24h 默认。
func TestApprovalTTLSetting(t *testing.T) {
	db := newApprovalTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.PlatformSetting{}))
	svc := NewApprovalService(db)
	settings := NewSettingsService(db, nil)
	require.NoError(t, settings.Update(map[string]string{SettingKeyApprovalTicketTTL: "1h"}))

	svc.SetSettingsReader(settings)
	require.Equal(t, time.Hour, svc.ticketTTL())

	// 写非法值：validateSettingValue 拒绝。
	err := settings.Update(map[string]string{SettingKeyApprovalTicketTTL: "abc"})
	require.ErrorIs(t, err, ErrSettingValueInvalid)

	// nil settings 回落默认。
	require.Equal(t, ApprovalTTL, NewApprovalService(db).ticketTTL())
}

// TestTTLSettingsValidation 四个 TTL 键的值校验：正 duration 且 ≤365 天。
func TestTTLSettingsValidation(t *testing.T) {
	db := newApprovalTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.PlatformSetting{}))
	settings := NewSettingsService(db, nil)
	for _, key := range []string{SettingKeyOAuthAuthCodeTTL, SettingKeyOAuthAccessTTL, SettingKeyOAuthRefreshTTL, SettingKeyApprovalTicketTTL} {
		require.ErrorIs(t, settings.Update(map[string]string{key: "-1s"}), ErrSettingValueInvalid, key)
		require.ErrorIs(t, settings.Update(map[string]string{key: "0s"}), ErrSettingValueInvalid, key)
		require.ErrorIs(t, settings.Update(map[string]string{key: "9000h"}), ErrSettingValueInvalid, key) // 375 天 > 365 天
		require.NoError(t, settings.Update(map[string]string{key: "30m"}), key)
	}
}

var _ = gorm.ErrRecordNotFound
