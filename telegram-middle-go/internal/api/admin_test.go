package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"telegram-cs-go/internal/domain"
	"telegram-cs-go/internal/web"
)

// ---------------- 测试辅助 ----------------

// login 用 token 登录并返回 Set-Cookie 头里的 cookie 名值对（用于后续请求）。
func (h *apiTestHarness) login(t *testing.T, token string) *http.Cookie {
	t.Helper()
	rec := h.call(t, http.MethodPost, "/v1/admin/login", map[string]any{"token": token}, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("login status = %d body=%s", rec.Code, rec.Body.String())
	}
	for _, c := range rec.Result().Cookies() {
		if c.Name == adminCookieName {
			return c
		}
	}
	t.Fatal("login response missing admin_session cookie")
	return nil
}

// cookieHeader 把 cookie 拼成请求头值。
func cookieHeader(c *http.Cookie) string {
	return c.Name + "=" + c.Value
}

// callCookie 带 cookie 的请求（可附加 headers）。
func (h *apiTestHarness) callCookie(t *testing.T, method, path string, body any, c *http.Cookie, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	hs := map[string]string{"Cookie": cookieHeader(c)}
	for k, v := range headers {
		hs[k] = v
	}
	return h.call(t, method, path, body, hs)
}

// csrf 写请求带 CSRF 头。
func csrfHeaders() map[string]string { return map[string]string{"X-Requested-With": "XMLHttpRequest"} }

// listAudit 直接读仓储里的审计记录（按 action 过滤）。
func (h *apiTestHarness) auditByAction(t *testing.T, action string) []domain.SettingsAuditEntry {
	t.Helper()
	list, err := h.repo.ListAudit(t.Context(), "default", 0)
	if err != nil {
		t.Fatal(err)
	}
	out := []domain.SettingsAuditEntry{}
	for _, a := range list {
		if a.Action == action {
			out = append(out, a)
		}
	}
	return out
}

// ---------------- 鉴权（§5.2） ----------------

func TestAdminLoginCookieFlow(t *testing.T) {
	h := newAPITestApp(t, apiTestOpts{adminToken: "adm-secret", apiToken: "api"})

	// 未登录：/v1/admin/me → 401
	if rec := h.call(t, http.MethodGet, "/v1/admin/me", nil, nil); rec.Code != 401 {
		t.Fatalf("me before login = %d", rec.Code)
	}
	// 错误 token → 401
	bad := h.call(t, http.MethodPost, "/v1/admin/login", map[string]any{"token": "wrong"}, nil)
	if bad.Code != 401 {
		t.Fatalf("bad login status = %d", bad.Code)
	}
	if b := decodeBody(t, bad); b["error"] != "unauthorized" {
		t.Fatalf("bad login body = %v", b)
	}
	// 正确 token → 204 + cookie 属性
	rec := h.call(t, http.MethodPost, "/v1/admin/login", map[string]any{"token": "adm-secret"}, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("login status = %d body=%s", rec.Code, rec.Body.String())
	}
	var cookie *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == "admin_session" {
			cookie = c
		}
	}
	if cookie == nil {
		t.Fatalf("missing admin_session cookie, headers=%v", rec.Header())
	}
	if !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode || cookie.Path != "/" || cookie.MaxAge != 43200 || cookie.Secure {
		t.Fatalf("cookie attrs wrong: %+v", cookie)
	}
	// cookie 不含明文 token
	if strings.Contains(cookie.Value, "adm-secret") {
		t.Fatal("cookie must not contain admin token")
	}
	// payload.sig 结构
	if parts := strings.Split(cookie.Value, "."); len(parts) != 2 {
		t.Fatalf("cookie value format wrong: %q", cookie.Value)
	}

	// /me（cookie）→ auth: cookie
	me := h.callCookie(t, http.MethodGet, "/v1/admin/me", nil, cookie, nil)
	if me.Code != 200 {
		t.Fatalf("me status = %d body=%s", me.Code, me.Body.String())
	}
	if b := decodeBody(t, me); b["ok"] != true || b["actor"] != "admin" || b["auth"] != "cookie" {
		t.Fatalf("me body = %v", b)
	}
	// /me（token）→ auth: token
	meTok := h.call(t, http.MethodGet, "/v1/admin/me", nil, map[string]string{"x-admin-token": "adm-secret"})
	if b := decodeBody(t, meTok); b["auth"] != "token" {
		t.Fatalf("me token body = %v", b)
	}
	// cookie 可读管理接口
	if rec := h.callCookie(t, http.MethodGet, "/v1/admin/overview", nil, cookie, nil); rec.Code != 200 {
		t.Fatalf("overview with cookie = %d body=%s", rec.Code, rec.Body.String())
	}

	// CSRF：cookie 写请求不带 X-Requested-With → 403
	noCSRF := h.callCookie(t, http.MethodPost, "/v1/admin/kill-switch", map[string]any{"enabled": true}, cookie, nil)
	if noCSRF.Code != 403 {
		t.Fatalf("cookie write without CSRF = %d body=%s", noCSRF.Code, noCSRF.Body.String())
	}
	if b := decodeBody(t, noCSRF); b["error"] != "csrf" {
		t.Fatalf("csrf body = %v", b)
	}
	if h.ks.Enabled() {
		t.Fatal("kill switch must not change when CSRF check fails")
	}
	// 带 X-Requested-With → 通过
	withCSRF := h.callCookie(t, http.MethodPost, "/v1/admin/kill-switch", map[string]any{"enabled": true}, cookie, csrfHeaders())
	if withCSRF.Code != 200 || !h.ks.Enabled() {
		t.Fatalf("cookie write with CSRF = %d body=%s", withCSRF.Code, withCSRF.Body.String())
	}
	// token 鉴权写请求不需要 CSRF 头
	h.ks.Set(false)
	tokWrite := h.call(t, http.MethodPost, "/v1/admin/kill-switch", map[string]any{"enabled": true}, map[string]string{"x-admin-token": "adm-secret"})
	if tokWrite.Code != 200 {
		t.Fatalf("token write = %d", tokWrite.Code)
	}

	// 错误 cookie → 401
	if rec := h.call(t, http.MethodGet, "/v1/admin/me", nil, map[string]string{"Cookie": "admin_session=bad.value"}); rec.Code != 401 {
		t.Fatalf("bad cookie = %d", rec.Code)
	}
	// 篡改签名 → 401
	parts := strings.Split(cookie.Value, ".")
	tampered := parts[0] + ".AAAA" + parts[1][4:]
	if rec := h.call(t, http.MethodGet, "/v1/admin/me", nil, map[string]string{"Cookie": "admin_session=" + tampered}); rec.Code != 401 {
		t.Fatalf("tampered cookie = %d", rec.Code)
	}

	// logout：204 + 清 cookie（需已登录；写请求走 cookie 鉴权要带 CSRF 头）
	lo := h.callCookie(t, http.MethodPost, "/v1/admin/logout", nil, cookie, csrfHeaders())
	if lo.Code != http.StatusNoContent {
		t.Fatalf("logout status = %d body=%s", lo.Code, lo.Body.String())
	}
	cleared := false
	for _, c := range lo.Result().Cookies() {
		if c.Name == "admin_session" && c.MaxAge < 0 && c.Value == "" {
			cleared = true
		}
	}
	if !cleared {
		t.Fatalf("logout must clear cookie, headers=%v", lo.Header())
	}
	// 退出后旧 cookie 不再可用（无状态：清 cookie 即可；这里确认服务端不额外记录会话）
	// 过期（12h 后）→ 401
	h.clock.t = h.clock.t.Add(12*time.Hour + time.Second)
	if rec := h.callCookie(t, http.MethodGet, "/v1/admin/me", nil, cookie, nil); rec.Code != 401 {
		t.Fatalf("expired cookie = %d", rec.Code)
	}
}

func TestAdminSessionSecretAndSecureFlag(t *testing.T) {
	// ADMIN_SESSION_SECRET 覆盖默认密钥；改密钥后旧 cookie 失效
	h := newAPITestApp(t, apiTestOpts{adminToken: "adm", sessionSecret: "s1"})
	c := h.login(t, "adm")
	if rec := h.callCookie(t, http.MethodGet, "/v1/admin/me", nil, c, nil); rec.Code != 200 {
		t.Fatalf("cookie with secret s1 = %d", rec.Code)
	}
	// 用相同 token 但不同 secret 的新 Server 校验 → 401
	h2 := newAPITestApp(t, apiTestOpts{adminToken: "adm", sessionSecret: "s2"})
	if rec := h2.callCookie(t, http.MethodGet, "/v1/admin/me", nil, c, nil); rec.Code != 401 {
		t.Fatalf("cookie with secret s2 = %d", rec.Code)
	}
	// 改 ADMIN_TOKEN 后（默认密钥源自 token）旧 cookie 失效
	h3 := newAPITestApp(t, apiTestOpts{adminToken: "adm", sessionSecret: "s1"})
	h3.server.deps.AdminToken = "adm-new"
	if rec := h3.callCookie(t, http.MethodGet, "/v1/admin/me", nil, c, nil); rec.Code != 401 {
		t.Fatalf("cookie after token change = %d", rec.Code)
	}

	// CookieSecure=true → 加 Secure
	hs := newAPITestApp(t, apiTestOpts{adminToken: "adm", cookieSecure: true})
	rec := hs.call(t, http.MethodPost, "/v1/admin/login", map[string]any{"token": "adm"}, nil)
	var sec *http.Cookie
	for _, ck := range rec.Result().Cookies() {
		if ck.Name == adminCookieName {
			sec = ck
		}
	}
	if sec == nil || !sec.Secure {
		t.Fatalf("Secure flag missing: %+v", sec)
	}
	// HTTPS 反代（X-Forwarded-Proto: https）也加 Secure
	rec2 := hs.call(t, http.MethodPost, "/v1/admin/login", map[string]any{"token": "adm"}, map[string]string{"X-Forwarded-Proto": "https"})
	found := false
	for _, ck := range rec2.Result().Cookies() {
		if ck.Name == adminCookieName && ck.Secure {
			found = true
		}
	}
	if !found {
		t.Fatal("https forwarded login should set Secure")
	}
}

func TestAdminLoginDisabledAndRateLimit(t *testing.T) {
	// 未配置 ADMIN_TOKEN → 503 login_disabled
	h := newAPITestApp(t, apiTestOpts{sessionSecret: "only-secret"})
	rec := h.call(t, http.MethodPost, "/v1/admin/login", map[string]any{"token": "x"}, nil)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("login disabled status = %d", rec.Code)
	}
	if b := decodeBody(t, rec); b["error"] != "login_disabled" {
		t.Fatalf("login disabled body = %v", b)
	}

	// 限流：同 IP 1 分钟 5 次失败 → 第 6 次 429
	h2 := newAPITestApp(t, apiTestOpts{adminToken: "adm"})
	for i := 0; i < 5; i++ {
		r := h2.call(t, http.MethodPost, "/v1/admin/login", map[string]any{"token": "bad"}, nil)
		if r.Code != 401 {
			t.Fatalf("attempt %d status = %d", i+1, r.Code)
		}
	}
	r6 := h2.call(t, http.MethodPost, "/v1/admin/login", map[string]any{"token": "bad"}, nil)
	if r6.Code != http.StatusTooManyRequests {
		t.Fatalf("6th attempt status = %d body=%s", r6.Code, r6.Body.String())
	}
	if b := decodeBody(t, r6); b["error"] != "too_many_attempts" {
		t.Fatalf("429 body = %v", b)
	}
	// 被限流期间即使 token 正确也 429
	if r := h2.call(t, http.MethodPost, "/v1/admin/login", map[string]any{"token": "adm"}, nil); r.Code != http.StatusTooManyRequests {
		t.Fatalf("correct token while limited = %d", r.Code)
	}
	// 其它 IP 不受影响
	if r := h2.callFrom(t, "10.0.0.9:1234", http.MethodPost, "/v1/admin/login", map[string]any{"token": "adm"}, nil); r.Code != http.StatusNoContent {
		t.Fatalf("other ip login = %d body=%s", r.Code, r.Body.String())
	}
	// 1 分钟后窗口过期 → 恢复
	h2.clock.t = h2.clock.t.Add(time.Minute + time.Second)
	if r := h2.call(t, http.MethodPost, "/v1/admin/login", map[string]any{"token": "adm"}, nil); r.Code != http.StatusNoContent {
		t.Fatalf("after window login = %d body=%s", r.Code, r.Body.String())
	}
	// 登录成功会清空失败计数：再失败 4 次仍不触发 429
	for i := 0; i < 4; i++ {
		if r := h2.call(t, http.MethodPost, "/v1/admin/login", map[string]any{"token": "bad"}, nil); r.Code != 401 {
			t.Fatalf("post-reset attempt %d = %d", i+1, r.Code)
		}
	}
	if r := h2.call(t, http.MethodPost, "/v1/admin/login", map[string]any{"token": "adm"}, nil); r.Code != http.StatusNoContent {
		t.Fatalf("after 4 failures login = %d body=%s", r.Code, r.Body.String())
	}
}

func TestAdminResponseHeadersNoStore(t *testing.T) {
	h := newAPITestApp(t, apiTestOpts{adminToken: "adm"})
	for _, path := range []string{"/v1/admin/me", "/v1/admin/overview", "/v1/admin/accounts", "/v1/admin/audit", "/v1/admin/login"} {
		method := http.MethodGet
		if path == "/v1/admin/login" {
			method = http.MethodPost
		}
		rec := h.call(t, method, path, nil, map[string]string{"x-admin-token": "adm"})
		if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
			t.Fatalf("%s Cache-Control = %q", path, cc)
		}
		if xct := rec.Header().Get("X-Content-Type-Options"); xct != "nosniff" {
			t.Fatalf("%s X-Content-Type-Options = %q", path, xct)
		}
	}
	// 401 也带 no-store
	rec := h.call(t, http.MethodGet, "/v1/admin/overview", nil, nil)
	if rec.Code != 401 || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("401 headers = %d %v", rec.Code, rec.Header())
	}
}

// ---------------- 静态页面 / Mount ----------------

func TestAdminStaticPagesPublic(t *testing.T) {
	h := newAPITestApp(t, apiTestOpts{adminToken: "adm", apiToken: "api"})
	// /admin → 302 /admin/（无需 token）
	rec := h.call(t, http.MethodGet, "/admin", nil, nil)
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/admin/" {
		t.Fatalf("/admin = %d loc=%q", rec.Code, rec.Header().Get("Location"))
	}
	// /admin/ 与 history 子路由 → index.html，无需 token
	for _, p := range []string{"/admin/", "/admin/dashboard", "/admin/tickets"} {
		rec = h.call(t, http.MethodGet, p, nil, nil)
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), "<html") {
			t.Fatalf("%s = %d body=%q", p, rec.Code, rec.Body.String())
		}
		if rec.Header().Get("Cache-Control") != "no-cache" {
			t.Fatalf("%s cache-control = %q", p, rec.Header().Get("Cache-Control"))
		}
		if !strings.Contains(rec.Header().Get("Content-Security-Policy"), "default-src 'self'") {
			t.Fatalf("%s csp = %q", p, rec.Header().Get("Content-Security-Policy"))
		}
	}
	// 自定义 Web handler（主线可传 web.Handler(cfg.WebDir)）
	h2 := newAPITestApp(t, apiTestOpts{adminToken: "adm", web: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Custom-Web", "1")
		_, _ = w.Write([]byte("custom"))
	})})
	rec = h2.call(t, http.MethodGet, "/admin/anything", nil, nil)
	if rec.Code != 200 || rec.Body.String() != "custom" || rec.Header().Get("X-Custom-Web") != "1" {
		t.Fatalf("custom web handler = %d %q", rec.Code, rec.Body.String())
	}
	// 默认使用内嵌 web.Handler("") 时 /admin/assets/... 命中长缓存（占位 dist 无 assets，用 WEB_DIR 测试见 web 包）
	_ = web.ContentSecurityPolicy
}

func TestDepsMountBeforeCatchAll(t *testing.T) {
	mounted := false
	h := newAPITestApp(t, apiTestOpts{
		adminToken: "adm",
		mount: []func(mux *http.ServeMux){
			func(mux *http.ServeMux) {
				mounted = true
				mux.HandleFunc("GET /v1/gateway/ws", func(w http.ResponseWriter, r *http.Request) {
					w.WriteHeader(http.StatusSwitchingProtocols)
				})
				mux.HandleFunc("PUT /v1/admin/gateway/accounts/{accountId}/token", func(w http.ResponseWriter, r *http.Request) {
					writeJSON(w, http.StatusOK, map[string]any{"ok": true, "accountId": r.PathValue("accountId")})
				})
			},
		},
	})
	if !mounted {
		t.Fatal("mount func not called")
	}
	// 网关路由跳过全局鉴权，命中挂载 handler
	if rec := h.call(t, http.MethodGet, "/v1/gateway/ws", nil, nil); rec.Code != http.StatusSwitchingProtocols {
		t.Fatalf("mounted gateway route = %d", rec.Code)
	}
	// 挂载的管理路由走管理鉴权（无 token 401；有 token 200）
	if rec := h.call(t, http.MethodPut, "/v1/admin/gateway/accounts/acc1/token", map[string]any{"token": "12345678"}, nil); rec.Code != 401 {
		t.Fatalf("mounted admin route no token = %d", rec.Code)
	}
	rec := h.call(t, http.MethodPut, "/v1/admin/gateway/accounts/acc1/token", map[string]any{"token": "12345678"}, map[string]string{"x-admin-token": "adm"})
	if rec.Code != 200 || decodeBody(t, rec)["accountId"] != "acc1" {
		t.Fatalf("mounted admin route = %d body=%s", rec.Code, rec.Body.String())
	}
	// 未匹配仍 404 JSON
	if rec := h.call(t, http.MethodGet, "/v1/admin/nope", nil, map[string]string{"x-admin-token": "adm"}); rec.Code != 404 {
		t.Fatalf("unmatched = %d", rec.Code)
	}
}

// ---------------- 总览 ----------------

func TestAdminOverview(t *testing.T) {
	presence := &fakePresence{byID: map[string]AccountPresence{
		"acc1": {Online: true, Connected: true, Transport: "ws", ClientVersion: "1.2.3"},
		"acc2": {Online: false, Transport: "http", LastError: "boom"},
	}}
	h := newAPITestApp(t, apiTestOpts{adminToken: "adm", presence: presence})
	ctx := t.Context()
	// 账号：acc1(在线) / acc2(离线) / acc3(离线)
	for _, id := range []string{"acc1", "acc2", "acc3"} {
		if err := h.repo.CreateAccount(ctx, domain.AccountRow{AccountID: id}); err != nil {
			t.Fatal(err)
		}
	}
	// 下行：2 PENDING / 1 RETRY / 1 DISPATCHED / 1 FAILED / 1 SENT
	enq := func(key string) {
		rec := domain.NewOutbound(domain.OutboundDraft{TaskID: "t-" + key, IdempotencyKey: key, AccountID: "acc1", ChatID: 1001, ActionType: domain.OutboundSendReply})
		if _, err := h.repo.EnqueueOutbound(ctx, rec); err != nil {
			t.Fatal(err)
		}
	}
	enq("p1")
	enq("p2")
	enq("r1")
	enq("d1")
	enq("f1")
	enq("s1")
	_ = h.repo.AckOutbound(ctx, "r1", domain.OutboundAck{Outcome: domain.OutcomeRetry, Error: "x"})
	_ = h.repo.AckOutbound(ctx, "f1", domain.OutboundAck{Outcome: domain.OutcomeFailed, Error: "x"})
	_ = h.repo.AckOutbound(ctx, "s1", domain.OutboundAck{Outcome: domain.OutcomeSent})
	if _, err := h.repo.PullOutbound(ctx, "acc1", 1, time.Hour); err != nil { // 抢走最早一条 PENDING → DISPATCHED
		t.Fatal(err)
	}
	// 工单：2 未解决 + 1 已解决
	_ = h.repo.InsertTicket(ctx, domain.HumanTicketInput{ChatID: 1, AnchorMsgID: 1, Reason: "a"})
	_ = h.repo.InsertTicket(ctx, domain.HumanTicketInput{ChatID: 1, AnchorMsgID: 2, Reason: "b"})
	_ = h.repo.InsertTicket(ctx, domain.HumanTicketInput{ChatID: 1, AnchorMsgID: 3, Reason: "c"})
	_, _ = h.repo.ResolveTicket(ctx, 3, "admin", h.clock.now())
	// 日志：近 1h 2 条 REPLIED + 1 条 HUMAN；2h 前 1 条 REPLIED 不计入
	_ = h.repo.InsertLog(ctx, domain.MessageLogInput{Status: domain.LogReplied, ChatID: 1})
	_ = h.repo.InsertLog(ctx, domain.MessageLogInput{Status: domain.LogReplied, ChatID: 1})
	_ = h.repo.InsertLog(ctx, domain.MessageLogInput{Status: domain.LogHuman, ChatID: 1})
	h.clock.t = h.clock.t.Add(-2 * time.Hour)
	_ = h.repo.InsertLog(ctx, domain.MessageLogInput{Status: domain.LogReplied, ChatID: 1})
	h.clock.t = h.clock.t.Add(2 * time.Hour)
	h.ks.Set(true)

	rec := h.call(t, http.MethodGet, "/v1/admin/overview", nil, map[string]string{"x-admin-token": "adm"})
	if rec.Code != 200 {
		t.Fatalf("overview status = %d body=%s", rec.Code, rec.Body.String())
	}
	body := decodeBody(t, rec)
	acc := body["accounts"].(map[string]any)
	if acc["total"] != float64(3) || acc["online"] != float64(1) || acc["offline"] != float64(2) {
		t.Fatalf("accounts = %v", acc)
	}
	ob := body["outbound"].(map[string]any)
	// p1 被 pull 成 DISPATCHED；d1 仍 PENDING → PENDING 2, DISPATCHED 1, RETRY 1, FAILED 1, unacked 4
	if ob["pending"] != float64(2) || ob["dispatched"] != float64(1) || ob["retry"] != float64(1) || ob["failed"] != float64(1) || ob["unacked"] != float64(4) {
		t.Fatalf("outbound = %v", ob)
	}
	if body["tickets"].(map[string]any)["open"] != float64(2) {
		t.Fatalf("tickets = %v", body["tickets"])
	}
	if body["logs_1h_total"] != float64(3) {
		t.Fatalf("logs_1h_total = %v", body["logs_1h_total"])
	}
	logs1h := body["logs_1h"].([]any)
	if len(logs1h) != 2 {
		t.Fatalf("logs_1h = %v", logs1h)
	}
	first := logs1h[0].(map[string]any)
	if first["status"] != "REPLIED" || first["count"] != float64(2) {
		t.Fatalf("logs_1h[0] = %v", first)
	}
	if body["kill_switch"].(map[string]any)["enabled"] != true {
		t.Fatalf("kill_switch = %v", body["kill_switch"])
	}
	if body["pack"].(map[string]any)["id"] != "pix" || body["pack"].(map[string]any)["version"] != "3.0.0" {
		t.Fatalf("pack = %v", body["pack"])
	}
	if body["server_time"] != "2026-01-05T10:00:00.000Z" {
		t.Fatalf("server_time = %v", body["server_time"])
	}
}

// fakePresence 测试用 PresenceSource。
type fakePresence struct{ byID map[string]AccountPresence }

func (f *fakePresence) AccountPresence(accountID string) AccountPresence {
	return f.byID[accountID]
}

// ---------------- 账号 ----------------

func TestAdminAccountsCRUD(t *testing.T) {
	hb := time.Date(2026, 1, 5, 9, 0, 0, 0, time.UTC)
	presence := &fakePresence{byID: map[string]AccountPresence{
		"acc1": {Online: true, Connected: true, Transport: "ws", ClientVersion: "2.0.0", LastHeartbeatAt: &hb},
	}}
	h := newAPITestApp(t, apiTestOpts{adminToken: "adm", presence: presence})
	auth := map[string]string{"x-admin-token": "adm"}

	// 空列表
	rec := h.call(t, http.MethodGet, "/v1/admin/accounts", nil, auth)
	if rec.Code != 200 || len(decodeBody(t, rec)["accounts"].([]any)) != 0 {
		t.Fatalf("empty accounts = %d %s", rec.Code, rec.Body.String())
	}

	// 新建：成功 201
	create := h.call(t, http.MethodPost, "/v1/admin/accounts", map[string]any{
		"account_id": "acc1", "phone_masked": "55**1", "proxy_url": "socks5://p", "max_groups": 100,
	}, auth)
	if create.Code != http.StatusCreated {
		t.Fatalf("create = %d body=%s", create.Code, create.Body.String())
	}
	acc := decodeBody(t, create)["account"].(map[string]any)
	if acc["account_id"] != "acc1" || acc["phone_masked"] != "55**1" || acc["proxy_url"] != "socks5://p" || acc["max_groups"] != float64(100) ||
		acc["status"] != "ACTIVE" || acc["online"] != true || acc["connected"] != true || acc["transport"] != "ws" ||
		acc["client_version"] != "2.0.0" || acc["unacked_outbound"] != float64(0) || acc["has_token"] != false ||
		acc["last_heartbeat_at"] != "2026-01-05T09:00:00.000Z" || acc["created_at"] != "2026-01-05T10:00:00.000Z" || acc["updated_at"] != "2026-01-05T10:00:00.000Z" {
		t.Fatalf("created account = %v", acc)
	}
	if _, leaked := acc["token_hash"]; leaked {
		t.Fatal("account view must not expose token_hash")
	}
	// 重复 → 409 conflict
	dup := h.call(t, http.MethodPost, "/v1/admin/accounts", map[string]any{"account_id": "acc1"}, auth)
	if dup.Code != http.StatusConflict || decodeBody(t, dup)["error"] != "conflict" {
		t.Fatalf("duplicate create = %d %s", dup.Code, dup.Body.String())
	}
	// 校验：account_id 空 / 超 64 字符 → 400
	if r := h.call(t, http.MethodPost, "/v1/admin/accounts", map[string]any{"account_id": ""}, auth); r.Code != 400 {
		t.Fatalf("empty account_id = %d", r.Code)
	}
	if r := h.call(t, http.MethodPost, "/v1/admin/accounts", map[string]any{"account_id": strings.Repeat("a", 65)}, auth); r.Code != 400 {
		t.Fatalf("too long account_id = %d", r.Code)
	}
	if r := h.call(t, http.MethodPost, "/v1/admin/accounts", map[string]any{"account_id": "ok", "max_groups": 0}, auth); r.Code != 400 {
		t.Fatalf("bad max_groups = %d", r.Code)
	}
	// 64 字符合法
	if r := h.call(t, http.MethodPost, "/v1/admin/accounts", map[string]any{"account_id": strings.Repeat("a", 64)}, auth); r.Code != http.StatusCreated {
		t.Fatalf("64 char account_id = %d body=%s", r.Code, r.Body.String())
	}
	// 未配置 Presence → 离线（列表按 account_id 排序：64 个 a 的账号在 acc1 前）
	list := decodeBody(t, h.call(t, http.MethodGet, "/v1/admin/accounts", nil, auth))["accounts"].([]any)
	if len(list) != 2 {
		t.Fatalf("accounts list len = %d", len(list))
	}
	acc2 := list[0].(map[string]any)
	if acc2["account_id"] != strings.Repeat("a", 64) || acc2["online"] != false || acc2["connected"] != false || acc2["transport"] != nil {
		t.Fatalf("offline account = %v", acc2)
	}
	// acc1 有未确认下行时 unacked_outbound 计数
	_, _ = h.repo.EnqueueOutbound(t.Context(), domain.NewOutbound(domain.OutboundDraft{TaskID: "t1", IdempotencyKey: "k1", AccountID: "acc1", ChatID: 1001, ActionType: domain.OutboundSendReply}))
	list = decodeBody(t, h.call(t, http.MethodGet, "/v1/admin/accounts", nil, auth))["accounts"].([]any)
	if list[1].(map[string]any)["account_id"] != "acc1" || list[1].(map[string]any)["unacked_outbound"] != float64(1) {
		t.Fatalf("unacked_outbound = %v", list[1])
	}

	// PATCH：局部更新
	h.clock.t = h.clock.t.Add(time.Minute)
	patch := h.call(t, http.MethodPatch, "/v1/admin/accounts/acc1", map[string]any{"status": "BANNED", "max_groups": 50}, auth)
	if patch.Code != 200 {
		t.Fatalf("patch = %d body=%s", patch.Code, patch.Body.String())
	}
	pa := decodeBody(t, patch)["account"].(map[string]any)
	if pa["status"] != "BANNED" || pa["max_groups"] != float64(50) || pa["phone_masked"] != "55**1" || pa["updated_at"] != "2026-01-05T10:01:00.000Z" {
		t.Fatalf("patched account = %v", pa)
	}
	// PATCH 不存在 → 404
	if r := h.call(t, http.MethodPatch, "/v1/admin/accounts/nope", map[string]any{"status": "PAUSED"}, auth); r.Code != http.StatusNotFound {
		t.Fatalf("patch missing = %d", r.Code)
	}
	// PATCH 校验：非法 status / 空 body / 非字符串 phone_masked → 400
	if r := h.call(t, http.MethodPatch, "/v1/admin/accounts/acc1", map[string]any{"status": "WHATEVER"}, auth); r.Code != 400 {
		t.Fatalf("bad status = %d", r.Code)
	}
	if r := h.call(t, http.MethodPatch, "/v1/admin/accounts/acc1", map[string]any{}, auth); r.Code != 400 {
		t.Fatalf("empty patch = %d", r.Code)
	}
	if r := h.call(t, http.MethodPatch, "/v1/admin/accounts/acc1", map[string]any{"phone_masked": 123}, auth); r.Code != 400 {
		t.Fatalf("bad phone_masked = %d", r.Code)
	}

	// 审计：account.create / account.update（token 鉴权缺省 actor=token）
	if a := h.auditByAction(t, "account.create"); len(a) != 2 || a[0].Actor != "token" {
		t.Fatalf("account.create audit = %+v", a)
	}
	if a := h.auditByAction(t, "account.update"); len(a) != 1 || a[0].Actor != "token" {
		t.Fatalf("account.update audit = %+v", a)
	}

	// 审计 actor 规则（§7 第 5 条）：cookie → admin；token 取 body.actor，缺省 token
	c := h.login(t, "adm")
	cp := h.callCookie(t, http.MethodPatch, "/v1/admin/accounts/acc1", map[string]any{"phone_masked": "55**2", "actor": "ignored"}, c, csrfHeaders())
	if cp.Code != 200 {
		t.Fatalf("cookie patch = %d body=%s", cp.Code, cp.Body.String())
	}
	tp := h.call(t, http.MethodPatch, "/v1/admin/accounts/acc1", map[string]any{"phone_masked": "55**3", "actor": "ops-bot"}, auth)
	if tp.Code != 200 {
		t.Fatalf("token patch with actor = %d", tp.Code)
	}
	updates := h.auditByAction(t, "account.update")
	// ListAudit 倒序：最新的在前
	if len(updates) != 3 || updates[0].Actor != "ops-bot" || updates[1].Actor != "admin" {
		t.Fatalf("actor rule wrong: %+v", updates)
	}
}

// ---------------- 群策略 ----------------

func TestAdminGroups(t *testing.T) {
	h := newAPITestApp(t, apiTestOpts{adminToken: "adm"})
	auth := map[string]string{"x-admin-token": "adm"}
	ctx := t.Context()
	_ = h.repo.CreateAccount(ctx, domain.AccountRow{AccountID: "acc1"})
	_ = h.repo.CreateAccount(ctx, domain.AccountRow{AccountID: "acc2"})

	// 空列表
	rec := h.call(t, http.MethodGet, "/v1/admin/groups", nil, auth)
	if rec.Code != 200 || decodeBody(t, rec)["total"] != float64(0) {
		t.Fatalf("empty groups = %d %s", rec.Code, rec.Body.String())
	}

	// 新建：账号不存在 → 400
	if r := h.call(t, http.MethodPost, "/v1/admin/groups", map[string]any{"chat_id": 1001, "account_id": "nope"}, auth); r.Code != 400 {
		t.Fatalf("create with missing account = %d body=%s", r.Code, r.Body.String())
	}
	// 新建：成功 201，其余默认
	create := h.call(t, http.MethodPost, "/v1/admin/groups", map[string]any{"chat_id": 1001, "account_id": "acc1", "title": "测试群"}, auth)
	if create.Code != http.StatusCreated {
		t.Fatalf("create group = %d body=%s", create.Code, create.Body.String())
	}
	g := decodeBody(t, create)["group"].(map[string]any)
	if g["chat_id"] != float64(1001) || g["account_id"] != "acc1" || g["title"] != "测试群" || g["enabled"] != true ||
		g["trigger_mode"] != "all" || g["cooldown_sec"] != float64(3) || g["max_message_age_sec"] != float64(300) ||
		g["handled_look_ahead"] != float64(5) || g["reply_bot_abnormal_enabled"] != true || g["source_ask_bot"] != "AtmPayAdminBot" ||
		g["policy_version"] != float64(1) {
		t.Fatalf("default group = %v", g)
	}
	if kw, ok := g["keywords"].([]any); !ok || len(kw) != 0 {
		t.Fatalf("keywords should be empty array: %v", g["keywords"])
	}
	// 重复 → 409
	if r := h.call(t, http.MethodPost, "/v1/admin/groups", map[string]any{"chat_id": 1001, "account_id": "acc1"}, auth); r.Code != http.StatusConflict {
		t.Fatalf("duplicate group = %d", r.Code)
	}
	// chat_id 非法 / 缺 account_id → 400
	if r := h.call(t, http.MethodPost, "/v1/admin/groups", map[string]any{"chat_id": "abc", "account_id": "acc1"}, auth); r.Code != 400 {
		t.Fatalf("bad chat_id = %d", r.Code)
	}
	if r := h.call(t, http.MethodPost, "/v1/admin/groups", map[string]any{"chat_id": 1002}, auth); r.Code != 400 {
		t.Fatalf("missing account_id = %d", r.Code)
	}
	// 再建两条
	_ = h.call(t, http.MethodPost, "/v1/admin/groups", map[string]any{"chat_id": 2002, "account_id": "acc2", "title": "VIP 群"}, auth)
	_ = h.call(t, http.MethodPost, "/v1/admin/groups", map[string]any{"chat_id": 3003, "account_id": "acc1", "title": "普通群"}, auth)

	// 列表 + 过滤 + 分页
	list := decodeBody(t, h.call(t, http.MethodGet, "/v1/admin/groups?page=1&page_size=2", nil, auth))
	if list["total"] != float64(3) || len(list["items"].([]any)) != 2 || list["items"].([]any)[0].(map[string]any)["chat_id"] != float64(1001) {
		t.Fatalf("groups page 1 = %v", list)
	}
	page2 := decodeBody(t, h.call(t, http.MethodGet, "/v1/admin/groups?page=2&page_size=2", nil, auth))
	if page2["total"] != float64(3) || len(page2["items"].([]any)) != 1 || page2["items"].([]any)[0].(map[string]any)["chat_id"] != float64(3003) {
		t.Fatalf("groups page 2 = %v", page2)
	}
	byAcc := decodeBody(t, h.call(t, http.MethodGet, "/v1/admin/groups?account_id=acc1", nil, auth))
	if byAcc["total"] != float64(2) {
		t.Fatalf("groups by account = %v", byAcc)
	}
	byQ := decodeBody(t, h.call(t, http.MethodGet, "/v1/admin/groups?q=vip", nil, auth))
	if byQ["total"] != float64(1) || byQ["items"].([]any)[0].(map[string]any)["chat_id"] != float64(2002) {
		t.Fatalf("groups q = %v", byQ)
	}

	// 详情 / 404 / 非法 chatId
	get := h.call(t, http.MethodGet, "/v1/admin/groups/1001", nil, auth)
	if get.Code != 200 || decodeBody(t, get)["group"].(map[string]any)["title"] != "测试群" {
		t.Fatalf("get group = %d %s", get.Code, get.Body.String())
	}
	if r := h.call(t, http.MethodGet, "/v1/admin/groups/9999", nil, auth); r.Code != http.StatusNotFound {
		t.Fatalf("get missing group = %d", r.Code)
	}
	if r := h.call(t, http.MethodGet, "/v1/admin/groups/abc", nil, auth); r.Code != 400 {
		t.Fatalf("get bad chatId = %d", r.Code)
	}

	// PUT 全量更新
	put := h.call(t, http.MethodPut, "/v1/admin/groups/1001", map[string]any{
		"account_id": "acc2", "title": "改名", "enabled": false, "test_recognize": true, "human_takeover": true,
		"trigger_mode": "keyword", "keywords": []string{"kw1", "kw2"}, "cooldown_sec": 10, "max_message_age_sec": 120,
		"handled_look_ahead": 3, "reply_without_quote": true, "reply_delay_min_ms": 100, "reply_delay_max_ms": 500,
		"reply_no_eid_enabled": true, "reply_bot_abnormal_enabled": false, "reply_blurry_enabled": true,
		"support_accounts": []string{"10001"}, "query_bots": []string{"@bot"}, "test_reply_from": []string{"@t"},
		"source_ask_bot": "OtherBot", "policy_version": 99,
	}, auth)
	if put.Code != 200 {
		t.Fatalf("put group = %d body=%s", put.Code, put.Body.String())
	}
	pg := decodeBody(t, put)["group"].(map[string]any)
	if pg["account_id"] != "acc2" || pg["title"] != "改名" || pg["enabled"] != false || pg["test_recognize"] != true || pg["human_takeover"] != true ||
		pg["trigger_mode"] != "keyword" || len(pg["keywords"].([]any)) != 2 || pg["cooldown_sec"] != float64(10) || pg["reply_delay_min_ms"] != float64(100) ||
		pg["reply_delay_max_ms"] != float64(500) || pg["reply_no_eid_enabled"] != true || pg["reply_bot_abnormal_enabled"] != false ||
		pg["reply_blurry_enabled"] != true || pg["source_ask_bot"] != "OtherBot" || pg["policy_version"] != float64(2) {
		t.Fatalf("put group result = %v", pg)
	}
	// 持久化确认
	again := decodeBody(t, h.call(t, http.MethodGet, "/v1/admin/groups/1001", nil, auth))["group"].(map[string]any)
	if again["title"] != "改名" || again["policy_version"] != float64(2) {
		t.Fatalf("group not persisted: %v", again)
	}

	// PUT 校验失败
	cases := []map[string]any{
		{"trigger_mode": "bogus"},
		{"reply_delay_min_ms": 600, "reply_delay_max_ms": 100},
		{"keywords": "not-array"},
		{"keywords": []any{"ok", 1}},
		{"support_accounts": []any{1}},
		{"enabled": "yes"},
		{"cooldown_sec": -1},
		{"title": 5},
		{"account_id": "nope"},
		{"account_id": ""},
	}
	for i, body := range cases {
		if r := h.call(t, http.MethodPut, "/v1/admin/groups/1001", body, auth); r.Code != 400 {
			t.Fatalf("case %d (%v) status = %d body=%s", i, body, r.Code, r.Body.String())
		}
	}
	// PUT 不存在 → 404
	if r := h.call(t, http.MethodPut, "/v1/admin/groups/9999", map[string]any{"enabled": true}, auth); r.Code != http.StatusNotFound {
		t.Fatalf("put missing group = %d", r.Code)
	}
	// 审计 group.create / group.update
	if a := h.auditByAction(t, "group.create"); len(a) != 3 {
		t.Fatalf("group.create audit len = %d", len(a))
	}
	if a := h.auditByAction(t, "group.update"); len(a) != 1 || a[0].Actor != "token" {
		t.Fatalf("group.update audit = %+v", a)
	}
}

// ---------------- 工单 ----------------

func TestAdminTickets(t *testing.T) {
	h := newAPITestApp(t, apiTestOpts{adminToken: "adm"})
	auth := map[string]string{"x-admin-token": "adm"}
	ctx := t.Context()
	_ = h.repo.InsertTicket(ctx, domain.HumanTicketInput{ChatID: 1001, ChatTitle: "A", AnchorMsgID: 11, TaskID: "t1", SenderName: "u1", Number: "N1", Reason: "low_conf", Detail: "full detail"})
	h.clock.t = h.clock.t.Add(time.Second)
	_ = h.repo.InsertTicket(ctx, domain.HumanTicketInput{ChatID: 1002, ChatTitle: "B", AnchorMsgID: 22, TaskID: "t2", Reason: "timeout"})
	h.clock.t = h.clock.t.Add(time.Second)
	_ = h.repo.InsertTicket(ctx, domain.HumanTicketInput{ChatID: 1001, ChatTitle: "A", AnchorMsgID: 33, TaskID: "t3", Reason: "low_conf"})

	// 全部（resolved 省略）
	all := decodeBody(t, h.call(t, http.MethodGet, "/v1/admin/tickets", nil, auth))
	if all["total"] != float64(3) || len(all["items"].([]any)) != 3 {
		t.Fatalf("tickets all = %v", all)
	}
	item := all["items"].([]any)[0].(map[string]any)
	if item["ticket_id"] != float64(3) || item["chat_id"] != float64(1001) || item["chat_title"] != "A" || item["anchor_msg_id"] != float64(33) ||
		item["task_id"] != "t3" || item["reason"] != "low_conf" || item["resolved"] != false || item["resolved_at"] != nil {
		t.Fatalf("ticket item = %v", item)
	}
	first := all["items"].([]any)[2].(map[string]any)
	if first["sender_name"] != "u1" || first["number"] != "N1" || first["detail"] != "full detail" || first["created_at"] != "2026-01-05T10:00:00.000Z" {
		t.Fatalf("first ticket = %v", first)
	}

	// resolved=false / true / chat_id / reason / 分页
	if b := decodeBody(t, h.call(t, http.MethodGet, "/v1/admin/tickets?resolved=false", nil, auth)); b["total"] != float64(3) {
		t.Fatalf("resolved=false = %v", b["total"])
	}
	if b := decodeBody(t, h.call(t, http.MethodGet, "/v1/admin/tickets?resolved=true", nil, auth)); b["total"] != float64(0) {
		t.Fatalf("resolved=true = %v", b["total"])
	}
	if b := decodeBody(t, h.call(t, http.MethodGet, "/v1/admin/tickets?chat_id=1001", nil, auth)); b["total"] != float64(2) {
		t.Fatalf("chat_id filter = %v", b["total"])
	}
	if b := decodeBody(t, h.call(t, http.MethodGet, "/v1/admin/tickets?reason=timeout", nil, auth)); b["total"] != float64(1) {
		t.Fatalf("reason filter = %v", b["total"])
	}
	if b := decodeBody(t, h.call(t, http.MethodGet, "/v1/admin/tickets?page=2&page_size=2", nil, auth)); b["total"] != float64(3) || len(b["items"].([]any)) != 1 {
		t.Fatalf("paging = %v", b)
	}
	// 非法参数 → 400
	if r := h.call(t, http.MethodGet, "/v1/admin/tickets?resolved=maybe", nil, auth); r.Code != 400 {
		t.Fatalf("bad resolved = %d", r.Code)
	}
	if r := h.call(t, http.MethodGet, "/v1/admin/tickets?chat_id=abc", nil, auth); r.Code != 400 {
		t.Fatalf("bad chat_id = %d", r.Code)
	}

	// resolve：成功 200 {ok:true}
	res := h.call(t, http.MethodPost, "/v1/admin/tickets/1/resolve", map[string]any{"actor": "admin"}, auth)
	if res.Code != 200 || decodeBody(t, res)["ok"] != true {
		t.Fatalf("resolve = %d %s", res.Code, res.Body.String())
	}
	// 幂等：再次 resolve 仍 200，resolved_by 不变
	h.clock.t = h.clock.t.Add(time.Minute)
	res2 := h.call(t, http.MethodPost, "/v1/admin/tickets/1/resolve", map[string]any{"actor": "other"}, auth)
	if res2.Code != 200 {
		t.Fatalf("idempotent resolve = %d", res2.Code)
	}
	resolved := decodeBody(t, h.call(t, http.MethodGet, "/v1/admin/tickets?resolved=true", nil, auth))
	if resolved["total"] != float64(1) {
		t.Fatalf("resolved=true after resolve = %v", resolved)
	}
	rt := resolved["items"].([]any)[0].(map[string]any)
	// token 鉴权：actor 取请求体（"admin"）
	if rt["ticket_id"] != float64(1) || rt["resolved"] != true || rt["resolved_by"] != "admin" || rt["resolved_at"] != "2026-01-05T10:00:02.000Z" {
		t.Fatalf("resolved ticket = %v", rt)
	}
	// 不存在 → 404；非法 id → 400
	if r := h.call(t, http.MethodPost, "/v1/admin/tickets/999/resolve", nil, auth); r.Code != http.StatusNotFound {
		t.Fatalf("resolve missing = %d", r.Code)
	}
	if r := h.call(t, http.MethodPost, "/v1/admin/tickets/abc/resolve", nil, auth); r.Code != 400 {
		t.Fatalf("resolve bad id = %d", r.Code)
	}
	// 审计：只在真正变更时写一条（幂等第二次不重复），token 鉴权取 body.actor="admin"
	if a := h.auditByAction(t, "ticket.resolve"); len(a) != 1 || a[0].Actor != "admin" {
		t.Fatalf("ticket.resolve audit = %+v", a)
	}
}

// ---------------- 日志 ----------------

func TestAdminLogs(t *testing.T) {
	h := newAPITestApp(t, apiTestOpts{adminToken: "adm"})
	auth := map[string]string{"x-admin-token": "adm"}
	ctx := t.Context()
	base := h.clock.t
	_ = h.repo.InsertLog(ctx, domain.MessageLogInput{
		TaskID: "t1", ChatID: 1001, AccountID: "acc1", UserID: 7, BatchID: "b1", AnchorMsgID: 11, TierUsed: "L0",
		UserText: "hello", CommandSent: "/cu", BotReplyText: "br", FinalReply: "fr", ModelUsed: "m", PromptVersion: "3.0.0",
		AiRawJSON: `{"a":1}`, LatencyMs: 12, Status: domain.LogReplied, Reason: "quick", ImageMeta: []any{}, MsgTsMs: 1700000000000,
	})
	h.clock.t = h.clock.t.Add(time.Hour)
	_ = h.repo.InsertLog(ctx, domain.MessageLogInput{TaskID: "t2", ChatID: 1002, AccountID: "acc2", AnchorMsgID: 22, TierUsed: "L2_VISION", Status: domain.LogHuman, Reason: "low_conf", ImageMeta: map[string]any{"w": 1}})
	h.clock.t = h.clock.t.Add(time.Hour)
	_ = h.repo.InsertLog(ctx, domain.MessageLogInput{TaskID: "t3", ChatID: 1001, AccountID: "acc1", AnchorMsgID: 33, TierUsed: "L1", Status: domain.LogSkipped, Reason: "no_trigger"})

	// 默认近 24h：3 条全部
	all := decodeBody(t, h.call(t, http.MethodGet, "/v1/admin/logs", nil, auth))
	if all["total"] != float64(3) || len(all["items"].([]any)) != 3 {
		t.Fatalf("logs all = %v", all)
	}
	first := all["items"].([]any)[0].(map[string]any)
	if first["task_id"] != "t3" || first["status"] != "SKIPPED" || first["created_at"] != "2026-01-05T12:00:00.000Z" || first["image_meta"] == nil {
		t.Fatalf("latest log = %v", first)
	}
	oldest := all["items"].([]any)[2].(map[string]any)
	if oldest["task_id"] != "t1" || oldest["user_id"] != float64(7) || oldest["batch_id"] != "b1" || oldest["anchor_msg_id"] != float64(11) ||
		oldest["from_bot"] != false || oldest["tier_used"] != "L0" || oldest["user_text"] != "hello" || oldest["command_sent"] != "/cu" ||
		oldest["bot_reply_text"] != "br" || oldest["final_reply"] != "fr" || oldest["model_used"] != "m" || oldest["prompt_version"] != "3.0.0" ||
		oldest["ai_raw_json"] != `{"a":1}` || oldest["latency_ms"] != float64(12) || oldest["reason"] != "quick" || oldest["id"] != float64(1) ||
		oldest["msg_ts_ms"] != float64(1700000000000) {
		t.Fatalf("oldest log = %v", oldest)
	}

	// 默认近 24h：把时钟拨到 26h 后（窗口 = base+2h 起）→ 只剩 t3
	h.clock.t = base.Add(26 * time.Hour)
	recent := decodeBody(t, h.call(t, http.MethodGet, "/v1/admin/logs", nil, auth))
	if recent["total"] != float64(1) || recent["items"].([]any)[0].(map[string]any)["task_id"] != "t3" {
		t.Fatalf("default 24h window = %v", recent)
	}
	// 显式 from/to（闭区间）
	h.clock.t = base.Add(3 * time.Hour)
	fromTo := decodeBody(t, h.call(t, http.MethodGet, "/v1/admin/logs?from=2026-01-05T11:00:00Z&to=2026-01-05T11:00:00Z", nil, auth))
	if fromTo["total"] != float64(1) || fromTo["items"].([]any)[0].(map[string]any)["task_id"] != "t2" {
		t.Fatalf("from/to = %v", fromTo)
	}
	// 过滤：chat_id / account_id / status / reason / anchor_msg_id
	if b := decodeBody(t, h.call(t, http.MethodGet, "/v1/admin/logs?chat_id=1001", nil, auth)); b["total"] != float64(2) {
		t.Fatalf("chat_id filter = %v", b["total"])
	}
	if b := decodeBody(t, h.call(t, http.MethodGet, "/v1/admin/logs?account_id=acc2", nil, auth)); b["total"] != float64(1) {
		t.Fatalf("account filter = %v", b["total"])
	}
	if b := decodeBody(t, h.call(t, http.MethodGet, "/v1/admin/logs?status=HUMAN", nil, auth)); b["total"] != float64(1) {
		t.Fatalf("status filter = %v", b["total"])
	}
	if b := decodeBody(t, h.call(t, http.MethodGet, "/v1/admin/logs?reason=TRIGGER", nil, auth)); b["total"] != float64(1) {
		t.Fatalf("reason filter = %v", b["total"])
	}
	if b := decodeBody(t, h.call(t, http.MethodGet, "/v1/admin/logs?anchor_msg_id=22", nil, auth)); b["total"] != float64(1) {
		t.Fatalf("anchor filter = %v", b["total"])
	}
	// 分页 + 单页上限 200
	if b := decodeBody(t, h.call(t, http.MethodGet, "/v1/admin/logs?page=2&page_size=2", nil, auth)); b["total"] != float64(3) || len(b["items"].([]any)) != 1 {
		t.Fatalf("logs paging = %v", b)
	}
	if r := h.call(t, http.MethodGet, "/v1/admin/logs?page_size=9999", nil, auth); r.Code != 200 {
		t.Fatalf("logs big page_size = %d", r.Code)
	}
	// 非法参数 → 400
	for _, q := range []string{"from=yesterday", "to=2026-01-05", "status=BOGUS", "chat_id=x"} {
		if r := h.call(t, http.MethodGet, "/v1/admin/logs?"+q, nil, auth); r.Code != 400 {
			t.Fatalf("logs bad query %q = %d", q, r.Code)
		}
	}
}

// ---------------- 下行队列 ----------------

func TestAdminOutbound(t *testing.T) {
	h := newAPITestApp(t, apiTestOpts{adminToken: "adm"})
	auth := map[string]string{"x-admin-token": "adm"}
	ctx := t.Context()
	enq := func(key, acc string, chat int64) {
		rec := domain.NewOutbound(domain.OutboundDraft{TaskID: "t-" + key, IdempotencyKey: key, AccountID: acc, ChatID: chat, ActionType: domain.OutboundSendReply, Payload: map[string]any{"text": key}})
		if _, err := h.repo.EnqueueOutbound(ctx, rec); err != nil {
			t.Fatal(err)
		}
		h.clock.t = h.clock.t.Add(time.Second)
	}
	enq("k1", "acc1", 1001)
	enq("k2", "acc1", 1001)
	enq("k3", "acc2", 1002)
	enq("k4", "acc1", 1001)
	_ = h.repo.AckOutbound(ctx, "k1", domain.OutboundAck{Outcome: domain.OutcomeFailed, Error: "send failed"})
	_ = h.repo.AckOutbound(ctx, "k2", domain.OutboundAck{Outcome: domain.OutcomeSent, SentMsgID: domain.Ptr(int64(999))})
	pulled, _ := h.repo.PullOutbound(ctx, "acc2", 1, time.Hour) // k3 → DISPATCHED
	if len(pulled) != 1 || pulled[0].IdempotencyKey != "k3" {
		t.Fatalf("pull = %+v", pulled)
	}

	// 列表（按 updated_at DESC, id DESC：k3 被 pull/ack 后更新，排最前）
	all := decodeBody(t, h.call(t, http.MethodGet, "/v1/admin/outbound", nil, auth))
	if all["total"] != float64(4) || len(all["items"].([]any)) != 4 {
		t.Fatalf("outbound all = %v", all)
	}
	item := all["items"].([]any)[0].(map[string]any)
	if item["idempotency_key"] != "k3" || item["state"] != "DISPATCHED" || item["updated_at"] != "2026-01-05T10:00:04.000Z" {
		t.Fatalf("outbound item = %v", item)
	}
	var k4 map[string]any
	for _, it := range all["items"].([]any) {
		if m := it.(map[string]any); m["idempotency_key"] == "k4" {
			k4 = m
		}
	}
	if k4 == nil || k4["account_id"] != "acc1" || k4["chat_id"] != float64(1001) || k4["state"] != "PENDING" ||
		k4["action_type"] != "SEND_REPLY" || k4["attempts"] != float64(0) || k4["max_attempts"] != float64(5) ||
		k4["payload"].(map[string]any)["text"] != "k4" || k4["created_at"] == nil || k4["updated_at"] == nil || k4["next_run_at"] == nil {
		t.Fatalf("outbound k4 = %v", k4)
	}
	// 过滤 state / account_id / chat_id
	failed := decodeBody(t, h.call(t, http.MethodGet, "/v1/admin/outbound?state=FAILED", nil, auth))
	if failed["total"] != float64(1) {
		t.Fatalf("state filter = %v", failed["total"])
	}
	fi := failed["items"].([]any)[0].(map[string]any)
	if fi["idempotency_key"] != "k1" || fi["last_error"] != "send failed" {
		t.Fatalf("failed item = %v", fi)
	}
	sent := decodeBody(t, h.call(t, http.MethodGet, "/v1/admin/outbound?state=SENT", nil, auth))
	if sent["total"] != float64(1) || sent["items"].([]any)[0].(map[string]any)["sent_msg_id"] != float64(999) {
		t.Fatalf("sent = %v", sent)
	}
	disp := decodeBody(t, h.call(t, http.MethodGet, "/v1/admin/outbound?state=DISPATCHED", nil, auth))
	if disp["total"] != float64(1) || disp["items"].([]any)[0].(map[string]any)["lease_until"] == nil {
		t.Fatalf("dispatched = %v", disp)
	}
	if b := decodeBody(t, h.call(t, http.MethodGet, "/v1/admin/outbound?account_id=acc2", nil, auth)); b["total"] != float64(1) {
		t.Fatalf("account filter = %v", b["total"])
	}
	if b := decodeBody(t, h.call(t, http.MethodGet, "/v1/admin/outbound?chat_id=1001", nil, auth)); b["total"] != float64(3) {
		t.Fatalf("chat filter = %v", b["total"])
	}
	if b := decodeBody(t, h.call(t, http.MethodGet, "/v1/admin/outbound?page=2&page_size=3", nil, auth)); b["total"] != float64(4) || len(b["items"].([]any)) != 1 {
		t.Fatalf("paging = %v", b)
	}
	if r := h.call(t, http.MethodGet, "/v1/admin/outbound?state=BOGUS", nil, auth); r.Code != 400 {
		t.Fatalf("bad state = %d", r.Code)
	}
	if r := h.call(t, http.MethodGet, "/v1/admin/outbound?chat_id=x", nil, auth); r.Code != 400 {
		t.Fatalf("bad chat_id = %d", r.Code)
	}

	// retry FAILED → 200 {ok, state:PENDING}；重置 attempts=0、next_run_at=now
	now := h.clock.t
	r1 := h.call(t, http.MethodPost, "/v1/admin/outbound/k1/retry", nil, auth)
	if r1.Code != 200 {
		t.Fatalf("retry failed = %d %s", r1.Code, r1.Body.String())
	}
	if b := decodeBody(t, r1); b["ok"] != true || b["state"] != "PENDING" {
		t.Fatalf("retry body = %v", b)
	}
	rec, _ := h.repo.GetOutbound(ctx, "k1")
	if rec == nil || rec.State != domain.OutboundPending || rec.Attempts != 0 || rec.LastError != "" {
		t.Fatalf("after retry = %+v", rec)
	}
	// retry DISPATCHED（k3）→ 200 {ok, state:DISPATCHED}，lease_until 置为 now-1s
	r3 := h.call(t, http.MethodPost, "/v1/admin/outbound/k3/retry", nil, auth)
	if r3.Code != 200 || decodeBody(t, r3)["state"] != "DISPATCHED" {
		t.Fatalf("retry dispatched = %d %s", r3.Code, r3.Body.String())
	}
	rows, _, _ := h.repo.ListOutbound(ctx, domain.OutboundFilter{State: "DISPATCHED"})
	if len(rows) != 1 || rows[0].LeaseUntil == nil || !rows[0].LeaseUntil.Equal(now.Add(-time.Second)) {
		t.Fatalf("lease release wrong: %+v", rows)
	}
	// 非 FAILED/DISPATCHED → 409 invalid_state
	r2 := h.call(t, http.MethodPost, "/v1/admin/outbound/k2/retry", nil, auth)
	if r2.Code != http.StatusConflict || decodeBody(t, r2)["error"] != "invalid_state" {
		t.Fatalf("retry SENT = %d %s", r2.Code, r2.Body.String())
	}
	if r := h.call(t, http.MethodPost, "/v1/admin/outbound/k4/retry", nil, auth); r.Code != http.StatusConflict {
		t.Fatalf("retry PENDING = %d", r.Code)
	}
	// 不存在 → 404
	if r := h.call(t, http.MethodPost, "/v1/admin/outbound/nope/retry", nil, auth); r.Code != http.StatusNotFound {
		t.Fatalf("retry missing = %d", r.Code)
	}
	// 审计 outbound.retry
	if a := h.auditByAction(t, "outbound.retry"); len(a) != 2 || a[0].Actor != "token" {
		t.Fatalf("outbound.retry audit = %+v", a)
	}
}

// ---------------- 模板列表 / 审计 ----------------

func TestAdminTemplateList(t *testing.T) {
	h := newAPITestApp(t, apiTestOpts{adminToken: "adm"})
	auth := map[string]string{"x-admin-token": "adm"}

	// 初始全部来自场景包（pack）
	rec := h.call(t, http.MethodGet, "/v1/admin/reply-templates", nil, auth)
	if rec.Code != 200 {
		t.Fatalf("templates list = %d body=%s", rec.Code, rec.Body.String())
	}
	body := decodeBody(t, rec)
	tpls := body["templates"].([]any)
	if len(tpls) != 16 {
		t.Fatalf("templates len = %d", len(tpls))
	}
	if body["version"] != float64(1) {
		t.Fatalf("version = %v", body["version"])
	}
	found := map[string]map[string]any{}
	for _, it := range tpls {
		m := it.(map[string]any)
		found[m["key"].(string)] = m
	}
	if found["refunded"]["source"] != "pack" || found["refunded"]["text"] != "退了" || found["refunded"]["updated_at"] != nil {
		t.Fatalf("pack template = %v", found["refunded"])
	}
	// 覆盖一条 → source 变 db，带 updated_at / updated_by
	put := h.call(t, http.MethodPut, "/v1/admin/reply-templates/refunded", map[string]any{"text": "已退款", "actor": "alice"}, auth)
	if put.Code != 200 {
		t.Fatalf("put template = %d body=%s", put.Code, put.Body.String())
	}
	h.clock.t = h.clock.t.Add(time.Minute)
	body = decodeBody(t, h.call(t, http.MethodGet, "/v1/admin/reply-templates", nil, auth))
	if body["version"] != float64(2) {
		t.Fatalf("version after put = %v", body["version"])
	}
	found = map[string]map[string]any{}
	for _, it := range body["templates"].([]any) {
		m := it.(map[string]any)
		found[m["key"].(string)] = m
	}
	if found["refunded"]["source"] != "db" || found["refunded"]["text"] != "已退款" || found["refunded"]["updated_by"] != "alice" || found["refunded"]["updated_at"] == nil {
		t.Fatalf("db template = %v", found["refunded"])
	}
	if found["rate_reply"]["source"] != "pack" {
		t.Fatalf("other template should stay pack: %v", found["rate_reply"])
	}
	// 新增一个不在场景包里的 key（通过 PUT 写入）也出现在列表
	_ = h.call(t, http.MethodPut, "/v1/admin/reply-templates/custom_key", map[string]any{"text": "自定义"}, auth)
	body = decodeBody(t, h.call(t, http.MethodGet, "/v1/admin/reply-templates", nil, auth))
	if len(body["templates"].([]any)) != 17 {
		t.Fatalf("templates after custom = %d", len(body["templates"].([]any)))
	}
}

func TestAdminAuditList(t *testing.T) {
	h := newAPITestApp(t, apiTestOpts{adminToken: "adm"})
	auth := map[string]string{"x-admin-token": "adm"}
	// 通过真实写接口产生审计：create account ×2 + kill-switch（不写审计）+ group 不存在（不写）
	_ = h.call(t, http.MethodPost, "/v1/admin/accounts", map[string]any{"account_id": "acc1"}, auth)
	h.clock.t = h.clock.t.Add(time.Second)
	_ = h.call(t, http.MethodPost, "/v1/admin/accounts", map[string]any{"account_id": "acc2"}, auth)
	// 也直接写一条其它 action 的审计（带 detail）
	_ = h.repo.AppendAudit(t.Context(), "default", "rate.update", map[string]any{"scope": "NORMAL"}, "admin")
	_ = h.repo.AppendAudit(t.Context(), "other-tenant", "account.create", map[string]any{}, "x")

	all := decodeBody(t, h.call(t, http.MethodGet, "/v1/admin/audit", nil, auth))
	if all["total"] != float64(3) || len(all["items"].([]any)) != 3 {
		t.Fatalf("audit all = %v", all)
	}
	top := all["items"].([]any)[0].(map[string]any)
	if top["action"] != "rate.update" || top["actor"] != "admin" || top["detail"].(map[string]any)["scope"] != "NORMAL" || top["created_at"] != "2026-01-05T10:00:01.000Z" {
		t.Fatalf("audit top = %v", top)
	}
	if _, hasTenant := top["tenantId"]; hasTenant {
		t.Fatalf("audit view should be snake_case: %v", top)
	}
	// action 过滤 + 分页
	only := decodeBody(t, h.call(t, http.MethodGet, "/v1/admin/audit?action=account.create", nil, auth))
	if only["total"] != float64(2) {
		t.Fatalf("audit action filter = %v", only)
	}
	page := decodeBody(t, h.call(t, http.MethodGet, "/v1/admin/audit?page=2&page_size=2", nil, auth))
	if page["total"] != float64(3) || len(page["items"].([]any)) != 1 || page["items"].([]any)[0].(map[string]any)["action"] != "account.create" {
		t.Fatalf("audit paging = %v", page)
	}
}

// ---------------- 鉴权边界 ----------------

func TestAdminAuthEdgeCases(t *testing.T) {
	h := newAPITestApp(t, apiTestOpts{adminToken: "adm", apiToken: "api"})
	// /v1/adminx 不是管理路径 → 走旧接口 API_TOKEN
	if rec := h.call(t, http.MethodGet, "/v1/adminx", nil, map[string]string{"x-admin-token": "adm"}); rec.Code != 401 {
		t.Fatalf("/v1/adminx should require api token, got %d", rec.Code)
	}
	if rec := h.call(t, http.MethodGet, "/v1/adminx", nil, map[string]string{"x-api-token": "api"}); rec.Code != 404 {
		t.Fatalf("/v1/adminx with api token = %d", rec.Code)
	}
	// 管理接口不接受 API_TOKEN
	if rec := h.call(t, http.MethodGet, "/v1/admin/me", nil, map[string]string{"x-api-token": "api"}); rec.Code != 401 {
		t.Fatalf("api token on admin = %d", rec.Code)
	}
	// 旧接口不接受 ADMIN_TOKEN
	if rec := h.call(t, http.MethodGet, "/v1/outbound/pull", nil, map[string]string{"x-admin-token": "adm"}); rec.Code != 401 {
		t.Fatalf("admin token on legacy = %d", rec.Code)
	}
	// /v1/admin 本身（无尾斜杠）也受管理鉴权
	if rec := h.call(t, http.MethodGet, "/v1/admin", nil, nil); rec.Code != 401 {
		t.Fatalf("/v1/admin no token = %d", rec.Code)
	}
	// /v1/gateway 仍跳过全局鉴权
	if rec := h.call(t, http.MethodGet, "/v1/gateway/anything", nil, nil); rec.Code != 404 {
		t.Fatalf("/v1/gateway skip auth = %d", rec.Code)
	}
	// 仅配置 ADMIN_SESSION_SECRET（ADMIN_TOKEN 为空）：login 503，但 token 鉴权被关闭，cookie 可用
	h2 := newAPITestApp(t, apiTestOpts{sessionSecret: "sec"})
	if rec := h2.call(t, http.MethodPost, "/v1/admin/login", map[string]any{"token": ""}, nil); rec.Code != 503 {
		t.Fatalf("login with only secret = %d", rec.Code)
	}
	// 非本机来源、无凭据 → 401（不是 403：因为配置了 secret）
	if rec := h2.callFrom(t, "192.0.2.1:1", http.MethodGet, "/v1/admin/me", nil, nil); rec.Code != 401 {
		t.Fatalf("remote me with only secret = %d", rec.Code)
	}
	// 手工构造一个用 "sec" 签名的 cookie 可通过
	h2.server.deps.AdminToken = ""
	cookie, err := h2.server.mintSessionCookie(httptest.NewRequest(http.MethodPost, "/v1/admin/login", nil), h2.clock.now())
	if err != nil {
		t.Fatal(err)
	}
	if rec := h2.callFrom(t, "192.0.2.1:1", http.MethodGet, "/v1/admin/me", nil, map[string]string{"Cookie": cookieHeader(cookie)}); rec.Code != 200 {
		t.Fatalf("cookie-only me = %d body=%s", rec.Code, rec.Body.String())
	}
	// JSON body 响应（错误格式统一 {error, message}）
	rec := h.call(t, http.MethodGet, "/v1/admin/nope", nil, map[string]string{"x-admin-token": "adm"})
	if rec.Code != 404 {
		t.Fatalf("unknown admin route = %d", rec.Code)
	}
	var e errorResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &e)
	if e.Error != "not_found" || e.Message == "" {
		t.Fatalf("404 body = %+v", e)
	}
}

// ---------------- 边界与异常输入 ----------------

func TestAdminEdgeInputs(t *testing.T) {
	h := newAPITestApp(t, apiTestOpts{adminToken: "adm"})
	auth := map[string]string{"x-admin-token": "adm"}

	// 非法 JSON / 非对象 JSON → 400
	for _, raw := range []string{"{not json", "[1,2,3]"} {
		if r := h.call(t, http.MethodPost, "/v1/admin/accounts", raw, auth); r.Code != 400 {
			t.Fatalf("create account with %q = %d body=%s", raw, r.Code, r.Body.String())
		}
		if r := h.call(t, http.MethodPost, "/v1/admin/login", raw, nil); r.Code != 400 {
			t.Fatalf("login with %q = %d", raw, r.Code)
		}
	}
	// 空 body 的写接口：groups 新建缺字段 → 400；logout 空 body → 204（token 鉴权）
	if r := h.call(t, http.MethodPost, "/v1/admin/groups", nil, auth); r.Code != 400 {
		t.Fatalf("create group empty body = %d", r.Code)
	}
	if r := h.call(t, http.MethodPost, "/v1/admin/logout", nil, auth); r.Code != http.StatusNoContent {
		t.Fatalf("logout empty body = %d", r.Code)
	}

	// page_size 上限 200：page_size=9999 被夹到 200（用 201 条日志验证）
	ctx := t.Context()
	for i := 0; i < 201; i++ {
		_ = h.repo.InsertLog(ctx, domain.MessageLogInput{Status: domain.LogReplied, ChatID: 1, TaskID: "t"})
	}
	if b := decodeBody(t, h.call(t, http.MethodGet, "/v1/admin/logs?page_size=9999", nil, auth)); b["total"] != float64(201) || len(b["items"].([]any)) != 200 {
		t.Fatalf("page_size cap: total=%v items=%d", b["total"], len(b["items"].([]any)))
	}
	// 非法 page / page_size 回落默认（page=0、page_size=abc → 第 1 页默认 50 条）
	if b := decodeBody(t, h.call(t, http.MethodGet, "/v1/admin/logs?page=0&page_size=abc", nil, auth)); len(b["items"].([]any)) != 50 {
		t.Fatalf("bad paging fallback items=%d", len(b["items"].([]any)))
	}

	// q 含 LIKE 通配符在内存仓储里按字面匹配（不应全命中）
	_ = h.repo.CreateAccount(ctx, domain.AccountRow{AccountID: "acc1"})
	_ = h.call(t, http.MethodPost, "/v1/admin/groups", map[string]any{"chat_id": 1001, "account_id": "acc1", "title": "alpha"}, auth)
	_ = h.call(t, http.MethodPost, "/v1/admin/groups", map[string]any{"chat_id": 2002, "account_id": "acc1", "title": "beta"}, auth)
	if b := decodeBody(t, h.call(t, http.MethodGet, "/v1/admin/groups?q=%25", nil, auth)); b["total"] != float64(0) {
		t.Fatalf("q=%% should match nothing literally, got %v", b["total"])
	}
	if b := decodeBody(t, h.call(t, http.MethodGet, "/v1/admin/groups?q=_", nil, auth)); b["total"] != float64(0) {
		t.Fatalf("q=_ should match nothing literally, got %v", b["total"])
	}

	// 空仓储的 overview 全 0
	h2 := newAPITestApp(t, apiTestOpts{adminToken: "adm"})
	ov := decodeBody(t, h2.call(t, http.MethodGet, "/v1/admin/overview", nil, auth))
	if ov["accounts"].(map[string]any)["total"] != float64(0) || ov["logs_1h_total"] != float64(0) || ov["tickets"].(map[string]any)["open"] != float64(0) {
		t.Fatalf("empty overview = %v", ov)
	}
	if logs1h, ok := ov["logs_1h"].([]any); !ok || len(logs1h) != 0 {
		t.Fatalf("empty logs_1h = %v", ov["logs_1h"])
	}

	// 账号 PATCH：null 值 → 400；cookie 鉴权 GET 不需要 CSRF
	if r := h.call(t, http.MethodPatch, "/v1/admin/accounts/acc1", map[string]any{"phone_masked": nil}, auth); r.Code != 400 {
		t.Fatalf("patch null phone = %d", r.Code)
	}
	c := h.login(t, "adm")
	if r := h.callCookie(t, http.MethodGet, "/v1/admin/accounts", nil, c, nil); r.Code != 200 {
		t.Fatalf("cookie GET accounts = %d", r.Code)
	}
	// cookie 鉴权 HEAD 也视为非 GET → 需 CSRF 头
	req := httptest.NewRequest(http.MethodHead, "/v1/admin/me", nil)
	req.Header.Set("Cookie", cookieHeader(c))
	rec := httptest.NewRecorder()
	h.server.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("cookie HEAD without CSRF = %d", rec.Code)
	}
}

func TestAdminLogsTimeRangeEdge(t *testing.T) {
	h := newAPITestApp(t, apiTestOpts{adminToken: "adm"})
	auth := map[string]string{"x-admin-token": "adm"}
	ctx := t.Context()
	_ = h.repo.InsertLog(ctx, domain.MessageLogInput{TaskID: "t1", Status: domain.LogReplied, ChatID: 1})
	h.clock.t = h.clock.t.Add(48 * time.Hour)
	_ = h.repo.InsertLog(ctx, domain.MessageLogInput{TaskID: "t2", Status: domain.LogReplied, ChatID: 1})
	// 只给 to（过去的时间）→ 以 to 为基准往前 24h：只剩 t1
	b := decodeBody(t, h.call(t, http.MethodGet, "/v1/admin/logs?to=2026-01-05T11:00:00Z", nil, auth))
	if b["total"] != float64(1) || b["items"].([]any)[0].(map[string]any)["task_id"] != "t1" {
		t.Fatalf("to-only window = %v", b)
	}
	// from 晚于 to → 400
	if r := h.call(t, http.MethodGet, "/v1/admin/logs?from=2026-01-06T00:00:00Z&to=2026-01-05T00:00:00Z", nil, auth); r.Code != 400 {
		t.Fatalf("from>to = %d", r.Code)
	}
	// 超出 from/to 之外为空
	b = decodeBody(t, h.call(t, http.MethodGet, "/v1/admin/logs?from=2026-01-01T00:00:00Z&to=2026-01-02T00:00:00Z", nil, auth))
	if b["total"] != float64(0) {
		t.Fatalf("empty window = %v", b)
	}
	// page 极大值不溢出
	if r := h.call(t, http.MethodGet, "/v1/admin/logs?page=999999999999999999999", nil, auth); r.Code != 200 {
		t.Fatalf("huge page = %d", r.Code)
	}
}

func TestAdminLiveMessagesShowsInboundTimestamp(t *testing.T) {
	h := newAPITestApp(t, apiTestOpts{adminToken: "adm"})
	auth := map[string]string{"x-admin-token": "adm"}
	ts := h.clock.now().UnixMilli()
	rec := h.call(t, http.MethodPost, "/v1/events/message", h.eventBody(func(m map[string]any) {
		m["text"] = "实时消息"
		m["msgTsMs"] = ts
		m["senderName"] = "张三"
		m["chatTitle"] = "无锡老司机"
		m["keyboard"] = []any{
			map[string]any{"text": "关注频道", "type": "url"},
			map[string]any{"text": "我已关注", "type": "callback"},
		}
	}), nil)
	if rec.Code != 200 {
		t.Fatalf("event status = %d body=%s", rec.Code, rec.Body.String())
	}
	body := decodeBody(t, h.call(t, http.MethodGet, "/v1/admin/live-messages", nil, auth))
	items, _ := body["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("live items = %v", body)
	}
	row := items[0].(map[string]any)
	if row["text"] != "实时消息" || row["sender_name"] != "张三" || row["chat_title"] != "无锡老司机" {
		t.Fatalf("live row = %v", row)
	}
	if row["from_bot"] != false || row["sender_kind"] != "user" {
		t.Fatalf("live sender = %v", row)
	}
	keyboard, _ := row["keyboard"].([]any)
	if len(keyboard) != 2 || keyboard[0] != "关注频道" || keyboard[1] != "我已关注" {
		t.Fatalf("keyboard = %v", row["keyboard"])
	}
	buttons, _ := row["keyboard_buttons"].([]any)
	if len(buttons) != 2 {
		t.Fatalf("keyboard_buttons = %v", row["keyboard_buttons"])
	}
	first, _ := buttons[0].(map[string]any)
	second, _ := buttons[1].(map[string]any)
	if first["type"] != "url" || second["type"] != "callback" {
		t.Fatalf("keyboard_buttons = %v", buttons)
	}
	if int64(row["msg_ts_ms"].(float64)) != ts {
		t.Fatalf("msg_ts_ms = %v want %d", row["msg_ts_ms"], ts)
	}
}

func TestAdminLiveClickEnqueuesButton(t *testing.T) {
	h := newAPITestApp(t, apiTestOpts{adminToken: "adm"})
	auth := map[string]string{"x-admin-token": "adm"}
	posted := h.call(t, http.MethodPost, "/v1/events/message", h.eventBody(func(m map[string]any) {
		m["text"] = ""
		m["keyboard"] = []any{"关注频道", "我已关注"}
	}), nil)
	if posted.Code != 200 {
		t.Fatalf("event status = %d body=%s", posted.Code, posted.Body.String())
	}
	live := decodeBody(t, h.call(t, http.MethodGet, "/v1/admin/live-messages", nil, auth))
	items, _ := live["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("live items = %v", live)
	}
	row := items[0].(map[string]any)
	chatID := int64(row["chat_id"].(float64))
	msgID := int64(row["msg_id"].(float64))
	clicked := h.call(t, http.MethodPost, "/v1/admin/live-messages/click", map[string]any{
		"chat_id": chatID,
		"msg_id":  msgID,
		"button":  "我已关注",
	}, auth)
	if clicked.Code != 200 {
		t.Fatalf("click status = %d body=%s", clicked.Code, clicked.Body.String())
	}
	body := decodeBody(t, clicked)
	key, _ := body["key"].(string)
	if key == "" {
		t.Fatalf("click body = %v", body)
	}
	out, err := h.repo.GetOutbound(t.Context(), key)
	if err != nil || out == nil {
		t.Fatalf("outbound = %v err=%v", out, err)
	}
	if out.ActionType != domain.OutboundClickSourceBtn || out.ReplyToMsgID != msgID || out.ChatID != chatID {
		t.Fatalf("outbound = %+v", out)
	}
	if out.Payload["buttonText"] != "我已关注" {
		t.Fatalf("payload = %v", out.Payload)
	}
	bad := h.call(t, http.MethodPost, "/v1/admin/live-messages/click", map[string]any{
		"chat_id": chatID,
		"msg_id":  msgID,
		"button":  "不存在",
	}, auth)
	if bad.Code != 400 {
		t.Fatalf("unknown button status = %d", bad.Code)
	}
}

func TestAdminRuntimeShowsRatesAndConnection(t *testing.T) {
	presence := &fakePresence{byID: map[string]AccountPresence{
		"acc1": {Online: true, Connected: true, Transport: "ws"},
	}}
	h := newAPITestApp(t, apiTestOpts{adminToken: "adm", presence: presence})
	auth := map[string]string{"x-admin-token": "adm"}
	if rec := h.call(t, http.MethodPost, "/v1/admin/accounts", map[string]any{"account_id": "acc1"}, auth); rec.Code != http.StatusCreated {
		t.Fatalf("create account = %d body=%s", rec.Code, rec.Body.String())
	}
	posted := h.call(t, http.MethodPost, "/v1/events/message", h.eventBody(func(m map[string]any) {
		m["text"] = "实时吞吐"
	}), nil)
	if posted.Code != 200 {
		t.Fatalf("event status = %d body=%s", posted.Code, posted.Body.String())
	}
	body := decodeBody(t, h.call(t, http.MethodGet, "/v1/admin/runtime", nil, auth))
	if body["received_total"] != float64(1) || body["processed_total"] != float64(1) {
		t.Fatalf("totals = %v", body)
	}
	if body["received_per_sec"] != float64(1) || body["processed_per_sec"] != float64(1) {
		t.Fatalf("rates = %v", body)
	}
	acc := body["accounts"].(map[string]any)
	if acc["total"] != float64(1) || acc["online"] != float64(1) || acc["connected"] != float64(1) {
		t.Fatalf("accounts = %v", acc)
	}
	if body["kill_switch"].(map[string]any)["enabled"] != false {
		t.Fatalf("kill_switch = %v", body["kill_switch"])
	}
	features, _ := body["features"].(map[string]any)
	items, _ := features["items"].([]any)
	if len(items) == 0 {
		t.Fatalf("features = %v", body["features"])
	}
}
