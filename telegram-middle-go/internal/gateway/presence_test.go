package gateway

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

type presenceTestClock struct{ t time.Time }

func (c *presenceTestClock) now() time.Time { return c.t }

func newPresenceTest(now *presenceTestClock) *Presence {
	return NewPresence(&PresenceOptions{Now: now.now})
}

func TestPresenceWsLifecycle(t *testing.T) {
	clk := &presenceTestClock{t: time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC)}
	p := newPresenceTest(clk)

	// 初始 OFFLINE 默认值
	info := p.Get("acc1")
	if info.Status != PresenceOffline || info.Connected || info.Transport != "" || info.ConnectedAt != nil || info.ClientGroups == nil || len(info.ClientGroups) != 0 {
		t.Fatalf("unexpected initial: %+v", info)
	}
	if p.IsWsConnected("acc1") {
		t.Fatalf("should not be ws connected")
	}

	// WS hello → ONLINE
	p.WsHello("acc1", PresenceHelloInfo{ClientVersion: "v1", Groups: []int64{1001, 1002}})
	info = p.Get("acc1")
	if info.Status != PresenceOnline || !info.Connected || info.Transport != "ws" || info.ClientVersion != "v1" || len(info.ClientGroups) != 2 {
		t.Fatalf("unexpected ws hello: %+v", info)
	}
	if info.ConnectedAt == nil || *info.ConnectedAt != "2026-01-05T10:00:00.000Z" {
		t.Fatalf("connectedAt = %v", info.ConnectedAt)
	}
	if info.LastHelloAt == nil || info.LastSeenAt == nil || info.LastHeartbeatAt == nil {
		t.Fatalf("times should be set: %+v", info)
	}
	if p.IsWsConnected("acc2") {
		t.Fatalf("acc2 未创建")
	}
	if !p.IsWsConnected("acc1") {
		t.Fatalf("acc1 should be ws connected")
	}

	// 再次 hello 保留原 connectedAt
	clk.t = clk.t.Add(5 * time.Second)
	p.WsHello("acc1", PresenceHelloInfo{ClientVersion: "v2"})
	info = p.Get("acc1")
	if *info.ConnectedAt != "2026-01-05T10:00:00.000Z" || info.ClientVersion != "v2" {
		t.Fatalf("unexpected re-hello: %+v", info)
	}

	// 断开 → OFFLINE，lastError 记录原因
	p.WsDisconnected("acc1", "socket_closed")
	info = p.Get("acc1")
	if info.Status != PresenceOffline || info.Connected || info.Transport != "" || info.ConnectedAt != nil {
		t.Fatalf("unexpected disconnect: %+v", info)
	}
	if info.LastError != "socket_closed" {
		t.Fatalf("lastError = %q", info.LastError)
	}
	if p.IsWsConnected("acc1") {
		t.Fatalf("should not be ws connected after disconnect")
	}
	// 已有 lastError 时不被后续非空 reason 覆盖
	p.WsDisconnected("acc1", "other")
	if p.Get("acc1").LastError != "socket_closed" {
		t.Fatalf("lastError overwritten")
	}
}

func TestPresenceHTTPMode(t *testing.T) {
	clk := &presenceTestClock{t: time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC)}
	p := newPresenceTest(clk)

	p.HttpHello("acc1", PresenceHelloInfo{ClientVersion: "http-1.0", Groups: []int64{1001}})
	info := p.Get("acc1")
	if info.Status != PresenceOnline || info.Connected || info.Transport != "http" || info.ClientVersion != "http-1.0" {
		t.Fatalf("unexpected http hello: %+v", info)
	}
	if info.ConnectedAt != nil || info.LastHelloAt == nil || *info.LastHelloAt != "2026-01-05T10:00:00.000Z" {
		t.Fatalf("unexpected http hello times: %+v", info)
	}

	// 59.999s 内仍在线；到 60s 超时离线（严格小于）
	clk.t = clk.t.Add(60*time.Second - time.Millisecond)
	if got := p.Get("acc1").Status; got != PresenceOnline {
		t.Fatalf("status at 59.999s = %s", got)
	}
	clk.t = clk.t.Add(time.Millisecond)
	if got := p.Get("acc1").Status; got != PresenceOffline {
		t.Fatalf("status at 60s = %s", got)
	}

	// 任意请求刷新 lastSeen
	p.TouchHTTP("acc1")
	if got := p.Get("acc1").Status; got != PresenceOnline {
		t.Fatalf("status after touch = %s", got)
	}
	if *p.Get("acc1").LastSeenAt != "2026-01-05T10:01:00.000Z" {
		t.Fatalf("lastSeenAt = %v", p.Get("acc1").LastSeenAt)
	}

	// 心跳更新 queued 与 clientVersion（空串不覆盖）
	queued := int64(3)
	cv := "http-2.0"
	p.Heartbeat("acc1", PresenceHeartbeat{Queued: &queued, ClientVersion: &cv})
	info = p.Get("acc1")
	if info.Queued != 3 || info.ClientVersion != "http-2.0" {
		t.Fatalf("unexpected heartbeat: %+v", info)
	}
	empty := ""
	p.Heartbeat("acc1", PresenceHeartbeat{ClientVersion: &empty})
	if p.Get("acc1").ClientVersion != "http-2.0" {
		t.Fatalf("empty clientVersion should not overwrite")
	}

	// 计数器与 lastSeen 刷新
	p.RecordEvent("acc1", 2)
	p.RecordOutboundPushed("acc1", 5)
	p.RecordOutboundAcked("acc1")
	info = p.Get("acc1")
	if info.EventsReceived != 2 || info.OutboundPushed != 5 || info.OutboundAcked != 1 {
		t.Fatalf("unexpected counters: %+v", info)
	}

	// HTTP 模式被 WS 连接接管：connected=true 后断开只清 WS 字段，不再回落到 http 在线
	p.WsHello("acc2", PresenceHelloInfo{})
	p.TouchHTTP("acc2")
	if got := p.Get("acc2").Transport; got != "ws" {
		t.Fatalf("transport should stay ws, got %q", got)
	}
	p.WsDisconnected("acc2", "")
	// 断开后 transport 为 null，lastSeenAt 还在但 transport != http → 离线
	if got := p.Get("acc2").Status; got != PresenceOffline {
		t.Fatalf("acc2 status = %s", got)
	}
}

func TestPresenceRecordErrorAndListAndJSON(t *testing.T) {
	clk := &presenceTestClock{t: time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC)}
	p := newPresenceTest(clk)

	p.RecordError("", "ignored")
	if len(p.List()) != 0 {
		t.Fatalf("empty accountID should be ignored")
	}
	long := strings.Repeat("错", 600)
	p.RecordError("acc1", long)
	if got := len([]rune(p.Get("acc1").LastError)); got != 500 {
		t.Fatalf("lastError rune length = %d", got)
	}

	// List 按插入顺序，返回副本（修改副本 groups 不影响内部）
	p.WsHello("acc2", PresenceHelloInfo{Groups: []int64{2002}})
	p.TouchHTTP("acc3")
	list := p.List()
	if len(list) != 3 || list[0].AccountID != "acc1" || list[1].AccountID != "acc2" || list[2].AccountID != "acc3" {
		t.Fatalf("unexpected list order: %+v", list)
	}
	list[1].ClientGroups[0] = 999
	if p.Get("acc2").ClientGroups[0] != 2002 {
		t.Fatalf("clientGroups should be copied")
	}

	// JSON：transport 空串 → null，clientGroups 为数组
	b, err := json.Marshal(p.Get("acc3"))
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if m["transport"] == nil {
		t.Fatalf("empty transport should marshal to null")
	}
	if _, ok := m["clientGroups"].([]any); !ok {
		t.Fatalf("clientGroups should be array: %v", m["clientGroups"])
	}
	if m["connectedAt"] != nil || m["lastHelloAt"] != nil {
		t.Fatalf("null times expected: %v", m)
	}
	for _, key := range []string{"accountId", "status", "connected", "transport", "connectedAt", "lastHelloAt", "lastSeenAt", "lastHeartbeatAt", "clientVersion", "clientGroups", "queued", "lastError", "eventsReceived", "outboundPushed", "outboundAcked"} {
		if _, ok := m[key]; !ok {
			t.Fatalf("missing json field %q in %v", key, m)
		}
	}

	p.WsHello("acc4", PresenceHelloInfo{})
	b, _ = json.Marshal(p.Get("acc4"))
	_ = json.Unmarshal(b, &m)
	if m["transport"] != "ws" {
		t.Fatalf("transport = %v", m["transport"])
	}
}
