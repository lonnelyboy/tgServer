package forwarder

import (
	"encoding/json"
	"fmt"
)

// 网关协议 v1 中转发端客户端用到的帧与 DTO（对应 TS src/gateway/protocol.ts）。
// 所有帧都是 JSON 文本帧，统一信封 { "type": "...", ...字段 }。
// 客户端→服务端：hello / event / ack / heartbeat / ping；
// 服务端→客户端：hello_ok / outbound / event_ack / pong / error。
//
// 注意：本包位于 pkg/ 供外部转发端项目 import，故不依赖 internal/ 下的任何包，
// 这里的类型与服务端协议保持 JSON 字段名、type 字符串完全一致。

const (
	// ProtocolVersion 协议版本。
	ProtocolVersion = 1
	// MaxMediaBytes 单张原图上限（解码后字节）。
	MaxMediaBytes = 4 * 1024 * 1024
	// MaxFrameBytes WS 单帧上限。
	MaxFrameBytes = 8 * 1024 * 1024
	// MaxMediaBase64Len 内联 base64 文本长度上限（≈4MB 原图 + 33%）；超过则走 HTTP PUT 两步上传。
	MaxMediaBase64Len = 6_000_000

	// WSPath 网关 WebSocket 路径。
	WSPath = "/v1/gateway/ws"
)

// 帧 type 字符串。
const (
	FrameHello     = "hello"
	FrameEvent     = "event"
	FrameAck       = "ack"
	FrameHeartbeat = "heartbeat"
	FramePing      = "ping"

	FrameHelloOk  = "hello_ok"
	FrameOutbound = "outbound"
	FrameEventAck = "event_ack"
	FramePong     = "pong"
	FrameError    = "error"
)

// MsgType 消息类型（与服务端 domain MsgType 一致）。
type MsgType string

// 消息类型取值。
const (
	MsgText     MsgType = "text"
	MsgPhoto    MsgType = "photo"
	MsgAlbum    MsgType = "album"
	MsgDocument MsgType = "document"
	MsgService  MsgType = "service"
	MsgOther    MsgType = "other"
)

// SenderKind 发送者类型（与服务端 domain SenderKind 一致）。
type SenderKind string

// 发送者类型取值。
const (
	SenderUser    SenderKind = "user"
	SenderBot     SenderKind = "bot"
	SenderSupport SenderKind = "support"
	SenderSelfOut SenderKind = "self_out"
	SenderChannel SenderKind = "channel"
)

// ---------------- DTO ----------------

// GatewaySender 事件发送者。
type GatewaySender struct {
	UserID   int64  `json:"userId"`
	Username string `json:"username,omitempty"`
	Name     string `json:"name,omitempty"`
	// IsBot 其他机器人（查询机器人/通知机器人）的消息
	IsBot bool `json:"isBot"`
	// IsSelf 真人账号自己发的消息（服务端忽略）
	IsSelf bool `json:"isSelf"`
}

// GatewayReplyTo 被回复的消息。
type GatewayReplyTo struct {
	MsgID  int64  `json:"msgId"`
	UserID int64  `json:"userId,omitempty"`
	IsBot  *bool  `json:"isBot,omitempty"`
	Text   string `json:"text,omitempty"`
}

// GatewayMedia 事件附带的媒体。
type GatewayMedia struct {
	Key    string `json:"key"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
	Mime   string `json:"mime,omitempty"`
	// Base64 内联原图（≤MaxMediaBase64Len）；不带时服务端按 key 去缓存取（HTTP PUT 两步上传）
	Base64 string `json:"base64,omitempty"`
}

// GatewayEvent 一条上报的群消息事件。
type GatewayEvent struct {
	// AccountID 可选：带则必须与 token 绑定的 accountId 一致
	AccountID   string          `json:"accountId,omitempty"`
	ChatID      int64           `json:"chatId"`
	MsgID       int64           `json:"msgId"`
	MsgTsMs     int64           `json:"msgTsMs,omitempty"`
	Sender      *GatewaySender  `json:"sender,omitempty"`
	MsgType     string          `json:"msgType,omitempty"`
	Text        string          `json:"text"`
	ReplyTo     *GatewayReplyTo `json:"replyTo"`
	TopicRootID int64           `json:"topicRootId"`
	Keyboard    []string        `json:"keyboard"`
	Media       []GatewayMedia  `json:"media"`
}

// OutboundItem 服务端下发的一条待发送消息。
type OutboundItem struct {
	// Key 幂等键（ack 时回传；重复下发时不变）
	Key string `json:"key"`
	// Kind "SEND_CMD" | "SEND_REPLY"
	Kind        string `json:"kind"`
	ChatID      int64  `json:"chatId"`
	TopicRootID int64  `json:"topicRootId"`
	// ReplyToMsgID >0 时转发端必须用引用发送；0 普通发送
	ReplyToMsgID int64 `json:"replyToMsgId"`
	// Text 最终要发的内容（命令或渲染好的话术）
	Text     string `json:"text"`
	Attempts int    `json:"attempts"`
}

// EventResult event_ack.results 的一项。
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

// ---------------- 客户端 → 服务端 ----------------

// HelloFrame 握手帧。
type HelloFrame struct {
	Type          string  `json:"type"`
	ClientVersion string  `json:"clientVersion,omitempty"`
	Groups        []int64 `json:"groups,omitempty"`
	// AccountID 仅全局 API_TOKEN 兜底时必填
	AccountID string `json:"accountId,omitempty"`
}

// EventFrame 事件上报帧。
type EventFrame struct {
	Type string `json:"type"`
	// ID 客户端请求 id，用于回 event_ack
	ID     string         `json:"id"`
	Events []GatewayEvent `json:"events"`
}

// AckFrame 下行发送结果回执。
type AckFrame struct {
	Type      string `json:"type"`
	Key       string `json:"key"`
	OK        bool   `json:"ok"`
	SentMsgID *int64 `json:"sentMsgId,omitempty"`
	Error     string `json:"error,omitempty"`
}

// HeartbeatFrame 心跳帧。
type HeartbeatFrame struct {
	Type          string `json:"type"`
	Queued        int    `json:"queued"`
	Connected     bool   `json:"connected"`
	ClientVersion string `json:"clientVersion,omitempty"`
}

// PingFrame 应用层 ping。
type PingFrame struct {
	Type string `json:"type"`
	Ts   int64  `json:"ts,omitempty"`
}

// ---------------- 服务端 → 客户端 ----------------

// HelloOkFrame 握手成功。
type HelloOkFrame struct {
	Type            string  `json:"type"`
	AccountID       string  `json:"accountId"`
	ServerTime      int64   `json:"serverTime"`
	ListenGroups    []int64 `json:"listenGroups"`
	MaxMediaBytes   int64   `json:"maxMediaBytes"`
	ProtocolVersion int     `json:"protocolVersion"`
}

// OutboundFrame 下行推送。
type OutboundFrame struct {
	Type  string         `json:"type"`
	Items []OutboundItem `json:"items"`
}

// EventAckFrame 事件处理结果。
type EventAckFrame struct {
	Type    string        `json:"type"`
	ID      string        `json:"id"`
	Results []EventResult `json:"results"`
}

// PongFrame 应用层 pong。
type PongFrame struct {
	Type string `json:"type"`
	Ts   int64  `json:"ts"`
}

// ErrorFrame 服务端错误。
type ErrorFrame struct {
	Type    string `json:"type"`
	Code    string `json:"code"`
	Message string `json:"message"`
	ID      string `json:"id,omitempty"`
}

// ParseServerFrame 解析服务端文本帧，返回具体帧类型的值
// （*HelloOkFrame / *OutboundFrame / *EventAckFrame / *PongFrame / *ErrorFrame）。
// 未知 type 返回 (nil, nil)，由调用方忽略（向前兼容）。
func ParseServerFrame(raw []byte) (any, error) {
	var env struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, fmt.Errorf("帧不是合法 JSON: %w", err)
	}
	var target any
	switch env.Type {
	case FrameHelloOk:
		target = &HelloOkFrame{}
	case FrameOutbound:
		target = &OutboundFrame{}
	case FrameEventAck:
		target = &EventAckFrame{}
	case FramePong:
		target = &PongFrame{}
	case FrameError:
		target = &ErrorFrame{}
	case "":
		return nil, fmt.Errorf("缺少 type")
	default:
		return nil, nil
	}
	if err := json.Unmarshal(raw, target); err != nil {
		return nil, fmt.Errorf("%s 帧解析失败: %w", env.Type, err)
	}
	return target, nil
}
