//go:build dbtest

package service

import (
	"context"
	"database/sql"
	"encoding/base64"
	"os"
	"strings"
	"testing"
	"time"

	_ "github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

type testPrefixEncryptor struct{}

func (testPrefixEncryptor) Encrypt(plaintext string) (string, error) {
	return base64.StdEncoding.EncodeToString([]byte("enc:" + plaintext)), nil
}
func (testPrefixEncryptor) Decrypt(ciphertext string) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(ciphertext)
	if err != nil {
		return "", err
	}
	return strings.TrimPrefix(string(raw), "enc:"), nil
}

func openVoiceScratchDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := os.Getenv("VOICE_TEST_PG_DSN")
	if dsn == "" {
		dsn = os.Getenv("CIYUAN_TEST_PG_DSN")
	}
	if dsn == "" {
		t.Skip("VOICE_TEST_PG_DSN / CIYUAN_TEST_PG_DSN not set; skipping real-DB voice store test")
	}
	db, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = db.Exec(`DELETE FROM user_voice_credentials WHERE user_id = 7`)
		_ = db.Close()
	})
	require.NoError(t, db.Ping())
	_, err = db.Exec(`CREATE TABLE IF NOT EXISTS users (id BIGSERIAL PRIMARY KEY, email TEXT)`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO users (id, email) VALUES (7, 'voice-test@example.com') ON CONFLICT (id) DO NOTHING`)
	require.NoError(t, err)
	return db
}

func TestSQLVoiceCredentialStore_RoundTripAndModes(t *testing.T) {
	db := openVoiceScratchDB(t)
	store := NewSQLVoiceCredentialStore(db, testPrefixEncryptor{})
	ctx := context.Background()

	cred, err := store.Get(ctx, 7)
	require.NoError(t, err)
	require.Nil(t, cred, "无记录 = 平台默认")

	// 未保存 Key 不能切 BYOK。
	_, err = store.SetMode(ctx, 7, VoiceCredentialModeBYOK)
	require.ErrorIs(t, err, ErrVoiceCredentialNotConfigured)

	key := "user-volc-secret-key-123456"
	cred, err = store.SaveBYOK(ctx, 7, key)
	require.NoError(t, err)
	require.Equal(t, VoiceCredentialModeBYOK, cred.Mode)
	require.Equal(t, VoiceCredentialProviderVolcengine, cred.Provider)
	require.Equal(t, VoiceKeyMasked(key), cred.APIKeyMasked)
	require.Equal(t, VoiceKeyHash(key), cred.APIKeyHash)
	require.NotContains(t, cred.APIKeyEncrypted, key, "明文不得入库")
	require.True(t, cred.UpdatedAt.After(time.Now().Add(-time.Minute)))

	got, err := store.Get(ctx, 7)
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Equal(t, cred.APIKeyEncrypted, got.APIKeyEncrypted)
	plain, err := store.DecryptAPIKey(got)
	require.NoError(t, err)
	require.Equal(t, key, plain)

	// 切回平台保留 Key，再切回 BYOK 不需要重新填 Key。
	cred, err = store.SetMode(ctx, 7, VoiceCredentialModePlatform)
	require.NoError(t, err)
	require.Equal(t, VoiceCredentialModePlatform, cred.Mode)
	require.NotEmpty(t, cred.APIKeyEncrypted)
	cred, err = store.SetMode(ctx, 7, VoiceCredentialModeBYOK)
	require.NoError(t, err)
	require.Equal(t, VoiceCredentialModeBYOK, cred.Mode)

	// 覆盖保存新 Key。
	key2 := "user-volc-secret-key-new-987654"
	cred, err = store.SaveBYOK(ctx, 7, key2)
	require.NoError(t, err)
	require.Equal(t, VoiceKeyHash(key2), cred.APIKeyHash)
	require.NotEqual(t, VoiceKeyMasked(key), cred.APIKeyMasked)

	// 清除 Key = 平台默认。
	require.NoError(t, store.Delete(ctx, 7))
	got, err = store.Get(ctx, 7)
	require.NoError(t, err)
	require.Nil(t, got)
}
