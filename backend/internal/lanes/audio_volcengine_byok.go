package lanes

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"go.uber.org/zap"
)

// 语音合成 BYOK（用户自带火山引擎 Seed-TTS 3.0 API Key）。
//
// 产品口径：用户可在 /api/v1/user/voice-credential 选择凭证来源：
//   - platform：萬星词元平台调度池（默认，按现有 TTS 计量扣平台额度）
//   - byok：用户自己的火山引擎 Key 直连 Seed-TTS 3.0 HTTP streaming，平台 0 费
//
// 硬约束：
//   - BYOK 失败显式报错，不静默回退平台池（避免用户以为用自己的 Key 却被扣平台费）。
//   - Key 明文只在内存中用于上游请求头，绝不入日志/响应/错误文本。
//   - 上游响应为 JSONL（ready/audio/alignment/final/error），按 event 解析并拼接音频。
const (
	volcSeedTTS3BaseURL      = "https://voice.cn-beijing.volces.com/api/v3/text-to-speech"
	volcSeedTTS3Model        = "doubao-seed-tts-3.0"
	volcSeedTTS3DefaultVoice = "multi_female_zhixingnv_v3_uranus_bigtts"
	volcSeedTTS3SampleRate   = 24000
	voiceBYOKMarker          = "byok:"
	voiceBYOKMaxAudioBytes   = 128 << 20
)

func loadVoiceCredentialForAPIKey(c *gin.Context, apiKey *service.APIKey) (*service.VoiceCredential, error) {
	store := service.GetVoiceCredentialStore()
	if store == nil {
		// 未装配存储（单测/未初始化）→ 走平台默认路径，不影响既有调用者。
		return nil, nil
	}
	userID := apiKeyUserID(apiKey)
	if userID <= 0 {
		return nil, nil
	}
	cred, err := store.Get(c.Request.Context(), userID)
	if err != nil {
		return nil, err
	}
	return cred, nil
}

func laneVoiceCredentialUnavailable(c *gin.Context) {
	writeLaneError(c, http.StatusServiceUnavailable, laneError{
		Type:    "voice_credential_store_error",
		Message: "voice credential store is temporarily unavailable; please retry later",
		Lane:    LaneAudio,
		Engine:  "volcengine",
	})
}

func laneVoiceBYOKNotConfigured(c *gin.Context) {
	writeLaneError(c, http.StatusBadRequest, laneError{
		Type:    "voice_credential_not_configured",
		Message: "voice credential mode is byok but no Volcengine API key is saved; save a key or switch back to platform",
		Lane:    LaneAudio,
		Engine:  "volcengine",
	})
}

// volcModelSupported 校验请求 model 是否可走 Seed-TTS 3.0。
// 留空默认 Seed-TTS 3.0；显式传了其它厂商/其它代模型则明确 400，不静默换模型。
func volcModelSupported(model string) bool {
	m := strings.ToLower(strings.TrimSpace(model))
	if m == "" {
		return true
	}
	return m == volcSeedTTS3Model || m == "seed-tts-3.0" || strings.Contains(m, "seed-tts-3")
}

func volcVoiceOrDefault(voice string) string {
	v := strings.TrimSpace(voice)
	if v == "" || strings.EqualFold(v, audioDefaultTTSVoice) || strings.HasPrefix(v, "FunAudioLLM/") {
		return volcSeedTTS3DefaultVoice
	}
	return v
}

// volcOutputFormat 把 OpenAI response_format 映射到 Seed-TTS 3.0 原生格式。
// wav 通过请求上游 pcm 后本地补 44 字节 RIFF/WAVE 头实现，兼容 VaaS 词元车道默认 wav。
func volcOutputFormat(raw string) (format, contentType string, wrapWAV, ok bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "mp3":
		return "mp3", "audio/mpeg", false, true
	case "pcm":
		return "pcm", "audio/pcm", false, true
	case "ogg_opus", "opus", "ogg":
		return "ogg_opus", "audio/ogg", false, true
	case "wav":
		return "pcm", "audio/wav", true, true
	default:
		return "", "", false, false
	}
}

// wrapPCMAsWAV 给 16-bit signed little-endian mono PCM 加 RIFF/WAVE 头。
func wrapPCMAsWAV(pcm []byte, sampleRate int) []byte {
	if sampleRate <= 0 {
		sampleRate = volcSeedTTS3SampleRate
	}
	const (
		channelCount  = 1
		bitsPerSample = 16
	)
	blockAlign := channelCount * bitsPerSample / 8
	byteRate := sampleRate * blockAlign
	dataLen := len(pcm)
	out := make([]byte, 44+dataLen)
	copy(out[0:4], "RIFF")
	binary.LittleEndian.PutUint32(out[4:8], uint32(36+dataLen))
	copy(out[8:12], "WAVE")
	copy(out[12:16], "fmt ")
	binary.LittleEndian.PutUint32(out[16:20], 16)
	binary.LittleEndian.PutUint16(out[20:22], 1) // PCM
	binary.LittleEndian.PutUint16(out[22:24], channelCount)
	binary.LittleEndian.PutUint32(out[24:28], uint32(sampleRate))
	binary.LittleEndian.PutUint32(out[28:32], uint32(byteRate))
	binary.LittleEndian.PutUint16(out[32:34], uint16(blockAlign))
	binary.LittleEndian.PutUint16(out[34:36], bitsPerSample)
	copy(out[36:40], "data")
	binary.LittleEndian.PutUint32(out[40:44], uint32(dataLen))
	copy(out[44:], pcm)
	return out
}

func toFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	default:
		return 0, false
	}
}

func clampFloat(v, lo, hi float64) float64 {
	return math.Max(lo, math.Min(hi, v))
}

func normalizeInstructions(v any) []string {
	var out []string
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s != "" {
			out = append(out, s)
		}
	}
	switch ins := v.(type) {
	case string:
		add(ins)
	case []string:
		for _, s := range ins {
			add(s)
		}
	case []any:
		for _, item := range ins {
			if s, ok := item.(string); ok {
				add(s)
			}
		}
	}
	return out
}

func buildVolcVoiceSettings(req map[string]any) map[string]any {
	settings := map[string]any{}
	applyOne := func(key string, value any) {
		switch key {
		case "speed":
			if n, ok := toFloat(value); ok {
				settings["speed"] = clampFloat(n, 0.5, 2.0)
			}
		case "volume":
			if n, ok := toFloat(value); ok {
				settings["volume"] = clampFloat(n, 0.5, 2.0)
			}
		case "pitch":
			if n, ok := toFloat(value); ok {
				settings["pitch"] = int(clampFloat(math.Round(n), -12, 12))
			}
		case "instructions":
			if ins := normalizeInstructions(value); len(ins) > 0 {
				settings["instructions"] = ins
			}
		}
	}
	if ws, ok := req["voice_settings"].(map[string]any); ok {
		for _, key := range []string{"speed", "volume", "pitch", "instructions"} {
			if v, exists := ws[key]; exists {
				applyOne(key, v)
			}
		}
	}
	// 顶层 OpenAI 风格字段仅在 voice_settings 未提供时补位，避免覆盖显式 voice_settings。
	for _, key := range []string{"speed", "volume", "pitch", "instructions"} {
		if _, exists := settings[key]; exists {
			continue
		}
		if v, exists := req[key]; exists {
			applyOne(key, v)
		}
	}
	return settings
}

type volcTTSStreamEvent struct {
	Event   string `json:"event"`
	Audio   string `json:"audio"`
	Code    any    `json:"code"`
	Message any    `json:"message"`
	Reason  any    `json:"reason"`
	Error   any    `json:"error"`
}

func (a *AudioAdapter) serveSpeechBYOK(
	c *gin.Context,
	apiKey *service.APIKey,
	cred *service.VoiceCredential,
	meter *Meter,
	started time.Time,
	req map[string]any,
	input string,
	accounts []*service.Account,
) {
	store := service.GetVoiceCredentialStore()
	if store == nil {
		laneVoiceCredentialUnavailable(c)
		return
	}
	userKey, err := store.DecryptAPIKey(cred)
	if err != nil {
		if errors.Is(err, service.ErrVoiceCredentialNotConfigured) {
			laneVoiceBYOKNotConfigured(c)
			return
		}
		logger.L().With(
			zap.String("component", "lanes.audio.byok"),
			zap.Int64("user_id", cred.UserID),
		).Warn("lanes.audio.byok_key_decrypt_failed", zap.Error(err))
		laneVoiceBYOKNotConfigured(c)
		return
	}

	modelRaw, _ := req["model"].(string)
	if !volcModelSupported(modelRaw) {
		laneBadRequest(c, LaneAudio, fmt.Sprintf(
			"model %q is not supported with Volcengine BYOK; use %q or leave model empty",
			strings.TrimSpace(modelRaw), volcSeedTTS3Model))
		return
	}
	voiceRaw, _ := req["voice"].(string)
	voice := volcVoiceOrDefault(voiceRaw)
	formatRaw, _ := req["response_format"].(string)
	format, contentType, wrapWAV, ok := volcOutputFormat(formatRaw)
	if !ok {
		laneBadRequest(c, LaneAudio, fmt.Sprintf(
			"response_format %q is not supported with Volcengine Seed-TTS 3.0 BYOK; supported: mp3, pcm, ogg_opus, wav",
			strings.TrimSpace(formatRaw)))
		return
	}
	sampleRate := volcSeedTTS3SampleRate
	if sr, ok := toFloat(req["sample_rate"]); ok && sr > 0 {
		sampleRate = int(sr)
	}

	body := map[string]any{
		"text":            input,
		"model_id":        volcSeedTTS3Model,
		"enable_subtitle": false,
		"output_format": map[string]any{
			"format":      format,
			"sample_rate": sampleRate,
		},
	}
	if settings := buildVolcVoiceSettings(req); len(settings) > 0 {
		body["voice_settings"] = settings
	}
	payload, err := json.Marshal(body)
	if err != nil {
		laneBadRequest(c, LaneAudio, "failed to serialize volcengine request")
		return
	}

	upstreamURL := strings.TrimRight(a.volcBaseURL, "/") + "/" + url.PathEscape(voice) + "/streaming"
	httpReq, err := http.NewRequestWithContext(c.Request.Context(), http.MethodPost, upstreamURL, bytes.NewReader(payload))
	if err != nil {
		laneUpstreamError(c, LaneAudio, 0)
		return
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("X-Api-Key", userKey)
	httpReq.Header.Set("X-Request-Id", uuid.NewString())

	client := a.volcClient
	if client == nil {
		client = &http.Client{Timeout: 300 * time.Second}
	}
	resp, err := client.Do(httpReq)
	if err != nil {
		// 不打印 err 里可能携带的请求细节/URL；只记用户维度与阶段。
		logger.L().With(
			zap.String("component", "lanes.audio.byok"),
			zap.Int64("user_id", cred.UserID),
		).Warn("lanes.audio.byok_upstream_request_failed")
		laneUpstreamError(c, LaneAudio, 0)
		return
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		switch resp.StatusCode {
		case http.StatusBadRequest, http.StatusNotFound, http.StatusUnprocessableEntity:
			laneBadRequest(c, LaneAudio, "volcengine seed-tts rejected the request (check model, voice, response_format and voice_settings)")
		case http.StatusUnauthorized, http.StatusForbidden:
			writeLaneError(c, http.StatusBadGateway, laneError{
				Type:    "voice_byok_auth_failed",
				Message: "volcengine rejected the saved API key; update your key or switch back to platform",
				Lane:    LaneAudio,
				Engine:  "volcengine",
			})
		case http.StatusPaymentRequired:
			writeLaneError(c, http.StatusBadGateway, laneError{
				Type:    "voice_byok_quota_exhausted",
				Message: "volcengine account quota/credit is exhausted for the saved API key",
				Lane:    LaneAudio,
				Engine:  "volcengine",
			})
		case http.StatusTooManyRequests:
			writeLaneError(c, http.StatusBadGateway, laneError{
				Type:    "voice_byok_rate_limited",
				Message: "volcengine rate-limited the request; retry later or switch back to platform",
				Lane:    LaneAudio,
				Engine:  "volcengine",
			})
		default:
			writeLaneError(c, http.StatusBadGateway, laneError{
				Type:    "voice_byok_upstream_error",
				Message: fmt.Sprintf("volcengine seed-tts upstream request failed (status %d)", resp.StatusCode),
				Lane:    LaneAudio,
				Engine:  "volcengine",
			})
		}
		return
	}

	var audio bytes.Buffer
	dec := json.NewDecoder(io.LimitReader(resp.Body, voiceBYOKMaxAudioBytes))
	sawAudio := false
	for {
		var ev volcTTSStreamEvent
		err := dec.Decode(&ev)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			logger.L().With(
				zap.String("component", "lanes.audio.byok"),
				zap.Int64("user_id", cred.UserID),
			).Warn("lanes.audio.byok_stream_parse_failed", zap.Error(err))
			writeLaneError(c, http.StatusBadGateway, laneError{
				Type:    "voice_byok_upstream_error",
				Message: "volcengine seed-tts returned a malformed stream",
				Lane:    LaneAudio,
				Engine:  "volcengine",
			})
			return
		}
		switch ev.Event {
		case "audio":
			chunk := strings.TrimSpace(ev.Audio)
			if chunk == "" {
				continue
			}
			decoded, err := base64.StdEncoding.DecodeString(chunk)
			if err != nil {
				writeLaneError(c, http.StatusBadGateway, laneError{
					Type:    "voice_byok_upstream_error",
					Message: "volcengine seed-tts returned invalid audio data",
					Lane:    LaneAudio,
					Engine:  "volcengine",
				})
				return
			}
			_, _ = audio.Write(decoded)
			sawAudio = true
		case "error":
			logger.L().With(
				zap.String("component", "lanes.audio.byok"),
				zap.Int64("user_id", cred.UserID),
				zap.String("event_code", firstN(fmt.Sprint(ev.Code), 64)),
				zap.String("event_message", firstN(fmt.Sprint(ev.Message), 200)),
			).Warn("lanes.audio.byok_stream_error_event")
			writeLaneError(c, http.StatusBadGateway, laneError{
				Type:    "voice_byok_upstream_error",
				Message: "volcengine seed-tts stream returned an error",
				Lane:    LaneAudio,
				Engine:  "volcengine",
			})
			return
		case "final":
			// final 事件只携带 usage/reason，不需要回传调用者。
		}
	}
	if !sawAudio || audio.Len() == 0 {
		writeLaneError(c, http.StatusBadGateway, laneError{
			Type:    "voice_byok_upstream_error",
			Message: "volcengine seed-tts returned no audio data",
			Lane:    LaneAudio,
			Engine:  "volcengine",
		})
		return
	}

	audioBytes := audio.Bytes()
	if wrapWAV {
		audioBytes = wrapPCMAsWAV(audioBytes, sampleRate)
	}
	c.Header("X-Voice-Source", "byok-volcengine")
	c.Data(http.StatusOK, contentType, audioBytes)

	if meter != nil {
		// 0 费用量归因：与 websearch BYOK 同形（UpstreamModel=byok:<hash8>），
		// 账号位锚定池首号（usage_logs.account_id NOT NULL+FK）；池空时无锚点可写，
		// 不阻塞 BYOK 成功响应（BYOK 本就不扣平台额度）。
		if len(accounts) == 0 || accounts[0] == nil {
			logger.L().With(
				zap.String("component", "lanes.audio.byok"),
				zap.Int64("user_id", cred.UserID),
			).Info("lanes.audio.byok_skip_usage_no_pool_account")
			return
		}
		hash := strings.TrimSpace(cred.APIKeyHash)
		if hash == "" {
			hash = service.VoiceKeyHash(userKey)
		}
		chars := utf8.RuneCountInString(input)
		meter.WriteUsage(c, apiKey, UsageInput{
			Lane:             LaneAudio,
			Model:            "audio:tts",
			UpstreamModel:    voiceBYOKMarker + hash,
			RequestID:        laneRequestID(c),
			Account:          accounts[0],
			Audio:            &service.AudioUsage{Mode: "tts", DurationOrUnits: float64(chars) / 1_000_000},
			Duration:         time.Since(started),
			UpstreamEndpoint: "/api/v3/text-to-speech/" + voice + "/streaming",
		})
	}
}
