package lanes

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/stretchr/testify/require"
)

// 真机验收：用真实火山引擎 Seed-TTS 3.0 Key 走一遍 BYOK 适配器（含 JSONL 音频拼接）。
// 需显式开启，避免 CI 依赖外部服务与付费额度：
//
//	VOLC_TTS_LIVE_TEST=1 VOLC_TTS_KEY_FILE=/path/to/key go test ./internal/lanes -run TestVolcengineSeedTTS3BYOKLIVE -v
func TestVolcengineSeedTTS3BYOKLIVE(t *testing.T) {
	if os.Getenv("VOLC_TTS_LIVE_TEST") != "1" {
		t.Skip("set VOLC_TTS_LIVE_TEST=1 to run against the real Volcengine Seed-TTS 3.0 service")
	}
	keyFile := strings.TrimSpace(os.Getenv("VOLC_TTS_KEY_FILE"))
	if keyFile == "" {
		t.Skip("VOLC_TTS_KEY_FILE not set")
	}
	raw, err := os.ReadFile(keyFile)
	require.NoError(t, err)
	key := strings.TrimSpace(string(raw))
	require.NotEmpty(t, key)

	service.SetVoiceCredentialStore(&fakeVoiceCredentialStore{
		creds: map[int64]*service.VoiceCredential{7: {
			UserID: 7, Provider: service.VoiceCredentialProviderVolcengine,
			Mode: service.VoiceCredentialModeBYOK, APIKeyEncrypted: "enc",
			APIKeyMasked: service.VoiceKeyMasked(key), APIKeyHash: service.VoiceKeyHash(key),
		}},
		plain: map[int64]string{7: key},
	})
	t.Cleanup(func() { service.SetVoiceCredentialStore(nil) })

	app := &Lanes{adapters: map[string]LaneAdapter{LaneAudio: NewAudioAdapter()}}
	body, _ := json.Marshal(map[string]any{
		"input":           "你好，这是萬星词元语音 BYOK 真机验收。",
		"model":           "doubao-seed-tts-3.0",
		"voice":           "multi_female_zhixingnv_v3_uranus_bigtts",
		"response_format": "mp3",
		"instructions":    "自然、清晰",
	})
	w := serveAudio(t, app, "/v1/audio/speech", body, "application/json")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Greater(t, w.Body.Len(), 1000, "real TTS audio too short")
	require.Equal(t, "byok-volcengine", w.Header().Get("X-Voice-Source"))
	require.True(t, strings.HasPrefix(w.Body.String(), "ID3") || w.Body.Len() > 0)
	t.Logf("LIVE OK: %d bytes of audio, source=%s content-type=%s",
		w.Body.Len(), w.Header().Get("X-Voice-Source"), w.Header().Get("Content-Type"))
}
