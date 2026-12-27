// 网关协议 v1（WS 帧与 HTTP 兜底接口共用同一套 DTO）。
// 帧：客户端→服务端 hello / event / ack / heartbeat / ping；
//
//	服务端→客户端 hello_ok / outbound / event_ack / pong / error。
//
// 所有消息是 JSON 文本帧，统一信封 { "type": "...", ...字段 }。
//
// 对应 TS src/gateway/protocol.ts。
package gateway

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"

	"telegram-cs-go/internal/domain"
	"telegram-cs-go/internal/service"
)

const (
	// ProtocolVersion 协议版本。
	ProtocolVersion = 1
	// MaxMediaBytes 单张原图上限（解码后字节）。
	MaxMediaBytes = 4 * 1024 * 1024
	// MaxFrameBytes WS 单帧上限。
	MaxFrameBytes = 8 * 1024 * 1024
	// MaxMediaBase64Len base64 文本长度上限（≈ 4MB 原图 + 33%）；与旧 /v1/media 接口一致。
	MaxMediaBase64Len = 6_000_000
)

// 协议错误码（与 TS 一致）。
const (
	ErrCodeBadJSON         = "BAD_JSON"
	ErrCodeBadFrame        = "BAD_FRAME"
	ErrCodeBadEvent        = "BAD_EVENT"
	ErrCodeHelloRequired   = "HELLO_REQUIRED"
	ErrCodeAccountRequired = "ACCOUNT_REQUIRED"
	ErrCodeAccountMismatch = "ACCOUNT_MISMATCH"
	ErrCodeAccountBanned   = "ACCOUNT_BANNED"
	ErrCodeAckNotFound     = "ACK_NOT_FOUND"
	ErrCodeInternal        = "INTERNAL"
)

// msgTypes 合法 msgType 白名单（与 TS MSG_TYPES 一致）。
var msgTypes = map[string]bool{
	"text": true, "photo": true, "album": true, "document": true, "service": true, "other": true,
}

// eventBase64Re 内联图片 base64 合法性（对应 TS /^[A-Za-z0-9+/=]+$/）。
var eventBase64Re = regexp.MustCompile(`^[A-Za-z0-9+/=]+$`)

// ---------------- DTO ----------------

// GatewaySender 事件发送者（对应 TS GatewaySender）。
type GatewaySender struct {
	UserID   int64  `json:"userId,omitempty"`
	Username string `json:"username,omitempty"`
	Name     string `json:"name,omitempty"`
	// 其他机器人（查询机器人/通知机器人）的消息
	IsBot bool `json:"isBot,omitempty"`
	// 真人账号自己发的消息（服务端忽略）
	IsSelf bool `json:"isSelf,omitempty"`
}

// GatewayReplyTo 引用回复的消息（对应 TS GatewayReplyTo）。
type GatewayReplyTo struct {
	MsgID  int64   `json:"msgId"`
	UserID *int64  `json:"userId,omitempty"`
	IsBot  *bool   `json:"isBot,omitempty"`
	Text   *string `json:"text,omitempty"`
}

// GatewayMedia 内联/已上传的图片引用（对应 TS GatewayMedia）。
type GatewayMedia struct {
	Key string `json:"key"`
	// Width/Height 0 表示未提供（TS 归一化为 0）
	Width  int    `json:"width"`
	Height int    `json:"height"`
	Mime   string `json:"mime,omitempty"`
	// Base64 内联原图 base64（≤4MB 原图）；不带时服务端按 key 去缓存取（HTTP PUT 两步上传）
	Base64 string `json:"base64,omitempty"`
}

// GatewayEvent 协议入站事件（对应 TS GatewayEvent）。
type GatewayEvent struct {
	// AccountID 可选：带则必须与 token 绑定的 accountId 一致（空串 = TS undefined）
	AccountID       string                  `json:"accountId,omitempty"`
	ChatID          int64                   `json:"chatId"`
	ChatTitle       string                  `json:"chatTitle,omitempty"`
	MsgID           int64                   `json:"msgId"`
	MsgTsMs         int64                   `json:"msgTsMs,omitempty"` // 0 = TS undefined
	Sender          *GatewaySender          `json:"sender,omitempty"`
	MsgType         *string                 `json:"msgType,omitempty"` // nil = TS undefined
	Text            string                  `json:"text"`
	ReplyTo         *GatewayReplyTo         `json:"replyTo"` // nil = TS null
	TopicRootID     int64                   `json:"topicRootId"`
	Keyboard        []string                `json:"keyboard,omitempty"`
	KeyboardButtons []domain.KeyboardButton `json:"-"`
	MediaGroupID    string                  `json:"mediaGroupId,omitempty"`
	Media           []GatewayMedia          `json:"media"`
}

// OutboundItem 下行消息项（对应 TS OutboundItem）。
type OutboundItem struct {
	// Key 幂等键（ack 时回传；重复下发时不变）
	Key          string `json:"key"`
	Kind         string `json:"kind"` // SEND_CMD | SEND_REPLY | CLICK_SOURCE_BTN
	ChatID       int64  `json:"chatId"`
	TopicRootID  int64  `json:"topicRootId"`
	ReplyToMsgID int64  `json:"replyToMsgId"` // SEND_*：引用发送；CLICK_SOURCE_BTN：键盘所在消息
	Text         string `json:"text"`         // CLICK_SOURCE_BTN：要点的按钮文案
	Attempts     int    `json:"attempts"`
}

// EventResult event_ack.results 的一项（对应 TS EventResult）。
type EventResult struct {
	ChatID         int64  `json:"chatId"`
	MsgID          int64  `json:"msgId"`
	Action         string `json:"action"`
	Reason         string `json:"reason,omitempty"`
	TaskID         string `json:"taskId,omitempty"`
	Intent         string `json:"intent,omitempty"`
	RuleID         string `json:"ruleId,omitempty"`
	ReplyKey       string `json:"replyKey,omitempty"`
	ReplyText      string `json:"replyText,omitempty"`
	OutboundKey    string `json:"outboundKey,omitempty"`
	NextState      string `json:"nextState,omitempty"`
	DecisionAction string `json:"decisionAction,omitempty"`
}

// ---------------- 帧 ----------------

// ClientFrame 客户端帧（对应 TS ClientFrame 联合类型）。
type ClientFrame interface {
	FrameType() string
}

// HelloFrame 握手帧（对应 TS HelloFrame）。
type HelloFrame struct {
	Type          string `json:"type"`
	ClientVersion string `json:"clientVersion,omitempty"`
	// Groups 转发端当前监听的群（仅记录/排查；以服务端 listenGroups 为准）
	Groups []int64 `json:"groups,omitempty"`
	// GroupTitles 勾选群的标题，启动时同步给管理端。
	GroupTitles map[int64]string `json:"-"`
	// AccountID 仅全局 API_TOKEN 兜底时必填
	AccountID string `json:"accountId,omitempty"`
}

func (f *HelloFrame) FrameType() string { return "hello" }

// EventFrame 事件上报帧（对应 TS EventFrame）。
type EventFrame struct {
	Type string `json:"type"`
	// ID 客户端请求 id，用于回 event_ack
	ID     string         `json:"id"`
	Events []GatewayEvent `json:"events"`
}

func (f *EventFrame) FrameType() string { return "event" }

// AckFrame 下发送达回执帧（对应 TS AckFrame）。
type AckFrame struct {
	Type      string `json:"type"`
	Key       string `json:"key"`
	OK        bool   `json:"ok"`
	SentMsgID *int64 `json:"sentMsgId"` // nil 序列化为 null（与 TS 一致）
	Error     string `json:"error,omitempty"`
}

func (f *AckFrame) FrameType() string { return "ack" }

// HeartbeatFrame 心跳帧（对应 TS HeartbeatFrame）。
type HeartbeatFrame struct {
	Type          string  `json:"type"`
	Queued        *int64  `json:"queued,omitempty"`
	Connected     *bool   `json:"connected,omitempty"`
	ClientVersion *string `json:"clientVersion,omitempty"`
}

func (f *HeartbeatFrame) FrameType() string { return "heartbeat" }

// PingFrame 业务层 ping（对应 TS PingFrame）。
type PingFrame struct {
	Type string `json:"type"`
	TS   *int64 `json:"ts,omitempty"`
}

func (f *PingFrame) FrameType() string { return "ping" }

// HelloOkFrame hello 成功应答（对应 TS HelloOkFrame）。
type HelloOkFrame struct {
	Type            string  `json:"type"`
	AccountID       string  `json:"accountId"`
	ServerTime      int64   `json:"serverTime"`
	ListenGroups    []int64 `json:"listenGroups"`
	MaxMediaBytes   int64   `json:"maxMediaBytes"`
	ProtocolVersion int     `json:"protocolVersion"`
}

// OutboundFrame 下行消息帧（对应 TS OutboundFrame）。
type OutboundFrame struct {
	Type  string         `json:"type"`
	Items []OutboundItem `json:"items"`
}

// EventAckFrame 事件处理结果帧（对应 TS EventAckFrame）。
type EventAckFrame struct {
	Type    string        `json:"type"`
	ID      string        `json:"id"`
	Results []EventResult `json:"results"`
}

// PongFrame ping 应答（对应 TS PongFrame）。
type PongFrame struct {
	Type string `json:"type"`
	TS   int64  `json:"ts"`
}

// ErrorFrame 错误帧（对应 TS ErrorFrame）。
type ErrorFrame struct {
	Type    string `json:"type"`
	Code    string `json:"code"`
	Message string `json:"message"`
	ID      string `json:"id,omitempty"`
}

// ---------------- 解析 / 校验 ----------------

// ParseResult 帧解析结果（对应 TS ParseResult<ClientFrame>）。
type ParseResult struct {
	OK      bool
	Frame   ClientFrame
	Code    string
	Message string
	ID      string // 空串 = TS undefined（错误帧不带 id）
}

func parseFail(code, message, id string) ParseResult {
	return ParseResult{OK: false, Code: code, Message: message, ID: id}
}

func parseWatchedGroupTitles(raw any) map[int64]string {
	arr, ok := raw.([]any)
	if !ok || len(arr) == 0 {
		return nil
	}
	out := make(map[int64]string, len(arr))
	for _, item := range arr {
		row, ok := item.(map[string]any)
		if !ok {
			continue
		}
		id, ok := isNum(row["id"])
		if !ok || id == 0 {
			continue
		}
		title, _ := row["title"].(string)
		out[int64(id)] = title
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// isNum 对应 TS isNum：number 且有限。JSON 解码后数字为 float64；同时兼容进程内直接传入的整数类型。
func isNum(v any) (float64, bool) {
	var f float64
	switch n := v.(type) {
	case float64:
		f = n
	case float32:
		f = float64(n)
	case int:
		f = float64(n)
	case int64:
		f = float64(n)
	case int32:
		f = float64(n)
	case json.Number:
		x, err := n.Float64()
		if err != nil {
			return 0, false
		}
		f = x
	default:
		return 0, false
	}
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	return f, true
}

// jsNumberString 近似 JS String(number)：整数不带小数点，其余用最短表示。
func jsNumberString(f float64) string {
	if f == math.Trunc(f) && math.Abs(f) < 1e21 {
		return strconv.FormatFloat(f, 'f', -1, 64)
	}
	return strconv.FormatFloat(f, 'g', -1, 64)
}

// jsStringLen 按 JS 字符串语义（UTF-16 码元数）计算长度。
func jsStringLen(s string) int {
	n := 0
	for _, r := range s {
		if r > 0xFFFF {
			n += 2
		} else {
			n++
		}
	}
	return n
}

// sliceChars 对应 JS String.prototype.slice(0, max)（按 UTF-16 码元近似，按 rune 边界截断）。
func sliceChars(s string, max int) string {
	if max <= 0 {
		return ""
	}
	units := 0
	for i, r := range s {
		w := 1
		if r > 0xFFFF {
			w = 2
		}
		if units+w > max {
			return s[:i]
		}
		units += w
	}
	return s
}

// ParseClientFrame 解析客户端发来的原始文本帧（JSON）。对应 TS parseClientFrame。
func ParseClientFrame(raw string) ParseResult {
	var data any
	if err := json.Unmarshal([]byte(raw), &data); err != nil {
		return parseFail(ErrCodeBadJSON, "帧不是合法 JSON", "")
	}
	obj, ok := data.(map[string]any)
	if !ok {
		return parseFail(ErrCodeBadFrame, "帧必须是 JSON 对象", "")
	}
	typeVal, exists := obj["type"]
	typ, ok := typeVal.(string)
	if !exists || !ok {
		return parseFail(ErrCodeBadFrame, "缺少 type", "")
	}

	switch typ {
	case "hello":
		frame := &HelloFrame{Type: "hello"}
		if s, ok := obj["clientVersion"].(string); ok {
			frame.ClientVersion = s
		}
		if arr, ok := obj["groups"].([]any); ok {
			groups := make([]int64, 0, len(arr))
			for _, x := range arr {
				if f, ok := isNum(x); ok {
					groups = append(groups, int64(f))
				}
			}
			frame.Groups = groups
		}
		frame.GroupTitles = parseWatchedGroupTitles(obj["watchedGroups"])
		for id := range frame.GroupTitles {
			found := false
			for _, existing := range frame.Groups {
				if existing == id {
					found = true
					break
				}
			}
			if !found {
				frame.Groups = append(frame.Groups, id)
			}
		}
		if s, ok := obj["accountId"].(string); ok && s != "" {
			frame.AccountID = s
		}
		return ParseResult{OK: true, Frame: frame}

	case "event":
		id := ""
		switch v := obj["id"].(type) {
		case string:
			id = v
		case float64:
			if _, ok := isNum(v); ok {
				id = jsNumberString(v)
			}
		}
		if id == "" {
			return parseFail(ErrCodeBadFrame, "event 帧缺少 id", "")
		}
		eventsRaw, ok := obj["events"].([]any)
		if !ok || len(eventsRaw) == 0 {
			return parseFail(ErrCodeBadFrame, "event 帧缺少 events", id)
		}
		checked := make([]GatewayEvent, 0, len(eventsRaw))
		for _, rawEv := range eventsRaw {
			ev, errMsg := ValidateGatewayEvent(rawEv)
			if errMsg != "" {
				return parseFail(ErrCodeBadEvent, errMsg, id)
			}
			checked = append(checked, ev)
		}
		return ParseResult{OK: true, Frame: &EventFrame{Type: "event", ID: id, Events: checked}}

	case "ack":
		key, ok := obj["key"].(string)
		if !ok || key == "" {
			return parseFail(ErrCodeBadFrame, "ack 帧缺少 key", "")
		}
		okVal, ok := obj["ok"].(bool)
		if !ok {
			return parseFail(ErrCodeBadFrame, "ack 帧缺少 ok", key)
		}
		frame := &AckFrame{Type: "ack", Key: key, OK: okVal}
		if f, ok := isNum(obj["sentMsgId"]); ok {
			n := int64(f)
			frame.SentMsgID = &n
		}
		if s, ok := obj["error"].(string); ok {
			frame.Error = s
		}
		return ParseResult{OK: true, Frame: frame}

	case "heartbeat":
		frame := &HeartbeatFrame{Type: "heartbeat"}
		if f, ok := isNum(obj["queued"]); ok {
			n := int64(f)
			frame.Queued = &n
		}
		if b, ok := obj["connected"].(bool); ok {
			frame.Connected = &b
		}
		if s, ok := obj["clientVersion"].(string); ok {
			frame.ClientVersion = &s
		}
		return ParseResult{OK: true, Frame: frame}

	case "ping":
		frame := &PingFrame{Type: "ping"}
		if f, ok := isNum(obj["ts"]); ok {
			n := int64(f)
			frame.TS = &n
		}
		return ParseResult{OK: true, Frame: frame}
	}

	return parseFail(ErrCodeBadFrame, "未知帧类型: "+typ, "")
}

// ValidateGatewayEvent 校验单条入站事件；通过返回归一化后的 GatewayEvent 且 errMsg == ""，
// 否则 errMsg 为错误描述。对应 TS validateGatewayEvent。
func ValidateGatewayEvent(raw any) (GatewayEvent, string) {
	obj, ok := raw.(map[string]any)
	if !ok {
		return GatewayEvent{}, "event 必须是对象"
	}
	chatID, ok := isNum(obj["chatId"])
	if !ok {
		return GatewayEvent{}, "event 缺少 chatId"
	}
	msgID, ok := isNum(obj["msgId"])
	if !ok || msgID <= 0 {
		return GatewayEvent{}, "event 缺少 msgId"
	}
	if v, exists := obj["accountId"]; exists {
		if _, ok := v.(string); !ok {
			return GatewayEvent{}, "event.accountId 必须是字符串"
		}
	}

	var msgType *string
	if v, exists := obj["msgType"]; exists {
		s, ok := v.(string)
		if !ok {
			return GatewayEvent{}, "event.msgType 必须是字符串"
		}
		msgType = &s
	}
	if v, exists := obj["text"]; exists {
		if _, ok := v.(string); !ok {
			return GatewayEvent{}, "event.text 必须是字符串"
		}
	}
	if v, exists := obj["chatTitle"]; exists {
		if _, ok := v.(string); !ok {
			return GatewayEvent{}, "event.chatTitle 必须是字符串"
		}
	}
	if v, exists := obj["topicRootId"]; exists {
		if _, ok := isNum(v); !ok {
			return GatewayEvent{}, "event.topicRootId 必须是数字"
		}
	}
	if v, exists := obj["msgTsMs"]; exists {
		if _, ok := isNum(v); !ok {
			return GatewayEvent{}, "event.msgTsMs 必须是数字"
		}
	}

	var sender *GatewaySender
	if v, exists := obj["sender"]; exists && v != nil {
		s, ok := v.(map[string]any)
		if !ok {
			return GatewayEvent{}, "event.sender 必须是对象"
		}
		var userID int64
		if sv, exists := s["userId"]; exists {
			f, ok := isNum(sv)
			if !ok {
				return GatewayEvent{}, "event.sender.userId 必须是数字"
			}
			userID = int64(f)
		}
		gs := &GatewaySender{UserID: userID}
		if str, ok := s["username"].(string); ok {
			gs.Username = str
		}
		if str, ok := s["name"].(string); ok {
			gs.Name = str
		}
		if b, ok := s["isBot"].(bool); ok {
			gs.IsBot = b
		}
		if b, ok := s["isSelf"].(bool); ok {
			gs.IsSelf = b
		}
		sender = gs
	}

	var replyTo *GatewayReplyTo
	if v, exists := obj["replyTo"]; exists && v != nil {
		r, ok := v.(map[string]any)
		if !ok {
			return GatewayEvent{}, "event.replyTo 必须是对象或 null"
		}
		f, ok := isNum(r["msgId"])
		if !ok || f <= 0 {
			return GatewayEvent{}, "event.replyTo.msgId 缺失"
		}
		rt := &GatewayReplyTo{MsgID: int64(f)}
		if u, ok := isNum(r["userId"]); ok {
			n := int64(u)
			rt.UserID = &n
		}
		if b, ok := r["isBot"].(bool); ok {
			rt.IsBot = &b
		}
		if s, ok := r["text"].(string); ok {
			rt.Text = &s
		}
		replyTo = rt
	}

	var keyboard []string
	var keyboardButtons []domain.KeyboardButton
	if v, exists := obj["keyboard"]; exists {
		arr, ok := v.([]any)
		if !ok {
			return GatewayEvent{}, "event.keyboard 必须是数组"
		}
		keyboard = make([]string, 0, len(arr))
		keyboardButtons = make([]domain.KeyboardButton, 0, len(arr))
		for _, x := range arr {
			if s, ok := x.(string); ok {
				if s == "" {
					continue
				}
				keyboard = append(keyboard, s)
				keyboardButtons = append(keyboardButtons, domain.KeyboardButton{Text: s})
				continue
			}
			item, ok := x.(map[string]any)
			if !ok {
				continue
			}
			text, _ := item["text"].(string)
			text = strings.TrimSpace(text)
			if text == "" {
				continue
			}
			typ, _ := item["type"].(string)
			keyboard = append(keyboard, text)
			keyboardButtons = append(keyboardButtons, domain.KeyboardButton{Text: text, Type: strings.TrimSpace(typ)})
		}
	}

	media := make([]GatewayMedia, 0)
	if v, exists := obj["media"]; exists {
		arr, ok := v.([]any)
		if !ok {
			return GatewayEvent{}, "event.media 必须是数组"
		}
		for _, mv := range arr {
			m, ok := mv.(map[string]any)
			if !ok {
				return GatewayEvent{}, "event.media[] 必须是对象"
			}
			key, ok := m["key"].(string)
			if !ok || key == "" {
				return GatewayEvent{}, "event.media[].key 缺失"
			}
			gm := GatewayMedia{Key: key}
			if bv, exists := m["base64"]; exists {
				str, ok := bv.(string)
				if !ok {
					return GatewayEvent{}, "event.media[].base64 必须是字符串"
				}
				if jsStringLen(str) > MaxMediaBase64Len {
					return GatewayEvent{}, fmt.Sprintf("event.media[].base64 超过上限（%d 字符）", MaxMediaBase64Len)
				}
				if !eventBase64Re.MatchString(str) {
					return GatewayEvent{}, "event.media[].base64 非法"
				}
				gm.Base64 = str
			}
			if f, ok := isNum(m["width"]); ok {
				gm.Width = int(f)
			}
			if f, ok := isNum(m["height"]); ok {
				gm.Height = int(f)
			}
			if s, ok := m["mime"].(string); ok && s != "" {
				gm.Mime = s
			}
			media = append(media, gm)
		}
	}

	ev := GatewayEvent{
		ChatID:  int64(chatID),
		MsgID:   int64(msgID),
		Sender:  sender,
		MsgType: msgType,
		ReplyTo: replyTo,
		Media:   media,
		// Keyboard nil 表示未提供；非 nil 空切片表示提供了空数组（与 TS undefined / [] 对应）
		Keyboard:        keyboard,
		KeyboardButtons: keyboardButtons,
	}
	if s, ok := obj["accountId"].(string); ok && s != "" {
		ev.AccountID = s
	}
	if f, ok := isNum(obj["msgTsMs"]); ok {
		ev.MsgTsMs = int64(f)
	}
	if s, ok := obj["text"].(string); ok {
		ev.Text = s
	}
	if s, ok := obj["chatTitle"].(string); ok {
		ev.ChatTitle = strings.TrimSpace(s)
	}
	if f, ok := isNum(obj["topicRootId"]); ok {
		ev.TopicRootID = int64(f)
	}
	if s, ok := obj["mediaGroupId"].(string); ok {
		ev.MediaGroupID = s
	}
	return ev, ""
}

// NormalizeMsgType 归一化消息类型：nil → "text"；白名单外 → "other"。对应 TS normalizeMsgType。
func NormalizeMsgType(v *string) domain.MsgType {
	if v == nil {
		return domain.MsgText
	}
	if msgTypes[*v] {
		return domain.MsgType(*v)
	}
	return domain.MsgOther
}

// ToInboundEvent 协议事件 → 内部 InboundEvent（eventId = accountId:chatId:msgId，重复上报由 intake 去重为 DUPLICATE）。
// 对应 TS toInboundEvent。
func ToInboundEvent(accountID, tenantID string, ge GatewayEvent, nowMs int64) domain.InboundEvent {
	sender := ge.Sender
	if sender == nil {
		sender = &GatewaySender{}
	}
	isBot := sender.IsBot
	isSelf := sender.IsSelf

	media := make([]domain.MediaRef, 0, len(ge.Media))
	for _, m := range ge.Media {
		media = append(media, domain.MediaRef{MediaKey: m.Key, Width: m.Width, Height: m.Height})
	}

	senderKind := domain.SenderUser
	if isBot {
		senderKind = domain.SenderBot
	} else if isSelf {
		senderKind = domain.SenderSelfOut
	}

	replyToMsgID := int64(0)
	replyToText := ""
	if ge.ReplyTo != nil {
		replyToMsgID = ge.ReplyTo.MsgID
		if ge.ReplyTo.Text != nil {
			replyToText = *ge.ReplyTo.Text
		}
	}

	keyboard := make([]string, 0, len(ge.Keyboard))
	keyboard = append(keyboard, ge.Keyboard...)
	keyboardButtons := make([]domain.KeyboardButton, 0, len(ge.KeyboardButtons))
	keyboardButtons = append(keyboardButtons, ge.KeyboardButtons...)
	if len(keyboardButtons) == 0 {
		for _, text := range keyboard {
			keyboardButtons = append(keyboardButtons, domain.KeyboardButton{Text: text})
		}
	}

	msgTsMs := nowMs
	if ge.MsgTsMs > 0 {
		msgTsMs = ge.MsgTsMs
	}

	return domain.InboundEvent{
		TenantID:        tenantID,
		EventID:         fmt.Sprintf("%s:%d:%d", accountID, ge.ChatID, ge.MsgID),
		AccountID:       accountID,
		ChatID:          ge.ChatID,
		ChatTitle:       ge.ChatTitle,
		MsgID:           ge.MsgID,
		TopicRootID:     ge.TopicRootID,
		UserID:          sender.UserID,
		SenderKind:      senderKind,
		SenderUsername:  sender.Username,
		SenderName:      sender.Name,
		FromBot:         isBot,
		IsOut:           isSelf,
		MsgType:         NormalizeMsgType(ge.MsgType),
		Text:            ge.Text,
		ReplyToMsgID:    replyToMsgID,
		ReplyToText:     replyToText,
		GroupID:         strconv.FormatInt(ge.ChatID, 10),
		MediaGroupID:    ge.MediaGroupID,
		Media:           media,
		Keyboard:        keyboard,
		KeyboardButtons: keyboardButtons,
		MsgTsMs:         msgTsMs,
	}
}

// payloadNumber 读取 payload 中的数字（兼容 JSON 解码的 float64 与进程内写入的整数类型）。
func payloadNumber(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case int32:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	default:
		return 0, false
	}
}

// OutboundItemText 下行 outbox 记录要发送的文本：SEND_CMD 取 command ?? text；
// CLICK_SOURCE_BTN 取 buttonText；其余取 text。
func OutboundItemText(rec domain.OutboundRecord) string {
	p := rec.Payload
	var t any
	switch rec.ActionType {
	case domain.OutboundSendCmd:
		if v, ok := p["command"]; ok && v != nil {
			t = v
		} else if v, ok := p["text"]; ok {
			t = v
		}
	case domain.OutboundClickSourceBtn:
		if v, ok := p["buttonText"]; ok {
			t = v
		} else if v, ok := p["text"]; ok {
			t = v
		}
	default:
		if v, ok := p["text"]; ok {
			t = v
		}
	}
	if s, ok := t.(string); ok {
		return s
	}
	return ""
}

// ToOutboundItem 下行 outbox 记录 → 协议 OutboundItem。
func ToOutboundItem(rec domain.OutboundRecord) OutboundItem {
	replyTo := rec.ReplyToMsgID
	if f, ok := payloadNumber(rec.Payload["replyToMsgId"]); ok && f > 0 {
		replyTo = int64(f)
	}
	if replyTo < 0 {
		replyTo = 0
	}
	kind := "SEND_REPLY"
	switch rec.ActionType {
	case domain.OutboundSendCmd:
		kind = "SEND_CMD"
	case domain.OutboundClickSourceBtn:
		kind = "CLICK_SOURCE_BTN"
	}
	return OutboundItem{
		Key:          rec.IdempotencyKey,
		Kind:         kind,
		ChatID:       rec.ChatID,
		TopicRootID:  rec.TopicRootID,
		ReplyToMsgID: replyTo,
		Text:         OutboundItemText(rec),
		Attempts:     rec.Attempts,
	}
}

// ToEventResult IntakeResult → 协议 event_ack.results 的一项。对应 TS toEventResult。
func ToEventResult(ge GatewayEvent, r service.IntakeResult) EventResult {
	return EventResult{
		ChatID:         ge.ChatID,
		MsgID:          ge.MsgID,
		Action:         string(r.Action),
		Reason:         r.Reason,
		TaskID:         r.TaskID,
		Intent:         r.Intent,
		RuleID:         r.RuleID,
		ReplyKey:       r.ReplyKey,
		ReplyText:      r.ReplyText,
		OutboundKey:    r.OutboundKey,
		NextState:      string(r.NextState),
		DecisionAction: r.DecisionAction,
	}
}

// NewHelloOkFrame 构造 hello_ok 帧。对应 TS helloOkFrame。
func NewHelloOkFrame(accountID string, listenGroups []int64, nowMs int64) HelloOkFrame {
	if listenGroups == nil {
		listenGroups = []int64{}
	}
	return HelloOkFrame{
		Type:            "hello_ok",
		AccountID:       accountID,
		ServerTime:      nowMs,
		ListenGroups:    listenGroups,
		MaxMediaBytes:   MaxMediaBytes,
		ProtocolVersion: ProtocolVersion,
	}
}
