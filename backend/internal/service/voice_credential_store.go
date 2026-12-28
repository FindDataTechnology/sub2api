package service

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"strings"
	"sync"
	"time"
)

// 用户语音合成凭证来源（火山引擎 BYOK / 萬星词元平台调度池）。
//
// 与 lanes_task_store.go 同一装配惯例：DB/加密器只在 cmd/server/wire_gen.go
// 可得，启动时通过包级 setter 注入。未注入时按 platform 默认路径处理；
// 存储查询报错则显式失败，避免「用户选了 BYOK 却被静默扣平台费」。
const (
	VoiceCredentialProviderVolcengine = "volcengine"

	VoiceCredentialModePlatform = "platform"
	VoiceCredentialModeBYOK     = "byok"
)

var (
	ErrVoiceCredentialStoreUnavailable = errors.New("voice credential store is not available")
	ErrVoiceCredentialNotConfigured    = errors.New("voice credential key is not configured")
	ErrVoiceCredentialInvalidMode      = errors.New("invalid voice credential mode")
	ErrVoiceCredentialInvalidKey       = errors.New("invalid voice credential api key")
)

// VoiceCredential 是用户语音凭证配置（api_key_encrypted 永不直接序列化给前端）。
type VoiceCredential struct {
	UserID          int64
	Provider        string
	Mode            string
	APIKeyEncrypted string
	APIKeyMasked    string
	APIKeyHash      string
	UpdatedAt       time.Time
}

// VoiceCredentialStore 抽象存储以便 lanes 单测注入内存桩；生产实现为 SQL。
type VoiceCredentialStore interface {
	Get(ctx context.Context, userID int64) (*VoiceCredential, error)
	SaveBYOK(ctx context.Context, userID int64, apiKey string) (*VoiceCredential, error)
	SetMode(ctx context.Context, userID int64, mode string) (*VoiceCredential, error)
	Delete(ctx context.Context, userID int64) error
	DecryptAPIKey(cred *VoiceCredential) (string, error)
}

var (
	voiceCredentialStoreMu sync.RWMutex
	voiceCredentialStore   VoiceCredentialStore
)

// SetVoiceCredentialStore 由装配层（cmd/server/wire_gen.go）在启动时注入一次。
func SetVoiceCredentialStore(s VoiceCredentialStore) {
	voiceCredentialStoreMu.Lock()
	voiceCredentialStore = s
	voiceCredentialStoreMu.Unlock()
}

// GetVoiceCredentialStore 返回当前装配的 store；未装配返回 nil。
func GetVoiceCredentialStore() VoiceCredentialStore {
	voiceCredentialStoreMu.RLock()
	s := voiceCredentialStore
	voiceCredentialStoreMu.RUnlock()
	return s
}

// IsVoiceBYOKActive 判断用户是否选择了 BYOK（mode=byok）。
// 即便 Key 尚未保存/解密失败也返回 true：由适配器给出明确的 400
// voice_credential_not_configured，而不是按平台默认路径去扣平台额度。
// 任何存储/解析错误都按 false 处理，由调用方走平台默认路径或自身错误面。
func IsVoiceBYOKActive(ctx context.Context, userID int64) bool {
	store := GetVoiceCredentialStore()
	if store == nil || userID <= 0 {
		return false
	}
	cred, err := store.Get(ctx, userID)
	if err != nil || cred == nil {
		return false
	}
	return cred.Mode == VoiceCredentialModeBYOK
}

// VoiceKeyHash 返回 API Key 的 8 位 hex 归因标签（同 websearch BYOK 的 byok:<hash8>）。
func VoiceKeyHash(apiKey string) string {
	sum := sha256.Sum256([]byte(apiKey))
	return hex.EncodeToString(sum[:4])
}

// VoiceKeyMasked 只保留首尾各 4 位用于回显；短 key 全部掩码。
func VoiceKeyMasked(apiKey string) string {
	key := strings.TrimSpace(apiKey)
	if len(key) <= 8 {
		return strings.Repeat("*", len(key))
	}
	return key[:4] + "****" + key[len(key)-4:]
}

// SQLVoiceCredentialStore 是 VoiceCredentialStore 的 Postgres 实现。
type SQLVoiceCredentialStore struct {
	db        *sql.DB
	encryptor SecretEncryptor
}

// NewSQLVoiceCredentialStore 构造 SQL 存储。db/encryptor 为 nil 时退化为不可用
// （保存/读取返回 ErrVoiceCredentialStoreUnavailable，而不是假装成功）。
func NewSQLVoiceCredentialStore(db *sql.DB, encryptor SecretEncryptor) *SQLVoiceCredentialStore {
	return &SQLVoiceCredentialStore{db: db, encryptor: encryptor}
}

func (s *SQLVoiceCredentialStore) available() bool {
	return s != nil && s.db != nil && s.encryptor != nil
}

const voiceCredentialColumns = `
	user_id, provider, mode, api_key_encrypted, api_key_masked, api_key_hash, updated_at`

func scanVoiceCredential(row interface{ Scan(dest ...any) error }) (*VoiceCredential, error) {
	var c VoiceCredential
	if err := row.Scan(
		&c.UserID, &c.Provider, &c.Mode, &c.APIKeyEncrypted,
		&c.APIKeyMasked, &c.APIKeyHash, &c.UpdatedAt,
	); err != nil {
		return nil, err
	}
	return &c, nil
}

func (s *SQLVoiceCredentialStore) Get(ctx context.Context, userID int64) (*VoiceCredential, error) {
	if !s.available() {
		return nil, ErrVoiceCredentialStoreUnavailable
	}
	if userID <= 0 {
		return nil, nil
	}
	cred, err := scanVoiceCredential(s.db.QueryRowContext(ctx,
		`SELECT `+voiceCredentialColumns+` FROM user_voice_credentials WHERE user_id = $1`, userID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return cred, nil
}

func (s *SQLVoiceCredentialStore) SaveBYOK(ctx context.Context, userID int64, apiKey string) (*VoiceCredential, error) {
	if !s.available() {
		return nil, ErrVoiceCredentialStoreUnavailable
	}
	if userID <= 0 {
		return nil, ErrVoiceCredentialInvalidKey
	}
	key := strings.TrimSpace(apiKey)
	if key == "" || len(key) > 1024 {
		return nil, ErrVoiceCredentialInvalidKey
	}
	encrypted, err := s.encryptor.Encrypt(key)
	if err != nil {
		return nil, err
	}
	masked := VoiceKeyMasked(key)
	hash := VoiceKeyHash(key)
	cred, err := scanVoiceCredential(s.db.QueryRowContext(ctx, `
		INSERT INTO user_voice_credentials
			(user_id, provider, mode, api_key_encrypted, api_key_masked, api_key_hash, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, now())
		ON CONFLICT (user_id) DO UPDATE SET
			provider = EXCLUDED.provider,
			mode = EXCLUDED.mode,
			api_key_encrypted = EXCLUDED.api_key_encrypted,
			api_key_masked = EXCLUDED.api_key_masked,
			api_key_hash = EXCLUDED.api_key_hash,
			updated_at = now()
		RETURNING `+voiceCredentialColumns,
		userID, VoiceCredentialProviderVolcengine, VoiceCredentialModeBYOK,
		encrypted, masked, hash))
	if err != nil {
		return nil, err
	}
	return cred, nil
}

func (s *SQLVoiceCredentialStore) SetMode(ctx context.Context, userID int64, mode string) (*VoiceCredential, error) {
	if !s.available() {
		return nil, ErrVoiceCredentialStoreUnavailable
	}
	if userID <= 0 {
		return nil, ErrVoiceCredentialInvalidMode
	}
	mode = strings.ToLower(strings.TrimSpace(mode))
	switch mode {
	case VoiceCredentialModePlatform:
		cred, err := scanVoiceCredential(s.db.QueryRowContext(ctx, `
			INSERT INTO user_voice_credentials (user_id, provider, mode, updated_at)
			VALUES ($1, $2, $3, now())
			ON CONFLICT (user_id) DO UPDATE SET
				mode = EXCLUDED.mode,
				updated_at = now()
			RETURNING `+voiceCredentialColumns,
			userID, VoiceCredentialProviderVolcengine, VoiceCredentialModePlatform))
		if err != nil {
			return nil, err
		}
		return cred, nil
	case VoiceCredentialModeBYOK:
		cred, err := scanVoiceCredential(s.db.QueryRowContext(ctx, `
			UPDATE user_voice_credentials
			SET mode = $2, updated_at = now()
			WHERE user_id = $1 AND api_key_encrypted <> ''
			RETURNING `+voiceCredentialColumns,
			userID, VoiceCredentialModeBYOK))
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrVoiceCredentialNotConfigured
		}
		if err != nil {
			return nil, err
		}
		return cred, nil
	default:
		return nil, ErrVoiceCredentialInvalidMode
	}
}

func (s *SQLVoiceCredentialStore) Delete(ctx context.Context, userID int64) error {
	if !s.available() {
		return ErrVoiceCredentialStoreUnavailable
	}
	if userID <= 0 {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM user_voice_credentials WHERE user_id = $1`, userID)
	return err
}

func (s *SQLVoiceCredentialStore) DecryptAPIKey(cred *VoiceCredential) (string, error) {
	if !s.available() {
		return "", ErrVoiceCredentialStoreUnavailable
	}
	if cred == nil || strings.TrimSpace(cred.APIKeyEncrypted) == "" {
		return "", ErrVoiceCredentialNotConfigured
	}
	plain, err := s.encryptor.Decrypt(cred.APIKeyEncrypted)
	if err != nil {
		return "", err
	}
	plain = strings.TrimSpace(plain)
	if plain == "" {
		return "", ErrVoiceCredentialNotConfigured
	}
	return plain, nil
}
