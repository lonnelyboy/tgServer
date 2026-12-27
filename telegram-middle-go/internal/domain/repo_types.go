package domain

import "time"

// 任务/下行/工单/日志侧的数据结构（对应 TS src/repository/types.ts 的 TaskStore 部分）。

type AccountStatus string

const (
	AccountActive      AccountStatus = "ACTIVE"
	AccountPaused      AccountStatus = "PAUSED"
	AccountFloodPaused AccountStatus = "FLOOD_PAUSED"
	AccountBanned      AccountStatus = "BANNED"
)

// AccountRow 账号（tg_accounts 一行）。TokenHash 为每账号独立 token 的 sha256（空串 = 未配置）。
type AccountRow struct {
	AccountID       string        `json:"accountId"`
	PhoneMasked     string        `json:"phoneMasked"`
	ProxyURL        string        `json:"proxyUrl"`
	MaxGroups       int           `json:"maxGroups"`
	Status          AccountStatus `json:"status"`
	FloodUntil      *time.Time    `json:"floodUntil"`
	LastHeartbeatAt *time.Time    `json:"lastHeartbeatAt"`
	TokenHash       string        `json:"tokenHash,omitempty"`
	LastEventAt     *time.Time    `json:"lastEventAt"`
}

type HumanTicketInput struct {
	ChatID      int64
	ChatTitle   string
	AnchorMsgID int64
	TaskID      string
	SenderName  string
	Number      string
	Reason      string
	Detail      string
}

type LogStatus string

const (
	LogReplied LogStatus = "REPLIED"
	LogSkipped LogStatus = "SKIPPED"
	LogHuman   LogStatus = "HUMAN"
	LogShadow  LogStatus = "SHADOW"
	LogTimeout LogStatus = "TIMEOUT"
	LogFailed  LogStatus = "FAILED"
)

type MessageLogInput struct {
	TaskID        string
	ChatID        int64
	AccountID     string
	UserID        int64
	BatchID       string
	AnchorMsgID   int64
	FromBot       bool
	TierUsed      string
	UserText      string
	ImageMeta     any
	CommandSent   string
	BotReplyText  string
	FinalReply    string
	ModelUsed     string
	PromptVersion string
	AiRawJSON     string
	LatencyMs     int
	Status        LogStatus
	Reason        string
	MsgTsMs       int64
}

// OutboundOutcome ack 结果分类（TS：'SENT' | 'RETRY' | 'FAILED'）。
type OutboundOutcome string

const (
	OutcomeSent   OutboundOutcome = "SENT"
	OutcomeRetry  OutboundOutcome = "RETRY"
	OutcomeFailed OutboundOutcome = "FAILED"
)

type OutboundAck struct {
	Outcome   OutboundOutcome
	SentMsgID *int64
	Error     string
	// RetryAfterMs nil → 1000（与 TS `ack.retryAfterMs ?? 1000` 一致）。
	RetryAfterMs *int
}

// TaskPatch 任务局部更新（对应 TS TaskPatch）：
//   - State nil = 不改状态
//   - Payload nil = 不改 payload；非 nil 时按 JSON 浅合并（payload || patch）
//   - SetDeadline false = 不改 deadline_at；true 时 DeadlineAt nil 表示置 NULL
type TaskPatch struct {
	State       *TaskState
	Payload     map[string]any
	SetDeadline bool
	DeadlineAt  *time.Time
}
