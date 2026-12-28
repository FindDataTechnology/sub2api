package handler

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

// VoiceCredentialHandler 管理当前用户的语音合成（TTS）凭证来源：
//   - platform（默认）：萬星词元平台调度池，按现有语音计量扣平台余额/额度；
//   - byok：自带火山引擎 Seed-TTS 3.0 API Key，直连上游、0 费，不静默回退平台。
//
// 所有登录用户（含 Docker 新用户）均可通过 /api/v1/user/voice-credential 读写；
// 不依赖 .env 或管理员个性化配置。
type VoiceCredentialHandler struct{}

func NewVoiceCredentialHandler() *VoiceCredentialHandler {
	return &VoiceCredentialHandler{}
}

type voiceCredentialView struct {
	Mode          string  `json:"mode"`
	Provider      string  `json:"provider"`
	KeyConfigured bool    `json:"key_configured"`
	KeyMasked     string  `json:"key_masked,omitempty"`
	UpdatedAt     *string `json:"updated_at,omitempty"`
}

func buildVoiceCredentialView(cred *service.VoiceCredential) voiceCredentialView {
	view := voiceCredentialView{
		Mode:     service.VoiceCredentialModePlatform,
		Provider: service.VoiceCredentialProviderVolcengine,
	}
	if cred == nil {
		return view
	}
	if cred.Provider != "" {
		view.Provider = cred.Provider
	}
	if cred.Mode == service.VoiceCredentialModeBYOK || cred.Mode == service.VoiceCredentialModePlatform {
		view.Mode = cred.Mode
	}
	view.KeyConfigured = strings.TrimSpace(cred.APIKeyEncrypted) != ""
	if view.KeyConfigured {
		view.KeyMasked = cred.APIKeyMasked
	}
	if !cred.UpdatedAt.IsZero() {
		ts := cred.UpdatedAt.UTC().Format(time.RFC3339)
		view.UpdatedAt = &ts
	}
	return view
}

func voiceCredentialUserID(c *gin.Context) (int64, bool) {
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok || subject.UserID <= 0 {
		response.Unauthorized(c, "User not authenticated")
		return 0, false
	}
	return subject.UserID, true
}

func writeVoiceCredentialError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, service.ErrVoiceCredentialStoreUnavailable):
		response.Error(c, http.StatusServiceUnavailable, "语音凭证服务暂不可用，请稍后重试")
	case errors.Is(err, service.ErrVoiceCredentialNotConfigured):
		response.BadRequest(c, "请先填写并保存火山引擎 API Key，再切换到自带 Key")
	case errors.Is(err, service.ErrVoiceCredentialInvalidMode):
		response.BadRequest(c, "mode 只能是 platform 或 byok")
	case errors.Is(err, service.ErrVoiceCredentialInvalidKey):
		response.BadRequest(c, "请填写有效的火山引擎 API Key")
	default:
		logger.L().With(
			zap.String("component", "handler.voice_credential"),
		).Error("voice_credential_store_failed", zap.Error(err))
		response.Error(c, http.StatusInternalServerError, "语音凭证保存失败，请稍后重试")
	}
}

func voiceCredentialStore(c *gin.Context) (service.VoiceCredentialStore, bool) {
	store := service.GetVoiceCredentialStore()
	if store == nil {
		response.Error(c, http.StatusServiceUnavailable, "语音凭证服务尚未就绪，请稍后重试")
		return nil, false
	}
	return store, true
}

// Get GET /api/v1/user/voice-credential
func (h *VoiceCredentialHandler) Get(c *gin.Context) {
	userID, ok := voiceCredentialUserID(c)
	if !ok {
		return
	}
	store, ok := voiceCredentialStore(c)
	if !ok {
		return
	}
	cred, err := store.Get(c.Request.Context(), userID)
	if err != nil {
		writeVoiceCredentialError(c, err)
		return
	}
	response.Success(c, buildVoiceCredentialView(cred))
}

type updateVoiceCredentialRequest struct {
	Mode   string `json:"mode" binding:"required"`
	APIKey string `json:"api_key"`
}

// Update PUT /api/v1/user/voice-credential
//
//	{"mode":"platform"}                      → 切回萬星词元平台调度池（保留已存 Key）
//	{"mode":"byok","api_key":"<volc key>"}   → 保存 Key 并启用 BYOK
//	{"mode":"byok"}                          → 使用已保存 Key 启用 BYOK（未存 Key 时 400）
func (h *VoiceCredentialHandler) Update(c *gin.Context) {
	userID, ok := voiceCredentialUserID(c)
	if !ok {
		return
	}
	store, ok := voiceCredentialStore(c)
	if !ok {
		return
	}
	var req updateVoiceCredentialRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "请求体格式错误：需要 mode（platform|byok）与可选 api_key")
		return
	}
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	var (
		cred *service.VoiceCredential
		err  error
	)
	switch mode {
	case service.VoiceCredentialModePlatform:
		cred, err = store.SetMode(c.Request.Context(), userID, service.VoiceCredentialModePlatform)
	case service.VoiceCredentialModeBYOK:
		key := strings.TrimSpace(req.APIKey)
		if key != "" {
			cred, err = store.SaveBYOK(c.Request.Context(), userID, key)
		} else {
			cred, err = store.SetMode(c.Request.Context(), userID, service.VoiceCredentialModeBYOK)
		}
	default:
		err = service.ErrVoiceCredentialInvalidMode
	}
	if err != nil {
		writeVoiceCredentialError(c, err)
		return
	}
	response.Success(c, buildVoiceCredentialView(cred))
}

// Delete DELETE /api/v1/user/voice-credential
// 清除已保存的火山引擎 Key 并切回平台默认（platform）。
func (h *VoiceCredentialHandler) Delete(c *gin.Context) {
	userID, ok := voiceCredentialUserID(c)
	if !ok {
		return
	}
	store, ok := voiceCredentialStore(c)
	if !ok {
		return
	}
	if err := store.Delete(c.Request.Context(), userID); err != nil {
		writeVoiceCredentialError(c, err)
		return
	}
	response.Success(c, buildVoiceCredentialView(nil))
}
