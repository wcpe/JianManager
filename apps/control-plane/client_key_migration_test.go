package main

import (
	"crypto/rand"
	"encoding/base64"
	"path/filepath"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/service"
)

func credentialTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "test.db")), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { pool.Close() })
	require.NoError(t, db.AutoMigrate(&model.ArtifactStorageChannel{}, &model.ClientPullKey{}, &model.AssistantProvider{}, &model.AssistantMCPConnection{}))
	return db
}

func testProductionKey(t *testing.T) (string, *service.KeyEncryptor) {
	t.Helper()
	raw := make([]byte, 32)
	_, err := rand.Read(raw)
	require.NoError(t, err)
	key := base64.StdEncoding.EncodeToString(raw)
	enc, _, err := service.ResolveKeyEncryptor(key, false, "")
	require.NoError(t, err)
	return key, enc
}

func TestCredentialUpgradeFromDev(t *testing.T) {
	for _, col := range credentialColumns {
		t.Run(col.name, func(t *testing.T) {
			db := credentialTestDB(t)
			has, err := hasExistingClientKeyCiphertexts(db)
			require.NoError(t, err)
			require.False(t, has)
			key, target := testProductionKey(t)
			dev, _, err := service.ResolveKeyEncryptor("", true, "")
			require.NoError(t, err)
			old, err := dev.Encrypt("old data")
			require.NoError(t, err)
			// 创建与目标列对应的实际模型行，保留其它列的非空约束和默认值。
			row := map[string]any{"access_key_enc": &model.ArtifactStorageChannel{}, "secret_key_enc": &model.ArtifactStorageChannel{}, "key_enc": &model.ClientPullKey{}, "credential_enc": &model.AssistantProvider{}, "auth_enc": &model.AssistantMCPConnection{}}[col.name]
			require.NoError(t, db.Create(row).Error)
			require.NoError(t, db.Model(row).UpdateColumn(col.name, old).Error)
			has, err = hasExistingClientKeyCiphertexts(db)
			require.NoError(t, err)
			require.True(t, has)
			require.Error(t, validateClientKeyCiphertexts(db, target))
			require.NoError(t, validateClientKeyCiphertexts(db, dev))
			n, err := migrateDevCredentials(db, key, false)
			require.NoError(t, err)
			require.Equal(t, 1, n)
			require.NoError(t, validateClientKeyCiphertexts(db, dev))
			n, err = migrateDevCredentials(db, key, true)
			require.NoError(t, err)
			require.Equal(t, 1, n)
			n, err = migrateDevCredentials(db, key, true)
			require.NoError(t, err)
			require.Zero(t, n)
			restart, _, err := service.ResolveKeyEncryptorWithExistingData(key, false, filepath.Join(t.TempDir(), "absent"), true)
			require.NoError(t, err)
			require.NoError(t, validateClientKeyCiphertexts(db, restart))
			var saved []string
			require.NoError(t, db.Model(col.model).Pluck(col.name, &saved).Error)
			require.Len(t, saved, 1)
			value, err := restart.Decrypt(saved[0])
			require.NoError(t, err)
			require.Equal(t, "old data", value)
		})
	}
}

func TestMixedCredentialsRollback(t *testing.T) {
	db := credentialTestDB(t)
	dev, _, err := service.ResolveKeyEncryptor("", true, "")
	require.NoError(t, err)
	old, err := dev.Encrypt("prior")
	require.NoError(t, err)
	require.NoError(t, db.Create(&model.ClientPullKey{KeyEnc: old}).Error)
	_, other := testProductionKey(t)
	unknown, err := other.Encrypt("unrelated")
	require.NoError(t, err)
	require.NoError(t, db.Create(&model.AssistantMCPConnection{AuthEnc: unknown}).Error)
	key, _ := testProductionKey(t)
	for _, k := range []string{"", service.DevKeyEncSecretBase64, key} {
		_, err := migrateDevCredentials(db, k, true)
		require.Error(t, err)
		require.NotContains(t, err.Error(), unknown)
		var stored model.ClientPullKey
		require.NoError(t, db.First(&stored).Error)
		require.Equal(t, old, stored.KeyEnc)
	}
}
