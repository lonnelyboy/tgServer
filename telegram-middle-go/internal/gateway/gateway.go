// Gateway 网关服务装配：Options / New / Register / Start / Close / Presence 等对外 API。
// 对应 TS src/gateway/wsServer.ts 的 GatewayContext + src/api/app.ts 第 105~137 行的网关装配。
package gateway

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"telegram-cs-go/internal/domain"
	"telegram-cs-go/internal/media"
	"telegram-cs-go/internal/repo"
	"telegram-cs-go/internal/service"
)

// KillSwitch 全局紧急开关（开启后网关忽略入站事件，仅回 IGNORED / kill_switch）。
type KillSwitch interface {
	Enabled() bool
}

// Options 网关选项（对应 TS GatewayAppOptions + GatewayContext 的装配参数）。
type Options struct {
	Repo       repo.Repository
	Intake     *service.IntakeService
	Outbound   *service.OutboundService
	Media      media.Store // 可 nil
	TenantID   string      // 空 → "default"
	KillSwitch KillSwitch  // 可 nil
	Stats      *service.RuntimeStats
	APIToken   string           // 全局兜底 token，空 = 不启用兜底
	Bus        OutboundBus      // 可 nil
	Now        func() time.Time // nil → time.Now
	// PollInterval 兜底回查 outbox 的间隔；0 → 500ms（TS 默认），< 0 关闭 tick
	PollInterval time.Duration
	// PingInterval 服务端 WS ping 间隔；0 → 15s（TS 默认），< 0 关闭 ping
	PingInterval time.Duration
	// PongTimeout 多久收不到 pong 视为断开；0 → 45s（TS 默认）
	PongTimeout time.Duration
	Logger      *slog.Logger
}

// Gateway 网关实例（WS + HTTP 兜底 + 管理端网关账号路由）。
type Gateway struct {
	repo         repo.Repository
	intake       *service.IntakeService
	outbound     *service.OutboundService
	media        media.Store
	tenantID     string
	killSwitch   KillSwitch
	stats        *service.RuntimeStats
	auth         *AccountAuth
	presence     *Presence
	hub          *hub
	nowFn        func() time.Time
	pingInterval time.Duration
	pongTimeout  time.Duration
	logger       *slog.Logger
	upgrader     wsUpgrader

	mu        sync.Mutex
	conns     map[string]*wsConn
	allConns  map[*wsConn]struct{}
	cancelSub context.CancelFunc
	started   bool
	closed    bool
}

// New 创建网关（对应 TS app.ts 的网关装配段）。Repo / Intake / Outbound 必填。
func New(opts Options) (*Gateway, error) {
	if opts.Repo == nil {
		return nil, fmt.Errorf("gateway: repo 为空")
	}
	if opts.Intake == nil {
		return nil, fmt.Errorf("gateway: intake 为空")
	}
	if opts.Outbound == nil {
		return nil, fmt.Errorf("gateway: outbound 为空")
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	tenantID := opts.TenantID
	if tenantID == "" {
		tenantID = "default"
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	// 0 → TS 默认值；< 0 表示关闭（测试用）
	poll := opts.PollInterval
	switch {
	case poll == 0:
		poll = 500 * time.Millisecond
	case poll < 0:
		poll = 0
	}
	pingInterval := opts.PingInterval
	switch {
	case pingInterval == 0:
		pingInterval = 15 * time.Second
	case pingInterval < 0:
		pingInterval = 0
	}
	pongTimeout := opts.PongTimeout
	switch {
	case pongTimeout == 0:
		pongTimeout = 45 * time.Second
	case pongTimeout < 0:
		pongTimeout = 0
	}

	g := &Gateway{
		repo:         opts.Repo,
		intake:       opts.Intake,
		outbound:     opts.Outbound,
		media:        opts.Media,
		tenantID:     tenantID,
		killSwitch:   opts.KillSwitch,
		stats:        opts.Stats,
		auth:         NewAccountAuth(opts.Repo, &AccountAuthOptions{GlobalAPIToken: opts.APIToken}),
		presence:     NewPresence(&PresenceOptions{Now: nowFn}),
		nowFn:        nowFn,
		pingInterval: pingInterval,
		pongTimeout:  pongTimeout,
		logger:       logger,
		conns:        map[string]*wsConn{},
		allConns:     map[*wsConn]struct{}{},
	}
	g.upgrader.init()
	g.hub = newHub(&hubOptions{
		outbound: opts.Outbound,
		rep:      opts.Repo,
		bus:      opts.Bus,
		limit:    20,
		poll:     poll,
		onError: func(accountID string, err error) {
			g.presence.RecordError(accountID, err.Error())
		},
		logger: logger,
	})
	return g, nil
}

func (g *Gateway) now() time.Time { return g.nowFn() }

func (g *Gateway) nowMs() int64 { return g.nowFn().UnixMilli() }

func (g *Gateway) isoNow() string { return domain.FormatISO(g.now()) }

func (g *Gateway) logf(format string, args ...any) {
	if g.logger == nil {
		return
	}
	g.logger.Info("[gateway] " + fmt.Sprintf(format, args...))
}

// Register 注册网关全部路由：
//
//	GET  /v1/gateway/ws
//	POST /v1/gateway/{accountId}/hello
//	POST /v1/gateway/{accountId}/events
//	GET  /v1/gateway/{accountId}/outbound
//	POST /v1/gateway/{accountId}/outbound/{key}/ack
//	POST /v1/gateway/{accountId}/heartbeat
//	PUT  /v1/gateway/{accountId}/media/{key}
//	GET  /v1/gateway/{accountId}/media/{key}
//	GET  /v1/gateway/{accountId}/config
//	GET  /v1/admin/gateway/accounts
//	PUT  /v1/admin/gateway/accounts/{accountId}/token
//
// 鉴权：/v1/gateway* 自己做每账号 token；/v1/admin* 由 api 层中间件做 admin token 鉴权。
func (g *Gateway) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET "+WSPath, g.handleWS)
	g.registerHTTPRoutes(mux)
	g.registerAdminRoutes(mux)
}

// Start 启动 hub（兜底 tick、总线订阅）。ctx 结束或 Close 时停止订阅。
func (g *Gateway) Start(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	g.mu.Lock()
	if g.closed || g.started {
		g.mu.Unlock()
		return nil
	}
	g.started = true
	subCtx, cancel := context.WithCancel(ctx)
	g.cancelSub = cancel
	g.mu.Unlock()

	if err := g.hub.start(subCtx); err != nil {
		g.presence.RecordError("", err.Error())
		return err
	}
	return nil
}

// Close 关闭全部 WS（1001 server_shutdown）并停止 hub。幂等。
func (g *Gateway) Close() {
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		return
	}
	g.closed = true
	cancel := g.cancelSub
	g.cancelSub = nil
	g.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	g.closeAll(1001, "server_shutdown")
	g.hub.stop()
}

// Presence 返回在线状态表。
func (g *Gateway) Presence() *Presence { return g.presence }

// HasConnection 某账号当前是否有 WS 连接（hello 成功后计入）。
func (g *Gateway) HasConnection(accountID string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	_, ok := g.conns[accountID]
	return ok
}

// ConnectionCount 当前在线的（已 hello 的）WS 连接数。
func (g *Gateway) ConnectionCount() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.conns)
}

// processGatewayEvents 处理一批协议事件（WS event 帧与 HTTP POST /events 共用）：
// 内联 base64 图片先入媒体缓存 → 归一化为 InboundEvent → intake 按群串行处理。
// 对应 TS processGatewayEvents。
func (g *Gateway) processGatewayEvents(ctx context.Context, accountID string, events []GatewayEvent) []EventResult {
	results := make([]EventResult, 0, len(events))
	for _, ge := range events {
		if ge.AccountID != "" && ge.AccountID != accountID {
			results = append(results, EventResult{ChatID: ge.ChatID, MsgID: ge.MsgID, Action: "ERROR", Reason: "account_mismatch"})
			continue
		}
		if g.killSwitch != nil && g.killSwitch.Enabled() {
			g.stats.IncReceived()
			results = append(results, EventResult{ChatID: ge.ChatID, MsgID: ge.MsgID, Action: "IGNORED", Reason: "kill_switch"})
			continue
		}
		r, err := g.processOneEvent(ctx, accountID, ge)
		if err != nil {
			message := err.Error()
			g.presence.RecordError(accountID, message)
			results = append(results, EventResult{ChatID: ge.ChatID, MsgID: ge.MsgID, Action: "ERROR", Reason: sliceChars(message, 200)})
			continue
		}
		results = append(results, r)
	}
	if err := g.repo.TouchAccountEvent(ctx, accountID, g.now()); err != nil {
		// 记录失败不影响处理结果
	}
	g.presence.RecordEvent(accountID, len(events))
	return results
}

// processOneEvent 处理单条事件（媒体落缓存 → toInboundEvent → intake）。
func (g *Gateway) processOneEvent(ctx context.Context, accountID string, ge GatewayEvent) (EventResult, error) {
	// 内联图片（base64 随事件转发）→ 媒体缓存；超大图由转发端走 HTTP PUT .../media/:key 两步上传
	if g.media != nil && len(ge.Media) > 0 {
		for _, m := range ge.Media {
			if m.Base64 != "" {
				mime := m.Mime
				if mime == "" {
					mime = "image/jpeg"
				}
				if err := g.media.Put(ctx, m.Key, media.Item{Base64: m.Base64, Mime: mime}); err != nil {
					return EventResult{}, err
				}
			}
		}
	}
	ev := ToInboundEvent(accountID, g.tenantID, ge, g.nowMs())
	r, err := g.intake.Handle(ctx, ev)
	if err != nil {
		return EventResult{}, err
	}
	return ToEventResult(ge, r), nil
}
