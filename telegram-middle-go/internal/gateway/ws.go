// WebSocket 网关：GET /v1/gateway/ws（Upgrade）
//   - 握手鉴权：每账号 token（Authorization: Bearer / x-account-token / ?token=）→ accountId；全局 API_TOKEN 兜底
//   - 每账号同一时刻只保留一条连接（新连接顶掉旧连接，关闭码 4001）
//   - 帧分发：hello → hello_ok + 补发积压 outbound；event → event_ack；ack → 推进任务 + 同群 FIFO 下一条；heartbeat；ping → pong
//   - 每连接：读 goroutine + 顺序处理 goroutine（等价 TS conn.chain）+ 唯一写 goroutine
//   - 保活：服务端每 pingInterval 发 ping；pongTimeout 内无 pong/消息视为断开
//
// 对应 TS src/gateway/wsServer.ts。
package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"

	"telegram-cs-go/internal/domain"
	"telegram-cs-go/internal/service"
)

// WSPath WebSocket 网关路径（对应 TS WS_PATH）。
const WSPath = "/v1/gateway/ws"

const wsWriteWait = 10 * time.Second

// wsUpgrader 包装 gorilla Upgrader（CheckOrigin 放行，与 TS ws 库默认一致）。
type wsUpgrader struct {
	up websocket.Upgrader
}

func (u *wsUpgrader) init() {
	u.up = websocket.Upgrader{
		ReadBufferSize:  4096,
		WriteBufferSize: 4096,
		CheckOrigin:     func(*http.Request) bool { return true },
	}
}

func (u *wsUpgrader) Upgrade(w http.ResponseWriter, r *http.Request) (*websocket.Conn, error) {
	return u.up.Upgrade(w, r, nil)
}

// 写队列消息类型
const (
	outText = iota
	outPing
	outClose
)

type outMsg struct {
	kind   int
	data   []byte
	code   int
	reason string
}

// wsConn 一条 WS 连接（对应 TS Conn）。
type wsConn struct {
	g              *Gateway
	socket         *websocket.Conn
	auth           *ResolvedAuth
	queryAccountID string
	ctx            context.Context

	mu            sync.Mutex
	accountID     string
	helloDone     bool
	clientVersion string
	pusher        *outboundPusher

	lastActivity atomic.Int64

	closed atomic.Bool

	sendCh   chan outMsg
	inCh     chan string
	done     chan struct{}
	doneOnce sync.Once
	pingStop chan struct{}
	pingOnce sync.Once
}

func newWsConn(g *Gateway, socket *websocket.Conn, auth *ResolvedAuth, queryAccountID string) *wsConn {
	c := &wsConn{
		g:              g,
		socket:         socket,
		auth:           auth,
		queryAccountID: queryAccountID,
		ctx:            context.Background(),
		sendCh:         make(chan outMsg, 128),
		inCh:           make(chan string, 64),
		done:           make(chan struct{}),
		pingStop:       make(chan struct{}),
	}
	c.lastActivity.Store(time.Now().UnixNano())
	c.pusher = &outboundPusher{fn: c.pushOutbound}
	return c
}

func (c *wsConn) getAccount() (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.accountID, c.helloDone
}

func (c *wsConn) getAccountID() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.accountID
}

func (c *wsConn) accountLabel() string {
	acc := c.getAccountID()
	if acc == "" {
		return "-"
	}
	return acc
}

func (c *wsConn) setAccount(accountID, clientVersion string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.accountID = accountID
	c.helloDone = true
	c.clientVersion = clientVersion
}

func (c *wsConn) getPusher() *outboundPusher {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.pusher
}

func (c *wsConn) touchActivity() {
	c.lastActivity.Store(time.Now().UnixNano())
}

func (c *wsConn) lastActivityTime() time.Time {
	return time.Unix(0, c.lastActivity.Load())
}

func (c *wsConn) stopPing() {
	c.pingOnce.Do(func() { close(c.pingStop) })
}

func (c *wsConn) enqueue(m outMsg) {
	select {
	case c.sendCh <- m:
	case <-c.done:
	}
}

// sendFrame 序列化并入写队列（唯一写 goroutine 负责实际写入）。
func (c *wsConn) sendFrame(frame any) {
	if c.closed.Load() {
		return
	}
	b, err := json.Marshal(frame)
	if err != nil {
		c.g.logf("send failed: %v", err)
		return
	}
	c.enqueue(outMsg{kind: outText, data: b})
}

func (c *wsConn) sendError(code, message, id string) {
	c.sendFrame(ErrorFrame{Type: "error", Code: code, Message: message, ID: id})
}

// requestClose 发送 WS close 帧（同账号被顶掉 / 协议错误 / 服务关闭）。幂等。
func (c *wsConn) requestClose(code int, reason string) {
	if !c.closed.CompareAndSwap(false, true) {
		return
	}
	select {
	case c.sendCh <- outMsg{kind: outClose, code: code, reason: reason}:
	case <-c.done:
	}
}

// terminate 粗暴断开（不走 close 握手，对应 TS socket.terminate()）。
func (c *wsConn) terminate() {
	c.closed.Store(true)
	_ = c.socket.Close()
}

// pushOutbound hub 的 pusher：把一批下行项推给本连接（对应 TS pusher）。
func (c *wsConn) pushOutbound(items []OutboundItem) error {
	if c.closed.Load() {
		return errors.New("socket_not_open")
	}
	c.sendFrame(OutboundFrame{Type: "outbound", Items: items})
	if acc := c.getAccountID(); acc != "" {
		c.g.presence.RecordOutboundPushed(acc, len(items))
	}
	return nil
}

// handleWS GET /v1/gateway/ws：升级前鉴权，失败回 401 JSON。
func (g *Gateway) handleWS(w http.ResponseWriter, r *http.Request) {
	token := ExtractToken(r.Header, r.URL.Query().Get("token"))
	resolved, err := g.auth.ResolveToken(r.Context(), token)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if resolved == nil {
		writeError(w, http.StatusUnauthorized, "unauthorized", "account token 缺失或错误")
		return
	}
	socket, err := g.upgrader.Upgrade(w, r)
	if err != nil {
		// Upgrade 失败时 gorilla 已写回 HTTP 错误响应
		g.logf("ws upgrade failed: %v", err)
		return
	}
	socket.SetReadLimit(MaxFrameBytes)
	c := newWsConn(g, socket, resolved, r.URL.Query().Get("accountId"))
	socket.SetPongHandler(func(string) error {
		c.touchActivity()
		return nil
	})
	g.addAllConn(c)
	go c.writeLoop()
	go c.pingLoop()
	go c.processLoop()
	c.readLoop()
}

// ---------------- 连接注册表 ----------------

func (g *Gateway) addAllConn(c *wsConn) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.allConns[c] = struct{}{}
}

func (g *Gateway) removeAllConn(c *wsConn) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.allConns, c)
}

// takeConnIfOther 同账号新连接顶掉旧连接：删除并返回旧连接（旧连接就是自己时返回 nil）。
func (g *Gateway) takeConnIfOther(accountID string, c *wsConn) *wsConn {
	g.mu.Lock()
	defer g.mu.Unlock()
	old := g.conns[accountID]
	if old == nil || old == c {
		return nil
	}
	delete(g.conns, accountID)
	return old
}

func (g *Gateway) putConn(accountID string, c *wsConn) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.conns[accountID] = c
}

func (g *Gateway) removeConnIfSame(accountID string, c *wsConn) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.conns[accountID] != c {
		return false
	}
	delete(g.conns, accountID)
	return true
}

// closeAll 关闭全部连接（默认 1001 server_shutdown）；清空注册表。
func (g *Gateway) closeAll(code int, reason string) {
	g.mu.Lock()
	list := make([]*wsConn, 0, len(g.allConns))
	for c := range g.allConns {
		list = append(list, c)
	}
	g.conns = map[string]*wsConn{}
	g.allConns = map[*wsConn]struct{}{}
	g.mu.Unlock()
	for _, c := range list {
		c.stopPing()
		c.requestClose(code, reason)
	}
}

// ---------------- 每连接的三个 goroutine ----------------

// writeLoop 唯一写 goroutine：按入队顺序写文本帧 / ping / close。
func (c *wsConn) writeLoop() {
	for {
		select {
		case m := <-c.sendCh:
			switch m.kind {
			case outText:
				_ = c.socket.SetWriteDeadline(time.Now().Add(wsWriteWait))
				if err := c.socket.WriteMessage(websocket.TextMessage, m.data); err != nil {
					_ = c.socket.Close()
					return
				}
			case outPing:
				_ = c.socket.WriteControl(websocket.PingMessage, nil, time.Now().Add(wsWriteWait))
			case outClose:
				_ = c.socket.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(m.code, m.reason), time.Now().Add(time.Second))
				// 等待对端回 close（读 goroutine 清理时关闭 done）或短暂超时
				select {
				case <-c.done:
				case <-time.After(time.Second):
				}
				_ = c.socket.Close()
				return
			}
		case <-c.done:
			return
		}
	}
}

// pingLoop 服务端主动 ping / 超时断开（对应 TS setInterval pingTimer）。
func (c *wsConn) pingLoop() {
	interval := c.g.pingInterval
	if interval <= 0 {
		return
	}
	timeout := c.g.pongTimeout
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-c.pingStop:
			return
		case <-c.done:
			return
		case <-t.C:
			if timeout > 0 && time.Since(c.lastActivityTime()) >= timeout {
				c.g.logf("pong timeout account=%s", c.accountLabel())
				c.terminate()
				return
			}
			c.enqueue(outMsg{kind: outPing})
		}
	}
}

// readLoop 读 goroutine：读帧入队、处理 pong、错误记录；退出时清理。
func (c *wsConn) readLoop() {
	defer c.cleanup()
	for {
		mt, data, err := c.socket.ReadMessage()
		if err != nil {
			var ce *websocket.CloseError
			if !errors.As(err, &ce) && !c.closed.Load() {
				if acc := c.getAccountID(); acc != "" {
					c.g.presence.RecordError(acc, err.Error())
				}
			}
			return
		}
		c.touchActivity()
		if acc := c.getAccountID(); acc != "" {
			c.g.presence.TouchHTTP(acc)
		}
		if mt == websocket.TextMessage || mt == websocket.BinaryMessage {
			select {
			case c.inCh <- string(data):
			case <-c.done:
				return
			}
		}
	}
}

// cleanup 连接关闭清理（对应 TS socket.on('close') + 清 pingTimer）。
func (c *wsConn) cleanup() {
	c.stopPing()
	c.closed.Store(true)
	_ = c.socket.Close()
	accountID := c.getAccountID()
	pusher := c.getPusher()
	if accountID != "" && c.g.removeConnIfSame(accountID, c) {
		c.g.hub.unregister(accountID, pusher)
		c.g.presence.WsDisconnected(accountID, "socket_closed")
		c.g.logf("closed account=%s", accountID)
	}
	c.g.removeAllConn(c)
	close(c.inCh)
	c.doneOnce.Do(func() { close(c.done) })
}

// processLoop 顺序处理 goroutine：逐条解析并分发（等价 TS conn.chain）。
func (c *wsConn) processLoop() {
	for raw := range c.inCh {
		c.processRaw(raw)
	}
}

func (c *wsConn) processRaw(raw string) {
	parsed := ParseClientFrame(raw)
	if !parsed.OK {
		c.sendError(parsed.Code, parsed.Message, parsed.ID)
		return
	}
	if err := c.dispatch(parsed.Frame); err != nil {
		msg := err.Error()
		c.g.logf("frame %s error: %s", parsed.Frame.FrameType(), msg)
		c.sendError(ErrCodeInternal, sliceChars(msg, 300), "")
	}
}

// dispatch 帧分发（对应 TS dispatch）。
func (c *wsConn) dispatch(frame ClientFrame) error {
	switch f := frame.(type) {
	case *PingFrame:
		ts := c.g.nowMs()
		if f.TS != nil {
			ts = *f.TS
		}
		c.sendFrame(PongFrame{Type: "pong", TS: ts})
		return nil
	case *HelloFrame:
		return c.onHello(f)
	}
	accountID, helloDone := c.getAccount()
	if !helloDone || accountID == "" {
		id := ""
		switch f := frame.(type) {
		case *EventFrame:
			id = f.ID
		case *AckFrame:
			id = f.Key
		}
		c.sendError(ErrCodeHelloRequired, "请先发送 hello 帧", id)
		return nil
	}
	switch f := frame.(type) {
	case *EventFrame:
		return c.onEvent(f)
	case *AckFrame:
		return c.onAck(f)
	case *HeartbeatFrame:
		return c.onHeartbeat(f)
	}
	return nil
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// onHello 对应 TS onHello。
func (c *wsConn) onHello(frame *HelloFrame) error {
	g := c.g
	ctx := c.ctx
	accountID := c.auth.AccountID
	if accountID == "" {
		accountID = frame.AccountID
	}
	if accountID == "" {
		accountID = c.queryAccountID
	}
	if accountID == "" {
		c.sendError(ErrCodeAccountRequired, "全局 API_TOKEN 兜底时 hello 必须带 accountId", "")
		c.requestClose(4400, "account_required")
		return nil
	}
	if c.auth.AccountID != "" && frame.AccountID != "" && frame.AccountID != c.auth.AccountID {
		c.sendError(ErrCodeAccountMismatch, "hello.accountId 与 token 绑定账号不一致", "")
		c.requestClose(4403, "account_mismatch")
		return nil
	}
	account, err := g.repo.GetAccount(ctx, accountID)
	if err != nil {
		return err
	}
	if account != nil && account.Status == domain.AccountBanned {
		c.sendError(ErrCodeAccountBanned, fmt.Sprintf("账号已被禁用: %s", accountID), "")
		c.requestClose(4403, "account_banned")
		return nil
	}
	// 同账号新连接顶掉旧连接
	if old := g.takeConnIfOther(accountID, c); old != nil {
		g.hub.unregister(accountID, old.getPusher())
		old.requestClose(4001, "replaced")
	}
	listenGroups, err := g.repo.ListGroupsByAccount(ctx, accountID)
	if err != nil {
		return err
	}
	if listenGroups == nil {
		listenGroups = []int64{}
	}
	if err := g.repo.HeartbeatAccount(ctx, accountID, g.now()); err != nil {
		return err
	}
	c.setAccount(accountID, frame.ClientVersion)
	g.putConn(accountID, c)
	g.presence.WsHello(accountID, PresenceHelloInfo{ClientVersion: frame.ClientVersion, Groups: frame.Groups, GroupTitles: frame.GroupTitles})
	g.hub.register(accountID, c.getPusher())
	c.sendFrame(NewHelloOkFrame(accountID, listenGroups, g.nowMs()))
	g.logf("hello account=%s client=%s listenGroups=%d", accountID, orDash(frame.ClientVersion), len(listenGroups))
	// hello_ok 之后立即补发该账号所有待发/租约已过期的 outbox
	go func() {
		if _, err := g.hub.pushNow(ctx, accountID); err != nil {
			g.presence.RecordError(accountID, err.Error())
		}
	}()
	return nil
}

// onEvent 对应 TS onEvent。
func (c *wsConn) onEvent(frame *EventFrame) error {
	accountID, _ := c.getAccount()
	for _, ge := range frame.Events {
		if ge.AccountID != "" && ge.AccountID != accountID {
			c.sendError(ErrCodeAccountMismatch, fmt.Sprintf("事件 accountId=%s 与 token 绑定账号 %s 不一致", ge.AccountID, accountID), frame.ID)
			return nil
		}
	}
	results := c.g.processGatewayEvents(c.ctx, accountID, frame.Events)
	c.sendFrame(EventAckFrame{Type: "event_ack", ID: frame.ID, Results: results})
	return nil
}

// onAck 对应 TS onAck。
func (c *wsConn) onAck(frame *AckFrame) error {
	g := c.g
	accountID, _ := c.getAccount()
	g.presence.RecordOutboundAcked(accountID)
	res, err := g.outbound.Ack(c.ctx, frame.Key, service.OutboundAckInput{
		OK:        frame.OK,
		SentMsgID: frame.SentMsgID,
		Error:     frame.Error,
	})
	if err != nil {
		return err
	}
	if res.Outcome == "NOT_FOUND" {
		c.sendError(ErrCodeAckNotFound, fmt.Sprintf("未知下行 key: %s", frame.Key), frame.Key)
		return nil
	}
	// 同群 FIFO：前一条 ack 后立刻推该群的下一条；RETRY 到点后由 tick 重发
	go func() {
		if _, err := g.hub.pushNow(c.ctx, accountID); err != nil {
			g.presence.RecordError(accountID, err.Error())
		}
	}()
	return nil
}

// onHeartbeat 对应 TS onHeartbeat。
func (c *wsConn) onHeartbeat(frame *HeartbeatFrame) error {
	g := c.g
	accountID, _ := c.getAccount()
	if err := g.repo.HeartbeatAccount(c.ctx, accountID, g.now()); err != nil {
		return err
	}
	g.presence.Heartbeat(accountID, PresenceHeartbeat{Queued: frame.Queued, ClientVersion: frame.ClientVersion})
	return nil
}
