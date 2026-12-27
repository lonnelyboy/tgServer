package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"telegram-cs-go/internal/domain"
	"telegram-cs-go/internal/media"
	"telegram-cs-go/internal/repo"
	"telegram-cs-go/internal/service"
)

// apiTestClock 可控时钟。
type apiTestClock struct{ t time.Time }

func (c *apiTestClock) now() time.Time { return c.t }

// apiTestOpts makeApp 选项。
type apiTestOpts struct {
	apiToken      string
	adminToken    string
	sessionSecret string
	cookieSecure  bool
	policy        func(p *domain.GroupPolicy)
	presence      PresenceSource
	web           http.Handler
	mount         []func(mux *http.ServeMux)
}

// apiTestHarness 对应 TS tests/api.test.ts 的 makeApp：内存仓储 + 全套 service + Server。
type apiTestHarness struct {
	server *Server
	clock  *apiTestClock
	repo   *repo.MemoryRepository
	ks     *KillSwitch
	seq    int
}

func newAPITestApp(t *testing.T, o apiTestOpts) *apiTestHarness {
	t.Helper()
	pack := testPack(t)
	clk := &apiTestClock{t: time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC)}
	now := clk.now
	r := repo.NewMemory(pack, &repo.MemoryOptions{Now: now})
	settings := service.NewSettingsService(r, &service.SettingsOptions{Now: now})
	dp := domain.NewGroupPolicy(0, "")
	dp.Enabled = true
	dp.CooldownSec = 0
	if o.policy != nil {
		o.policy(&dp)
	}
	feed := service.NewLiveFeed(50)
	stats := service.NewRuntimeStats(now)
	intake, err := service.NewIntakeService(service.IntakeOptions{Repo: r, Settings: settings, Pack: pack, Now: now, DefaultPolicy: &dp, LiveFeed: feed, Stats: stats})
	if err != nil {
		t.Fatal(err)
	}
	outbound := service.NewOutboundService(r, &service.OutboundOptions{Now: now})
	scheduler := service.NewSchedulerService(service.SchedulerOptions{Repo: r, Settings: settings, Pack: pack, LiveFeed: feed, Now: now})
	ks := &KillSwitch{}
	srv := New(Deps{
		Pack:          pack,
		AdminToken:    o.adminToken,
		APIToken:      o.apiToken,
		SessionSecret: o.sessionSecret,
		CookieSecure:  o.cookieSecure,
		Presence:      o.presence,
		Web:           o.web,
		Mount:         o.mount,
		KillSwitch:    ks,
		Repo:          r,
		Settings:      settings,
		Intake:        intake,
		Outbound:      outbound,
		Scheduler:     scheduler,
		Media:         media.NewMemoryStore(),
		LiveFeed:      feed,
		Stats:         stats,
		Now:           now,
	})
	return &apiTestHarness{server: srv, clock: clk, repo: r, ks: ks}
}

// eventBody 构造 POST /v1/events/message 的请求体（对应 TS h.userEvent）。
func (h *apiTestHarness) eventBody(mods ...func(m map[string]any)) map[string]any {
	h.seq++
	m := map[string]any{
		"tenantId":     "default",
		"eventId":      fmt.Sprintf("evt-%d", h.seq),
		"accountId":    "acc1",
		"chatId":       1001,
		"msgId":        5000 + h.seq,
		"topicRootId":  0,
		"userId":       777,
		"senderKind":   "user",
		"fromBot":      false,
		"isOut":        false,
		"msgType":      "text",
		"text":         "",
		"replyToMsgId": 0,
		"groupId":      "1001",
		"media":        []any{},
		"keyboard":     []any{},
		"msgTsMs":      h.clock.now().UnixMilli(),
	}
	for _, fn := range mods {
		fn(m)
	}
	return m
}

// call 发请求；body 非 nil 时序列化为 JSON。
// 默认来源地址为 127.0.0.1（未配置 ADMIN_TOKEN 时管理接口仅允许本机来源，docs/05 §5.2）；
// 需要模拟外部来源时用 callFrom。
func (h *apiTestHarness) call(t *testing.T, method, path string, body any, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	return h.callFrom(t, "127.0.0.1:50000", method, path, body, headers)
}

// callFrom 同 call，但指定 RemoteAddr（测试本机/非本机来源判定）。
func (h *apiTestHarness) callFrom(t *testing.T, remoteAddr, method, path string, body any, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if raw, ok := body.([]byte); ok {
			buf.Write(raw)
		} else if s, ok := body.(string); ok {
			buf.WriteString(s)
		} else if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	req.RemoteAddr = remoteAddr
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.server.ServeHTTP(rec, req)
	return rec
}

func decodeBody(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("响应不是 JSON 对象: %v body=%q", err, rec.Body.String())
	}
	return out
}

// ---------------- 测试 ----------------

func TestAPIHealth(t *testing.T) {
	h := newAPITestApp(t, apiTestOpts{})
	rec := h.call(t, http.MethodGet, "/v1/health", nil, nil)
	if rec.Code != 200 {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	body := decodeBody(t, rec)
	if body["ok"] != true || body["pack"] != "pix" {
		t.Fatalf("health body = %v", body)
	}
}

func TestAPIEventMessageQuickReplyPullAck(t *testing.T) {
	h := newAPITestApp(t, apiTestOpts{})
	rec := h.call(t, http.MethodPost, "/v1/events/message", h.eventBody(func(m map[string]any) { m["text"] = "费率多少" }), nil)
	if rec.Code != 200 {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	body := decodeBody(t, rec)
	if body["action"] != "QUICK_REPLIED" || body["replyText"] != "代收3.2% 代付1%" {
		t.Fatalf("event result = %v", body)
	}

	pull := h.call(t, http.MethodGet, "/v1/outbound/pull?account_id=acc1&limit=10", nil, nil)
	if pull.Code != 200 {
		t.Fatalf("pull status = %d body=%s", pull.Code, pull.Body.String())
	}
	pullBody := decodeBody(t, pull)
	items, _ := pullBody["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("items = %v", pullBody["items"])
	}
	item := items[0].(map[string]any)
	payload, _ := item["payload"].(map[string]any)
	if payload["text"] != "代收3.2% 代付1%" {
		t.Fatalf("payload = %v", payload)
	}
	key := item["idempotencyKey"].(string)

	ack := h.call(t, http.MethodPost, "/v1/outbound/"+url.PathEscape(key)+"/ack", map[string]any{"ok": true, "sentMsgId": 4321}, nil)
	if ack.Code != 200 {
		t.Fatalf("ack status = %d body=%s", ack.Code, ack.Body.String())
	}
	if ackBody := decodeBody(t, ack); ackBody["outcome"] != "SENT" {
		t.Fatalf("ack body = %v", ackBody)
	}
	rec2, err := h.repo.GetOutbound(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	if rec2 == nil || rec2.State != domain.OutboundSent || rec2.SentMsgID == nil || *rec2.SentMsgID != 4321 {
		t.Fatalf("outbound record = %+v", rec2)
	}
}

func TestAPIMissingFieldsAndPullMissingAccountID(t *testing.T) {
	h := newAPITestApp(t, apiTestOpts{})
	bad := h.call(t, http.MethodPost, "/v1/events/message", map[string]any{"text": "hi"}, nil)
	if bad.Code != 400 {
		t.Fatalf("bad event status = %d body=%s", bad.Code, bad.Body.String())
	}
	if b := decodeBody(t, bad); b["error"] != "bad_request" {
		t.Fatalf("bad event body = %v", b)
	}
	pull := h.call(t, http.MethodGet, "/v1/outbound/pull", nil, nil)
	if pull.Code != 400 {
		t.Fatalf("pull status = %d", pull.Code)
	}
}

func TestAPIEndpointTokenAuth(t *testing.T) {
	h := newAPITestApp(t, apiTestOpts{apiToken: "api-secret", adminToken: "adm-secret"})
	if rec := h.call(t, http.MethodGet, "/v1/health", nil, nil); rec.Code != 200 {
		t.Fatalf("health = %d", rec.Code)
	}
	if rec := h.call(t, http.MethodPost, "/v1/events/message", map[string]any{}, nil); rec.Code != 401 {
		t.Fatalf("no token: %d", rec.Code)
	}
	if rec := h.call(t, http.MethodPost, "/v1/events/message", map[string]any{}, map[string]string{"x-api-token": "wrong"}); rec.Code != 401 {
		t.Fatalf("wrong token: %d", rec.Code)
	}
	if rec := h.call(t, http.MethodPost, "/v1/events/message", map[string]any{}, map[string]string{"x-api-token": "api-secret"}); rec.Code != 400 {
		t.Fatalf("ok api token but bad body: %d", rec.Code)
	}
	if rec := h.call(t, http.MethodGet, "/v1/admin/rates", nil, nil); rec.Code != 401 {
		t.Fatalf("admin no token: %d", rec.Code)
	}
	if rec := h.call(t, http.MethodGet, "/v1/admin/rates", nil, map[string]string{"Authorization": "Bearer adm-secret"}); rec.Code != 200 {
		t.Fatalf("admin bearer: %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestAPIRateChangeTakesEffectImmediately(t *testing.T) {
	h := newAPITestApp(t, apiTestOpts{})
	put := h.call(t, http.MethodPut, "/v1/admin/rates", map[string]any{"scope": "NORMAL", "rate": 5.5, "mode": "MANUAL", "actor": "ops"}, nil)
	if put.Code != 200 {
		t.Fatalf("put status = %d body=%s", put.Code, put.Body.String())
	}
	putBody := decodeBody(t, put)
	meta, _ := putBody["meta"].(map[string]any)
	if meta["version"] != float64(2) {
		t.Fatalf("meta = %v", meta)
	}
	rates, _ := putBody["rates"].(map[string]any)
	normal, _ := rates["NORMAL"].(map[string]any)
	if normal["rate"] != 5.5 {
		t.Fatalf("rates = %v", rates)
	}

	ev := map[string]any{
		"accountId": "acc1", "chatId": 1001, "msgId": 60001, "text": "汇率多少",
		"msgTsMs": h.clock.now().UnixMilli(), "userId": 1,
	}
	res := h.call(t, http.MethodPost, "/v1/events/message", ev, nil)
	if res.Code != 200 {
		t.Fatalf("event status = %d body=%s", res.Code, res.Body.String())
	}
	if body := decodeBody(t, res); body["replyText"] != "今日雷亚尔（BRL）下发 USDT价格：5.5" {
		t.Fatalf("reply = %v", body)
	}
}

func TestAPIRateFeeValidationErrors(t *testing.T) {
	h := newAPITestApp(t, apiTestOpts{})
	if rec := h.call(t, http.MethodPut, "/v1/admin/rates", map[string]any{"scope": "XX", "rate": 5.5}, nil); rec.Code != 400 {
		t.Fatalf("bad scope: %d body=%s", rec.Code, rec.Body.String())
	}
	if rec := h.call(t, http.MethodPut, "/v1/admin/rates", map[string]any{"scope": "VIP", "rate": -1}, nil); rec.Code != 400 {
		t.Fatalf("bad rate: %d body=%s", rec.Code, rec.Body.String())
	}
	rec := h.call(t, http.MethodPut, "/v1/admin/fees", map[string]any{"scope": "VIP", "collect_pct": "x", "payout_pct": 1}, nil)
	if rec.Code != 400 {
		t.Fatalf("bad fee: %d body=%s", rec.Code, rec.Body.String())
	}
	if b := decodeBody(t, rec); b["error"] != "validation" {
		t.Fatalf("bad fee body = %v", b)
	}
}

func TestAPIAdminSettingsEndpoints(t *testing.T) {
	h := newAPITestApp(t, apiTestOpts{})

	fee := h.call(t, http.MethodPut, "/v1/admin/fees", map[string]any{"scope": "VIP", "collect_pct": 2.8, "payout_pct": 0.9}, nil)
	if fee.Code != 200 {
		t.Fatalf("fee status = %d body=%s", fee.Code, fee.Body.String())
	}
	feeBody := decodeBody(t, fee)
	fees, _ := feeBody["fees"].(map[string]any)
	vip, _ := fees["VIP"].(map[string]any)
	if vip["collectPct"] != 2.8 {
		t.Fatalf("fees = %v", fees)
	}

	vipAdd := h.call(t, http.MethodPost, "/v1/admin/vip-groups", map[string]any{"chat_ids": []int64{20001, 20002}}, nil)
	if vipAdd.Code != 200 {
		t.Fatalf("vip add status = %d body=%s", vipAdd.Code, vipAdd.Body.String())
	}
	if ids := decodeBody(t, vipAdd)["chat_ids"].([]any); len(ids) != 2 || ids[0] != float64(20001) || ids[1] != float64(20002) {
		t.Fatalf("vip add = %v", ids)
	}
	vipList := h.call(t, http.MethodGet, "/v1/admin/vip-groups", nil, nil)
	if ids := decodeBody(t, vipList)["chat_ids"].([]any); len(ids) != 2 {
		t.Fatalf("vip list = %v", ids)
	}
	vipDel := h.call(t, http.MethodDelete, "/v1/admin/vip-groups/20002", nil, nil)
	if ids := decodeBody(t, vipDel)["chat_ids"].([]any); len(ids) != 1 || ids[0] != float64(20001) {
		t.Fatalf("vip del = %v", ids)
	}

	kgGet := h.call(t, http.MethodGet, "/v1/admin/keyword-groups/channel_stuck", nil, nil)
	if kgGet.Code != 200 {
		t.Fatalf("kg get status = %d body=%s", kgGet.Code, kgGet.Body.String())
	}
	kgGroup, _ := decodeBody(t, kgGet)["group"].(map[string]any)
	kw, _ := kgGroup["keywords"].([]any)
	found := false
	for _, k := range kw {
		if k == "卡单了" {
			found = true
		}
	}
	if !found {
		t.Fatalf("kg keywords = %v", kw)
	}

	kgPut := h.call(t, http.MethodPut, "/v1/admin/keyword-groups/channel_stuck", map[string]any{
		"keywords":          []string{"卡单了", "加急处理"},
		"presets":           []map[string]any{{"text": "催促银行了"}, {"text": "已加急"}},
		"active_reply_text": "已加急",
	}, nil)
	if kgPut.Code != 200 {
		t.Fatalf("kg put status = %d body=%s", kgPut.Code, kgPut.Body.String())
	}
	putGroup, _ := decodeBody(t, kgPut)["group"].(map[string]any)
	putKw, _ := putGroup["keywords"].([]any)
	if len(putKw) != 2 || putKw[0] != "卡单了" || putKw[1] != "加急处理" || putGroup["activeReplyText"] != "已加急" {
		t.Fatalf("kg put group = %v", putGroup)
	}

	act := h.call(t, http.MethodPost, "/v1/admin/keyword-groups/channel_stuck/activate", map[string]any{"text": "催促银行了"}, nil)
	if act.Code != 200 {
		t.Fatalf("activate status = %d body=%s", act.Code, act.Body.String())
	}
	actGroup, _ := decodeBody(t, act)["group"].(map[string]any)
	if actGroup["activeReplyText"] != "催促银行了" {
		t.Fatalf("activate group = %v", actGroup)
	}

	if rec := h.call(t, http.MethodGet, "/v1/admin/keyword-groups/nope", nil, nil); rec.Code != 404 {
		t.Fatalf("missing kg status = %d", rec.Code)
	}

	tplGet := h.call(t, http.MethodGet, "/v1/admin/reply-templates/payout_success_prompt", nil, nil)
	if tplGet.Code != 200 {
		t.Fatalf("tpl get status = %d", tplGet.Code)
	}
	if text, _ := decodeBody(t, tplGet)["text"].(string); !bytes.Contains([]byte(text), []byte("确认下发")) {
		t.Fatalf("tpl text = %q", text)
	}
	tplPut := h.call(t, http.MethodPut, "/v1/admin/reply-templates/payout_success_prompt", map[string]any{"text": "请两位确认"}, nil)
	if tplPut.Code != 200 {
		t.Fatalf("tpl put status = %d body=%s", tplPut.Code, tplPut.Body.String())
	}
	if text := decodeBody(t, tplPut)["text"]; text != "请两位确认" {
		t.Fatalf("tpl put text = %v", text)
	}

	meta := h.call(t, http.MethodGet, "/v1/admin/settings/meta", nil, nil)
	if meta.Code != 200 {
		t.Fatalf("meta status = %d", meta.Code)
	}
	metaBody := decodeBody(t, meta)
	if v, _ := metaBody["version"].(float64); v < 6 {
		t.Fatalf("meta version = %v", metaBody["version"])
	}
	audit, _ := metaBody["audit"].([]any)
	if len(audit) < 6 {
		t.Fatalf("audit = %v", metaBody["audit"])
	}
}

func TestAPIKillSwitch(t *testing.T) {
	h := newAPITestApp(t, apiTestOpts{})
	on := h.call(t, http.MethodPost, "/v1/admin/kill-switch", map[string]any{"enabled": true}, nil)
	if decodeBody(t, on)["enabled"] != true {
		t.Fatalf("kill switch on = %s", on.Body.String())
	}
	r1 := h.call(t, http.MethodPost, "/v1/events/message", h.eventBody(func(m map[string]any) { m["text"] = "费率多少" }), nil)
	b1 := decodeBody(t, r1)
	if b1["action"] != "IGNORED" || b1["reason"] != "kill_switch" {
		t.Fatalf("kill switch event = %v", b1)
	}
	h.call(t, http.MethodPost, "/v1/admin/kill-switch", map[string]any{"enabled": false}, nil)
	r2 := h.call(t, http.MethodPost, "/v1/events/message", h.eventBody(func(m map[string]any) { m["text"] = "费率多少" }), nil)
	if decodeBody(t, r2)["action"] != "QUICK_REPLIED" {
		t.Fatalf("after kill switch off = %s", r2.Body.String())
	}
}

func TestAPIShardHeartbeatAndQuery(t *testing.T) {
	h := newAPITestApp(t, apiTestOpts{})
	hb := h.call(t, http.MethodPost, "/v1/shards/acc1/heartbeat", nil, nil)
	if hb.Code != 200 {
		t.Fatalf("heartbeat status = %d body=%s", hb.Code, hb.Body.String())
	}
	hbBody := decodeBody(t, hb)
	account, _ := hbBody["account"].(map[string]any)
	if account["lastHeartbeatAt"] == nil || hbBody["at"] == nil {
		t.Fatalf("heartbeat body = %v", hbBody)
	}
	info := h.call(t, http.MethodGet, "/v1/shards/acc1", nil, nil)
	if info.Code != 200 {
		t.Fatalf("shard info status = %d", info.Code)
	}
	none := h.call(t, http.MethodGet, "/v1/shards/nope", nil, nil)
	if none.Code != 404 {
		t.Fatalf("unknown shard status = %d", none.Code)
	}
}

func TestAPIMediaCache(t *testing.T) {
	h := newAPITestApp(t, apiTestOpts{})
	put := h.call(t, http.MethodPut, "/v1/media/photo:1001:1", map[string]any{"base64": "aGVsbG8=", "mime": "image/jpeg"}, nil)
	if put.Code != 200 {
		t.Fatalf("media put status = %d body=%s", put.Code, put.Body.String())
	}
	get := h.call(t, http.MethodGet, "/v1/media/photo:1001:1", nil, nil)
	if get.Code != 200 {
		t.Fatalf("media get status = %d", get.Code)
	}
	gb := decodeBody(t, get)
	if gb["base64"] != "aGVsbG8=" || gb["mime"] != "image/jpeg" {
		t.Fatalf("media get body = %v", gb)
	}
	if rec := h.call(t, http.MethodPut, "/v1/media/photo:1:1", map[string]any{"base64": ""}, nil); rec.Code != 400 {
		t.Fatalf("empty base64 status = %d", rec.Code)
	}
	if rec := h.call(t, http.MethodPut, "/v1/media/photo:1:1", map[string]any{"base64": "not base64!!"}, nil); rec.Code != 400 {
		t.Fatalf("bad base64 status = %d", rec.Code)
	}
	if rec := h.call(t, http.MethodGet, "/v1/media/nope", nil, nil); rec.Code != 404 {
		t.Fatalf("missing media status = %d", rec.Code)
	}
}

func TestAPISchedulerTick(t *testing.T) {
	h := newAPITestApp(t, apiTestOpts{})
	rec := h.call(t, http.MethodPost, "/v1/admin/scheduler/tick", nil, nil)
	if rec.Code != 200 {
		t.Fatalf("tick status = %d body=%s", rec.Code, rec.Body.String())
	}
	body := decodeBody(t, rec)
	if body["humanized"] != float64(0) || body["repliedAbnormal"] != float64(0) || body["requeuedOutbound"] != float64(0) {
		t.Fatalf("tick body = %v", body)
	}
	details, ok := body["details"].([]any)
	if !ok || len(details) != 0 {
		t.Fatalf("details = %v", body["details"])
	}
}
