// Package lanes 承载词元（ciyuan）自有三车道：rerank / websearch / audio。
//
// 谱系纪律（ADR-0024，台账 docs/sub2api-fork-patches §二）：车道代码全部新增
// 在本包，只增不改；上游唯一插入点 = routes/gateway.go apiKeyAuth 链上的一行
// 挂载（登记缝点「路由注册」）。车道不绑 chat 分组语义，故挂在组门
// （groupModelAllowlist / requireGroup*）之前，与 /v1/sub2api/billing 同位。
// 认证复用既有 apiKeyAuth 中间件：外部调用者拿词元 key 即用三车道。
package lanes

import (
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
)

// 车道错误面统一构造函数见 errors.go（tasks 3.4）：notImplemented /
// laneUpstreamUnavailable / laneBadRequest / laneUpstreamError /
// laneUpstreamHTTPError / laneUpstreamMisconfigured 三车道共用同一形状与判据。

// RegisterGatewayLanes 把三车道路由挂进已带 apiKeyAuth 的 /v1 组。
// group = routes/gateway.go 的 gateway 组（apiKeyAuth 已挂、组门之前）。
// app 可为 nil（未装配网关服务时退化为纯 501 骨架）；装配后服务链=
// 鉴权（组中间件）→ 计费准入 → 上游池取号 → 适配器位（3.x 接管）。
func RegisterGatewayLanes(group *gin.RouterGroup, app *Lanes) {
	serve := func(lane string) gin.HandlerFunc {
		return func(c *gin.Context) { serveLane(c, lane, app) }
	}
	group.POST("/rerank", serve(LaneRerank))
	group.POST("/search", serve(LaneWebsearch))
	group.POST("/audio/transcriptions", serve(LaneAudio))
	group.POST("/audio/speech", serve(LaneAudio))
	// 能力快照（ciyuan-capability-endpoint）：只读、不计费。命名空间化以避开上游
	// 未来新增的 /v1/* 端点，与 /v1/sub2api/billing 同构。
	group.GET("/ciyuan/capabilities", func(c *gin.Context) { ServeCapabilities(c, app) })
	// 任务车道（add-ciyuan-task-lane D1）：submit/poll 同形于 batch_image。
	// 挂在组门之前：任务本身不绑 chat 分组语义，真正的执行重放时才走完整组门。
	group.POST("/ciyuan/tasks", func(c *gin.Context) { serveTaskSubmit(c, app) })
	group.GET("/ciyuan/tasks/:id", func(c *gin.Context) { serveTaskGet(c, app) })
}

func serveTaskSubmit(c *gin.Context, app *Lanes) {
	if app == nil || app.Tasks == nil {
		taskUnavailable(c)
		return
	}
	app.Tasks.Submit(c)
}

func serveTaskGet(c *gin.Context, app *Lanes) {
	if app == nil || app.Tasks == nil {
		taskUnavailable(c)
		return
	}
	app.Tasks.Get(c)
}

func serveLane(c *gin.Context, lane string, app *Lanes) {
	if app == nil {
		notImplemented(c, lane)
		return
	}
	apiKey, ok := middleware.GetAPIKeyFromContext(c)
	if !ok {
		// 正常路径由 apiKeyAuth 中间件先拦（401）；此分支仅在中间件未装配
		// （如测试裸挂载）时出现，保持同一错误形状。
		laneUnauthorized(c, lane)
		return
	}
	// TTS BYOK（用户自选火山引擎 Key）：不占平台余额/上游池，跳过平台计费准入与池空拒绝；
	// 上游失败显式报错，不静默回退平台计费。
	voiceBYOK := lane == LaneAudio &&
		c.FullPath() == "/v1/audio/speech" &&
		service.IsVoiceBYOKActive(c.Request.Context(), apiKeyUserID(apiKey))
	if app.Meter != nil && app.Meter.billing != nil && !voiceBYOK {
		if err := app.Meter.CheckEligibility(c, apiKey); err != nil {
			laneBillingError(c, lane, err)
			return
		}
	}
	if app.Pool != nil {
		// 跨协议车道（audio）按平台集合归并取候选；其余车道等价于单平台。
		platforms := LanePlatforms(lane)
		var accounts []*service.Account
		var err error
		if len(platforms) > 1 {
			accounts, err = app.Pool.CandidatesForPlatforms(c.Request.Context(), platforms)
		} else {
			accounts, err = app.Pool.Candidates(c.Request.Context(), LanePlatform(lane))
		}
		if err != nil || len(accounts) == 0 {
			if voiceBYOK {
				// 池空/查询失败不影响 BYOK 直连；有候选账号时仍传入作为 0 费用量行锚点。
				if adapter := app.Adapter(lane); adapter != nil {
					adapter.Serve(c, apiKey, accounts, app.Pool, app.Meter)
					return
				}
			}
			laneUpstreamUnavailable(c, lane)
			return
		}
		if adapter := app.Adapter(lane); adapter != nil {
			adapter.Serve(c, apiKey, accounts, app.Pool, app.Meter)
			return
		}
	}
	if voiceBYOK {
		if adapter := app.Adapter(lane); adapter != nil {
			adapter.Serve(c, apiKey, nil, app.Pool, app.Meter)
			return
		}
	}
	notImplemented(c, lane)
}

// apiKeyUserID 兼容两种装配：线上 apiKeyAuth 同时填 UserID/User，单测裸桩可能只填 User.ID。
func apiKeyUserID(apiKey *service.APIKey) int64 {
	if apiKey == nil {
		return 0
	}
	if apiKey.UserID > 0 {
		return apiKey.UserID
	}
	if apiKey.User != nil {
		return apiKey.User.ID
	}
	return 0
}
