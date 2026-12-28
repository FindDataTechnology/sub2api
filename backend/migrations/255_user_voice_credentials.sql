-- 255: 用户语音合成凭证来源（火山引擎 BYOK / 萬星词元平台调度池）
--
-- 设计：
--   - 每个用户最多一行；没有行等价于默认 mode='platform'（平台调度池），
--     因此 Docker 新用户/存量用户无需任何迁移即可开箱可用。
--   - mode='platform' 只用平台上游池，不读取 api_key_encrypted；
--     mode='byok' 使用用户自己的火山引擎 Seed-TTS 3.0 Key 直连上游，0 费不扣平台。
--   - Key 只存 AES-256-GCM 密文（复用 TOTP encryption key 的 SecretEncryptor），
--     列表/回显只暴露脱敏字符串与 hash8 归因标签；明文绝不入库。
--   - 切回 platform 时保留已存 Key 以便用户随时切回；DELETE 才彻底清除。

CREATE TABLE IF NOT EXISTS user_voice_credentials (
    user_id           BIGINT       PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    provider          TEXT         NOT NULL DEFAULT 'volcengine',
    mode              TEXT         NOT NULL DEFAULT 'platform',
    api_key_encrypted TEXT         NOT NULL DEFAULT '',
    api_key_masked    TEXT         NOT NULL DEFAULT '',
    api_key_hash      TEXT         NOT NULL DEFAULT '',
    created_at        TIMESTAMPTZ  NOT NULL DEFAULT now(),
    updated_at        TIMESTAMPTZ  NOT NULL DEFAULT now()
);

ALTER TABLE user_voice_credentials
    DROP CONSTRAINT IF EXISTS user_voice_credentials_mode_check,
    ADD CONSTRAINT user_voice_credentials_mode_check
        CHECK (mode IN ('platform', 'byok'));

ALTER TABLE user_voice_credentials
    DROP CONSTRAINT IF EXISTS user_voice_credentials_provider_check,
    ADD CONSTRAINT user_voice_credentials_provider_check
        CHECK (provider IN ('volcengine'));