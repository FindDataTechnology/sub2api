package lanes

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type fakeVoiceCredentialStore struct {
	creds map[int64]*service.VoiceCredential
	plain map[int64]string
}

func (f *fakeVoiceCredentialStore) Get(_ context.Context, userID int64) (*service.VoiceCredential, error) {
	c := f.creds[userID]
	if c == nil {
		return nil, nil
	}
	cp := *c
	return &cp, nil
}
func (f *fakeVoiceCredentialStore) SaveBYOK(_ context.Context, userID int64, apiKey string) (*service.VoiceCredential, error) {
	c := &service.VoiceCredential{
		UserID: userID, Provider: service.VoiceCredentialProviderVolcengine,
		Mode: service.VoiceCredentialModeBYOK, APIKeyEncrypted: "enc:" + apiKey,
		APIKeyMasked: service.VoiceKeyMasked(apiKey), APIKeyHash: service.VoiceKeyHash(apiKey),
		UpdatedAt: time.Now().UTC(),
	}
	f.creds[userID] = c
	f.plain[userID] = apiKey
	cp := *c
	return &cp, nil
}
func (f *fakeVoiceCredentialStore) SetMode(_ context.Context, userID int64, mode string) (*service.VoiceCredential, error) {
	c := f.creds[userID]
	if c == nil {
		if mode != service.VoiceCredentialModePlatform {
			return nil, service.ErrVoiceCredentialNotConfigured
		}
		c = &service.VoiceCredential{UserID: userID, Provider: service.VoiceCredentialProviderVolcengine}
		f.creds[userID] = c
	}
	c.Mode = mode
	cp := *c
	return &cp, nil
}
func (f *fakeVoiceCredentialStore) Delete(_ context.Context, userID int64) error {
	delete(f.creds, userID)
	delete(f.plain, userID)
	return nil
}
func (f *fakeVoiceCredentialStore) DecryptAPIKey(cred *service.VoiceCredential) (string, error) {
	if cred == nil {
		return "", service.ErrVoiceCredentialNotConfigured
	}
	key := f.plain[cred.UserID]
	if key == "" {
		return "", service.ErrVoiceCredentialNotConfigured
	}
	return key, nil
}

func newBYOKTestApp(platformUpstream *httptest.Server, recorded chan *service.OpenAIRecordUsageInput) *Lanes {
	lister := &fakeLaneAccountLister{accounts: []service.Account{
		{ID: 41, Platform: domain.PlatformOpenAINext, Status: service.StatusActive, Priority: 1,
			Credentials: map[string]any{"api_key": "sk-platform", "base_url": platformUpstream.URL}},
	}}
	meter := &Meter{recordUsage: func(_ context.Context, input *service.OpenAIRecordUsageInput) error {
		if recorded != nil {
			recorded <- input
		}
		return nil
	}}
	return &Lanes{
		Meter: meter,
		Pool:  NewPool(lister, nil),
		adapters: map[string]LaneAdapter{
			LaneAudio: NewAudioAdapter(),
		},
	}
}

func TestAudioLaneSpeechBYOKVolcengine(t *testing.T) {
	gin.SetMode(gin.TestMode)
	userKey := "volc-test-user-key-123456"
	store := &fakeVoiceCredentialStore{
		creds: map[int64]*service.VoiceCredential{7: {
			UserID: 7, Provider: service.VoiceCredentialProviderVolcengine,
			Mode: service.VoiceCredentialModeBYOK, APIKeyEncrypted: "enc",
			APIKeyMasked: service.VoiceKeyMasked(userKey), APIKeyHash: service.VoiceKeyHash(userKey),
			UpdatedAt: time.Now().UTC(),
		}},
		plain: map[int64]string{7: userKey},
	}
	service.SetVoiceCredentialStore(store)
	t.Cleanup(func() { service.SetVoiceCredentialStore(nil) })

	var gotPath, gotKey, gotRequestID string
	var gotBody map[string]any
	chunk1 := []byte("ID3-chunk1-")
	chunk2 := []byte("chunk2")
	volc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotKey = r.Header.Get("X-Api-Key")
		gotRequestID = r.Header.Get("X-Request-Id")
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(strings.Join([]string{
			`{"event":"ready"}`,
			`{"event":"audio","audio":"` + base64.StdEncoding.EncodeToString(chunk1) + `"}`,
			`{"event":"alignment","words":[]}`,
			`{"event":"audio","audio":"` + base64.StdEncoding.EncodeToString(chunk2) + `"}`,
			`{"event":"final","usage":{"text_words":2}}`,
		}, "\n")))
	}))
	t.Cleanup(volc.Close)

	platformHits := int32(0)
	platform := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&platformHits, 1)
		w.Header().Set("Content-Type", "audio/mpeg")
		_, _ = w.Write([]byte("platform-audio-should-not-be-used"))
	}))
	t.Cleanup(platform.Close)

	recorded := make(chan *service.OpenAIRecordUsageInput, 1)
	app := newBYOKTestApp(platform, recorded)
	adapter, ok := app.adapters[LaneAudio].(*AudioAdapter)
	require.True(t, ok)
	adapter.volcBaseURL = volc.URL

	body, _ := json.Marshal(map[string]any{
		"input":           "你好，测试语气",
		"model":           "doubao-seed-tts-3.0",
		"voice":           "multi_female_zhixingnv_v3_uranus_bigtts",
		"response_format": "mp3",
		"instructions":    "温柔一点",
		"speed":           1.2,
	})
	w := serveAudio(t, app, "/v1/audio/speech", body, "application/json")

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, append(append([]byte{}, chunk1...), chunk2...), w.Body.Bytes())
	require.Equal(t, "audio/mpeg", w.Header().Get("Content-Type"))
	require.Equal(t, "byok-volcengine", w.Header().Get("X-Voice-Source"))
	require.Equal(t, "/multi_female_zhixingnv_v3_uranus_bigtts/streaming", gotPath)
	require.Equal(t, userKey, gotKey)
	require.NotEmpty(t, gotRequestID)
	require.Equal(t, "doubao-seed-tts-3.0", gotBody["model_id"])
	require.Equal(t, "你好，测试语气", gotBody["text"])
	outputFormat, ok := gotBody["output_format"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "mp3", outputFormat["format"])
	settings, ok := gotBody["voice_settings"].(map[string]any)
	require.True(t, ok)
	require.InDelta(t, 1.2, settings["speed"], 1e-9)
	require.Equal(t, []any{"温柔一点"}, settings["instructions"])
	require.Equal(t, int32(0), atomic.LoadInt32(&platformHits), "BYOK 不应触达平台上游")

	select {
	case input := <-recorded:
		require.NotNil(t, input.Result.AudioUsage)
		require.Equal(t, "tts", input.Result.AudioUsage.Mode)
		require.True(t, strings.HasPrefix(input.Result.UpstreamModel, voiceBYOKMarker), input.Result.UpstreamModel)
		require.Equal(t, int64(41), input.Account.ID)
	case <-time.After(2 * time.Second):
		t.Fatal("BYOK usage was not recorded")
	}
}

func TestAudioLaneSpeechBYOKWorksWithoutPlatformPool(t *testing.T) {
	gin.SetMode(gin.TestMode)
	userKey := "volc-test-user-key-no-pool"
	service.SetVoiceCredentialStore(&fakeVoiceCredentialStore{
		creds: map[int64]*service.VoiceCredential{7: {
			UserID: 7, Mode: service.VoiceCredentialModeBYOK, APIKeyEncrypted: "enc",
		}},
		plain: map[int64]string{7: userKey},
	})
	t.Cleanup(func() { service.SetVoiceCredentialStore(nil) })

	volc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"event":"audio","audio":"` + base64.StdEncoding.EncodeToString([]byte("ok")) + `"}`))
	}))
	t.Cleanup(volc.Close)

	app := &Lanes{
		adapters: map[string]LaneAdapter{LaneAudio: NewAudioAdapter()},
	}
	adapter, ok := app.adapters[LaneAudio].(*AudioAdapter)
	require.True(t, ok)
	adapter.volcBaseURL = volc.URL
	recorded := make(chan *service.OpenAIRecordUsageInput, 1)
	app.Meter = &Meter{recordUsage: func(_ context.Context, input *service.OpenAIRecordUsageInput) error {
		recorded <- input
		return nil
	}}

	w := serveAudio(t, app, "/v1/audio/speech", []byte(`{"input":"hello"}`), "application/json")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, "ok", w.Body.String())
	select {
	case input := <-recorded:
		t.Fatalf("pool 空时不应写入无锚点用量行: %+v", input)
	case <-time.After(150 * time.Millisecond):
	}
}

func TestAudioLaneSpeechBYOKFailureDoesNotFallback(t *testing.T) {
	gin.SetMode(gin.TestMode)
	userKey := "volc-test-bad-key"
	service.SetVoiceCredentialStore(&fakeVoiceCredentialStore{
		creds: map[int64]*service.VoiceCredential{7: {
			UserID: 7, Mode: service.VoiceCredentialModeBYOK, APIKeyEncrypted: "enc",
		}},
		plain: map[int64]string{7: userKey},
	})
	t.Cleanup(func() { service.SetVoiceCredentialStore(nil) })

	volc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"message":"bad key"}}`))
	}))
	t.Cleanup(volc.Close)

	platformHits := int32(0)
	platform := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&platformHits, 1)
		w.Header().Set("Content-Type", "audio/mpeg")
		_, _ = w.Write([]byte("platform-fallback"))
	}))
	t.Cleanup(platform.Close)

	app := newBYOKTestApp(platform, nil)
	adapter, ok := app.adapters[LaneAudio].(*AudioAdapter)
	require.True(t, ok)
	adapter.volcBaseURL = volc.URL

	w := serveAudio(t, app, "/v1/audio/speech", []byte(`{"input":"hello","response_format":"mp3"}`), "application/json")
	require.Equal(t, http.StatusBadGateway, w.Code)
	require.Contains(t, w.Body.String(), `"voice_byok_auth_failed"`)
	require.NotContains(t, w.Body.String(), userKey)
	require.Equal(t, int32(0), atomic.LoadInt32(&platformHits), "BYOK 失败不得静默回退平台")
}

func TestAudioLaneSpeechBYOKMissingKeyAndUnsupportedModel(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service.SetVoiceCredentialStore(&fakeVoiceCredentialStore{
		creds: map[int64]*service.VoiceCredential{7: {
			UserID: 7, Mode: service.VoiceCredentialModeBYOK,
		}},
		plain: map[int64]string{},
	})
	t.Cleanup(func() { service.SetVoiceCredentialStore(nil) })

	app := &Lanes{adapters: map[string]LaneAdapter{LaneAudio: NewAudioAdapter()}}
	w := serveAudio(t, app, "/v1/audio/speech", []byte(`{"input":"hello"}`), "application/json")
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Contains(t, w.Body.String(), `"voice_credential_not_configured"`)

	// 有 key 但显式传了非 Seed-TTS 3.0 模型 → 400，不静默换模型。
	service.SetVoiceCredentialStore(&fakeVoiceCredentialStore{
		creds: map[int64]*service.VoiceCredential{7: {
			UserID: 7, Mode: service.VoiceCredentialModeBYOK, APIKeyEncrypted: "enc",
		}},
		plain: map[int64]string{7: "volc-key"},
	})
	w = serveAudio(t, app, "/v1/audio/speech", []byte(`{"input":"hello","model":"qwen3-tts-flash"}`), "application/json")
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Contains(t, w.Body.String(), "not supported with Volcengine BYOK")
}

func TestAudioLaneSpeechBYOKWavWrapsPCM(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service.SetVoiceCredentialStore(&fakeVoiceCredentialStore{
		creds: map[int64]*service.VoiceCredential{7: {
			UserID: 7, Mode: service.VoiceCredentialModeBYOK, APIKeyEncrypted: "enc",
		}},
		plain: map[int64]string{7: "volc-key"},
	})
	t.Cleanup(func() { service.SetVoiceCredentialStore(nil) })

	var gotFormat string
	pcm := []byte{0x01, 0x02, 0x03, 0x04}
	volc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		gotFormat, _ = body["output_format"].(map[string]any)["format"].(string)
		_, _ = w.Write([]byte(`{"event":"audio","audio":"` + base64.StdEncoding.EncodeToString(pcm) + `"}`))
	}))
	t.Cleanup(volc.Close)

	app := &Lanes{adapters: map[string]LaneAdapter{LaneAudio: NewAudioAdapter()}}
	adapter, ok := app.adapters[LaneAudio].(*AudioAdapter)
	require.True(t, ok)
	adapter.volcBaseURL = volc.URL
	w := serveAudio(t, app, "/v1/audio/speech", []byte(`{"input":"hello","response_format":"wav"}`), "application/json")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, "pcm", gotFormat)
	require.Equal(t, "audio/wav", w.Header().Get("Content-Type"))
	body := w.Body.Bytes()
	require.Len(t, body, 44+len(pcm))
	require.Equal(t, "RIFF", string(body[0:4]))
	require.Equal(t, "WAVE", string(body[8:12]))
	require.Equal(t, pcm, body[44:])
}
