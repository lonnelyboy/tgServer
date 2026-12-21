package forwarder

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// ---------------- 测试辅助 ----------------

// waitFor 轮询直到条件成立（宽松超时，避免依赖紧的时间窗）。
func waitFor(t *testing.T, what string, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if fn() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("waitFor 超时: %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// recvFrame 假服务端收到的一帧。
type recvFrame struct {
	ConnIdx int
	Type    string
	Raw     []byte
}

func (f recvFrame) decode(t *testing.T, v any) {
	t.Helper()
	if err := json.Unmarshal(f.Raw, v); err != nil {
		t.Fatalf("decode %s: %v", f.Raw, err)
	}
}

type putRecord struct {
	Path string
	Auth string
	Body map[string]string
}

// fakeServer 最小假服务端：按 protocol.ts / wsServer.ts 的协议回帧。
//   - 握手鉴权 Authorization: Bearer <token>，错误回 401
//   - hello → hello_ok；event → event_ack（可关闭自动确认）；ping → pong；ack 仅记录
//   - 同账号新连接顶掉旧连接
type fakeServer struct {
	t         *testing.T
	srv       *httptest.Server
	token     string
	accountID string

	reject    atomic.Bool // true 时握手直接 401（模拟服务端不可用）
	noAutoAck atomic.Bool // true 时收到 event 不回 event_ack

	mu         sync.Mutex
	conn       *websocket.Conn
	connIdx    int
	writeMu    sync.Mutex
	attempts   []time.Time
	auths      []string
	frames     []recvFrame
	closeCodes []*websocket.CloseError
	puts       []putRecord
	// onEvent 收到 event 帧（且已回 event_ack）后调用，可在里面 push outbound 模拟框架排队下行
	onEvent func(f EventFrame)
}

func newFakeServer(t *testing.T) *fakeServer {
	fs := &fakeServer{t: t, token: "tok-acc1", accountID: "acc1"}
	up := websocket.Upgrader{}
	mux := http.NewServeMux()
	mux.HandleFunc(WSPath, func(w http.ResponseWriter, r *http.Request) {
		fs.mu.Lock()
		fs.attempts = append(fs.attempts, time.Now())
		fs.auths = append(fs.auths, r.Header.Get("Authorization"))
		fs.mu.Unlock()
		if fs.reject.Load() || r.Header.Get("Authorization") != "Bearer "+fs.token {
			http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
			return
		}
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		fs.serveConn(c)
	})
	mux.HandleFunc("/v1/gateway/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut {
			http.NotFound(w, r)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		body := map[string]string{}
		_ = json.Unmarshal(raw, &body)
		fs.mu.Lock()
		fs.puts = append(fs.puts, putRecord{Path: r.URL.EscapedPath(), Auth: r.Header.Get("Authorization"), Body: body})
		fs.mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	fs.srv = httptest.NewServer(mux)
	t.Cleanup(func() {
		fs.kill()
		fs.srv.Close()
	})
	return fs
}

func (fs *fakeServer) baseURL() string { return fs.srv.URL }

func (fs *fakeServer) serveConn(c *websocket.Conn) {
	fs.mu.Lock()
	old := fs.conn
	fs.conn = c
	fs.connIdx++
	idx := fs.connIdx
	fs.mu.Unlock()
	if old != nil {
		// 新连接顶掉旧连接
		_ = old.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(4001, "replaced"), time.Now().Add(time.Second))
		_ = old.Close()
	}
	defer func() {
		fs.mu.Lock()
		if fs.conn == c {
			fs.conn = nil
		}
		fs.mu.Unlock()
		_ = c.Close()
	}()
	for {
		_, data, err := c.ReadMessage()
		if err != nil {
			var ce *websocket.CloseError
			if errors.As(err, &ce) {
				fs.mu.Lock()
				fs.closeCodes = append(fs.closeCodes, ce)
				fs.mu.Unlock()
			}
			return
		}
		var env struct {
			Type string `json:"type"`
		}
		_ = json.Unmarshal(data, &env)
		fs.mu.Lock()
		fs.frames = append(fs.frames, recvFrame{ConnIdx: idx, Type: env.Type, Raw: data})
		fs.mu.Unlock()
		switch env.Type {
		case FrameHello:
			var h HelloFrame
			_ = json.Unmarshal(data, &h)
			acc := fs.accountID
			fs.write(c, HelloOkFrame{Type: FrameHelloOk, AccountID: acc, ServerTime: time.Now().UnixMilli(),
				ListenGroups: []int64{1001}, MaxMediaBytes: MaxMediaBytes, ProtocolVersion: ProtocolVersion})
		case FrameEvent:
			var ef EventFrame
			_ = json.Unmarshal(data, &ef)
			if !fs.noAutoAck.Load() {
				fs.ackEvent(ef)
			}
			fs.mu.Lock()
			hook := fs.onEvent
			fs.mu.Unlock()
			if hook != nil {
				hook(ef)
			}
		case FramePing:
			var p PingFrame
			_ = json.Unmarshal(data, &p)
			fs.write(c, PongFrame{Type: FramePong, Ts: p.Ts})
		}
	}
}

func (fs *fakeServer) write(c *websocket.Conn, frame any) bool {
	data, _ := json.Marshal(frame)
	return fs.writeRaw(c, data)
}

func (fs *fakeServer) writeRaw(c *websocket.Conn, data []byte) bool {
	if c == nil {
		return false
	}
	fs.writeMu.Lock()
	defer fs.writeMu.Unlock()
	return c.WriteMessage(websocket.TextMessage, data) == nil
}

func (fs *fakeServer) current() *websocket.Conn {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	return fs.conn
}

// ackEvent 回 event_ack（results 每个事件一项）。
func (fs *fakeServer) ackEvent(ef EventFrame) {
	results := make([]EventResult, 0, len(ef.Events))
	for _, ev := range ef.Events {
		results = append(results, EventResult{ChatID: ev.ChatID, MsgID: ev.MsgID, Action: "NEW_TASK",
			TaskID: fmt.Sprintf("%d:%d", ev.ChatID, ev.MsgID)})
	}
	fs.write(fs.current(), EventAckFrame{Type: FrameEventAck, ID: ef.ID, Results: results})
}

// push 向当前连接推送 outbound。
func (fs *fakeServer) push(items ...OutboundItem) {
	if !fs.write(fs.current(), OutboundFrame{Type: FrameOutbound, Items: items}) {
		fs.t.Errorf("push outbound 失败：没有连接")
	}
}

// kill 粗暴断开当前连接（模拟网络中断）。
func (fs *fakeServer) kill() {
	fs.mu.Lock()
	c := fs.conn
	fs.conn = nil
	fs.mu.Unlock()
	if c != nil {
		_ = c.Close()
	}
}

func (fs *fakeServer) setOnEvent(fn func(EventFrame)) {
	fs.mu.Lock()
	fs.onEvent = fn
	fs.mu.Unlock()
}

func (fs *fakeServer) framesOf(typ string) []recvFrame {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	var out []recvFrame
	for _, f := range fs.frames {
		if f.Type == typ {
			out = append(out, f)
		}
	}
	return out
}

func (fs *fakeServer) allFrames() []recvFrame {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	return append([]recvFrame(nil), fs.frames...)
}

func (fs *fakeServer) acks(t *testing.T) []AckFrame {
	var out []AckFrame
	for _, f := range fs.framesOf(FrameAck) {
		var a AckFrame
		f.decode(t, &a)
		out = append(out, a)
	}
	return out
}

func (fs *fakeServer) events(t *testing.T) []struct {
	ConnIdx int
	Frame   EventFrame
} {
	var out []struct {
		ConnIdx int
		Frame   EventFrame
	}
	for _, f := range fs.framesOf(FrameEvent) {
		var ef EventFrame
		f.decode(t, &ef)
		out = append(out, struct {
			ConnIdx int
			Frame   EventFrame
		}{f.ConnIdx, ef})
	}
	return out
}

func (fs *fakeServer) attemptCount() int {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	return len(fs.attempts)
}

func (fs *fakeServer) connCount() int {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	return fs.connIdx
}

// sentMsg 假 Transport 记录的一次发送。
type sentMsg struct {
	ChatID int64
	Text   string
	Opts   SendOptions
}

// fakeTransport 假 Transport：push 模拟收到群消息；SendMessage 记录发送。
type fakeTransport struct {
	mu      sync.Mutex
	onMsg   MessageHandler
	sent    []sentMsg
	sendFn  func(chatID int64, text string, opts SendOptions) (int64, error)
	stopped bool
}

func (tr *fakeTransport) Start(_ context.Context, onMessage MessageHandler) error {
	tr.mu.Lock()
	tr.onMsg = onMessage
	tr.mu.Unlock()
	return nil
}

func (tr *fakeTransport) SendMessage(_ context.Context, chatID int64, text string, opts SendOptions) (int64, error) {
	tr.mu.Lock()
	fn := tr.sendFn
	tr.mu.Unlock()
	var id int64
	if fn != nil {
		var err error
		id, err = fn(chatID, text, opts)
		if err != nil {
			return 0, err
		}
	}
	tr.mu.Lock()
	defer tr.mu.Unlock()
	tr.sent = append(tr.sent, sentMsg{ChatID: chatID, Text: text, Opts: opts})
	if fn == nil {
		id = int64(70000 + len(tr.sent))
	}
	return id, nil
}

func (tr *fakeTransport) Stop(context.Context) error {
	tr.mu.Lock()
	tr.stopped = true
	tr.mu.Unlock()
	return nil
}

func (tr *fakeTransport) push(m Message) {
	tr.mu.Lock()
	fn := tr.onMsg
	tr.mu.Unlock()
	fn(context.Background(), m)
}

func (tr *fakeTransport) sentList() []sentMsg {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	return append([]sentMsg(nil), tr.sent...)
}

// mediaTransport 额外实现 MediaDownloader。
type mediaTransport struct {
	*fakeTransport
	data *MediaData
}

func (m *mediaTransport) DownloadMedia(context.Context, string) (*MediaData, error) {
	return m.data, nil
}

func newClient(t *testing.T, fs *fakeServer, tr Transport, mod func(*Options)) *Client {
	t.Helper()
	opts := Options{
		AccountID:         "acc1",
		APIBaseURL:        fs.baseURL(),
		APIToken:          fs.token,
		Transport:         tr,
		HeartbeatInterval: time.Minute,
		ReconnectMin:      10 * time.Millisecond,
		ReconnectMax:      50 * time.Millisecond,
		Log:               func(msg string) { t.Log(msg) },
	}
	if mod != nil {
		mod(&opts)
	}
	c, err := New(opts)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = c.Stop(context.Background()) })
	return c
}

func startClient(t *testing.T, c *Client) {
	t.Helper()
	if err := c.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
}

// ---------------- 用例 ----------------

// 对应 TS「端到端（WS）：消息上报 → 框架排队下行 → 转发端发送 → 回执」。
func TestEndToEnd_EventOutboundAck(t *testing.T) {
	fs := newFakeServer(t)
	fs.setOnEvent(func(ef EventFrame) {
		ev := ef.Events[0]
		if ev.ChatID == 1001 && ev.MsgID == 4242 && ev.Text == "费率多少" {
			fs.push(OutboundItem{Key: "reply:1001:4242:quick", Kind: "SEND_REPLY", ChatID: 1001,
				ReplyToMsgID: 4242, Text: "代收3.2% 代付1%", Attempts: 1})
		}
	})
	tr := &fakeTransport{}
	c := newClient(t, fs, tr, func(o *Options) {
		o.ClientVersion = "test-1"
		o.Groups = []int64{1001, 1002}
	})
	startClient(t, c)

	if !c.IsReady() {
		t.Fatal("Start 后应已握手")
	}
	if got := c.ServerAccountID(); got != "acc1" {
		t.Fatalf("ServerAccountID=%q", got)
	}
	fs.mu.Lock()
	auth := fs.auths[0]
	fs.mu.Unlock()
	if auth != "Bearer tok-acc1" {
		t.Fatalf("Authorization=%q", auth)
	}
	hellos := fs.framesOf(FrameHello)
	if len(hellos) != 1 {
		t.Fatalf("hello 帧数=%d", len(hellos))
	}
	var hello map[string]any
	hellos[0].decode(t, &hello)
	if hello["accountId"] != "acc1" || hello["clientVersion"] != "test-1" || fmt.Sprint(hello["groups"]) != "[1001 1002]" {
		t.Fatalf("hello=%v", hello)
	}

	tr.push(Message{ChatID: 1001, MsgID: 4242, UserID: 777, MsgType: MsgText, Text: "费率多少", MsgTsMs: 1_700_000_000_000})

	waitFor(t, "发送 1 条", func() bool { return len(tr.sentList()) == 1 })
	s := tr.sentList()[0]
	if s.ChatID != 1001 || s.Text != "代收3.2% 代付1%" || s.Opts.ReplyTo != 4242 || s.Opts.TopicRootID != 0 {
		t.Fatalf("sent=%+v", s)
	}
	waitFor(t, "ack 回执", func() bool { return len(fs.acks(t)) == 1 })
	a := fs.acks(t)[0]
	if a.Key != "reply:1001:4242:quick" || !a.OK || a.SentMsgID == nil || *a.SentMsgID != 70001 || a.Error != "" {
		t.Fatalf("ack=%+v", a)
	}
	waitFor(t, "event_ack 清空未确认", func() bool { return c.PendingEventCount() == 0 })

	// 事件帧内容与 TS buildGatewayEvent 一致
	evs := fs.framesOf(FrameEvent)
	var raw map[string]any
	evs[0].decode(t, &raw)
	if raw["id"] != "c-000001" {
		t.Fatalf("event id=%v", raw["id"])
	}
	ev := raw["events"].([]any)[0].(map[string]any)
	want := map[string]string{
		"accountId":   "acc1",
		"chatId":      "1001",
		"msgId":       "4242",
		"msgTsMs":     "1.7e+12",
		"msgType":     "text",
		"text":        "费率多少",
		"replyTo":     "<nil>",
		"topicRootId": "0",
		"keyboard":    "[]",
		"media":       "[]",
		"sender":      "map[isBot:false isSelf:false userId:777]",
	}
	for k, v := range want {
		got, ok := ev[k]
		if !ok {
			t.Fatalf("事件缺字段 %s: %v", k, ev)
		}
		if fmt.Sprint(got) != v {
			t.Fatalf("事件字段 %s=%v 期望 %s", k, got, v)
		}
	}
}

// 对应 TS「发送失败（FLOOD_WAIT）→ ack RETRY 并退避，到点后重发成功」：
// 客户端侧行为是失败回 ok:false+error，服务端重推同一 key 时重新发送（失败不进去重缓存）。
func TestSendFailureThenRedeliverSucceeds(t *testing.T) {
	fs := newFakeServer(t)
	var fail atomic.Bool
	fail.Store(true)
	tr := &fakeTransport{sendFn: func(int64, string, SendOptions) (int64, error) {
		if fail.Load() {
			return 0, errors.New("FLOOD_WAIT_5")
		}
		return 80001, nil
	}}
	c := newClient(t, fs, tr, nil)
	startClient(t, c)

	item := OutboundItem{Key: "reply:1001:4343:quick", Kind: "SEND_REPLY", ChatID: 1001, ReplyToMsgID: 4343, Text: "代收3.2% 代付1%", Attempts: 1}
	fs.push(item)
	waitFor(t, "失败 ack", func() bool { return len(fs.acks(t)) == 1 })
	a := fs.acks(t)[0]
	if a.OK || a.Error != "FLOOD_WAIT_5" || a.SentMsgID != nil {
		t.Fatalf("ack=%+v", a)
	}

	fail.Store(false)
	item.Attempts = 2
	fs.push(item)
	waitFor(t, "成功 ack", func() bool { return len(fs.acks(t)) == 2 })
	a = fs.acks(t)[1]
	if !a.OK || a.SentMsgID == nil || *a.SentMsgID != 80001 {
		t.Fatalf("ack=%+v", a)
	}
	if n := len(tr.sentList()); n != 1 {
		t.Fatalf("成功发送次数=%d", n)
	}
}

// 对应 TS「图片消息内联 base64 随事件转发（不再单独 PUT）」。
func TestInlineMediaBase64(t *testing.T) {
	fs := newFakeServer(t)
	tr := &mediaTransport{fakeTransport: &fakeTransport{}, data: &MediaData{Base64: "aGVsbG8=", Mime: "image/jpeg"}}
	c := newClient(t, fs, tr, nil)
	startClient(t, c)

	tr.push(Message{ChatID: 1001, MsgID: 4444, UserID: 777, MsgType: MsgPhoto,
		Media: []MediaRef{{MediaKey: "photo:1001:4444", Width: 1280, Height: 960}}})
	waitFor(t, "事件到达", func() bool { return len(fs.events(t)) == 1 })
	ev := fs.events(t)[0].Frame.Events[0]
	if ev.MsgType != "photo" || len(ev.Media) != 1 {
		t.Fatalf("ev=%+v", ev)
	}
	m := ev.Media[0]
	if m.Key != "photo:1001:4444" || m.Base64 != "aGVsbG8=" || m.Mime != "image/jpeg" || m.Width != 1280 || m.Height != 960 {
		t.Fatalf("media=%+v", m)
	}
	fs.mu.Lock()
	puts := len(fs.puts)
	fs.mu.Unlock()
	if puts != 0 {
		t.Fatalf("内联图片不应 PUT，puts=%d", puts)
	}
	if ev.MsgTsMs <= 0 {
		t.Fatal("msgTsMs 未填默认值")
	}
}

// 超大图：事件只带 key/mime，原图走 HTTP PUT /v1/gateway/:acc/media/:key。
func TestOversizeMediaUploadedViaHTTP(t *testing.T) {
	fs := newFakeServer(t)
	big := strings.Repeat("A", MaxMediaBase64Len+4)
	tr := &mediaTransport{fakeTransport: &fakeTransport{}, data: &MediaData{Base64: big}}
	c := newClient(t, fs, tr, nil)
	startClient(t, c)

	tr.push(Message{ChatID: 1001, MsgID: 4545, UserID: 777, MsgType: MsgPhoto,
		Media: []MediaRef{{MediaKey: "photo:1001:4545", Width: 10, Height: 20}}})
	waitFor(t, "事件到达", func() bool { return len(fs.events(t)) == 1 })
	m := fs.events(t)[0].Frame.Events[0].Media[0]
	if m.Base64 != "" || m.Key != "photo:1001:4545" || m.Mime != "image/jpeg" {
		t.Fatalf("media=%+v", m)
	}
	fs.mu.Lock()
	defer fs.mu.Unlock()
	if len(fs.puts) != 1 {
		t.Fatalf("puts=%d", len(fs.puts))
	}
	p := fs.puts[0]
	if p.Path != "/v1/gateway/acc1/media/photo:1001:4545" || p.Auth != "Bearer tok-acc1" ||
		p.Body["mime"] != "image/jpeg" || len(p.Body["base64"]) != len(big) {
		t.Fatalf("put=%s auth=%s mime=%s len=%d", p.Path, p.Auth, p.Body["mime"], len(p.Body["base64"]))
	}
}

// event_ack 超时未到 → 按 EventAckTimeout 重发同一 id；收到 event_ack 后停止。
func TestEventResentOnAckTimeout(t *testing.T) {
	fs := newFakeServer(t)
	fs.noAutoAck.Store(true)
	tr := &fakeTransport{}
	c := newClient(t, fs, tr, func(o *Options) { o.EventAckTimeout = 50 * time.Millisecond })
	startClient(t, c)

	tr.push(Message{ChatID: 1001, MsgID: 1, UserID: 7, MsgType: MsgText, Text: "hi"})
	waitFor(t, "至少重发 2 次", func() bool { return len(fs.events(t)) >= 3 })
	evs := fs.events(t)
	for _, e := range evs {
		if e.Frame.ID != "c-000001" {
			t.Fatalf("重发 id 变了: %s", e.Frame.ID)
		}
	}
	fs.ackEvent(evs[0].Frame)
	waitFor(t, "确认后清空", func() bool { return c.PendingEventCount() == 0 })
	n := len(fs.events(t))
	time.Sleep(200 * time.Millisecond)
	if m := len(fs.events(t)); m > n+1 { // 允许确认前已在途的一帧
		t.Fatalf("确认后仍在重发: %d → %d", n, m)
	}
}

// 断线重连：重连 hello_ok 后重发未确认事件（同一 id），已确认的不重发。
func TestReconnectResendsUnackedEvents(t *testing.T) {
	fs := newFakeServer(t)
	tr := &fakeTransport{}
	c := newClient(t, fs, tr, func(o *Options) { o.EventAckTimeout = time.Hour })
	startClient(t, c)

	// 第 1 条正常确认
	tr.push(Message{ChatID: 1001, MsgID: 1, UserID: 7, MsgType: MsgText, Text: "a"})
	waitFor(t, "第 1 条确认", func() bool { return c.PendingEventCount() == 0 })

	// 第 2 条服务端不确认，然后断线
	fs.noAutoAck.Store(true)
	tr.push(Message{ChatID: 1001, MsgID: 2, UserID: 7, MsgType: MsgText, Text: "b"})
	waitFor(t, "第 2 条到达", func() bool { return len(fs.events(t)) == 2 })
	fs.kill()

	waitFor(t, "重连并重发", func() bool {
		for _, e := range fs.events(t) {
			if e.ConnIdx == 2 {
				return true
			}
		}
		return false
	})
	waitFor(t, "重连后已握手", c.IsReady)
	var onConn2 []EventFrame
	for _, e := range fs.events(t) {
		if e.ConnIdx == 2 {
			onConn2 = append(onConn2, e.Frame)
		}
	}
	if len(onConn2) != 1 || onConn2[0].ID != "c-000002" || onConn2[0].Events[0].MsgID != 2 {
		t.Fatalf("conn2 上的事件=%+v", onConn2)
	}
	// 第二条连接上 hello 必须先于重发的 event
	var conn2 []recvFrame
	for _, f := range fs.allFrames() {
		if f.ConnIdx == 2 {
			conn2 = append(conn2, f)
		}
	}
	if conn2[0].Type != FrameHello {
		t.Fatalf("conn2 首帧=%s", conn2[0].Type)
	}
	fs.ackEvent(onConn2[0])
	waitFor(t, "重发后被确认", func() bool { return c.PendingEventCount() == 0 })
}

// 断线期间 Transport 发送完成 → ack 暂存，重连 hello_ok 后补发。
func TestPendingAckFlushedAfterReconnect(t *testing.T) {
	fs := newFakeServer(t)
	entered := make(chan struct{})
	release := make(chan struct{})
	tr := &fakeTransport{sendFn: func(int64, string, SendOptions) (int64, error) {
		close(entered)
		<-release
		return 90001, nil
	}}
	c := newClient(t, fs, tr, nil)
	startClient(t, c)

	fs.push(OutboundItem{Key: "k-ack", Kind: "SEND_CMD", ChatID: 1001, Text: "/cmd"})
	<-entered
	fs.reject.Store(true) // 暂时拒绝重连
	fs.kill()
	waitFor(t, "客户端感知断线", func() bool { return !c.IsReady() })
	close(release)
	waitFor(t, "发送完成", func() bool { return len(tr.sentList()) == 1 })
	time.Sleep(50 * time.Millisecond)
	if n := len(fs.acks(t)); n != 0 {
		t.Fatalf("断线期间不应收到 ack: %d", n)
	}
	fs.reject.Store(false)
	waitFor(t, "重连后补发 ack", func() bool { return len(fs.acks(t)) == 1 })
	a := fs.acks(t)[0]
	if a.Key != "k-ack" || !a.OK || a.SentMsgID == nil || *a.SentMsgID != 90001 {
		t.Fatalf("ack=%+v", a)
	}
	if f := fs.framesOf(FrameAck)[0]; f.ConnIdx != 2 {
		t.Fatalf("ack 应在新连接上，conn=%d", f.ConnIdx)
	}
}

// 下行按 key 去重：重复下发不重复发送，直接重发上次 ack；超过缓存容量的旧 key 被淘汰。
func TestOutboundDedupByKey(t *testing.T) {
	fs := newFakeServer(t)
	tr := &fakeTransport{}
	c := newClient(t, fs, tr, func(o *Options) { o.SentKeyCacheSize = 2 })
	startClient(t, c)

	item := OutboundItem{Key: "k1", Kind: "SEND_REPLY", ChatID: 1001, Text: "hello", ReplyToMsgID: 5}
	fs.push(item)
	waitFor(t, "第 1 次 ack", func() bool { return len(fs.acks(t)) == 1 })
	fs.push(item)
	waitFor(t, "重复下发 ack", func() bool { return len(fs.acks(t)) == 2 })
	acks := fs.acks(t)
	if len(tr.sentList()) != 1 {
		t.Fatalf("重复 key 不应重复发送: %d", len(tr.sentList()))
	}
	if !acks[1].OK || acks[1].SentMsgID == nil || *acks[1].SentMsgID != *acks[0].SentMsgID {
		t.Fatalf("重复 ack=%+v 首次=%+v", acks[1], acks[0])
	}

	// 缓存容量 2：再发 k2、k3 后 k1 被淘汰，再次下发 k1 会真正发送
	fs.push(OutboundItem{Key: "k2", ChatID: 1001, Text: "x"}, OutboundItem{Key: "k3", ChatID: 1001, Text: "y"})
	waitFor(t, "k2 k3 ack", func() bool { return len(fs.acks(t)) == 4 })
	fs.push(item)
	waitFor(t, "k1 再次 ack", func() bool { return len(fs.acks(t)) == 5 })
	if n := len(tr.sentList()); n != 4 {
		t.Fatalf("淘汰后应重新发送，发送次数=%d", n)
	}
}

// 同群串行发送（FIFO），空文本回 EMPTY_PAYLOAD；topicRootId 透传。
func TestOutboundPerChatSerialAndEmptyPayload(t *testing.T) {
	fs := newFakeServer(t)
	var inFlight, maxInFlight atomic.Int32
	tr := &fakeTransport{sendFn: func(int64, string, SendOptions) (int64, error) {
		n := inFlight.Add(1)
		for {
			m := maxInFlight.Load()
			if n <= m || maxInFlight.CompareAndSwap(m, n) {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
		inFlight.Add(-1)
		return 1, nil
	}}
	c := newClient(t, fs, tr, nil)
	startClient(t, c)

	fs.push(
		OutboundItem{Key: "a", ChatID: 1001, Text: "1", TopicRootID: 99},
		OutboundItem{Key: "b", ChatID: 1001, Text: "2"},
		OutboundItem{Key: "e", ChatID: 1001, Text: ""},
		OutboundItem{Key: "c", ChatID: 1001, Text: "3"},
	)
	waitFor(t, "4 个 ack", func() bool { return len(fs.acks(t)) == 4 })
	if maxInFlight.Load() != 1 {
		t.Fatalf("同群应串行，最大并发=%d", maxInFlight.Load())
	}
	sent := tr.sentList()
	if len(sent) != 3 || sent[0].Text != "1" || sent[1].Text != "2" || sent[2].Text != "3" {
		t.Fatalf("发送顺序=%+v", sent)
	}
	if sent[0].Opts.TopicRootID != 99 || sent[0].Opts.ReplyTo != 0 {
		t.Fatalf("opts=%+v", sent[0].Opts)
	}
	var keys []string
	for _, a := range fs.acks(t) {
		keys = append(keys, a.Key)
		if a.Key == "e" && (a.OK || a.Error != "EMPTY_PAYLOAD") {
			t.Fatalf("空文本 ack=%+v", a)
		}
	}
	if strings.Join(keys, ",") != "a,b,e,c" {
		t.Fatalf("ack 顺序=%v", keys)
	}
}

// 退避：200ms → 翻倍 → 5s 封顶（纯函数）；以及集成层面 ReconnectMax 生效、连上后退避复位。
func TestReconnectBackoffCap(t *testing.T) {
	seq := []time.Duration{}
	d := DefaultReconnectMin
	for i := 0; i < 8; i++ {
		seq = append(seq, d)
		d = nextBackoff(d, DefaultReconnectMax)
	}
	want := "[200ms 400ms 800ms 1.6s 3.2s 5s 5s 5s]"
	if fmt.Sprint(seq) != want {
		t.Fatalf("退避序列=%v 期望 %s", seq, want)
	}
	// 小于 200ms 的翻倍结果被抬到 200ms，再被 max 截断
	if got := nextBackoff(10*time.Millisecond, 50*time.Millisecond); got != 50*time.Millisecond {
		t.Fatalf("nextBackoff=%v", got)
	}

	fs := newFakeServer(t)
	fs.reject.Store(true)
	tr := &fakeTransport{}
	c := newClient(t, fs, tr, func(o *Options) {
		o.ReconnectMin = 10 * time.Millisecond
		o.ReconnectMax = 40 * time.Millisecond
		o.HelloTimeout = 100 * time.Millisecond
	})
	startClient(t, c) // 连不上也按超时返回，不报错
	if c.IsReady() {
		t.Fatal("被拒绝时不应就绪")
	}
	// 默认退避（200ms 起翻倍）下 8 次尝试至少要 ~11s；封顶 40ms 应很快达到
	waitFor(t, "封顶后快速重试", func() bool { return fs.attemptCount() >= 8 })
	c.mu.Lock()
	cur := c.reconnectDelay
	c.mu.Unlock()
	if cur != 40*time.Millisecond {
		t.Fatalf("退避未封顶: %v", cur)
	}

	fs.reject.Store(false)
	waitFor(t, "恢复后就绪", c.IsReady)
	c.mu.Lock()
	cur = c.reconnectDelay
	c.mu.Unlock()
	if cur != 10*time.Millisecond {
		t.Fatalf("连上后退避应复位为 ReconnectMin: %v", cur)
	}
}

// 心跳：就绪后按间隔发送 heartbeat（queued=0, connected=true, clientVersion）。
func TestHeartbeat(t *testing.T) {
	fs := newFakeServer(t)
	c := newClient(t, fs, &fakeTransport{}, func(o *Options) {
		o.HeartbeatInterval = 20 * time.Millisecond
		o.ClientVersion = "hb-1"
	})
	startClient(t, c)
	waitFor(t, "心跳", func() bool { return len(fs.framesOf(FrameHeartbeat)) >= 2 })
	var hb map[string]any
	fs.framesOf(FrameHeartbeat)[0].decode(t, &hb)
	if fmt.Sprint(hb) != "map[clientVersion:hb-1 connected:true queued:0 type:heartbeat]" {
		t.Fatalf("heartbeat=%v", hb)
	}
}

// 服务端发来坏帧 / error / pong / 未知类型帧 → 忽略，不影响后续工作。
func TestIgnoresBadAndUnknownServerFrames(t *testing.T) {
	fs := newFakeServer(t)
	tr := &fakeTransport{}
	var logs []string
	var logMu sync.Mutex
	c := newClient(t, fs, tr, func(o *Options) {
		o.Log = func(msg string) {
			logMu.Lock()
			logs = append(logs, msg)
			logMu.Unlock()
		}
	})
	startClient(t, c)
	conn := fs.current()
	fs.writeRaw(conn, []byte("not json"))
	fs.writeRaw(conn, []byte(`{"type":"error","code":"ACK_NOT_FOUND","message":"未知下行 key: x","id":"x"}`))
	fs.writeRaw(conn, []byte(`{"type":"pong","ts":1}`))
	fs.writeRaw(conn, []byte(`{"type":"future_frame"}`))
	fs.push(OutboundItem{Key: "ok", ChatID: 1, Text: "t"})
	waitFor(t, "仍能处理下行", func() bool { return len(fs.acks(t)) == 1 })
	if !c.IsReady() {
		t.Fatal("坏帧不应断开")
	}
	logMu.Lock()
	joined := strings.Join(logs, "\n")
	logMu.Unlock()
	if !strings.Contains(joined, "bad server frame") || !strings.Contains(joined, "server error ACK_NOT_FOUND") {
		t.Fatalf("日志=%s", joined)
	}
	if !strings.Contains(joined, "[forwarder:acc1] ") {
		t.Fatalf("日志前缀缺失: %s", joined)
	}
}

// 关闭：以 1000/client_stop 关闭连接、停止 Transport、不再重连；可重复调用；之后 Forward 返回 ErrStopped。
func TestStopClosesAndNoReconnect(t *testing.T) {
	fs := newFakeServer(t)
	tr := &fakeTransport{}
	c := newClient(t, fs, tr, nil)
	startClient(t, c)
	if err := c.Stop(context.Background()); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	waitFor(t, "服务端收到关闭帧", func() bool {
		fs.mu.Lock()
		defer fs.mu.Unlock()
		return len(fs.closeCodes) == 1
	})
	fs.mu.Lock()
	ce := fs.closeCodes[0]
	fs.mu.Unlock()
	if ce.Code != websocket.CloseNormalClosure || ce.Text != "client_stop" {
		t.Fatalf("close=%d %q", ce.Code, ce.Text)
	}
	tr.mu.Lock()
	stopped := tr.stopped
	tr.mu.Unlock()
	if !stopped {
		t.Fatal("Transport 未停止")
	}
	if c.IsReady() {
		t.Fatal("Stop 后不应就绪")
	}
	time.Sleep(150 * time.Millisecond)
	if n := fs.attemptCount(); n != 1 {
		t.Fatalf("Stop 后不应重连，尝试次数=%d", n)
	}
	if err := c.Stop(context.Background()); err != nil {
		t.Fatalf("重复 Stop: %v", err)
	}
	if _, err := c.Forward(context.Background(), Message{ChatID: 1, MsgID: 1}); !errors.Is(err, ErrStopped) {
		t.Fatalf("Forward after stop err=%v", err)
	}
	if err := c.Start(context.Background()); !errors.Is(err, ErrStopped) {
		t.Fatalf("Start after stop err=%v", err)
	}
}

// Run：ctx 取消后自动 Stop。
func TestRunStopsOnContextCancel(t *testing.T) {
	fs := newFakeServer(t)
	tr := &fakeTransport{}
	c := newClient(t, fs, tr, nil)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- c.Run(ctx) }()
	waitFor(t, "Run 就绪", c.IsReady)
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run 未退出")
	}
	if !c.isStopped() {
		t.Fatal("Run 退出后应已停止")
	}
}

// 发送者归一化：SenderKind=bot / self_out 等价 FromBot / IsOut；replyTo/keyboard/topic 透传。
func TestBuildGatewayEventSenderAndReply(t *testing.T) {
	c, err := New(Options{AccountID: "acc9", APIBaseURL: "http://x", Transport: &fakeTransport{}})
	if err != nil {
		t.Fatal(err)
	}
	ev := c.BuildGatewayEvent(context.Background(), Message{ChatID: -100, MsgID: 3, TopicRootID: 8, UserID: 5,
		SenderKind: SenderBot, SenderUsername: "qbot", SenderName: "Q", MsgType: MsgText, Text: "x",
		ReplyToMsgID: 2, Keyboard: []string{"A"}, MsgTsMs: 9})
	if !ev.Sender.IsBot || ev.Sender.IsSelf || ev.Sender.Username != "qbot" || ev.Sender.Name != "Q" {
		t.Fatalf("sender=%+v", ev.Sender)
	}
	if ev.ReplyTo == nil || ev.ReplyTo.MsgID != 2 || ev.TopicRootID != 8 || ev.Keyboard[0] != "A" || ev.AccountID != "acc9" {
		t.Fatalf("ev=%+v", ev)
	}
	ev = c.BuildGatewayEvent(context.Background(), Message{ChatID: 1, MsgID: 1, SenderKind: SenderSelfOut})
	if ev.Sender.IsBot || !ev.Sender.IsSelf || ev.ReplyTo != nil {
		t.Fatalf("self ev=%+v", ev)
	}
	ev = c.BuildGatewayEvent(context.Background(), Message{ChatID: 1, MsgID: 1, IsOut: true, FromBot: true})
	if !ev.Sender.IsBot || !ev.Sender.IsSelf {
		t.Fatalf("flags ev=%+v", ev.Sender)
	}
}

func TestWSURLAndNewValidation(t *testing.T) {
	cases := map[string]string{
		"http://127.0.0.1:8080":           "ws://127.0.0.1:8080/v1/gateway/ws",
		"https://cs.example.com/":         "wss://cs.example.com/v1/gateway/ws",
		"http://h:1/base/path?token=x#f":  "ws://h:1/v1/gateway/ws",
		"wss://cs.example.com":            "wss://cs.example.com/v1/gateway/ws",
		"ws://cs.example.com/v1/gateway/": "ws://cs.example.com/v1/gateway/ws",
	}
	for in, want := range cases {
		got, err := toWSURL(in)
		if err != nil || got != want {
			t.Errorf("toWSURL(%q)=%q,%v 期望 %q", in, got, err, want)
		}
	}
	if _, err := New(Options{APIBaseURL: "http://x", Transport: &fakeTransport{}}); err == nil {
		t.Error("缺 AccountID 应报错")
	}
	if _, err := New(Options{AccountID: "a", APIBaseURL: "http://x"}); err == nil {
		t.Error("缺 Transport 应报错")
	}
	if _, err := New(Options{AccountID: "a", APIBaseURL: "::bad", Transport: &fakeTransport{}}); err == nil {
		t.Error("非法 URL 应报错")
	}
}
