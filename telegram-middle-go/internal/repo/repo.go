// Package repo 存储抽象：Repository 接口 + 内存实现（测试/演示）+ PostgreSQL 实现（生产）。
// 方法一一对应 TS src/repository/types.ts 的 SettingsStore + TaskStore；sservices / api 不感知 SQL。
package repo

import (
	"context"
	"errors"
	"time"

	"telegram-cs-go/internal/domain"
)

// 仓储层通用错误（api 用 errors.Is 判断并映射为 HTTP 状态码）。
var (
	// ErrConflict 唯一键冲突（如 CreateAccount 账号已存在）。
	ErrConflict = errors.New("repo: conflict")
	// ErrNotFound 记录不存在（如 ResolveTicket / RetryOutbound 的目标不存在）。
	ErrNotFound = errors.New("repo: not found")
	// ErrInvalidState 当前状态不允许该操作（如 RetryOutbound 非 FAILED/DISPATCHED）。
	ErrInvalidState = errors.New("repo: invalid state")
)

// Repository 对应 TS 的 interface Repository extends SettingsStore, TaskStore。
type Repository interface {
	// ---------------- settings ----------------
	LoadSettings(ctx context.Context, tenantID string) (domain.SettingsData, error)
	GetSettingsMeta(ctx context.Context, tenantID string) (domain.SettingsMeta, error)
	BumpSettingsVersion(ctx context.Context, tenantID, actor string) (int, error)
	SaveRate(ctx context.Context, tenantID string, r domain.RateSetting) error
	SaveFee(ctx context.Context, tenantID string, f domain.FeeSetting) error
	AddVipGroups(ctx context.Context, tenantID string, chatIDs []int64, actor string) error
	RemoveVipGroup(ctx context.Context, tenantID string, chatID int64, actor string) error
	SaveKeywordGroup(ctx context.Context, tenantID string, g domain.KeywordGroupSetting) error
	SaveTemplate(ctx context.Context, tenantID, key, text, actor string) error
	AppendAudit(ctx context.Context, tenantID, action string, detail any, actor string) error
	ListAudit(ctx context.Context, tenantID string, limit int) ([]domain.SettingsAuditEntry, error)

	// ---------------- policy / account ----------------
	GetPolicy(ctx context.Context, chatID int64) (*domain.GroupPolicy, error)
	UpsertPolicy(ctx context.Context, p domain.GroupPolicy) error
	GetAccount(ctx context.Context, accountID string) (*domain.AccountRow, error)
	UpsertAccount(ctx context.Context, a domain.AccountRow) error
	HeartbeatAccount(ctx context.Context, accountID string, at time.Time) error
	ListGroupsByAccount(ctx context.Context, accountID string) ([]int64, error)
	ListAccounts(ctx context.Context) ([]domain.AccountRow, error)
	// FindAccountByTokenHash 网关鉴权：按 token 的 sha256 反查账号；空串不匹配任何账号。
	FindAccountByTokenHash(ctx context.Context, tokenHash string) (*domain.AccountRow, error)
	SetAccountToken(ctx context.Context, accountID, tokenHash string) error
	TouchAccountEvent(ctx context.Context, accountID string, at time.Time) error

	// ---------------- tasks ----------------
	SaveTask(ctx context.Context, task domain.TaskRecord) error
	GetTask(ctx context.Context, taskID string) (*domain.TaskRecord, error)
	// PatchTask 按 id 更新任务；Payload 为浅合并。
	PatchTask(ctx context.Context, taskID string, patch domain.TaskPatch) error
	// FindWaitingTask 查找某群某类命令（'cu' | 'trx' | 'query'）等待回包的任务（最新一条）。
	FindWaitingTask(ctx context.Context, chatID int64, cmdKind string) (*domain.TaskRecord, error)
	// FindWaitingTaskByCmdMsg 按「命令消息 id」找等待回包的任务（机器人回复引用了命令消息时）。
	FindWaitingTaskByCmdMsg(ctx context.Context, chatID, cmdMsgID int64) (*domain.TaskRecord, error)
	// FindLatestTaskInState 群内最新一条处于指定状态的任务（无引用回复时的兜底匹配）。
	FindLatestTaskInState(ctx context.Context, chatID int64, state domain.TaskState) (*domain.TaskRecord, error)
	// ListDueTasks deadline_at <= now 的非终态（非 HUMAN）任务。
	ListDueTasks(ctx context.Context, now time.Time, limit int) ([]domain.TaskRecord, error)
	ListTasksByState(ctx context.Context, state domain.TaskState, limit int) ([]domain.TaskRecord, error)
	// ClaimTask 条件抢占：仅当任务当前状态 == expectedState 时改成 nextState；成功返回 true。
	ClaimTask(ctx context.Context, taskID string, expectedState, nextState domain.TaskState) (bool, error)

	// ---------------- outbound ----------------
	// EnqueueOutbound 幂等入队（ON CONFLICT DO NOTHING）；返回是否新插入。
	// 新插入成功后触发 SubscribeOutboundEnqueued 注册的回调（网关即时推送）。
	EnqueueOutbound(ctx context.Context, rec domain.OutboundRecord) (bool, error)
	// PullOutbound 抢占待发送下行：PENDING/RETRY 且 next_run_at <= now → DISPATCHED + 租约。
	// 同群 FIFO：该群有 DISPATCHED（未 ack）或更早的待发消息时，后面的不下发；每次每群最多一条。
	PullOutbound(ctx context.Context, accountID string, limit int, lease time.Duration) ([]domain.OutboundRecord, error)
	// SubscribeOutboundEnqueued 注册「下行入队」回调（网关推送中心用）。
	SubscribeOutboundEnqueued(listener func(accountID string))
	// SubscribeAdminInvalidate 注册管理端实时失效通知（日志写入 / 下行新插入）。
	SubscribeAdminInvalidate(listener func(kind string, chatID int64))
	// CountUnackedOutbound 某账号未完成的下行数（PENDING + RETRY + DISPATCHED）。
	CountUnackedOutbound(ctx context.Context, accountID string) (int, error)
	AckOutbound(ctx context.Context, idempotencyKey string, ack domain.OutboundAck) error
	GetOutbound(ctx context.Context, idempotencyKey string) (*domain.OutboundRecord, error)
	ListOutboundByTask(ctx context.Context, taskID string) ([]domain.OutboundRecord, error)
	// RequeueExpiredOutbound 租约过期的 DISPATCHED → RETRY；返回处理条数。
	RequeueExpiredOutbound(ctx context.Context, now time.Time) (int, error)

	// ---------------- logs / tickets ----------------
	InsertLog(ctx context.Context, log domain.MessageLogInput) error
	InsertTicket(ctx context.Context, t domain.HumanTicketInput) error
	ResolveTicketsByAnchor(ctx context.Context, chatID, anchorMsgID int64, resolvedBy string) error

	// ---------------- 管理后台（M5，docs/05 §5.4） ----------------
	// 账号
	CountAccountsByStatus(ctx context.Context) (map[string]int, error)
	// CreateAccount 新建账号（已存在返回 ErrConflict）；MaxGroups <= 0 取默认 500，Status 空取 ACTIVE。
	CreateAccount(ctx context.Context, row domain.AccountRow) error
	// UpdateAccount 局部更新账号（不存在返回 ErrNotFound）；返回更新后的行。
	UpdateAccount(ctx context.Context, accountID string, patch domain.AccountPatch) (domain.AccountRow, error)
	// ListAccountRows 账号全量列表（含 created_at / updated_at，按 account_id 排序）。
	ListAccountRows(ctx context.Context) ([]domain.AccountAdminRow, error)
	// GetAccountRow 单个账号（含 created_at / updated_at）；不存在返回 (nil, nil)。
	GetAccountRow(ctx context.Context, accountID string) (*domain.AccountAdminRow, error)

	// 群策略
	// ListPolicies 群策略分页列表（按 chat_id 升序）+ 总数。
	ListPolicies(ctx context.Context, filter domain.PolicyFilter) ([]domain.GroupPolicyRow, int, error)
	// PolicyExists 群策略是否存在。
	PolicyExists(ctx context.Context, chatID int64) (bool, error)
	// GetPolicyRow 单条群策略（含 title）；不存在返回 (nil, nil)。
	GetPolicyRow(ctx context.Context, chatID int64) (*domain.GroupPolicyRow, error)
	// SavePolicyRow 整行保存群策略（含 title）；UpsertPolicy 不触碰 title。
	SavePolicyRow(ctx context.Context, row domain.GroupPolicyRow) error

	// 工单
	// ListTickets 工单分页列表（created_at DESC, ticket_id DESC）+ 总数。
	ListTickets(ctx context.Context, filter domain.TicketFilter) ([]domain.TicketRow, int, error)
	// ResolveTicket 按 ticket_id 标记已解决；已解决则保持不变（幂等）。
	// 返回值 changed 表示本次是否真正变更（已解决 → false，不覆盖 resolved_by / resolved_at）；
	// 工单不存在返回 ErrNotFound。
	ResolveTicket(ctx context.Context, ticketID int64, resolvedBy string, at time.Time) (bool, error)

	// 日志
	// ListLogs 消息日志分页列表（created_at DESC, id DESC）+ 总数。
	ListLogs(ctx context.Context, filter domain.LogFilter) ([]domain.LogRow, int, error)

	// 下行
	// ListOutbound 下行队列分页列表（updated_at DESC, id DESC）+ 总数。
	ListOutbound(ctx context.Context, filter domain.OutboundFilter) ([]domain.OutboundAdminRow, int, error)
	// RetryOutbound 仅 FAILED（重置 PENDING、attempts=0、next_run_at=now）或 DISPATCHED（lease_until=now-1s 等待租约回收）允许；
	// 不存在返回 ErrNotFound，其它状态返回 ErrInvalidState；返回操作后的状态。
	RetryOutbound(ctx context.Context, key string, now time.Time) (string, error)
	CountOutboundByState(ctx context.Context) (map[string]int, error)
	CountOpenTickets(ctx context.Context) (int, error)
	LogStatusCountsSince(ctx context.Context, since time.Time) (map[string]int, error)

	// 审计
	// ListAuditPage 审计分页（id DESC）+ 总数；action 非空时精确过滤。
	ListAuditPage(ctx context.Context, tenantID, action string, limit, offset int) ([]domain.SettingsAuditEntry, int, error)

	// 模板
	// ListTemplateOverrides 读话术模板覆盖（PG：tg_reply_templates chat_id=0 全部行；内存：仅后台保存过的覆盖）。
	ListTemplateOverrides(ctx context.Context) ([]domain.TemplateOverride, error)
}
