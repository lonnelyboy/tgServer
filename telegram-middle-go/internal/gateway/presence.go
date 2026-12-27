// 账号在线状态（进程内）：
//   - WS 连接 + hello → ONLINE；连接断开 → OFFLINE
//   - HTTP 兜底模式：hello / heartbeat / 任意请求 → 记 lastSeenAt，offlineAfter 内视为 ONLINE，超时 OFFLINE
//
// 供管理端 GET /v1/admin/gateway/accounts 与排查用；多实例下每个实例只知道自己持有的连接。
//
// 对应 TS src/gateway/presence.ts。
package gateway

import (
	"encoding/json"
	"sync"
	"time"

	"telegram-cs-go/internal/domain"
)

// PresenceStatus 在线状态（对应 TS PresenceStatus）。
type PresenceStatus string

const (
	PresenceOnline  PresenceStatus = "ONLINE"
	PresenceOffline PresenceStatus = "OFFLINE"
)

// PresenceInfo 某账号的在线信息（对应 TS PresenceInfo）。
// Transport "" 在 JSON 中输出 null（对应 TS 的 'ws' | 'http' | null）。
type PresenceInfo struct {
	AccountID string         `json:"accountId"`
	Status    PresenceStatus `json:"status"`
	// Connected WS 连接是否在线
	Connected       bool    `json:"connected"`
	Transport       string  `json:"transport"` // "" | "ws" | "http"
	ConnectedAt     *string `json:"connectedAt"`
	LastHelloAt     *string `json:"lastHelloAt"`
	LastSeenAt      *string `json:"lastSeenAt"`
	LastHeartbeatAt *string `json:"lastHeartbeatAt"`
	ClientVersion   string  `json:"clientVersion"`
	// ClientGroups 转发端 hello 时上报的监听群（仅记录）
	ClientGroups []int64 `json:"clientGroups"`
	// ClientGroupTitles 勾选群标题，chatId → title
	ClientGroupTitles map[int64]string `json:"clientGroupTitles,omitempty"`
	Queued         int64   `json:"queued"`
	LastError      string  `json:"lastError"`
	EventsReceived int64   `json:"eventsReceived"`
	OutboundPushed int64   `json:"outboundPushed"`
	OutboundAcked  int64   `json:"outboundAcked"`
}

// MarshalJSON 让 Transport 空串输出为 null（与 TS 的 null 一致）。
func (p PresenceInfo) MarshalJSON() ([]byte, error) {
	type alias PresenceInfo
	a := struct {
		alias
		Transport any `json:"transport"`
	}{alias: alias(p)}
	if p.Transport != "" {
		a.Transport = p.Transport
	}
	return json.Marshal(a)
}

// PresenceHelloInfo hello 时上报的客户端信息（对应 TS wsHello/httpHello 的 info 参数）。
type PresenceHelloInfo struct {
	ClientVersion string
	Groups        []int64
	GroupTitles   map[int64]string
}

// PresenceHeartbeat heartbeat 时上报的客户端信息（对应 TS heartbeat 的 info 参数）。
type PresenceHeartbeat struct {
	Queued        *int64
	ClientVersion *string
}

// PresenceOptions 在线状态选项（对应 TS PresenceOptions）。
type PresenceOptions struct {
	// Now 时钟；nil → time.Now
	Now func() time.Time
	// OfflineAfter HTTP 兜底模式多久没消息算掉线（默认 60s）
	OfflineAfter time.Duration
}

// presenceEntry 内部存储：PresenceInfo + 计算离线用的毫秒时间戳。
type presenceEntry struct {
	info        PresenceInfo
	lastSeenMs  int64
	hasLastSeen bool
}

// Presence 进程内账号在线状态表（对应 TS Presence）。
type Presence struct {
	mu           sync.Mutex
	entries      map[string]*presenceEntry
	order        []string // 插入顺序（与 TS Map 遍历顺序一致）
	nowFn        func() time.Time
	offlineAfter time.Duration
}

// NewPresence 创建在线状态表（对应 TS new Presence）。
func NewPresence(opts *PresenceOptions) *Presence {
	var o PresenceOptions
	if opts != nil {
		o = *opts
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.OfflineAfter == 0 {
		o.OfflineAfter = 60 * time.Second
	}
	return &Presence{
		entries:      map[string]*presenceEntry{},
		nowFn:        o.Now,
		offlineAfter: o.OfflineAfter,
	}
}

func (s *Presence) nowMs() int64 { return s.nowFn().UnixMilli() }

func isoFromMs(ms int64) string {
	return domain.FormatISO(time.UnixMilli(ms).UTC())
}

func strPtr(s string) *string { return &s }

// ensure 取或创建账号条目（调用方需持锁）。
func (s *Presence) ensure(accountID string) *presenceEntry {
	e, ok := s.entries[accountID]
	if !ok {
		e = &presenceEntry{
			info: PresenceInfo{
				AccountID:    accountID,
				Status:       PresenceOffline,
				ClientGroups: []int64{},
			},
		}
		s.entries[accountID] = e
		s.order = append(s.order, accountID)
	}
	return e
}

func copyGroups(g []int64) []int64 {
	out := make([]int64, len(g))
	copy(out, g)
	return out
}

func copyGroupTitles(in map[int64]string) map[int64]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[int64]string, len(in))
	for id, title := range in {
		out[id] = title
	}
	return out
}

// WsHello WS 连接 + hello 成功（对应 TS wsHello）。
func (s *Presence) WsHello(accountID string, info PresenceHelloInfo) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.ensure(accountID)
	p := &e.info
	nowMs := s.nowMs()
	at := isoFromMs(nowMs)
	p.Connected = true
	p.Transport = "ws"
	// TS: p.connectedAt = p.transport === 'ws' && p.connected ? p.connectedAt ?? at : at
	// 此处 transport/connected 已置位，故等价于 connectedAt ?? at
	if p.ConnectedAt == nil {
		p.ConnectedAt = strPtr(at)
	}
	p.LastHelloAt = strPtr(at)
	p.LastSeenAt = strPtr(at)
	p.LastHeartbeatAt = strPtr(at)
	e.lastSeenMs = nowMs
	e.hasLastSeen = true
	p.ClientVersion = info.ClientVersion
	p.ClientGroups = copyGroups(info.Groups)
	p.ClientGroupTitles = copyGroupTitles(info.GroupTitles)
	p.LastError = ""
	p.Status = PresenceOnline
}

// WsDisconnected WS 连接断开（对应 TS wsDisconnected）。
func (s *Presence) WsDisconnected(accountID, reason string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.ensure(accountID)
	p := &e.info
	if p.Transport == "ws" {
		p.Connected = false
		p.Transport = ""
		p.ConnectedAt = nil
	}
	if reason != "" && p.LastError == "" {
		p.LastError = reason
	}
}

// IsWsConnected 某账号是否有 WS 连接（对应 TS isWsConnected）。
func (s *Presence) IsWsConnected(accountID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.entries[accountID]
	return ok && e.info.Connected && e.info.Transport == "ws"
}

// HttpHello HTTP 兜底模式：hello（对应 TS httpHello）。
func (s *Presence) HttpHello(accountID string, info PresenceHelloInfo) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.ensure(accountID)
	p := &e.info
	nowMs := s.nowMs()
	at := isoFromMs(nowMs)
	p.LastHelloAt = strPtr(at)
	p.LastSeenAt = strPtr(at)
	p.LastHeartbeatAt = strPtr(at)
	e.lastSeenMs = nowMs
	e.hasLastSeen = true
	p.ClientVersion = info.ClientVersion
	p.ClientGroups = copyGroups(info.Groups)
	p.ClientGroupTitles = copyGroupTitles(info.GroupTitles)
	p.LastError = ""
	if !p.Connected {
		p.Transport = "http"
	}
}

// TouchHTTP HTTP 兜底模式：任意请求到达（events / outbound / ack / heartbeat / WS 消息也复用）。
// 对应 TS touchHttp。
func (s *Presence) TouchHTTP(accountID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.ensure(accountID)
	nowMs := s.nowMs()
	e.info.LastSeenAt = strPtr(isoFromMs(nowMs))
	e.lastSeenMs = nowMs
	e.hasLastSeen = true
	if !e.info.Connected {
		e.info.Transport = "http"
	}
}

// Heartbeat 记录心跳（对应 TS heartbeat）。
func (s *Presence) Heartbeat(accountID string, info PresenceHeartbeat) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.ensure(accountID)
	p := &e.info
	nowMs := s.nowMs()
	at := isoFromMs(nowMs)
	p.LastHeartbeatAt = strPtr(at)
	p.LastSeenAt = strPtr(at)
	e.lastSeenMs = nowMs
	e.hasLastSeen = true
	if info.Queued != nil {
		p.Queued = *info.Queued
	}
	if info.ClientVersion != nil && *info.ClientVersion != "" {
		p.ClientVersion = *info.ClientVersion
	}
}

// RecordEvent 记录收到的事件数并刷新 lastSeenAt（对应 TS recordEvent）。
func (s *Presence) RecordEvent(accountID string, n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.ensure(accountID)
	e.info.EventsReceived += int64(n)
	nowMs := s.nowMs()
	e.info.LastSeenAt = strPtr(isoFromMs(nowMs))
	e.lastSeenMs = nowMs
	e.hasLastSeen = true
}

// RecordOutboundPushed 记录推送的下行条数（对应 TS recordOutboundPushed）。
func (s *Presence) RecordOutboundPushed(accountID string, n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.ensure(accountID)
	e.info.OutboundPushed += int64(n)
}

// RecordOutboundAcked 记录一次下行 ack（对应 TS recordOutboundAcked）。
func (s *Presence) RecordOutboundAcked(accountID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.ensure(accountID)
	e.info.OutboundAcked++
	nowMs := s.nowMs()
	e.info.LastSeenAt = strPtr(isoFromMs(nowMs))
	e.lastSeenMs = nowMs
	e.hasLastSeen = true
}

// RecordError 记录最近一次错误（截断到 500 字符）；accountID 空串忽略。对应 TS recordError。
func (s *Presence) RecordError(accountID, message string) {
	if accountID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.ensure(accountID)
	e.info.LastError = sliceChars(message, 500)
}

// compute 计算状态并返回副本（调用方需持锁）。
func (s *Presence) compute(e *presenceEntry) PresenceInfo {
	nowMs := s.nowMs()
	out := e.info
	out.Status = PresenceOffline
	if out.Connected {
		out.Status = PresenceOnline
	} else if out.Transport == "http" && out.LastSeenAt != nil {
		// HTTP 兜底模式没有连接可感知断开：offlineAfter 内有请求即视为在线
		if e.hasLastSeen && nowMs-e.lastSeenMs < s.offlineAfter.Milliseconds() {
			out.Status = PresenceOnline
		}
	}
	out.ClientGroups = copyGroups(e.info.ClientGroups)
	out.ClientGroupTitles = copyGroupTitles(e.info.ClientGroupTitles)
	return out
}

// Get 取某账号在线信息（不存在则创建默认条目并返回）。对应 TS get。
func (s *Presence) Get(accountID string) PresenceInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.compute(s.ensure(accountID))
}

// List 列出全部已知账号的在线信息（按插入顺序）。对应 TS list。
func (s *Presence) List() []PresenceInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]PresenceInfo, 0, len(s.order))
	for _, id := range s.order {
		if e, ok := s.entries[id]; ok {
			out = append(out, s.compute(e))
		}
	}
	return out
}
