package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"telegram-cs-go/pkg/forwarder"
)

// syncBuffer 并发安全的输出缓冲（cmdAPI 在后台 goroutine 写日志）。
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// e2eTransport 实现 forwarder.Transport：push 模拟群里来了新消息；SendMessage 记录下发。
type e2eTransport struct {
	mu   sync.Mutex
	on   forwarder.MessageHandler
	sent []e2eSent
}

type e2eSent struct {
	ChatID int64
	Text   string
	Opts   forwarder.SendOptions
}

func (tr *e2eTransport) Start(_ context.Context, onMessage forwarder.MessageHandler) error {
	tr.mu.Lock()
	tr.on = onMessage
	tr.mu.Unlock()
	return nil
}

func (tr *e2eTransport) SendMessage(_ context.Context, chatID int64, text string, opts forwarder.SendOptions) (int64, error) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	tr.sent = append(tr.sent, e2eSent{ChatID: chatID, Text: text, Opts: opts})
	return int64(70000 + len(tr.sent)), nil
}

func (tr *e2eTransport) Stop(context.Context) error { return nil }

func (tr *e2eTransport) push(m forwarder.Message) {
	tr.mu.Lock()
	fn := tr.on
	tr.mu.Unlock()
	fn(context.Background(), m)
}

func (tr *e2eTransport) sentList() []e2eSent {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	return append([]e2eSent(nil), tr.sent...)
}

func waitFor(t *testing.T, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("等待超时: %s", what)
}

// TestEndToEndForwarderClientThroughGateway 端到端：
// 参考转发端（pkg/forwarder，WS 客户端）→ Go 网关 → intake 快捷回复 → outbound → hub 推送 → 转发端 Transport.SendMessage。
func TestEndToEndForwarderClientThroughGateway(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	cfg := configFromMap(map[string]string{
		"HOST":                     "127.0.0.1",
		"PORT":                     fmt.Sprint(port),
		"API_TOKEN":                "api-secret",
		"ADMIN_TOKEN":              "adm-secret",
		"GATEWAY_POLL_INTERVAL_MS": "50",
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stdout, stderr := &syncBuffer{}, &syncBuffer{}
	done := make(chan error, 1)
	go func() { done <- cmdAPI(ctx, cfg, false, stdout, stderr) }()
	waitFor(t, 5*time.Second, "api listening", func() bool {
		return strings.Contains(stdout.String(), "[api] listening")
	})

	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	{
		req, _ := http.NewRequest(http.MethodPut, base+"/v1/admin/debounce", strings.NewReader(`{"seconds":0,"persist":false}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("x-admin-token", "adm-secret")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Fatalf("PUT debounce status = %d", resp.StatusCode)
		}
	}
	adminPost := func(path, body string, want int) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPost, base+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("x-admin-token", "adm-secret")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("POST %s: %v", path, err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != want {
			t.Fatalf("POST %s status = %d, want %d body=%s", path, resp.StatusCode, want, raw)
		}
	}
	// 管理 API 建档：账号 + 群策略（新群默认 enabled=true、cooldownSec=3）。
	adminPost("/v1/admin/accounts", `{"account_id":"acc1"}`, 201)
	adminPost("/v1/admin/groups", `{"chat_id":1001,"account_id":"acc1","title":"测试群"}`, 201)

	tr := &e2eTransport{}
	client, err := forwarder.New(forwarder.Options{
		AccountID:         "acc1",
		APIBaseURL:        base,
		APIToken:          "api-secret",
		Transport:         tr,
		ReconnectMin:      20 * time.Millisecond,
		ReconnectMax:      100 * time.Millisecond,
		EventAckTimeout:   2 * time.Second,
		HeartbeatInterval: time.Hour,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := client.Start(ctx); err != nil {
		t.Fatalf("forwarder.Start: %v", err)
	}
	waitFor(t, 3*time.Second, "forwarder ready", client.IsReady)

	// 群消息「费率多少」→ 快捷回复。
	tr.push(forwarder.Message{
		ChatID: 1001, MsgID: 50001, UserID: 777, SenderKind: forwarder.SenderUser,
		MsgType: forwarder.MsgText, Text: "费率多少", MsgTsMs: time.Now().UnixMilli(),
	})
	waitFor(t, 5*time.Second, "reply sent via transport", func() bool { return len(tr.sentList()) >= 1 })
	got := tr.sentList()[0]
	if got.ChatID != 1001 || got.Text != "代收3.2% 代付1%" {
		t.Fatalf("sent = %+v", got)
	}
	if got.Opts.ReplyTo != 50001 {
		t.Fatalf("replyTo = %d, want 50001", got.Opts.ReplyTo)
	}

	// 管理端：网关账号状态反映 WS 在线（presenceAdapter 生效）。
	req, _ := http.NewRequest(http.MethodGet, base+"/v1/admin/gateway/accounts", nil)
	req.Header.Set("x-admin-token", "adm-secret")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("gateway accounts status = %d", resp.StatusCode)
	}
	var accBody struct {
		Accounts []struct {
			AccountID string `json:"accountId"`
			Online    bool   `json:"online"`
			Connected bool   `json:"connected"`
			Transport string `json:"transport"`
		} `json:"accounts"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&accBody); err != nil {
		t.Fatal(err)
	}
	foundOnline := false
	for _, a := range accBody.Accounts {
		if a.AccountID == "acc1" && a.Online && a.Connected && a.Transport == "ws" {
			foundOnline = true
		}
	}
	if !foundOnline {
		t.Fatalf("accounts = %+v", accBody.Accounts)
	}

	// 管理后台：/admin/ 静态页 + 登录。
	if r, err := http.Get(base + "/admin/"); err != nil || r.StatusCode != 200 {
		t.Fatalf("/admin/ = %v %v", r, err)
	} else {
		_, _ = io.Copy(io.Discard, r.Body)
		_ = r.Body.Close()
	}
	loginResp, err := http.Post(base+"/v1/admin/login", "application/json", strings.NewReader(`{"token":"adm-secret"}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = loginResp.Body.Close()
	if loginResp.StatusCode != 204 {
		t.Fatalf("login status = %d", loginResp.StatusCode)
	}

	if err := client.Stop(ctx); err != nil {
		t.Fatalf("forwarder.Stop: %v", err)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("cmdAPI error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cmdAPI did not stop on ctx cancel")
	}
	if strings.Contains(stderr.String(), "[fatal]") {
		t.Fatalf("stderr = %q", stderr.String())
	}
}
