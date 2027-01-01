package service

import (
	"crypto/rand"
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// randSecretB64 生成一把合法的 32 字节 base64 加密密钥（测试用）。
func randSecretB64(t *testing.T) string {
	t.Helper()
	b := make([]byte, keyEncSecretLen)
	_, err := rand.Read(b)
	require.NoError(t, err)
	return base64.StdEncoding.EncodeToString(b)
}

// keyEncFilePath 在临时数据根下拼出 etc/client-key-enc.key 路径。
func keyEncFilePath(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "etc", keyEncFileName)
}

func TestKeyEncryptor_RoundTrip(t *testing.T) {
	enc, src, err := ResolveKeyEncryptor(randSecretB64(t), false, "")
	require.NoError(t, err)
	require.Equal(t, KeyEncSourceEnv, src)
	require.NotNil(t, enc)

	plain := "jmck_abcdefg1234567890_round_trip"
	ct, err := enc.Encrypt(plain)
	require.NoError(t, err)
	require.NotEmpty(t, ct)
	// 密文不得是明文（已加密）。
	require.NotContains(t, ct, plain)

	// 每次加密 nonce 随机：同明文两次密文不同（语义安全）。
	ct2, err := enc.Encrypt(plain)
	require.NoError(t, err)
	require.NotEqual(t, ct, ct2)

	got, err := enc.Decrypt(ct)
	require.NoError(t, err)
	require.Equal(t, plain, got)
	got2, err := enc.Decrypt(ct2)
	require.NoError(t, err)
	require.Equal(t, plain, got2)
}

func TestKeyEncryptor_DecryptRejectsTampered(t *testing.T) {
	enc, _, err := ResolveKeyEncryptor(randSecretB64(t), false, "")
	require.NoError(t, err)

	ct, err := enc.Encrypt("jmck_secret")
	require.NoError(t, err)

	// 篡改密文（翻转最后一个 base64 字符）→ GCM 认证失败。
	raw, err := base64.StdEncoding.DecodeString(ct)
	require.NoError(t, err)
	raw[len(raw)-1] ^= 0xFF
	tampered := base64.StdEncoding.EncodeToString(raw)

	_, err = enc.Decrypt(tampered)
	require.Error(t, err)
}

func TestKeyEncryptor_DecryptWrongKeyFails(t *testing.T) {
	enc1, _, err := ResolveKeyEncryptor(randSecretB64(t), false, "")
	require.NoError(t, err)
	enc2, _, err := ResolveKeyEncryptor(randSecretB64(t), false, "")
	require.NoError(t, err)

	ct, err := enc1.Encrypt("jmck_secret")
	require.NoError(t, err)

	// 换一把密钥解不开（轮换 env 密钥后旧密文不可读，spec §6 风险）。
	_, err = enc2.Decrypt(ct)
	require.Error(t, err)
}

func TestResolveKeyEncryptor_DevFallbackWhenUnset(t *testing.T) {
	// dev_mode=true 且未注入 → 回退内置 dev 密钥，可用，不生成文件。
	enc, src, err := ResolveKeyEncryptor("", true, "")
	require.NoError(t, err)
	require.Equal(t, KeyEncSourceDev, src)
	require.NotNil(t, enc)

	ct, err := enc.Encrypt("jmck_dev")
	require.NoError(t, err)
	got, err := enc.Decrypt(ct)
	require.NoError(t, err)
	require.Equal(t, "jmck_dev", got)
}

func TestResolveKeyEncryptor_AutogenPersistsAndUsable(t *testing.T) {
	// 生产态未注入 → 自动生成并持久化，加密器可用。
	path := keyEncFilePath(t)
	enc, src, err := ResolveKeyEncryptor("", false, path)
	require.NoError(t, err)
	require.Equal(t, KeyEncSourceGenerated, src)
	require.NotNil(t, enc)

	// 文件已落盘，内容为可解析的 base64 密钥。
	// 注：0600 权限在 Windows 语义有限（Chmod 基本 no-op，见spec §6），不跨平台硬断言权限值。
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.NotEmpty(t, data)

	// 加密器可正常加解密（密钥可查看的基础）。
	ct, err := enc.Encrypt("jmck_autogen")
	require.NoError(t, err)
	got, err := enc.Decrypt(ct)
	require.NoError(t, err)
	require.Equal(t, "jmck_autogen", got)
}

func TestResolveKeyEncryptor_ExistingDataRequiresPersistedKey(t *testing.T) {
	path := keyEncFilePath(t)
	dev, src, devErr := ResolveKeyEncryptor("", true, path)
	require.NoError(t, devErr)
	require.Equal(t, KeyEncSourceDev, src)
	_, devErr = dev.Encrypt("legacy-dev-secret")
	require.NoError(t, devErr)

	enc, src, err := ResolveKeyEncryptorWithExistingData("", false, path, true)
	require.ErrorIs(t, err, ErrExistingEncryptedDataWithoutKey)
	require.Nil(t, enc)
	require.Empty(t, src)
	_, statErr := os.Stat(path)
	require.ErrorIs(t, statErr, os.ErrNotExist)
}

func TestResolveKeyEncryptor_ExistingDataUsesOriginalEnvironmentKey(t *testing.T) {
	path := keyEncFilePath(t)
	key := randSecretB64(t)
	first, _, err := ResolveKeyEncryptor(key, false, path)
	require.NoError(t, err)
	encrypted, err := first.Encrypt("fixture")
	require.NoError(t, err)
	restart, source, err := ResolveKeyEncryptorWithExistingData(key, false, path, true)
	require.NoError(t, err)
	require.Equal(t, KeyEncSourceEnv, source)
	value, err := restart.Decrypt(encrypted)
	require.NoError(t, err)
	require.Equal(t, "fixture", value)
	require.NoFileExists(t, path)
}

func TestResolveKeyEncryptor_ExistingDataReusesPersistedKey(t *testing.T) {
	path := keyEncFilePath(t)
	first, src, err := ResolveKeyEncryptor("", false, path)
	require.NoError(t, err)
	require.Equal(t, KeyEncSourceGenerated, src)
	require.NotNil(t, first)

	next, src, err := ResolveKeyEncryptorWithExistingData("", false, path, true)
	require.NoError(t, err)
	require.Equal(t, KeyEncSourceGenerated, src)
	ciphertext, err := first.Encrypt("existing-secret")
	require.NoError(t, err)
	plaintext, err := next.Decrypt(ciphertext)
	require.NoError(t, err)
	require.Equal(t, "existing-secret", plaintext)
}

func TestResolveKeyEncryptor_AutogenReuseAcrossRestart(t *testing.T) {
	// 同一 keyFilePath 两次解析 → 同一密钥（跨重启稳定）。
	path := keyEncFilePath(t)
	enc1, src1, err := ResolveKeyEncryptor("", false, path)
	require.NoError(t, err)
	require.Equal(t, KeyEncSourceGenerated, src1)

	enc2, src2, err := ResolveKeyEncryptor("", false, path)
	require.NoError(t, err)
	require.Equal(t, KeyEncSourceGenerated, src2)

	// 用第一次的加密器加密，第二次的能解密回明文（同一密钥）。
	ct, err := enc1.Encrypt("jmck_restart_stable")
	require.NoError(t, err)
	got, err := enc2.Decrypt(ct)
	require.NoError(t, err)
	require.Equal(t, "jmck_restart_stable", got)
}

func TestResolveKeyEncryptor_CorruptPersistedFileNeverOverwrites(t *testing.T) {
	// 已存在的持久化文件若损坏，绝不能自动覆盖成新密钥；否则存量 KeyEnc 会永久无法解密。
	path := keyEncFilePath(t)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte("broken-secret"), 0o600))

	enc, src, err := ResolveKeyEncryptor("", false, path)
	require.Error(t, err)
	require.Empty(t, src)
	require.Nil(t, enc)

	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, "broken-secret", string(data))
}

func TestResolveKeyEncryptor_EnvOverridesAutogen(t *testing.T) {
	// env 注入非空时优先于自动生成，且不生成/不写文件。
	path := keyEncFilePath(t)
	envSecret := randSecretB64(t)
	enc, src, err := ResolveKeyEncryptor(envSecret, false, path)
	require.NoError(t, err)
	require.Equal(t, KeyEncSourceEnv, src)
	require.NotNil(t, enc)

	// 文件不应被生成。
	_, statErr := os.Stat(path)
	require.True(t, os.IsNotExist(statErr))
}

func TestResolveKeyEncryptor_ChmodFailureStillPersists(t *testing.T) {
	// Linux 某些挂载盘允许写入但不支持 chmod；权限收紧失败不应导致密钥不可查看。
	old := chmodKeyFile
	chmodKeyFile = func(*os.File, os.FileMode) error { return os.ErrPermission }
	t.Cleanup(func() { chmodKeyFile = old })

	path := keyEncFilePath(t)
	enc, src, err := ResolveKeyEncryptor("", false, path)
	require.NoError(t, err)
	require.Equal(t, KeyEncSourceGenerated, src)
	require.NotNil(t, enc)

	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.NotEmpty(t, data)
}

func TestResolveKeyEncryptor_PersistFailureReturnsError(t *testing.T) {
	// 自动生成/持久化真实失败 → 返回错误给装配层记录原因，并由装配层降级不崩。
	// 构造一个父段为普通文件的路径，MkdirAll/ReadFile 均会失败。
	dir := t.TempDir()
	blocker := filepath.Join(dir, "blocker")
	require.NoError(t, os.WriteFile(blocker, []byte("x"), 0o644))
	badPath := filepath.Join(blocker, "etc", keyEncFileName)

	enc, src, err := ResolveKeyEncryptor("", false, badPath)
	require.Error(t, err)
	require.Nil(t, enc)
	require.Empty(t, src)
}

func TestResolveKeyEncryptor_InvalidSecretRejected(t *testing.T) {
	// 注入了非法密钥（非 base64 / 长度不对）→ 报错（想用却配错，快失败让运维修正）。
	_, _, err := ResolveKeyEncryptor("not-base64-!!!", false, "")
	require.Error(t, err)

	// 长度不足 32 字节也拒绝。
	short := base64.StdEncoding.EncodeToString([]byte("too-short"))
	_, _, err = ResolveKeyEncryptor(short, false, "")
	require.Error(t, err)
	require.ErrorIs(t, err, ErrInvalidKeyEncSecret)
}

func TestKeyEncryptor_NilSafe(t *testing.T) {
	// nil encryptor 表示「未配置」：Encrypt 返回空串无错（调用方据此不写 KeyEnc），Decrypt 报未配置。
	var enc *KeyEncryptor
	ct, err := enc.Encrypt("x")
	require.NoError(t, err)
	require.Empty(t, ct)

	_, err = enc.Decrypt("anything")
	require.ErrorIs(t, err, ErrKeyEncNotConfigured)
}

func TestDevKeyEncSecret_IsValidBase64Len(t *testing.T) {
	// 内置 dev 密钥常量必须是合法的 32 字节 base64（否则 dev 回退会崩）。
	raw, err := base64.StdEncoding.DecodeString(DevKeyEncSecretBase64)
	require.NoError(t, err)
	require.Len(t, raw, keyEncSecretLen)
}

func TestProductionRejectsDevelopmentKey(t *testing.T) {
	file := filepath.Join(t.TempDir(), "key")
	require.NoError(t, os.WriteFile(file, []byte(DevKeyEncSecretBase64), 0600))
	for _, existing := range []bool{false, true} {
		for _, source := range []string{"", DevKeyEncSecretBase64, DevKeyEncSecretBase64[:10] + "\n" + DevKeyEncSecretBase64[10:]} {
			enc, _, err := ResolveKeyEncryptorWithExistingData(source, false, file, existing)
			require.ErrorIs(t, err, ErrInvalidKeyEncSecret)
			require.Nil(t, enc)
		}
	}
}
