// Package domain 定义框架层与场景包共享的领域类型（对应 TS src/domain/types.ts）。
// 数据类（settings / account / ticket / log / ack）在同包 settings.go、repo_types.go 中。
package domain

import "time"

// ---------------- 任务状态 ----------------

type TaskState string

const (
	StateNew             TaskState = "NEW"
	StateDebouncing      TaskState = "DEBOUNCING"
	StateL1Processing    TaskState = "L1_PROCESSING"
	StateL2Queued        TaskState = "L2_QUEUED"
	StateL2Processing    TaskState = "L2_PROCESSING"
	StateCmdPending      TaskState = "CMD_PENDING"
	StateAwaitingOrderNo TaskState = "AWAITING_ORDER_NO"
	StateWaitingBotReply TaskState = "WAITING_BOT_REPLY"
	StateDeciding        TaskState = "DECIDING"
	StateReplied         TaskState = "REPLIED"
	StateHuman           TaskState = "HUMAN"
	StateSkipped         TaskState = "SKIPPED"
	StateFailed          TaskState = "FAILED"
)

// TerminalStates 与 TS 的 TERMINAL_STATES 一致（REPLIED / SKIPPED / FAILED）。
var TerminalStates = map[TaskState]bool{
	StateReplied: true,
	StateSkipped: true,
	StateFailed:  true,
}

func (s TaskState) IsTerminal() bool { return TerminalStates[s] }

// ---------------- 枚举（对应 TS 的联合类型） ----------------

type Source string

const (
	SourceNone                 Source = ""
	SourceOrderNumber          Source = "OrderNumber"
	SourceBothFlows            Source = "BothFlows"
	SourceBankFlow             Source = "BankFlow"
	SourceRefundQuestion       Source = "RefundQuestion"
	SourceRefundAskOrderNumber Source = "RefundAskOrderNumber"
)

type ReplyKind string

const (
	ReplyRefunded ReplyKind = "REFUNDED"
	ReplyNotFound ReplyKind = "NOT_FOUND"
	ReplyFailed   ReplyKind = "FAILED"
	ReplyPending  ReplyKind = "PENDING"
	ReplyFound    ReplyKind = "FOUND"
	ReplyUnknown  ReplyKind = "UNKNOWN"
)

type OrderType string

const (
	OrderCollect OrderType = "COLLECT"
	OrderPayout  OrderType = "PAYOUT"
	OrderUnknown OrderType = "UNKNOWN"
)

type ImageState string

const (
	ImageNone       ImageState = "NONE"
	ImageUnreadable ImageState = "UNREADABLE"
	ImageOnlyD      ImageState = "ONLY_D"
	ImageHasE       ImageState = "HAS_E"
)

type EidMatch string

const (
	EidMatchMatch          EidMatch = "MATCH"
	EidMatchMismatchConf   EidMatch = "MISMATCH_CONFIDENT"
	EidMatchMismatchUnsure EidMatch = "MISMATCH_UNSURE"
	EidMatchNotApplicable  EidMatch = "NA"
)

type SenderKind string

const (
	SenderUser    SenderKind = "user"
	SenderBot     SenderKind = "bot"
	SenderSupport SenderKind = "support"
	SenderSelfOut SenderKind = "self_out"
	SenderChannel SenderKind = "channel"
)

type MsgType string

const (
	MsgText     MsgType = "text"
	MsgPhoto    MsgType = "photo"
	MsgAlbum    MsgType = "album"
	MsgDocument MsgType = "document"
	MsgService  MsgType = "service"
	MsgOther    MsgType = "other"
)

type DecisionAction string

const (
	ActionReply         DecisionAction = "REPLY"
	ActionReplyWithFlow DecisionAction = "REPLY_WITH_FLOW"
	ActionReplyWithText DecisionAction = "REPLY_WITH_TEXT"
	ActionAskOrderNo    DecisionAction = "ASK_ORDER_NO"
	ActionHuman         DecisionAction = "HUMAN"
	ActionSkip          DecisionAction = "SKIP"
)

// ---------------- 核心记录 ----------------

// MediaRef 图片引用（协议 v1 内联 base64 已由 media store 接管，这里只留定位信息）。
type MediaRef struct {
	MediaKey   string `json:"mediaKey"`
	Width      int    `json:"width"`
	Height     int    `json:"height"`
	HasSpoiler bool   `json:"hasSpoiler,omitempty"`
}

// InboundEvent 归一化后的入站事件（网关 protocol.ToInboundEvent 产出，intake 消费）。
type InboundEvent struct {
	TenantID        string           `json:"tenantId"`
	EventID         string           `json:"eventId"`
	AccountID       string           `json:"accountId"`
	ChatID          int64            `json:"chatId"`
	ChatTitle       string           `json:"chatTitle,omitempty"`
	MsgID           int64            `json:"msgId"`
	TopicRootID     int64            `json:"topicRootId"`
	UserID          int64            `json:"userId"`
	SenderKind      SenderKind       `json:"senderKind"`
	SenderUsername  string           `json:"senderUsername,omitempty"`
	SenderName      string           `json:"senderName,omitempty"`
	FromBot         bool             `json:"fromBot"`
	IsOut           bool             `json:"isOut"`
	MsgType         MsgType          `json:"msgType"`
	Text            string           `json:"text"`
	ReplyToMsgID    int64            `json:"replyToMsgId"`
	ReplyToText     string           `json:"replyToText,omitempty"`
	GroupID         string           `json:"groupId"`
	MediaGroupID    string           `json:"mediaGroupId,omitempty"`
	RelatedMsgIDs   []int64          `json:"relatedMsgIds,omitempty"`
	Media           []MediaRef       `json:"media"`
	Keyboard        []string         `json:"keyboard"`
	KeyboardButtons []KeyboardButton `json:"keyboardButtons,omitempty"`
	MsgTsMs         int64            `json:"msgTsMs"`
}

type KeyboardButton struct {
	Text string `json:"text"`
	Type string `json:"type,omitempty"`
}

// GroupPolicy 群策略（tg_groups 一行）。
type GroupPolicy struct {
	TenantID                string   `json:"tenantId"`
	ChatID                  int64    `json:"chatId"`
	AccountID               string   `json:"accountId"`
	Enabled                 bool     `json:"enabled"`
	TestRecognize           bool     `json:"testRecognize"`
	HumanTakeover           bool     `json:"humanTakeover"`
	TriggerMode             string   `json:"triggerMode"` // all | keyword | mention
	Keywords                []string `json:"keywords"`
	CooldownSec             int      `json:"cooldownSec"`
	MaxMessageAgeSec        int      `json:"maxMessageAgeSec"`
	HandledLookAhead        int      `json:"handledLookAhead"`
	ReplyWithoutQuote       bool     `json:"replyWithoutQuote"`
	ReplyDelayMinMs         int      `json:"replyDelayMinMs"`
	ReplyDelayMaxMs         int      `json:"replyDelayMaxMs"`
	ReplyNoEidEnabled       bool     `json:"replyNoEidEnabled"`
	ReplyBotAbnormalEnabled bool     `json:"replyBotAbnormalEnabled"`
	ReplyBlurryEnabled      bool     `json:"replyBlurryEnabled"`
	SupportAccounts         []string `json:"supportAccounts"`
	QueryBots               []string `json:"queryBots"`
	TestReplyFrom           []string `json:"testReplyFrom"`
	SourceAskBot            string   `json:"sourceAskBot"`
	PolicyVersion           int      `json:"policyVersion"`
}

// TaskRecord 任务（tg_tasks 一行）。Payload 为 JSON 对象，按浅合并更新。
type TaskRecord struct {
	TaskID      string         `json:"taskId"`
	BatchID     string         `json:"batchId"`
	TenantID    string         `json:"tenantId"`
	ChatID      int64          `json:"chatId"`
	AccountID   string         `json:"accountId"`
	TopicRootID int64          `json:"topicRootId"`
	UserID      int64          `json:"userId"`
	AnchorMsgID int64          `json:"anchorMsgId"`
	FromBot     bool           `json:"fromBot"`
	SkipSendCmd bool           `json:"skipSendCmd"`
	Source      Source         `json:"source"`
	State       TaskState      `json:"state"`
	Payload     map[string]any `json:"payload"`
	DeadlineAt  *time.Time     `json:"deadlineAt"`
}

type OutboundActionType string

const (
	OutboundSendCmd        OutboundActionType = "SEND_CMD"
	OutboundSendReply      OutboundActionType = "SEND_REPLY"
	OutboundClickSourceBtn OutboundActionType = "CLICK_SOURCE_BTN"
)

type OutboundState string

const (
	OutboundPending    OutboundState = "PENDING"
	OutboundDispatched OutboundState = "DISPATCHED"
	OutboundSent       OutboundState = "SENT"
	OutboundRetry      OutboundState = "RETRY"
	OutboundFailed     OutboundState = "FAILED"
	OutboundAborted    OutboundState = "ABORTED"
)

// OutboundRecord 下行记录（tg_outbound_tasks 一行）。
type OutboundRecord struct {
	TaskID         string             `json:"taskId"`
	IdempotencyKey string             `json:"idempotencyKey"`
	TenantID       string             `json:"tenantId"`
	AccountID      string             `json:"accountId"`
	ChatID         int64              `json:"chatId"`
	TopicRootID    int64              `json:"topicRootId"`
	ReplyToMsgID   int64              `json:"replyToMsgId"`
	ActionType     OutboundActionType `json:"actionType"`
	Payload        map[string]any     `json:"payload"`
	State          OutboundState      `json:"state"`
	Attempts       int                `json:"attempts"`
	MaxAttempts    int                `json:"maxAttempts"`
	SentMsgID      *int64             `json:"sentMsgId"`
	LastError      string             `json:"lastError"`
}

// OutboundDraft 入队下行用的草稿（对应 TS makeOutbound 的入参）。
type OutboundDraft struct {
	TaskID         string
	IdempotencyKey string
	TenantID       string
	AccountID      string
	ChatID         int64
	TopicRootID    int64
	ReplyToMsgID   int64
	ActionType     OutboundActionType
	Payload        map[string]any
	// MaxAttempts 0 → 默认 5（与 TS `draft.maxAttempts ?? 5` 一致）。
	MaxAttempts int
}

// NewOutbound 按草稿生成初始为 PENDING 的下行记录（对应 TS makeOutbound）。
func NewOutbound(d OutboundDraft) OutboundRecord {
	maxAttempts := d.MaxAttempts
	if maxAttempts == 0 {
		maxAttempts = 5
	}
	payload := d.Payload
	if payload == nil {
		payload = map[string]any{}
	}
	return OutboundRecord{
		TaskID:         d.TaskID,
		IdempotencyKey: d.IdempotencyKey,
		TenantID:       d.TenantID,
		AccountID:      d.AccountID,
		ChatID:         d.ChatID,
		TopicRootID:    d.TopicRootID,
		ReplyToMsgID:   d.ReplyToMsgID,
		ActionType:     d.ActionType,
		Payload:        payload,
		State:          OutboundPending,
		Attempts:       0,
		MaxAttempts:    maxAttempts,
		SentMsgID:      nil,
		LastError:      "",
	}
}

// ISOLayout 与 JS Date.prototype.toISOString() 的输出格式一致（UTC、毫秒 3 位、Z 结尾）。
const ISOLayout = "2006-01-02T15:04:05.000Z"

// FormatISO 把时间格式化为与 TS 版完全一致的 ISO 字符串（对外 API JSON 输出用）。
func FormatISO(t time.Time) string { return t.UTC().Format(ISOLayout) }

// FormatISONil 同 FormatISO，nil → nil（JSON null）。
func FormatISONil(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := FormatISO(*t)
	return &s
}

// CloneAny 深拷贝 JSON 形态的值（map[string]any / []any / []string 递归复制），
// 其余类型按值返回。用于内存仓储隔离调用方与存储之间的引用（对应 TS structuredClone 的用途）。
func CloneAny(v any) any {
	switch x := v.(type) {
	case map[string]any:
		m := make(map[string]any, len(x))
		for k, e := range x {
			m[k] = CloneAny(e)
		}
		return m
	case []any:
		s := make([]any, len(x))
		for i, e := range x {
			s[i] = CloneAny(e)
		}
		return s
	case []string:
		return append([]string(nil), x...)
	default:
		return v
	}
}

// CloneMap 深拷贝 JSON 对象。
func CloneMap(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	return CloneAny(m).(map[string]any)
}

// PackLogImageMeta 写入日志 image_meta：媒体 key + 引用原文（管理端会话页展示用）。
func PackLogImageMeta(media []MediaRef, replyToMsgID int64, replyToText string) any {
	mediaAny := make([]any, 0, len(media))
	for _, m := range media {
		if m.MediaKey == "" {
			continue
		}
		mediaAny = append(mediaAny, map[string]any{
			"mediaKey": m.MediaKey,
			"width":    m.Width,
			"height":   m.Height,
		})
	}
	if replyToMsgID == 0 && replyToText == "" {
		if len(mediaAny) == 0 {
			return []any{}
		}
		return mediaAny
	}
	out := map[string]any{"media": mediaAny}
	if replyToMsgID != 0 {
		out["reply_to_msg_id"] = replyToMsgID
	}
	if replyToText != "" {
		out["reply_to_text"] = replyToText
	}
	return out
}

// UnpackLogImageMeta 从日志 image_meta 拆出媒体 key 与引用信息（兼容旧数组形态）。
func UnpackLogImageMeta(raw any) (mediaKeys []string, replyToMsgID int64, replyToText string) {
	mediaKeys = []string{}
	switch v := raw.(type) {
	case []any:
		mediaKeys = mediaKeysFromAny(v)
	case map[string]any:
		if arr, ok := v["media"].([]any); ok {
			mediaKeys = mediaKeysFromAny(arr)
		} else if arr, ok := v["media"].([]MediaRef); ok {
			for _, m := range arr {
				if m.MediaKey != "" {
					mediaKeys = append(mediaKeys, m.MediaKey)
				}
			}
		}
		switch n := v["reply_to_msg_id"].(type) {
		case float64:
			replyToMsgID = int64(n)
		case int64:
			replyToMsgID = n
		case int:
			replyToMsgID = int64(n)
		}
		if s, ok := v["reply_to_text"].(string); ok {
			replyToText = s
		}
	case []MediaRef:
		for _, m := range v {
			if m.MediaKey != "" {
				mediaKeys = append(mediaKeys, m.MediaKey)
			}
		}
	}
	return mediaKeys, replyToMsgID, replyToText
}

func mediaKeysFromAny(arr []any) []string {
	out := make([]string, 0, len(arr))
	for _, item := range arr {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if k, ok := m["mediaKey"].(string); ok && k != "" {
			out = append(out, k)
			continue
		}
		if k, ok := m["key"].(string); ok && k != "" {
			out = append(out, k)
		}
	}
	return out
}

// Ptr 返回 v 的指针（泛型辅助）。
func Ptr[T any](v T) *T { return &v }
