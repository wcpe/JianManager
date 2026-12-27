package service

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/config"
)

// TestAuthTTLSettings jwt.access_ttl / jwt.refresh_ttl 可经平台设置覆盖，只影响新签发。
func TestAuthTTLSettings(t *testing.T) {
	db := newSettingsTestDB(t)
	settings := NewSettingsService(db, testConfig())
	svc := NewAuthService(db, config.JWTConfig{Secret: "s", AccessTTL: 15 * time.Minute, RefreshTTL: 168 * time.Hour})

	// 未注入 settings：回落 cfg 基线。
	require.Equal(t, 15*time.Minute, svc.accessTTL())
	require.Equal(t, 168*time.Hour, svc.refreshTTL())

	svc.SetSettingsReader(settings)
	require.NoError(t, settings.Update(map[string]string{
		SettingKeyJWTAccessTTL:  "30m",
		SettingKeyJWTRefreshTTL: "48h",
	}))
	require.Equal(t, 30*time.Minute, svc.accessTTL(), "DB 覆盖应压过 cfg 基线")
	require.Equal(t, 48*time.Hour, svc.refreshTTL())

	// Get() 视图：这两项可编辑且即时，且已不在 readOnly。
	view, err := settings.Get()
	require.NoError(t, err)
	for _, key := range []string{SettingKeyJWTAccessTTL, SettingKeyJWTRefreshTTL} {
		it, ok := findItem(view.Editable, key)
		require.True(t, ok, "可编辑视图缺 %s", key)
		require.True(t, it.Editable)
		require.True(t, it.Overridden)
		require.True(t, it.EffectiveImmediately)
		_, inReadOnly := findItem(view.ReadOnly, key)
		require.False(t, inReadOnly, "%s 不应再是只读项", key)
	}
}

// TestAuthTTLSettings_InvalidRejected 非法值（负/零/超 365 天/非 duration）整体拒绝。
func TestAuthTTLSettings_InvalidRejected(t *testing.T) {
	db := newSettingsTestDB(t)
	settings := NewSettingsService(db, testConfig())
	for _, key := range []string{SettingKeyJWTAccessTTL, SettingKeyJWTRefreshTTL} {
		for _, bad := range []string{"-1s", "0s", "9000h", "abc"} {
			require.ErrorIs(t, settings.Update(map[string]string{key: bad}), ErrSettingValueInvalid, "%s=%s", key, bad)
		}
	}
}

// TestDevModeNotWritable 开发模式只能经配置文件/环境变量开启，不可后台改——
// 写进 platform_settings 必须被拒绝（防运行时翻转绕过审批/探针门禁）。
func TestDevModeNotWritable(t *testing.T) {
	db := newSettingsTestDB(t)
	settings := NewSettingsService(db, testConfig())
	require.ErrorIs(t, settings.Update(map[string]string{"server.dev_mode": "true"}), ErrSettingKeyNotWritable)

	// 视图里只读展示，且不可编辑。
	view, err := settings.Get()
	require.NoError(t, err)
	it, ok := findItem(view.ReadOnly, "server.dev_mode")
	require.True(t, ok, "server.dev_mode 应作为只读项展示")
	require.False(t, it.Editable)
	_, inEditable := findItem(view.Editable, "server.dev_mode")
	require.False(t, inEditable, "server.dev_mode 不得出现在可编辑列表")
}
