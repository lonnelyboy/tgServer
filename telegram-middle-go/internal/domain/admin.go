package domain

import "time"

// 管理后台（M5，docs/05 §5.3/§5.4）新增的行类型与过滤器类型；均为新增，不改动已有类型。

// AccountPatch 账号局部更新（nil 字段 = 不修改）。
type AccountPatch struct {
	PhoneMasked *string
	ProxyURL    *string
	MaxGroups   *int
	Status      *AccountStatus
}

// AccountAdminRow 管理后台账号列表/详情所需的完整行（AccountRow + created_at / updated_at）。
type AccountAdminRow struct {
	AccountRow
	CreatedAt time.Time
	UpdatedAt time.Time
}

// HasToken 是否已签发每账号 token（只暴露布尔值，不回传 token_hash）。
func (a AccountAdminRow) HasToken() bool { return a.TokenHash != "" }

// PolicyFilter 群策略列表过滤器（对应 docs/05 §5.4 ListPolicies）。
type PolicyFilter struct {
	AccountID string
	Q         string // chat_id 精确/前缀，或 title 模糊（忽略大小写）
	Limit     int
	Offset    int
}

// GroupPolicyRow 群策略行：GroupPolicy 不含 tg_groups.title，管理后台列表/编辑需要。
type GroupPolicyRow struct {
	GroupPolicy
	Title string
}

// TicketRow 工单行（tg_human_tickets 一行）。
type TicketRow struct {
	TicketID    int64
	ChatID      int64
	ChatTitle   string
	AnchorMsgID int64
	TaskID      string
	SenderName  string
	Number      string
	Reason      string
	Detail      string
	Resolved    bool
	ResolvedBy  string
	CreatedAt   time.Time
	ResolvedAt  *time.Time
}

// TicketFilter 工单列表过滤器。
type TicketFilter struct {
	Resolved *bool
	ChatID   *int64
	Reason   string
	Limit    int
	Offset   int
}

// LogRow 消息日志行（tg_message_logs 一行，含 id / created_at）。
type LogRow struct {
	ID            int64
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
	CreatedAt     time.Time
}

// LogFilter 消息日志列表过滤器（From/To 为闭区间；nil = 不限制）。
type LogFilter struct {
	ChatID      *int64
	AccountID   string
	Status      string
	Reason      string // 模糊匹配（忽略大小写）
	AnchorMsgID *int64
	From        *time.Time
	To          *time.Time
	Limit       int
	Offset      int
}

// OutboundAdminRow 管理后台下行队列行（含 id / lease_until / next_run_at / created_at / updated_at）。
type OutboundAdminRow struct {
	ID             int64
	TaskID         string
	IdempotencyKey string
	AccountID      string
	ChatID         int64
	TopicRootID    int64
	ReplyToMsgID   int64
	ActionType     OutboundActionType
	Payload        map[string]any
	State          OutboundState
	Attempts       int
	MaxAttempts    int
	LeaseUntil     *time.Time
	SentMsgID      *int64
	LastError      string
	NextRunAt      time.Time
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// OutboundFilter 下行队列列表过滤器。
type OutboundFilter struct {
	State     string
	AccountID string
	ChatID    *int64
	Limit     int
	Offset    int
}

// TemplateOverride 话术模板覆盖行（tg_reply_templates，chat_id = 0 的全局默认）。
type TemplateOverride struct {
	Key       string
	Text      string
	UpdatedAt time.Time
	UpdatedBy string // PG 表无 updated_by 列，读出时为空串；内存仓储记录写入 actor
}
