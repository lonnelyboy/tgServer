package forwarder

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// 参考转发端客户端：运行在「真人账号转发端」进程里（不在中间 server 内）。
// 职责：
//  1. 通过 Transport 实时收到群消息 → 组装 GatewayEvent → 发 event 帧（图片内联 base64；超大图走 HTTP PUT 两步上传）
//  2. 收到服务端 outbound 帧 → 用 Transport 以真人账号发送（ReplyToMsgID > 0 时引用发送）→ 回 ack 帧
//  3. WS 断线自动重连；重连 hello_ok 后重发未确认事件（服务端按 accountId:chatId:msgId 去重）；按 key 去重（保留最近 N 条已发）
//
// Transport 负责与 Telegram 通信（由使用方用自己已有的真人账号客户端实现；本包绝不登录 Telegram）。

// 默认参数（与 TS 版一致）。
const (
	DefaultClientVersion     = "forwarder-1.0"
	DefaultEventAckTimeout   = 10 * time.Second
	DefaultHeartbeatInterval = 15 * time.Second
	DefaultReconnectMin      = 200 * time.Millisecond
	DefaultReconnectMax      = 5 * time.Second
	DefaultSentKeyCacheSize  = 1000
	DefaultHelloTimeout      = 5 * time.Second

	// reconnectFloor 退避翻倍后的下限（TS: Math.max(delay*2, 200)）
	reconnectFloor = 200 * time.Millisecond
	// maxPendingAcks 断线期间暂存的未发出 ack 上限
	maxPendingAcks = 1000
	// writeTimeout 单帧写超时
	writeTimeout = 10 * time.Second
)

// ErrStopped 客户端已停止。
var ErrStopped = errors.New("forwarder: client stopped")

// MediaRef Transport 消息里的图片引用。
type MediaRef struct {
	MediaKey string
	Width    int
	Height   int
}

// Message Transport 收到的一条群消息（对应 TS TransportMessage）。
type Message struct {
	ChatID      int64
	MsgID       int64
	TopicRootID int64
	UserID      int64
	// SenderKind 可选；"bot" 等价 FromBot，"self_out" 等价 IsOut
	SenderKind     SenderKind
	SenderUsername string
	SenderName     string
	FromBot        bool
	IsOut          bool
	MsgType        MsgType
	Text           string
	// ReplyToMsgID >0 表示这条消息引用了另一条消息
	ReplyToMsgID int64
	Media        []MediaRef
	Keyboard     []string
	// MsgTsMs 消息时间（毫秒）；0 则取当前时间
	MsgTsMs int64
}

// SendOptions 发送选项；0 表示不设置。
type SendOptions struct {
	// ReplyTo >0 时必须引用该消息发送
	ReplyTo int64
	// TopicRootID >0 时发到该话题
	TopicRootID int64
}

// MediaData 下载到的图片。
type MediaData struct {
	Base64 string
	// Mime 为空时按 image/jpeg
	Mime string
}

// MessageHandler Transport 收到群消息时调用；内部完成上报（同步返回，错误只记日志）。
type MessageHandler func(ctx context.Context, m Message)

// Transport 与 Telegram 通信的部分，由使用方实现（生产用真人账号客户端；测试用假实现）。
type Transport interface {
	// Start 开始监听群消息；每收到一条调用 onMessage。应尽快返回（监听在后台进行）。
	Start(ctx context.Context, onMessage MessageHandler) error
	// SendMessage 以真人账号发送文本，返回发出消息的 msgId。
	SendMessage(ctx context.Context, chatID int64, text string, opts SendOptions) (int64, error)
	// Stop 停止监听并释放资源。
	Stop(ctx context.Context) error
}

// MediaDownloader 可选接口：Transport 额外实现它即可把图片（base64）随事件内联转发；
// 不实现则图片任务在服务端会转人工（media_missing）。返回 (nil, nil) 表示没有可用图片。
type MediaDownloader interface {
	DownloadMedia(ctx context.Context, mediaKey string) (*MediaData, error)
}

// Options 客户端配置。
type Options struct {
	// AccountID 账号 id（必填）
	AccountID string
	// APIBaseURL 中间 server 地址，如 http://127.0.0.1:8080（https 自动换 wss）（必填）
	APIBaseURL string
	// APIToken 账号 token（tg_accounts.token_hash 对应的明文；或全局 API_TOKEN 兜底）
	APIToken string
	// Transport 使用方实现（必填）
	Transport Transport
	// ClientVersion 默认 forwarder-1.0
	ClientVersion string
	// Groups 本转发端监听的群（随 hello 上报，仅记录；服务端以 tg_groups 为准）
	Groups []int64
	// EventAckTimeout event_ack 超时未收到则重发同一 id 的事件（默认 10s）
	EventAckTimeout time.Duration
	// HeartbeatInterval 心跳间隔（默认 15s）
	HeartbeatInterval time.Duration
	// ReconnectMin / ReconnectMax 重连退避（默认 200ms → 5s，每次翻倍）
	ReconnectMin time.Duration
	ReconnectMax time.Duration
	// SentKeyCacheSize 内存里保留最近多少条已发 key（去重，默认 1000）
	SentKeyCacheSize int
	// HelloTimeout Start 等待首次 hello_ok 的最长时间（默认 5s；超时不报错，后台继续重连）
	HelloTimeout time.Duration
	// Log 日志输出；nil 则不输出
	Log func(msg string)
	// HTTPClient 超大图 HTTP PUT 上传用；nil 用 http.DefaultClient
	HTTPClient *http.Client
	// Dialer WebSocket 拨号器；nil 用 websocket.DefaultDialer
	Dialer *websocket.Dialer
}

type pendingEvent struct {
	seq   int
	gen   int // 计时器代数：重新计时后旧回调失效
	frame EventFrame
	timer *time.Timer
}

type chatQueue struct {
	items []OutboundItem
}

// Client 转发端参考客户端（对应 TS ForwarderClient）。并发安全。
type Client struct {
	opts  Options
	wsURL string

	ctx    context.Context
	cancel context.CancelFunc
	stopCh chan struct{}
	wg     sync.WaitGroup

	writeMu sync.Mutex // gorilla 要求同一时刻只有一个写者

	mu              sync.Mutex
	conn            *websocket.Conn
	started         bool
	stopped         bool
	helloDone       bool
	readyCh         chan struct{} // hello_ok 时关闭；断线后换新
	seq             int
	reconnectDelay  time.Duration
	pendingEvents   map[string]*pendingEvent
	sentKeys        map[string]int64
	sentOrder       []string
	pendingAcks     map[string]AckFrame
	ackOrder        []string
	chatQueues      map[int64]*chatQueue
	serverAccountID string
}

// New 创建客户端（不连接）；调用 Start 或 Run 开始工作。
func New(opts Options) (*Client, error) {
	if opts.AccountID == "" {
		return nil, errors.New("forwarder: AccountID 必填")
	}
	if opts.Transport == nil {
		return nil, errors.New("forwarder: Transport 必填")
	}
	wsURL, err := toWSURL(opts.APIBaseURL)
	if err != nil {
		return nil, err
	}
	if opts.ClientVersion == "" {
		opts.ClientVersion = DefaultClientVersion
	}
	if opts.EventAckTimeout <= 0 {
		opts.EventAckTimeout = DefaultEventAckTimeout
	}
	if opts.HeartbeatInterval <= 0 {
		opts.HeartbeatInterval = DefaultHeartbeatInterval
	}
	if opts.ReconnectMin <= 0 {
		opts.ReconnectMin = DefaultReconnectMin
	}
	if opts.ReconnectMax <= 0 {
		opts.ReconnectMax = DefaultReconnectMax
	}
	if opts.SentKeyCacheSize <= 0 {
		opts.SentKeyCacheSize = DefaultSentKeyCacheSize
	}
	if opts.HelloTimeout <= 0 {
		opts.HelloTimeout = DefaultHelloTimeout
	}
	if opts.HTTPClient == nil {
		opts.HTTPClient = http.DefaultClient
	}
	if opts.Dialer == nil {
		opts.Dialer = websocket.DefaultDialer
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Client{
		opts:           opts,
		wsURL:          wsURL,
		ctx:            ctx,
		cancel:         cancel,
		stopCh:         make(chan struct{}),
		readyCh:        make(chan struct{}),
		reconnectDelay: opts.ReconnectMin,
		pendingEvents:  map[string]*pendingEvent{},
		sentKeys:       map[string]int64{},
		pendingAcks:    map[string]AckFrame{},
		chatQueues:     map[int64]*chatQueue{},
	}, nil
}

// toWSURL http(s) 基址 → ws(s)://host/v1/gateway/ws（丢弃 query）。
func toWSURL(base string) (string, error) {
	u, err := url.Parse(base)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("forwarder: APIBaseURL 非法: %q", base)
	}
	if u.Scheme == "https" || u.Scheme == "wss" {
		u.Scheme = "wss"
	} else {
		u.Scheme = "ws"
	}
	u.Path = WSPath
	u.RawPath = ""
	u.RawQuery = ""
	u.Fragment = ""
	return u.String(), nil
}

// nextBackoff 退避翻倍：min(max, max(delay*2, 200ms))。
func nextBackoff(delay, maxDelay time.Duration) time.Duration {
	next := delay * 2
	if next < reconnectFloor {
		next = reconnectFloor
	}
	if next > maxDelay {
		next = maxDelay
	}
	return next
}

func (c *Client) log(format string, args ...any) {
	if c.opts.Log != nil {
		c.opts.Log(fmt.Sprintf("[forwarder:%s] ", c.opts.AccountID) + fmt.Sprintf(format, args...))
	}
}

// Start 启动 Transport、连接服务端并等待首次 hello_ok（最多 HelloTimeout；超时不报错，后台继续重连），
// 然后开始定时心跳。ctx 只约束启动过程。
func (c *Client) Start(ctx context.Context) error {
	c.mu.Lock()
	if c.stopped {
		c.mu.Unlock()
		return ErrStopped
	}
	if c.started {
		c.mu.Unlock()
		return errors.New("forwarder: 已经启动")
	}
	c.started = true
	c.mu.Unlock()

	if err := c.opts.Transport.Start(ctx, c.onTransportMessage); err != nil {
		return fmt.Errorf("forwarder: transport start: %w", err)
	}
	c.wg.Add(1)
	go c.connLoop()
	if err := c.waitHello(ctx, c.opts.HelloTimeout); err != nil {
		return err
	}
	if !c.IsReady() {
		c.log("hello 未在 %s 内完成，后台继续重连", c.opts.HelloTimeout)
	}
	c.wg.Add(1)
	go c.heartbeatLoop()
	return nil
}

// Run 启动并阻塞到 ctx 结束，然后 Stop。正常退出返回 Stop 的错误。
func (c *Client) Run(ctx context.Context) error {
	if err := c.Start(ctx); err != nil {
		_ = c.Stop(context.Background())
		return err
	}
	<-ctx.Done()
	return c.Stop(context.Background())
}

// Stop 停止心跳与重连、清空未确认事件、以 1000/client_stop 关闭连接，最后停止 Transport。可重复调用。
func (c *Client) Stop(ctx context.Context) error {
	c.mu.Lock()
	if c.stopped {
		c.mu.Unlock()
		return nil
	}
	c.stopped = true
	close(c.stopCh)
	for _, p := range c.pendingEvents {
		if p.timer != nil {
			p.timer.Stop()
		}
	}
	c.pendingEvents = map[string]*pendingEvent{}
	conn := c.conn
	c.conn = nil
	c.helloDone = false
	started := c.started
	c.mu.Unlock()

	c.cancel() // 取消进行中的拨号与 Transport 调用
	if conn != nil {
		c.writeMu.Lock()
		_ = conn.WriteControl(websocket.CloseMessage,
			websocket.FormatCloseMessage(websocket.CloseNormalClosure, "client_stop"),
			time.Now().Add(time.Second))
		c.writeMu.Unlock()
		_ = conn.Close()
	}
	c.wg.Wait()
	if !started {
		return nil
	}
	return c.opts.Transport.Stop(ctx)
}

// IsReady 当前是否已握手成功（测试/排查用）。
func (c *Client) IsReady() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.helloDone
}

// ServerAccountID 服务端确认的账号 id（hello_ok.accountId）。
func (c *Client) ServerAccountID() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.serverAccountID
}

// PendingEventCount 尚未收到 event_ack 的事件数（测试/排查用）。
func (c *Client) PendingEventCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.pendingEvents)
}

func (c *Client) waitHello(ctx context.Context, timeout time.Duration) error {
	c.mu.Lock()
	ch := c.readyCh
	c.mu.Unlock()
	t := time.NewTimer(timeout)
	defer t.Stop()
	select {
	case <-ch:
	case <-t.C:
	case <-c.stopCh:
	case <-ctx.Done():
		return ctx.Err()
	}
	return nil
}

func (c *Client) isStopped() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stopped
}

// connLoop 连接 → 读循环 → 断开后按退避重连，直到 Stop。
func (c *Client) connLoop() {
	defer c.wg.Done()
	for {
		if c.isStopped() {
			return
		}
		c.connectOnce()
		c.mu.Lock()
		if c.stopped {
			c.mu.Unlock()
			return
		}
		delay := c.reconnectDelay
		c.reconnectDelay = nextBackoff(delay, c.opts.ReconnectMax)
		c.mu.Unlock()
		t := time.NewTimer(delay)
		select {
		case <-c.stopCh:
			t.Stop()
			return
		case <-t.C:
		}
	}
}

func (c *Client) connectOnce() {
	header := http.Header{}
	header.Set("Authorization", "Bearer "+c.opts.APIToken)
	conn, resp, err := c.opts.Dialer.DialContext(c.ctx, c.wsURL, header)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		if resp != nil {
			c.log("ws dial failed: %v (HTTP %d)", err, resp.StatusCode)
		} else {
			c.log("ws dial failed: %v", err)
		}
		return
	}
	conn.SetReadLimit(MaxFrameBytes)

	c.mu.Lock()
	if c.stopped {
		c.mu.Unlock()
		_ = conn.Close()
		return
	}
	c.conn = conn
	c.reconnectDelay = c.opts.ReconnectMin
	c.mu.Unlock()

	c.send(HelloFrame{
		Type:          FrameHello,
		ClientVersion: c.opts.ClientVersion,
		Groups:        c.opts.Groups,
		AccountID:     c.opts.AccountID,
	})

	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			if !c.isStopped() {
				c.log("ws closed: %v", err)
			}
			break
		}
		frame, perr := ParseServerFrame(data)
		if perr != nil {
			c.log("bad server frame: %v", perr)
			continue
		}
		if frame != nil {
			c.onFrame(frame)
		}
	}

	c.mu.Lock()
	if c.conn == conn {
		c.conn = nil
		if c.helloDone {
			c.helloDone = false
			c.readyCh = make(chan struct{})
		}
	}
	c.mu.Unlock()
	_ = conn.Close()
}

// send 写一帧；未连接或写失败返回 false。
func (c *Client) send(frame any) bool {
	c.mu.Lock()
	conn := c.conn
	c.mu.Unlock()
	if conn == nil {
		return false
	}
	data, err := json.Marshal(frame)
	if err != nil {
		c.log("marshal failed: %v", err)
		return false
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_ = conn.SetWriteDeadline(time.Now().Add(writeTimeout))
	if err := conn.WriteMessage(websocket.TextMessage, data); err != nil {
		c.log("send failed: %v", err)
		return false
	}
	return true
}

func (c *Client) onFrame(frame any) {
	switch f := frame.(type) {
	case *HelloOkFrame:
		c.mu.Lock()
		c.serverAccountID = f.AccountID
		if !c.helloDone {
			c.helloDone = true
			close(c.readyCh)
		}
		// 重连后：重发未确认事件（按上报顺序）+ 未发出的 ack；服务端随后会补发积压 outbound
		events := make([]*pendingEvent, 0, len(c.pendingEvents))
		for _, p := range c.pendingEvents {
			events = append(events, p)
		}
		sort.Slice(events, func(i, j int) bool { return events[i].seq < events[j].seq })
		frames := make([]EventFrame, len(events))
		for i, p := range events {
			frames[i] = p.frame
			// 断线期间计时器可能已停摆，重新计时
			if p.timer != nil {
				p.timer.Stop()
			}
			c.armEventTimerLocked(p)
		}
		acks := make([]AckFrame, 0, len(c.ackOrder))
		for _, k := range c.ackOrder {
			if a, ok := c.pendingAcks[k]; ok {
				acks = append(acks, a)
			}
		}
		c.pendingAcks = map[string]AckFrame{}
		c.ackOrder = nil
		c.mu.Unlock()
		for _, fr := range frames {
			c.send(fr)
		}
		for _, a := range acks {
			if !c.send(a) {
				c.stashAck(a)
			}
		}
	case *OutboundFrame:
		for _, item := range f.Items {
			c.EnqueueOutboundItem(item)
		}
	case *EventAckFrame:
		c.mu.Lock()
		if p, ok := c.pendingEvents[f.ID]; ok {
			if p.timer != nil {
				p.timer.Stop()
			}
			delete(c.pendingEvents, f.ID)
		}
		c.mu.Unlock()
	case *ErrorFrame:
		c.log("server error %s: %s", f.Code, f.Message)
	default:
		// pong：忽略
	}
}

func (c *Client) heartbeatLoop() {
	defer c.wg.Done()
	t := time.NewTicker(c.opts.HeartbeatInterval)
	defer t.Stop()
	for {
		select {
		case <-c.stopCh:
			return
		case <-t.C:
			if c.IsReady() {
				c.send(HeartbeatFrame{Type: FrameHeartbeat, Queued: 0, Connected: true, ClientVersion: c.opts.ClientVersion})
			}
		}
	}
}

func (c *Client) onTransportMessage(ctx context.Context, m Message) {
	if _, err := c.Forward(ctx, m); err != nil {
		c.log("forward failed: %v", err)
	}
}

// BuildGatewayEvent 组装协议事件（replyTo / sender / media 内联 base64；超大图走 HTTP PUT）。
func (c *Client) BuildGatewayEvent(ctx context.Context, m Message) GatewayEvent {
	media := make([]GatewayMedia, 0, len(m.Media))
	dl, canDownload := c.opts.Transport.(MediaDownloader)
	for _, ref := range m.Media {
		item := GatewayMedia{Key: ref.MediaKey, Width: ref.Width, Height: ref.Height}
		if canDownload {
			if err := c.attachMedia(ctx, dl, ref.MediaKey, &item); err != nil {
				c.log("media %s failed: %v", ref.MediaKey, err)
			}
		}
		media = append(media, item)
	}
	isBot := m.FromBot || m.SenderKind == SenderBot
	isSelf := m.IsOut || m.SenderKind == SenderSelfOut
	ts := m.MsgTsMs
	if ts == 0 {
		ts = time.Now().UnixMilli()
	}
	var replyTo *GatewayReplyTo
	if m.ReplyToMsgID > 0 {
		replyTo = &GatewayReplyTo{MsgID: m.ReplyToMsgID}
	}
	keyboard := m.Keyboard
	if keyboard == nil {
		keyboard = []string{}
	}
	return GatewayEvent{
		AccountID: c.opts.AccountID,
		ChatID:    m.ChatID,
		MsgID:     m.MsgID,
		MsgTsMs:   ts,
		Sender: &GatewaySender{
			UserID:   m.UserID,
			Username: m.SenderUsername,
			Name:     m.SenderName,
			IsBot:    isBot,
			IsSelf:   isSelf,
		},
		MsgType:     string(m.MsgType),
		Text:        m.Text,
		ReplyTo:     replyTo,
		TopicRootID: m.TopicRootID,
		Keyboard:    keyboard,
		Media:       media,
	}
}

func (c *Client) attachMedia(ctx context.Context, dl MediaDownloader, key string, item *GatewayMedia) error {
	data, err := dl.DownloadMedia(ctx, key)
	if err != nil {
		return err
	}
	if data == nil || data.Base64 == "" {
		return nil
	}
	item.Mime = data.Mime
	if item.Mime == "" {
		item.Mime = "image/jpeg"
	}
	if len(data.Base64) <= MaxMediaBase64Len {
		item.Base64 = data.Base64
		return nil
	}
	// 超大图：走 HTTP 两步上传（PUT .../media/:key），事件里只带 key
	return c.uploadMediaHTTP(ctx, key, data.Base64, item.Mime)
}

func (c *Client) uploadMediaHTTP(ctx context.Context, key, b64, mime string) error {
	u := strings.TrimRight(c.opts.APIBaseURL, "/") + "/v1/gateway/" +
		url.PathEscape(c.opts.AccountID) + "/media/" + url.PathEscape(key)
	body, err := json.Marshal(map[string]string{"base64": b64, "mime": mime})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, u, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.opts.APIToken)
	resp, err := c.opts.HTTPClient.Do(req)
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("media upload HTTP %d", resp.StatusCode)
	}
	return nil
}

// Forward 上报一条群消息（event 帧）；返回事件帧 id。
// 未收到 event_ack 会按 EventAckTimeout 重发同一 id；断线期间暂存，重连 hello_ok 后重发。
func (c *Client) Forward(ctx context.Context, m Message) (string, error) {
	if c.isStopped() {
		return "", ErrStopped
	}
	ge := c.BuildGatewayEvent(ctx, m)
	c.mu.Lock()
	if c.stopped {
		c.mu.Unlock()
		return "", ErrStopped
	}
	c.seq++
	id := fmt.Sprintf("c-%06d", c.seq)
	p := &pendingEvent{seq: c.seq, frame: EventFrame{Type: FrameEvent, ID: id, Events: []GatewayEvent{ge}}}
	c.pendingEvents[id] = p
	c.armEventTimerLocked(p)
	ready := c.helloDone
	c.mu.Unlock()
	if ready {
		c.send(p.frame)
	}
	return id, nil
}

// armEventTimerLocked 调用方须持有 c.mu。
func (c *Client) armEventTimerLocked(p *pendingEvent) {
	p.gen++
	gen := p.gen
	p.timer = time.AfterFunc(c.opts.EventAckTimeout, func() {
		c.mu.Lock()
		cur, ok := c.pendingEvents[p.frame.ID]
		if !ok || cur != p || p.gen != gen || c.stopped {
			c.mu.Unlock()
			return
		}
		ready := c.helloDone
		if ready {
			c.armEventTimerLocked(p)
		}
		c.mu.Unlock()
		// 未握手时不重发也不再计时：等重连 hello_ok 统一重发（与 TS 一致）
		if ready {
			c.send(p.frame)
		}
	})
}

// EnqueueOutboundItem 处理一条 outbound：同群串行发送；按 key 去重（重复下发直接重发上次 ack）。
func (c *Client) EnqueueOutboundItem(item OutboundItem) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stopped {
		return
	}
	q, ok := c.chatQueues[item.ChatID]
	if ok {
		q.items = append(q.items, item)
		return
	}
	q = &chatQueue{items: []OutboundItem{item}}
	c.chatQueues[item.ChatID] = q
	go c.chatWorker(item.ChatID, q)
}

func (c *Client) chatWorker(chatID int64, q *chatQueue) {
	for {
		c.mu.Lock()
		if len(q.items) == 0 {
			if c.chatQueues[chatID] == q {
				delete(c.chatQueues, chatID)
			}
			c.mu.Unlock()
			return
		}
		item := q.items[0]
		q.items = q.items[1:]
		c.mu.Unlock()
		c.processOutbound(item)
	}
}

func (c *Client) processOutbound(item OutboundItem) {
	c.mu.Lock()
	prev, dup := c.sentKeys[item.Key]
	c.mu.Unlock()
	if dup {
		c.ack(AckFrame{Type: FrameAck, Key: item.Key, OK: true, SentMsgID: &prev})
		return
	}
	if item.Text == "" {
		c.log("send %s failed: EMPTY_PAYLOAD", item.Key)
		c.ack(AckFrame{Type: FrameAck, Key: item.Key, OK: false, Error: "EMPTY_PAYLOAD"})
		return
	}
	opts := SendOptions{}
	if item.ReplyToMsgID > 0 {
		opts.ReplyTo = item.ReplyToMsgID
	}
	if item.TopicRootID > 0 {
		opts.TopicRootID = item.TopicRootID
	}
	sentMsgID, err := c.opts.Transport.SendMessage(c.ctx, item.ChatID, item.Text, opts)
	if err != nil {
		c.log("send %s failed: %v", item.Key, err)
		c.ack(AckFrame{Type: FrameAck, Key: item.Key, OK: false, Error: err.Error()})
		return
	}
	c.rememberSent(item.Key, sentMsgID)
	c.ack(AckFrame{Type: FrameAck, Key: item.Key, OK: true, SentMsgID: &sentMsgID})
}

func (c *Client) rememberSent(key string, sentMsgID int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.sentKeys[key]; !ok {
		c.sentOrder = append(c.sentOrder, key)
	}
	c.sentKeys[key] = sentMsgID
	for len(c.sentKeys) > c.opts.SentKeyCacheSize && len(c.sentOrder) > 0 {
		first := c.sentOrder[0]
		c.sentOrder = c.sentOrder[1:]
		delete(c.sentKeys, first)
	}
}

// ack 回执；未握手或发送失败则暂存，重连 hello_ok 后补发。
func (c *Client) ack(frame AckFrame) {
	c.mu.Lock()
	if !c.helloDone {
		// 与 hello_ok 的补发在同一把锁下判断，避免暂存晚于补发而滞留
		c.stashAckLocked(frame)
		c.mu.Unlock()
		return
	}
	c.mu.Unlock()
	if !c.send(frame) {
		c.stashAck(frame)
	}
}

func (c *Client) stashAck(frame AckFrame) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stashAckLocked(frame)
}

func (c *Client) stashAckLocked(frame AckFrame) {
	if _, ok := c.pendingAcks[frame.Key]; !ok {
		c.ackOrder = append(c.ackOrder, frame.Key)
	}
	c.pendingAcks[frame.Key] = frame
	for len(c.pendingAcks) > maxPendingAcks && len(c.ackOrder) > 0 {
		first := c.ackOrder[0]
		c.ackOrder = c.ackOrder[1:]
		delete(c.pendingAcks, first)
	}
}
