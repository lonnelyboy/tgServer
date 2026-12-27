package gateway

// 测试脚手架：内存仓储 + 配置服务 + 接入/下行/调度服务，统一可控时钟；
// 对应 TS tests/_harness.ts 与 tests/gatewayWs.test.ts 的 startApp / WsClient。

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"telegram-cs-go/internal/domain"
	"telegram-cs-go/internal/media"
	"telegram-cs-go/internal/repo"
	"telegram-cs-go/internal/scenario"
	"telegram-cs-go/internal/service"
)

// ---------------- 时钟 / harness ----------------

type gwTestClock struct{ t time.Time }

func (c *gwTestClock) now() time.Time { return c.t }

func (c *gwTestClock) advance(ms int64) { c.t = c.t.Add(time.Duration(ms) * time.Millisecond) }

type gwHarness struct {
	pack      *scenario.ScenarioPack
	repo      *repo.MemoryRepository
	settings  *service.SettingsService
	intake    *service.IntakeService
	outbound  *service.OutboundService
	scheduler *service.SchedulerService
	clock     *gwTestClock
	seq       int
}

func gwMakeHarness(t *testing.T, hasPolicy bool, policy func(p *domain.GroupPolicy)) *gwHarness {
	t.Helper()
	pack, err := scenario.LoadDir("../../scenario-packs/pix")
	if err != nil {
		t.Fatalf("加载场景包失败: %v", err)
	}
	_ = pack.SetDebounceSec(0, false)
	clk := &gwTestClock{t: time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC)}
	r := repo.NewMemory(pack, &repo.MemoryOptions{Now: clk.now})
	basePolicy := func(fn func(p *domain.GroupPolicy)) domain.GroupPolicy {
		p := domain.NewGroupPolicy(0, "")
		p.Enabled = true
		p.CooldownSec = 0
		if fn != nil {
			fn(&p)
		}
		return p
	}
	if hasPolicy {
		p := basePolicy(policy)
		p.ChatID = 1001
		p.AccountID = "acc1"
		if err := r.UpsertPolicy(context.Background(), p); err != nil {
			t.Fatalf("写入群策略失败: %v", err)
		}
	}
	settings := service.NewSettingsService(r, &service.SettingsOptions{Now: clk.now})
	dp := basePolicy(policy)
	intake, err := service.NewIntakeService(service.IntakeOptions{
		Repo:          r,
		Settings:      settings,
		Pack:          pack,
		Now:           clk.now,
		DefaultPolicy: &dp,
	})
	if err != nil {
		t.Fatalf("创建 intake 失败: %v", err)
	}
	outbound := service.NewOutboundService(r, &service.OutboundOptions{Now: clk.now})
	scheduler := service.NewSchedulerService(service.SchedulerOptions{Repo: r, Settings: settings, Pack: pack, Now: clk.now})
	return &gwHarness{
		pack:      pack,
		repo:      r,
		settings:  settings,
		intake:    intake,
		outbound:  outbound,
		scheduler: scheduler,
		clock:     clk,
	}
}

func (h *gwHarness) advance(ms int64) { h.clock.advance(ms) }

func (h *gwHarness) userEvent(mods ...func(*domain.InboundEvent)) domain.InboundEvent {
	h.seq++
	ev := domain.InboundEvent{
		TenantID:    "default",
		EventID:     "evt-" + strconv.Itoa(h.seq),
		AccountID:   "acc1",
		ChatID:      1001,
		MsgID:       int64(5000 + h.seq),
		TopicRootID: 0,
		UserID:      777,
		SenderKind:  domain.SenderUser,
		MsgType:     domain.MsgText,
		GroupID:     "1001",
		Media:       []domain.MediaRef{},
		Keyboard:    []string{},
		MsgTsMs:     h.clock.now().UnixMilli(),
	}
	for _, m := range mods {
		if m != nil {
			m(&ev)
		}
	}
	return ev
}

// ---------------- 测试用 KillSwitch / OutboundBus ----------------

type gwTestKillSwitch struct{ enabled atomic.Bool }

func (k *gwTestKillSwitch) Enabled() bool { return k.enabled.Load() }
func (k *gwTestKillSwitch) Set(v bool)    { k.enabled.Store(v) }

// gwTestBus 记录 Publish 并支持手工触发订阅回调。
type gwTestBus struct {
	mu        sync.Mutex
	published []string
	cb        func(accountID string)
	subErr    error
}

func (b *gwTestBus) PublishOutbound(_ context.Context, accountID string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.published = append(b.published, accountID)
	return nil
}

func (b *gwTestBus) SubscribeOutbound(ctx context.Context, fn func(accountID string)) error {
	if b.subErr != nil {
		return b.subErr
	}
	b.mu.Lock()
	b.cb = fn
	b.mu.Unlock()
	go func() { <-ctx.Done() }()
	return nil
}

func (b *gwTestBus) publishedIDs() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.published...)
}

func (b *gwTestBus) emit(accountID string) {
	b.mu.Lock()
	cb := b.cb
	b.mu.Unlock()
	if cb != nil {
		cb(accountID)
	}
}

// ---------------- 测试应用 ----------------

type gwStartOpts struct {
	apiToken   string
	adminToken string
	policy     func(p *domain.GroupPolicy)
	hasPolicy  bool
	accounts   map[string]string
	bus        OutboundBus
	ks         *gwTestKillSwitch
}

type gwTestApp struct {
	t     *testing.T
	h     *gwHarness
	g     *Gateway
	mux   *http.ServeMux
	srv   *httptest.Server
	port  int
	media *media.MemoryStore
	ks    *gwTestKillSwitch
	opts  gwStartOpts
}

func gwDiscardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func gwStartApp(t *testing.T, opts gwStartOpts) *gwTestApp {
	t.Helper()
	h := gwMakeHarness(t, opts.hasPolicy, opts.policy)
	mediaStore := media.NewMemoryStore()
	ks := opts.ks
	if ks == nil {
		ks = &gwTestKillSwitch{}
	}
	ctx := context.Background()
	g, err := New(Options{
		Repo:         h.repo,
		Intake:       h.intake,
		Outbound:     h.outbound,
		Media:        mediaStore,
		TenantID:     "default",
		KillSwitch:   ks,
		APIToken:     opts.apiToken,
		Bus:          opts.bus,
		Now:          h.clock.now,
		PollInterval: -1, // 关闭兜底 tick（对应 TS pollIntervalMs: 0）
		Logger:       gwDiscardLogger(),
	})
	if err != nil {
		t.Fatalf("New gateway: %v", err)
	}
	for accountID, token := range opts.accounts {
		if err := h.repo.SetAccountToken(ctx, accountID, HashAccountToken(token)); err != nil {
			t.Fatalf("setAccountToken(%s): %v", accountID, err)
		}
	}
	mux := http.NewServeMux()
	g.Register(mux)
	srv := httptest.NewServer(mux)
	port := srv.Listener.Addr().(*net.TCPAddr).Port
	if err := g.Start(ctx); err != nil {
		srv.Close()
		t.Fatalf("gateway.Start: %v", err)
	}
	app := &gwTestApp{t: t, h: h, g: g, mux: mux, srv: srv, port: port, media: mediaStore, ks: ks, opts: opts}
	t.Cleanup(func() {
		g.Close()
		srv.Close()
	})
	return app
}

// do 直接调用 mux（等价 TS app.inject）。body 为 nil 表示无请求体；否则 JSON 序列化。
func (a *gwTestApp) do(method, path string, headers map[string]string, body any) (int, map[string]any) {
	a.t.Helper()
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			a.t.Fatalf("marshal body: %v", err)
		}
		reader = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, reader)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	a.mux.ServeHTTP(rec, req)
	out := map[string]any{}
	if rec.Body.Len() > 0 {
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			a.t.Fatalf("响应不是 JSON 对象（status %d）: %q", rec.Code, rec.Body.String())
		}
	}
	return rec.Code, out
}

// ---------------- WS 测试客户端 ----------------

type gwCloseInfo struct {
	code   int
	reason string
}

type gwFrameWaiter struct {
	pred func(map[string]any) bool
	ch   chan map[string]any
}

type wsTestClient struct {
	t       *testing.T
	conn    *websocket.Conn
	writeMu sync.Mutex
	mu      sync.Mutex
	frames  []map[string]any
	waiters []*gwFrameWaiter
	closed  *gwCloseInfo
}

func gwConnect(t *testing.T, port int, token string) *wsTestClient {
	t.Helper()
	header := http.Header{}
	if token != "" {
		header.Set("Authorization", "Bearer "+token)
	}
	conn, resp, err := (&websocket.Dialer{HandshakeTimeout: 5 * time.Second}).Dial(fmt.Sprintf("ws://127.0.0.1:%d%s", port, WSPath), header)
	if err != nil {
		status := 0
		if resp != nil {
			status = resp.StatusCode
		}
		t.Fatalf("ws connect failed (status %d): %v", status, err)
	}
	c := &wsTestClient{t: t, conn: conn}
	go c.readLoop()
	t.Cleanup(func() { _ = conn.Close() })
	return c
}

// gwConnectRejected 尝试连接：成功返回 0，被拒绝返回 HTTP 状态码（-1 = 其它错误）。
func gwConnectRejected(t *testing.T, port int, token string) int {
	t.Helper()
	header := http.Header{}
	header.Set("Authorization", "Bearer "+token)
	conn, resp, err := (&websocket.Dialer{HandshakeTimeout: 5 * time.Second}).Dial(fmt.Sprintf("ws://127.0.0.1:%d%s", port, WSPath), header)
	if err == nil {
		_ = conn.Close()
		return 0
	}
	if resp != nil {
		return resp.StatusCode
	}
	return -1
}

func (c *wsTestClient) readLoop() {
	for {
		_, data, err := c.conn.ReadMessage()
		if err != nil {
			info := &gwCloseInfo{code: 1006}
			var ce *websocket.CloseError
			if errors.As(err, &ce) {
				info.code = ce.Code
				info.reason = ce.Text
			}
			c.mu.Lock()
			c.closed = info
			waiters := c.waiters
			c.waiters = nil
			c.mu.Unlock()
			for _, w := range waiters {
				close(w.ch)
			}
			return
		}
		var f map[string]any
		if err := json.Unmarshal(data, &f); err != nil {
			continue
		}
		c.mu.Lock()
		idx := -1
		for i, w := range c.waiters {
			if w.pred(f) {
				idx = i
				break
			}
		}
		if idx >= 0 {
			w := c.waiters[idx]
			c.waiters = append(c.waiters[:idx], c.waiters[idx+1:]...)
			c.mu.Unlock()
			w.ch <- f
		} else {
			c.frames = append(c.frames, f)
			c.mu.Unlock()
		}
	}
}

func (c *wsTestClient) next(pred func(map[string]any) bool, timeout time.Duration) (map[string]any, error) {
	if pred == nil {
		pred = func(map[string]any) bool { return true }
	}
	c.mu.Lock()
	for i, f := range c.frames {
		if pred(f) {
			c.frames = append(c.frames[:i], c.frames[i+1:]...)
			c.mu.Unlock()
			return f, nil
		}
	}
	if c.closed != nil {
		code := c.closed.code
		c.mu.Unlock()
		return nil, fmt.Errorf("socket closed %d", code)
	}
	w := &gwFrameWaiter{pred: pred, ch: make(chan map[string]any, 1)}
	c.waiters = append(c.waiters, w)
	c.mu.Unlock()

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case f, ok := <-w.ch:
		if !ok || f == nil {
			c.mu.Lock()
			code := 0
			if c.closed != nil {
				code = c.closed.code
			}
			c.mu.Unlock()
			return nil, fmt.Errorf("socket closed %d", code)
		}
		return f, nil
	case <-timer.C:
		c.mu.Lock()
		for i, x := range c.waiters {
			if x == w {
				c.waiters = append(c.waiters[:i], c.waiters[i+1:]...)
				break
			}
		}
		c.mu.Unlock()
		return nil, errors.New("timeout waiting frame")
	}
}

func (c *wsTestClient) mustNext(pred func(map[string]any) bool, timeout time.Duration) map[string]any {
	c.t.Helper()
	f, err := c.next(pred, timeout)
	if err != nil {
		c.t.Fatalf("next frame: %v", err)
	}
	return f
}

func (c *wsTestClient) send(frame any) {
	c.t.Helper()
	b, err := json.Marshal(frame)
	if err != nil {
		c.t.Fatalf("marshal frame: %v", err)
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_ = c.conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
	if err := c.conn.WriteMessage(websocket.TextMessage, b); err != nil {
		c.t.Fatalf("ws send: %v", err)
	}
}

func (c *wsTestClient) sendRaw(raw string) {
	c.t.Helper()
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_ = c.conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
	if err := c.conn.WriteMessage(websocket.TextMessage, []byte(raw)); err != nil {
		c.t.Fatalf("ws send raw: %v", err)
	}
}

func (c *wsTestClient) hello(accountID string) map[string]any {
	c.t.Helper()
	frame := map[string]any{"type": "hello", "clientVersion": "test-1.0"}
	if accountID != "" {
		frame["accountId"] = accountID
	}
	c.send(frame)
	return c.mustNext(func(f map[string]any) bool {
		t, _ := f["type"].(string)
		return t == "hello_ok" || t == "error"
	}, 2*time.Second)
}

func (c *wsTestClient) close() {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_ = c.conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second))
	_ = c.conn.Close()
}

func (c *wsTestClient) closeInfo() *gwCloseInfo {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed == nil {
		return nil
	}
	cp := *c.closed
	return &cp
}

// frameTo 把 JSON 对象帧转成强类型结构。
func frameTo[T any](f map[string]any) T {
	var out T
	b, _ := json.Marshal(f)
	_ = json.Unmarshal(b, &out)
	return out
}

func frameType(f map[string]any) string {
	s, _ := f["type"].(string)
	return s
}

func frameStr(f map[string]any, key string) string {
	s, _ := f[key].(string)
	return s
}

// gwCollectOutbound 收集 outbound 帧里的 item，直到凑够 n 条。
func gwCollectOutbound(t *testing.T, c *wsTestClient, n int, timeout time.Duration) []OutboundItem {
	t.Helper()
	out := make([]OutboundItem, 0, n)
	deadline := time.Now().Add(timeout)
	for len(out) < n {
		left := time.Until(deadline)
		if left <= 0 {
			t.Fatalf("collectOutbound timeout (got %d/%d)", len(out), n)
		}
		f, err := c.next(func(f map[string]any) bool { return frameType(f) == "outbound" }, left)
		if err != nil {
			t.Fatalf("collectOutbound: %v (got %d/%d)", err, len(out), n)
		}
		of := frameTo[OutboundFrame](f)
		out = append(out, of.Items...)
	}
	return out[:n]
}

// gwDrainOutbound 取出已到达但尚未消费的 outbound item（不等待）。
func gwDrainOutbound(c *wsTestClient) []OutboundItem {
	out := make([]OutboundItem, 0)
	rest := make([]map[string]any, 0, len(c.frames))
	c.mu.Lock()
	for _, f := range c.frames {
		if frameType(f) == "outbound" {
			of := frameTo[OutboundFrame](f)
			out = append(out, of.Items...)
		} else {
			rest = append(rest, f)
		}
	}
	c.frames = rest
	c.mu.Unlock()
	return out
}

func gwWaitFor(t *testing.T, fn func() bool, timeout time.Duration) {
	t.Helper()
	start := time.Now()
	for {
		if fn() {
			return
		}
		if time.Since(start) > timeout {
			t.Fatalf("waitFor timeout")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func gwSleep(ms int) { time.Sleep(time.Duration(ms) * time.Millisecond) }

type gwHTTPResult struct {
	status int
	body   map[string]any
}

// doAsync 在单独 goroutine 发起请求（长轮询测试用；不在 goroutine 里调用 t.Fatalf）。
func (a *gwTestApp) doAsync(method, path string, headers map[string]string, body any) <-chan gwHTTPResult {
	ch := make(chan gwHTTPResult, 1)
	go func() {
		var reader io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			reader = bytes.NewReader(b)
		}
		req := httptest.NewRequest(method, path, reader)
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		a.mux.ServeHTTP(rec, req)
		out := map[string]any{}
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		ch <- gwHTTPResult{status: rec.Code, body: out}
	}()
	return ch
}
