package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"telegram-cs-go/internal/scenario"
)

func testPack(t *testing.T) *scenario.ScenarioPack {
	t.Helper()
	p, err := scenario.LoadDir("../../scenario-packs/pix")
	if err != nil {
		t.Fatal(err)
	}
	_ = p.SetDebounceSec(0, false)
	return p
}

func newTestServer(t *testing.T, adminToken, apiToken string) (*Server, *KillSwitch) {
	t.Helper()
	h := newAPITestApp(t, apiTestOpts{adminToken: adminToken, apiToken: apiToken})
	return h.server, h.ks
}

func do(h http.Handler, method, path string, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestHealth(t *testing.T) {
	s, ks := newTestServer(t, "adm", "api")
	rec := do(s, http.MethodGet, "/v1/health", nil) // 配置了 token 也公开
	if rec.Code != 200 {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("content-type = %q", ct)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["ok"] != true || body["pack"] != "pix" || body["version"] != "3.0.0" || body["kill_switch"] != false || body["name"] == "" {
		t.Fatalf("health body wrong: %v", body)
	}
	ks.Set(true)
	rec = do(s, http.MethodGet, "/v1/health", nil)
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if body["kill_switch"] != true {
		t.Fatalf("kill_switch should reflect state: %v", body)
	}
	// 非 GET → 404（只有 GET /v1/health 路由；与 TS Fastify 未匹配路由 404 一致）
	if rec := do(s, http.MethodPost, "/v1/health", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("POST /v1/health status = %d", rec.Code)
	}
}

func TestAdminAuth(t *testing.T) {
	s, _ := newTestServer(t, "adm-token", "api-token")

	// 无 token → 401
	rec := do(s, http.MethodGet, "/v1/admin/anything", nil)
	if rec.Code != 401 {
		t.Fatalf("no token: status = %d", rec.Code)
	}
	var e errorResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &e)
	if e.Error != "unauthorized" || e.Message != "admin token 缺失或错误" {
		t.Fatalf("error body wrong: %+v", e)
	}
	// 错 token → 401
	if rec := do(s, http.MethodGet, "/v1/admin/anything", map[string]string{"x-admin-token": "wrong"}); rec.Code != 401 {
		t.Fatalf("wrong token: status = %d", rec.Code)
	}
	// api token 不能当 admin token
	if rec := do(s, http.MethodGet, "/v1/admin/anything", map[string]string{"x-api-token": "api-token"}); rec.Code != 401 {
		t.Fatalf("api token on admin path: status = %d", rec.Code)
	}
	// 正确 header → 通过鉴权，命中 404 JSON
	rec = do(s, http.MethodGet, "/v1/admin/anything", map[string]string{"x-admin-token": "adm-token"})
	if rec.Code != 404 {
		t.Fatalf("authorized unknown admin route: status = %d", rec.Code)
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &e)
	if e.Error != "not_found" {
		t.Fatalf("404 body wrong: %+v", e)
	}
	// Bearer
	if rec := do(s, http.MethodGet, "/v1/admin/anything", map[string]string{"Authorization": "Bearer adm-token"}); rec.Code != 404 {
		t.Fatalf("bearer admin: status = %d", rec.Code)
	}
}

func TestAPITokenAuth(t *testing.T) {
	s, _ := newTestServer(t, "adm-token", "api-token")
	// 旧兼容接口路径需要 API_TOKEN
	if rec := do(s, http.MethodGet, "/v1/outbound/pull", nil); rec.Code != 401 {
		t.Fatalf("no api token: status = %d", rec.Code)
	}
	var e errorResponse
	_ = json.Unmarshal(do(s, http.MethodGet, "/v1/outbound/pull", nil).Body.Bytes(), &e)
	if e.Error != "unauthorized" || e.Message != "api token 缺失或错误" {
		t.Fatalf("api 401 body wrong: %+v", e)
	}
	// 认证通过后进入旧路由：缺 account_id → 400
	if rec := do(s, http.MethodGet, "/v1/outbound/pull", map[string]string{"x-api-token": "api-token"}); rec.Code != 400 {
		t.Fatalf("header api token: status = %d", rec.Code)
	}
	if rec := do(s, http.MethodGet, "/v1/outbound/pull", map[string]string{"Authorization": "Bearer api-token"}); rec.Code != 400 {
		t.Fatalf("bearer api token: status = %d", rec.Code)
	}
	// admin token 不能当 api token
	if rec := do(s, http.MethodGet, "/v1/outbound/pull", map[string]string{"x-admin-token": "adm-token"}); rec.Code != 401 {
		t.Fatalf("admin token on api path: status = %d", rec.Code)
	}
}

func TestGatewayPathsSkipGlobalAuth(t *testing.T) {
	s, _ := newTestServer(t, "adm-token", "api-token")
	// 网关自己做每账号 token 鉴权；M0 尚未注册路由 → 直接 404 而不是 401
	if rec := do(s, http.MethodGet, "/v1/gateway/ws", nil); rec.Code != 404 {
		t.Fatalf("/v1/gateway/ws status = %d", rec.Code)
	}
	if rec := do(s, http.MethodPost, "/v1/gateway/acc1/events", nil); rec.Code != 404 {
		t.Fatalf("/v1/gateway/acc1/events status = %d", rec.Code)
	}
}

func TestNoTokensMeansOpen(t *testing.T) {
	// 按 docs/05 §5.2：ADMIN_TOKEN 与 ADMIN_SESSION_SECRET 均为空时，管理接口仅允许 127.0.0.1 / ::1 来源。
	s, _ := newTestServer(t, "", "")
	if rec := do(s, http.MethodGet, "/v1/health", nil); rec.Code != 200 {
		t.Fatalf("health = %d", rec.Code)
	}
	// httptest.NewRequest 默认 RemoteAddr = 192.0.2.1（非本机）→ 管理接口 403
	if rec := do(s, http.MethodGet, "/v1/admin/anything", nil); rec.Code != 403 {
		t.Fatalf("non-loopback admin = %d body=%s", rec.Code, rec.Body.String())
	}
	if rec := do(s, http.MethodGet, "/v1/admin/rates", nil); rec.Code != 403 {
		t.Fatalf("non-loopback admin rates = %d", rec.Code)
	}
	// 本机来源 → 放行（命中 404 JSON）
	for _, addr := range []string{"127.0.0.1:12345", "[::1]:12345"} {
		req := httptest.NewRequest(http.MethodGet, "/v1/admin/anything", nil)
		req.RemoteAddr = addr
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, req)
		if rec.Code != 404 {
			t.Fatalf("loopback %s admin = %d body=%s", addr, rec.Code, rec.Body.String())
		}
	}
	// 本机来源可以读写管理接口
	req := httptest.NewRequest(http.MethodGet, "/v1/admin/me", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"auth":"token"`) {
		t.Fatalf("loopback me = %d body=%s", rec.Code, rec.Body.String())
	}
	// 旧接口 API_TOKEN 为空 → 不校验（与 TS 版一致）
	if rec := do(s, http.MethodGet, "/v1/anything", nil); rec.Code != 404 {
		t.Fatalf("open api = %d", rec.Code)
	}
}
