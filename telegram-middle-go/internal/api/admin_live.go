// 管理端实时推送：GET /v1/admin/ws
// 鉴权走 authorizeAdmin（cookie / ADMIN_TOKEN）；收到日志写入或下行入队后广播
// {"type":"invalidate","kind":"log|outbound","chat_id":...}，前端按 chat 刷新。
package api

import (
	"encoding/json"
	"net/http"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

const adminLivePath = "/v1/admin/ws"

const (
	adminLiveWriteWait  = 10 * time.Second
	adminLivePongWait   = 60 * time.Second
	adminLivePingPeriod = 25 * time.Second
)

type adminLiveEvent struct {
	Type   string `json:"type"`
	Kind   string `json:"kind,omitempty"`
	ChatID int64  `json:"chat_id,omitempty"`
}

type adminLiveHub struct {
	mu   sync.Mutex
	subs map[*adminLiveConn]struct{}
}

type adminLiveConn struct {
	hub  *adminLiveHub
	conn *websocket.Conn
	send chan []byte
}

func newAdminLiveHub() *adminLiveHub {
	return &adminLiveHub{subs: map[*adminLiveConn]struct{}{}}
}

func (h *adminLiveHub) add(c *adminLiveConn) {
	h.mu.Lock()
	h.subs[c] = struct{}{}
	h.mu.Unlock()
}

func (h *adminLiveHub) remove(c *adminLiveConn) {
	h.mu.Lock()
	if _, ok := h.subs[c]; ok {
		delete(h.subs, c)
		close(c.send)
	}
	h.mu.Unlock()
}

func (h *adminLiveHub) Broadcast(kind string, chatID int64) {
	h.broadcastJSON(adminLiveEvent{
		Type:   "invalidate",
		Kind:   kind,
		ChatID: chatID,
	})
}

func (h *adminLiveHub) BroadcastMessage(msg any) {
	h.broadcastJSON(map[string]any{
		"type":    "message",
		"message": msg,
	})
}

func (h *adminLiveHub) broadcastJSON(v any) {
	payload, err := json.Marshal(v)
	if err != nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for c := range h.subs {
		select {
		case c.send <- payload:
		default:
			// 慢消费者：丢掉本次，避免拖垮写循环
		}
	}
}

var adminWSUpgrader = websocket.Upgrader{
	ReadBufferSize:  1024,
	WriteBufferSize: 1024,
	CheckOrigin:     func(*http.Request) bool { return true },
}

func (s *Server) handleAdminLiveWS(w http.ResponseWriter, r *http.Request) {
	if !s.adminReady(w) {
		return
	}
	conn, err := adminWSUpgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	c := &adminLiveConn{
		hub:  s.adminLive,
		conn: conn,
		send: make(chan []byte, 32),
	}
	s.adminLive.add(c)
	go c.writePump()
	go c.readPump()
}

func (c *adminLiveConn) readPump() {
	defer func() {
		c.hub.remove(c)
		_ = c.conn.Close()
	}()
	_ = c.conn.SetReadDeadline(time.Now().Add(adminLivePongWait))
	c.conn.SetPongHandler(func(string) error {
		return c.conn.SetReadDeadline(time.Now().Add(adminLivePongWait))
	})
	for {
		if _, _, err := c.conn.ReadMessage(); err != nil {
			return
		}
	}
}

func (c *adminLiveConn) writePump() {
	ticker := time.NewTicker(adminLivePingPeriod)
	defer func() {
		ticker.Stop()
		_ = c.conn.Close()
	}()
	for {
		select {
		case msg, ok := <-c.send:
			_ = c.conn.SetWriteDeadline(time.Now().Add(adminLiveWriteWait))
			if !ok {
				_ = c.conn.WriteMessage(websocket.CloseMessage, []byte{})
				return
			}
			if err := c.conn.WriteMessage(websocket.TextMessage, msg); err != nil {
				return
			}
		case <-ticker.C:
			_ = c.conn.SetWriteDeadline(time.Now().Add(adminLiveWriteWait))
			if err := c.conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				return
			}
		}
	}
}
