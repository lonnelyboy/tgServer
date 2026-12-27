// Package service 业务服务层（对应 TS src/services/*）：
//
//	settings.go     配置服务：读取/缓存/校验/写库/审计/广播
//	quick_router.go 快速意图路由：事件 → 计划（纯函数）
//	outbound.go     下行 ack 处理 + 任务状态推进
//	scheduler.go    超时巡检 + 过期租约回收
//	intake.go       消息接入：去重 → 策略 → 快速意图 → 补单号 → 文本查询 → 机器人回包裁决
//
// 本文件是 M2 的共享契约：跨文件共用的类型、构造函数签名约定、以及少量共享纯函数。
// 各服务的方法签名（约定，实现分散在同包各文件）：
//
//	settings.go
//	  func NewSettingsService(r repo.Repository, opts *SettingsOptions) *SettingsService
//	  func (s *SettingsService) TenantID() string
//	  func (s *SettingsService) Get(ctx context.Context) (domain.SettingsData, error)         // TS get(false)
//	  func (s *SettingsService) GetForce(ctx context.Context) (domain.SettingsData, error)    // TS get(true)
//	  func (s *SettingsService) Invalidate()
//	  func (s *SettingsService) SetRate(ctx context.Context, scope domain.RateScope, rate float64, mode domain.RateMode, actor string) (domain.SettingsMeta, error)
//	  func (s *SettingsService) SetFee(ctx context.Context, scope domain.RateScope, collectPct, payoutPct float64, actor string) (domain.SettingsMeta, error)
//	  func (s *SettingsService) AddVipGroups(ctx context.Context, chatIDs []int64, actor string) (domain.SettingsMeta, error)
//	  func (s *SettingsService) RemoveVipGroup(ctx context.Context, chatID int64, actor string) (domain.SettingsMeta, error)
//	  func (s *SettingsService) SaveKeywordGroup(ctx context.Context, input KeywordGroupInput, actor string) (domain.SettingsMeta, error)
//	  func (s *SettingsService) ActivateReply(ctx context.Context, groupKey, text, actor string) (domain.SettingsMeta, error)
//	  func (s *SettingsService) SetTemplate(ctx context.Context, key, text, actor string) (domain.SettingsMeta, error)
//	  （actor 为空串时按 "admin" 处理，对应 TS 默认参数 actor = 'admin'）
//
//	quick_router.go
//	  func effectiveQuickConfig(pack *scenario.ScenarioPack, snapshot domain.SettingsData) core.QuickConfig
//	  func planQuickResponse(ev domain.InboundEvent, snapshot domain.SettingsData, pack *scenario.ScenarioPack) *QuickPlan
//
//	outbound.go
//	  func classifySendError(errMsg string, attempt int) (outcome domain.OutboundOutcome, retryAfterMs *int)
//	  func NewOutboundService(r repo.Repository, opts *OutboundOptions) *OutboundService
//	  func (s *OutboundService) Pull(ctx context.Context, accountID string, limit int) ([]domain.OutboundRecord, error)
//	  func (s *OutboundService) Ack(ctx context.Context, idempotencyKey string, input OutboundAckInput) (OutboundAckResult, error)
//
//	scheduler.go
//	  func NewSchedulerService(opts SchedulerOptions) *SchedulerService
//	  func (s *SchedulerService) Tick(ctx context.Context) (SchedulerTickResult, error)
//
//	intake.go
//	  func NewIntakeService(opts IntakeOptions) (*IntakeService, error)
//	  func (s *IntakeService) Handle(ctx context.Context, ev domain.InboundEvent) (IntakeResult, error)
package service

import (
	"context"
	"fmt"
	"sync"
	"time"

	"telegram-cs-go/internal/core"
	"telegram-cs-go/internal/domain"
	"telegram-cs-go/internal/repo"
	"telegram-cs-go/internal/scenario"
)

// ---------------- settings ----------------

// SettingsValidationError 配置校验失败（对应 TS SettingsValidationError；API 层映射为 400 {error:"validation"}）。
type SettingsValidationError struct{ Message string }

func (e *SettingsValidationError) Error() string { return e.Message }

func settingsValidationErrorf(format string, args ...any) error {
	return &SettingsValidationError{Message: fmt.Sprintf(format, args...)}
}

// SettingsBus 跨实例失效广播（生产实现：Redis PUBLISH settings:changed:{tenant}；测试可省略）。
type SettingsBus interface {
	PublishChanged(ctx context.Context, tenantID string) error
}

// SettingsOptions 对应 TS SettingsServiceOptions。
type SettingsOptions struct {
	TenantID string           // 空 → "default"
	TTL      time.Duration    // 0 → 60s
	Now      func() time.Time // nil → time.Now
	Bus      SettingsBus      // 可空
}

// KeywordPresetInput 关键词组候选话术入参（对应 TS saveKeywordGroup 的 presets 项；指针字段 = TS 的可选 undefined）。
type KeywordPresetInput struct {
	Label *string `json:"label,omitempty"`
	Text  string  `json:"text"`
	Sort  *int    `json:"sort,omitempty"`
}

// KeywordGroupInput saveKeywordGroup 入参。
//   - 指针字段 nil = TS 的 undefined（沿用现有值/默认值）
//   - Presets nil = 未提供（沿用现有候选话术）；非 nil 空切片 = 显式清空
type KeywordGroupInput struct {
	GroupKey        string
	Name            *string
	Priority        *int
	Enabled         *bool
	ActiveReplyText *string
	Keywords        []string
	Presets         []KeywordPresetInput
}

// ---------------- quick_router ----------------

// QuickPlan.Kind 取值（对应 TS QuickPlan 联合类型的 kind）。
const (
	QuickKindPayoutReceipt = "PAYOUT_RECEIPT"
	QuickKindQuickReply    = "QUICK_REPLY"
	QuickKindSendCuCmd     = "SEND_CU_CMD"
)

// QuickPlan 对应 TS 的 QuickPlan 联合类型（按 Kind 取用不同字段）。
type QuickPlan struct {
	Kind           string `json:"kind"`                     // PAYOUT_RECEIPT | QUICK_REPLY | SEND_CU_CMD
	Intent         string `json:"intent"`                   // PAYOUT_RECEIPT | RATE_QUERY | FEE_QUERY | CHANNEL_STATUS | CHANNEL_STUCK | CHANNEL_SUCCESS
	ReceiptKind    string `json:"receiptKind,omitempty"`    // SUCCESS | FAILURE（仅 PAYOUT_RECEIPT）
	ReplyKey       string `json:"replyKey,omitempty"`       // PAYOUT_RECEIPT / QUICK_REPLY
	ReplyText      string `json:"replyText,omitempty"`      // PAYOUT_RECEIPT / QUICK_REPLY
	GroupKey       string `json:"groupKey,omitempty"`       // QUICK_REPLY（通道组；费率/汇率为空串）
	MatchedKeyword string `json:"matchedKeyword,omitempty"` // QUICK_REPLY
	Command        string `json:"command,omitempty"`        // SEND_CU_CMD
	IsVip          bool   `json:"isVip,omitempty"`          // SEND_CU_CMD
}

// templateText 取生效话术：配置表 > 场景包 templates.yaml > 裁决表内联模板 > ”。
// 注意 TS 用的是 `??`（只有缺失才回退，空串不回退），所以这里按 map 查找的 ok 判断。
func templateText(snapshot domain.SettingsData, pack *scenario.ScenarioPack, key string) string {
	if v, ok := snapshot.Templates[key]; ok {
		return v
	}
	if pack != nil {
		if v, ok := pack.Templates[key]; ok {
			return v
		}
		if pack.DecisionTable != nil {
			if v, ok := pack.DecisionTable.Templates[key]; ok {
				return v
			}
		}
	}
	return ""
}

// formatRate 汇率数字格式化：5.6050 → "5.605"，5.6000 → "5.6"（对应 TS String(Number(rate))）。
func formatRate(rate float64) string { return core.FormatRate(rate) }

// ---------------- outbound ----------------

// OutboundAckInput 对应 TS OutboundAckInput。
type OutboundAckInput struct {
	OK        bool
	SentMsgID *int64
	Error     string
}

// OutboundAckResult 对应 TS OutboundAckResult。
type OutboundAckResult struct {
	Outcome      string `json:"outcome"` // SENT | RETRY | FAILED | ABORTED | NOT_FOUND
	RetryAfterMs *int   `json:"retryAfterMs,omitempty"`
	State        string `json:"state,omitempty"`
}

// OutboundOptions 对应 TS OutboundServiceOptions（零值字段取默认：lease 30s / botReply 90s / ask 120s）。
type OutboundOptions struct {
	Now                func() time.Time
	Lease              time.Duration
	BotReplyTimeoutSec int
	AskTimeoutSec      int
	Pack               *scenario.ScenarioPack
}

// ---------------- scheduler ----------------

// SchedulerOptions 对应 TS SchedulerOptions。
type SchedulerOptions struct {
	Repo      repo.Repository
	Settings  *SettingsService
	Pack      *scenario.ScenarioPack
	LiveFeed  *LiveFeed
	Now       func() time.Time
	BatchSize int // 0 → 200
}

// SchedulerDetail 对应 TS details 数组项。
type SchedulerDetail struct {
	TaskID string           `json:"taskId"`
	From   domain.TaskState `json:"from"`
	To     domain.TaskState `json:"to"`
	Reason string           `json:"reason"`
}

// SchedulerTickResult 对应 TS SchedulerTickResult。
type SchedulerTickResult struct {
	Humanized        int               `json:"humanized"`
	RepliedAbnormal  int               `json:"repliedAbnormal"`
	RequeuedOutbound int               `json:"requeuedOutbound"`
	Details          []SchedulerDetail `json:"details"`
}

// ---------------- intake ----------------

// DedupStore 事件去重（对应 TS DedupStore）。
type DedupStore interface {
	// IsDuplicate 首次见到返回 false 并登记；重复事件返回 true。
	IsDuplicate(ctx context.Context, tenantID, eventID string) (bool, error)
}

// MemoryDedup 内存去重（对应 TS MemoryDedup）。
type MemoryDedup struct {
	mu   sync.Mutex
	seen map[string]struct{}
}

// NewMemoryDedup 创建内存去重器。
func NewMemoryDedup() *MemoryDedup { return &MemoryDedup{seen: map[string]struct{}{}} }

func (d *MemoryDedup) IsDuplicate(_ context.Context, tenantID, eventID string) (bool, error) {
	k := tenantID + ":" + eventID
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, ok := d.seen[k]; ok {
		return true, nil
	}
	d.seen[k] = struct{}{}
	return false, nil
}

// IntakeAction 对应 TS IntakeAction。
type IntakeAction string

const (
	IntakeDuplicate      IntakeAction = "DUPLICATE"
	IntakeIgnored        IntakeAction = "IGNORED"
	IntakeShadow         IntakeAction = "SHADOW"
	IntakeCooldown       IntakeAction = "COOLDOWN"
	IntakeQuickReplied   IntakeAction = "QUICK_REPLIED"
	IntakeCuCmdQueued    IntakeAction = "CU_CMD_QUEUED"
	IntakeCuReplied      IntakeAction = "CU_REPLIED"
	IntakeQueryCmdQueued IntakeAction = "QUERY_CMD_QUEUED"
	IntakeOrderProvided  IntakeAction = "ORDER_PROVIDED"
	IntakeBotDecided     IntakeAction = "BOT_DECIDED"
	IntakeDeferred       IntakeAction = "DEFERRED"
	IntakeBuffered       IntakeAction = "BUFFERED"
)

// IntakeResult 对应 TS IntakeResult（JSON 字段名与 TS 一致，网关 event_ack 直接使用）。
type IntakeResult struct {
	Action         IntakeAction     `json:"action"`
	Reason         string           `json:"reason,omitempty"`
	TaskID         string           `json:"taskId,omitempty"`
	Intent         string           `json:"intent,omitempty"`
	RuleID         string           `json:"ruleId,omitempty"`
	ReplyKey       string           `json:"replyKey,omitempty"`
	ReplyText      string           `json:"replyText,omitempty"`
	OutboundKey    string           `json:"outboundKey,omitempty"`
	NextState      domain.TaskState `json:"nextState,omitempty"`
	DecisionAction string           `json:"decisionAction,omitempty"`
}

// IntakeOptions 对应 TS IntakeOptions。
//
// DefaultPolicy：tg_groups 没有该群策略时的兜底策略模板（对应 TS 的 defaultPolicy: Partial<GroupPolicy>）。
// 非 nil 时：以该结构体为模板，ChatID/AccountID 按事件填充后使用。
// Cooldown：nil → 开启（对应 TS 默认）；指向 false → 关闭群冷却。
type IntakeOptions struct {
	Repo               repo.Repository
	Settings           *SettingsService
	Pack               *scenario.ScenarioPack
	Dedup              DedupStore
	Now                func() time.Time
	DefaultPolicy      *domain.GroupPolicy
	AskTimeoutSec      int
	BotReplyTimeoutSec int
	CuReplyTimeoutSec  int
	Cooldown           *bool
	LiveFeed           *LiveFeed
	Stats              *RuntimeStats
}

// terminalTaskStates 对应 TS TERMINAL（含 HUMAN）：巡检/裁决时不把已终结任务当作等待中任务。
var terminalTaskStates = map[domain.TaskState]bool{
	domain.StateReplied: true,
	domain.StateSkipped: true,
	domain.StateFailed:  true,
	domain.StateHuman:   true,
}
