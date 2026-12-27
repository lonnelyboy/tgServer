// Package api HTTP 入口（对应 TS src/api/app.ts）：路由注册、鉴权中间件、统一错误格式。
//
// 路由分组：
//   - GET /v1/health 公开
//   - /admin、/admin/* 管理后台前端静态页面（公开，不走 API_TOKEN；docs/05 §6）
//   - POST /v1/admin/login 公开；其余 /v1/admin* 需要有效会话 cookie 或 ADMIN_TOKEN（docs/05 §5.2）
//   - /v1/gateway* 跳过（网关自己做每账号 token 鉴权）
//   - 其余（旧兼容接口）需要全局 API_TOKEN
package api

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"telegram-cs-go/internal/media"
	"telegram-cs-go/internal/repo"
	"telegram-cs-go/internal/scenario"
	"telegram-cs-go/internal/service"
	"telegram-cs-go/internal/web"
)

// KillSwitch 全局紧急开关（开启后网关/入站忽略事件，仅记日志）。
type KillSwitch struct {
	enabled atomic.Bool
}

func (k *KillSwitch) Enabled() bool { return k.enabled.Load() }
func (k *KillSwitch) Set(v bool)    { k.enabled.Store(v) }

// AccountPresence 账号的网关在线状态（由主线提供适配器实现 PresenceSource）。
type AccountPresence struct {
	Online          bool
	Connected       bool
	Transport       string
	ClientVersion   string
	LastError       string
	LastHeartbeatAt *time.Time
}

// PresenceSource 网关在线状态来源：/v1/admin/accounts 与 /v1/admin/overview 用它填充
// online / connected / transport / client_version / last_error / last_heartbeat_at。
type PresenceSource interface {
	AccountPresence(accountID string) AccountPresence
}

// Deps api 依赖。随里程碑推进逐步补充（repo / services / gateway / media …）。
type Deps struct {
	Pack       *scenario.ScenarioPack
	AdminToken string
	APIToken   string
	KillSwitch *KillSwitch
	Logger     *slog.Logger

	// 管理后台会话（docs/05 §5.2）：
	//   SessionSecret 空 → 用 sha256(ADMIN_TOKEN + ":session") 作为 HMAC 密钥。
	//   CookieSecure true → 会话 cookie 始终加 Secure（HTTPS 请求自动加，无需配置）。
	SessionSecret string
	CookieSecure  bool

	// Presence 网关在线状态来源；nil → 按离线处理。
	Presence PresenceSource

	// Web 管理后台前端 handler（挂在 /admin 与 /admin/ 下）。nil → 使用内嵌 internal/web/dist。
	// 主线接线：Web: web.Handler(cfg.WebDir)（WEB_DIR 非空时用外部目录覆盖内嵌产物）。
	Web http.Handler

	// Mount 额外路由挂载（主线用它挂 /v1/gateway/* 与 /v1/admin/gateway/*）；
	// 在 routes() 里于 catch-all 404 之前依次调用。
	Mount []func(mux *http.ServeMux)

	// 业务服务（M2 起）：旧 HTTP 路由与管理设置接口复用同一批 service。
	Repo      repo.Repository
	Settings  *service.SettingsService
	Intake    *service.IntakeService
	Outbound  *service.OutboundService
	Scheduler *service.SchedulerService
	Media     media.Store
	LiveFeed  *service.LiveFeed
	Stats     *service.RuntimeStats
	// Now 时钟（测试注入）；nil → time.Now。
	Now func() time.Time
}

// Server 实现 http.Handler：中间件（recover → 鉴权 → mux）。
type Server struct {
	deps         Deps
	logger       *slog.Logger
	mux          *http.ServeMux
	loginLimiter *loginLimiter
	adminLive    *adminLiveHub
}

// New 构建 HTTP handler。
func New(deps Deps) *Server {
	if deps.KillSwitch == nil {
		deps.KillSwitch = &KillSwitch{}
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	s := &Server{
		deps:         deps,
		logger:       logger,
		mux:          http.NewServeMux(),
		loginLimiter: newLoginLimiter(),
		adminLive:    newAdminLiveHub(),
	}
	if deps.Repo != nil {
		deps.Repo.SubscribeAdminInvalidate(func(kind string, chatID int64) {
			s.adminLive.Broadcast(kind, chatID)
		})
	}
	if deps.LiveFeed != nil {
		deps.LiveFeed.Subscribe(func(msg service.LiveMessage) {
			s.adminLive.BroadcastMessage(msg)
		})
	}
	s.routes()
	return s
}

// Routes 暴露 mux 便于后续里程碑/测试追加路由（不直接暴露给调用方使用）。
func (s *Server) routes() {
	s.mux.HandleFunc("GET /v1/health", s.handleHealth)
	s.registerLegacyRoutes()
	s.registerAdminRoutes()
	s.registerAdminV2Routes()
	// 管理后台前端静态页面（公开，不走 API_TOKEN）。
	webHandler := s.deps.Web
	if webHandler == nil {
		webHandler = web.Handler("")
	}
	s.mux.Handle("/admin", webHandler)
	s.mux.Handle("/admin/", webHandler)
	// 主线挂载的额外路由（/v1/gateway/*、/v1/admin/gateway/*），必须在 catch-all 之前。
	for _, mount := range s.deps.Mount {
		if mount != nil {
			mount(s.mux)
		}
	}
	// 未匹配路由统一 JSON 404（Fastify 默认是 JSON，Go 默认是纯文本）。
	s.mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "not_found", fmt.Sprintf("Route %s:%s not found", r.Method, r.URL.Path))
	})
}

// authKind 请求的鉴权方式（存入 request context，供 /v1/admin/me 与审计 actor 使用）。
type authKind string

const (
	authKindNone   authKind = ""
	authKindToken  authKind = "token"  // x-admin-token / Authorization: Bearer ADMIN_TOKEN
	authKindCookie authKind = "cookie" // admin_session 签名 cookie
	authKindOpen   authKind = "open"   // 未配置 ADMIN_TOKEN/ADMIN_SESSION_SECRET，仅本机来源放行
)

type authKindKey struct{}

func authKindFrom(ctx context.Context) authKind {
	if k, ok := ctx.Value(authKindKey{}).(authKind); ok {
		return k
	}
	return authKindNone
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	defer func() {
		if rec := recover(); rec != nil {
			s.logger.Error("panic in handler", "method", r.Method, "path", r.URL.Path, "panic", fmt.Sprint(rec))
			writeError(w, http.StatusInternalServerError, "internal", "internal server error")
		}
	}()
	// 管理 API 响应统一禁止缓存 + nosniff（docs/05 §7 第 2 条）。
	if isAdminAPIPath(r.URL.Path) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
	}
	kind, ok := s.authorize(w, r)
	if !ok {
		return
	}
	if kind != authKindNone {
		r = r.WithContext(context.WithValue(r.Context(), authKindKey{}, kind))
	}
	s.mux.ServeHTTP(w, r)
}

// isAdminAPIPath 是否管理 API 路径（/v1/admin 或 /v1/admin/*）。
func isAdminAPIPath(path string) bool {
	return path == "/v1/admin" || strings.HasPrefix(path, "/v1/admin/")
}

// hasPathPrefix 判断 path 是否等于 prefix 或位于 prefix/ 之下（避免 /v1/adminx 误匹配 /v1/admin）。
func hasPathPrefix(path, prefix string) bool {
	return path == prefix || strings.HasPrefix(path, prefix+"/")
}

// authorize 对应 TS preHandler + docs/05 §5.2：
//   - /admin、/admin/* 管理后台静态页面公开
//   - /v1/health 公开
//   - /v1/admin/login 公开；其余 /v1/admin* 需要有效 cookie 或 ADMIN_TOKEN
//   - /v1/gateway* 跳过（网关自己做每账号 token 鉴权）
//   - 其余（旧兼容接口）需要全局 API_TOKEN（为空串 = 不校验，仅限本机调试，与 TS 版一致）
func (s *Server) authorize(w http.ResponseWriter, r *http.Request) (authKind, bool) {
	path := r.URL.Path
	if path == "/admin" || strings.HasPrefix(path, "/admin/") {
		return authKindNone, true
	}
	if path == "/v1/health" {
		return authKindNone, true
	}
	if isAdminAPIPath(path) {
		return s.authorizeAdmin(w, r)
	}
	if strings.HasPrefix(path, "/v1/gateway") {
		return authKindNone, true
	}
	if !bearerOrHeader(r, "x-api-token", s.deps.APIToken) {
		writeError(w, http.StatusUnauthorized, "unauthorized", "api token 缺失或错误")
		return authKindNone, false
	}
	return authKindNone, true
}

// authorizeAdmin 管理 API 鉴权：
//   - POST/任意 /v1/admin/login 公开
//   - ADMIN_TOKEN 与 ADMIN_SESSION_SECRET 均为空：仅允许 127.0.0.1 / ::1 来源（docs/05 §5.2 最后一句），其余 403
//   - x-admin-token / Authorization: Bearer <ADMIN_TOKEN> 通过
//   - 有效 admin_session cookie 通过；cookie 鉴权的非 GET 请求必须带 X-Requested-With: XMLHttpRequest（CSRF），否则 403
//   - 否则 401
func (s *Server) authorizeAdmin(w http.ResponseWriter, r *http.Request) (authKind, bool) {
	if r.URL.Path == "/v1/admin/login" {
		return authKindNone, true
	}
	token := s.deps.AdminToken
	if token == "" && s.deps.SessionSecret == "" {
		if isLoopbackRemote(r) {
			return authKindOpen, true
		}
		writeError(w, http.StatusForbidden, "forbidden", "未配置 ADMIN_TOKEN，仅允许本机访问管理接口")
		return authKindNone, false
	}
	if token != "" && bearerOrHeader(r, "x-admin-token", token) {
		return authKindToken, true
	}
	if c, err := r.Cookie(adminCookieName); err == nil && s.verifySessionCookie(c.Value, s.now()) {
		if r.Method != http.MethodGet && r.Header.Get("X-Requested-With") != "XMLHttpRequest" {
			writeError(w, http.StatusForbidden, "csrf", "cookie 鉴权的写请求必须携带 X-Requested-With: XMLHttpRequest")
			return authKindNone, false
		}
		return authKindCookie, true
	}
	writeError(w, http.StatusUnauthorized, "unauthorized", "admin token 缺失或错误")
	return authKindNone, false
}

// isLoopbackRemote 请求来源是否本机（RemoteAddr 为 127.0.0.0/8 或 ::1）。
func isLoopbackRemote(r *http.Request) bool {
	host := r.RemoteAddr
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// bearerOrHeader token 为空时不校验；否则 header 精确等于 token 或 Authorization 为 "Bearer <token>"。
func bearerOrHeader(r *http.Request, header, token string) bool {
	if token == "" {
		return true
	}
	if secureEqual(r.Header.Get(header), token) {
		return true
	}
	if secureEqual(r.Header.Get("Authorization"), "Bearer "+token) {
		return true
	}
	return false
}

func secureEqual(a, b string) bool {
	return len(a) == len(b) && subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

type healthResponse struct {
	OK         bool   `json:"ok"`
	Name       string `json:"name"`
	Version    string `json:"version"`
	Pack       string `json:"pack"`
	KillSwitch bool   `json:"kill_switch"`
}

// handleHealth GET /v1/health → {ok, name, version, pack, kill_switch}（字段与 TS 版一致）。
func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, healthResponse{
		OK:         true,
		Name:       "telegram-cs-go",
		Version:    s.deps.Pack.Version,
		Pack:       s.deps.Pack.ID,
		KillSwitch: s.deps.KillSwitch.Enabled(),
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

type errorResponse struct {
	Error   string `json:"error"`
	Message string `json:"message"`
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, errorResponse{Error: code, Message: message})
}
