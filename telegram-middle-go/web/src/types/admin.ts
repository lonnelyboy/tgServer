// 管理后台 API 类型定义（集中于此，便于与后端 docs/05 §5 契约对齐）。
//
// 字段命名约定（以 Go 实现为准）：
//   - §5.3 新增接口（overview / accounts / groups / tickets / logs / outbound / audit / reply-templates 列表…）
//     一律 snake_case（internal/api/admin_common.go 的 admin*View）。
//   - §5.1 旧接口（rates / fees / vip-groups / keyword-groups / reply-templates 单条 / settings/meta）
//     保持与 TS 版兼容的既有形状：rates/fees/keyword-groups 为 camelCase（views.go），
//     vip-groups / settings/meta 为 snake_case（admin.go）。

// ---------------- 通用 ----------------

export interface PageParams {
  page?: number
  page_size?: number
}

export interface PageResponse<T> {
  total: number
  items: T[]
}

// ---------------- 鉴权（§5.2） ----------------

export interface LoginInput {
  token: string
}

export type AuthKind = 'cookie' | 'token' | 'open' | string

export interface MeResponse {
  ok: boolean
  actor: string
  auth: AuthKind
}

// ---------------- 健康检查 ----------------

export interface HealthResponse {
  ok: boolean
  name: string
  version: string
  pack: string
  kill_switch: boolean
  /** §3.10：/v1/health 新增 build 字段（可选） */
  build?: string
}

// ---------------- 总览（§5.3） ----------------

export interface OverviewResponse {
  accounts: { total: number; online: number; offline: number }
  outbound: { pending: number; dispatched: number; retry: number; failed: number; unacked: number }
  tickets: { open: number }
  logs_1h: Array<{ status: string; count: number }>
  logs_1h_total: number
  kill_switch: { enabled: boolean }
  pack: { id: string; version: string }
  server_time: string
}

export interface RuntimeAccount {
  account_id: string
  online: boolean
  connected: boolean
  transport: string | null
  last_heartbeat_at: string | null
}

export interface RuntimeResponse {
  received_per_sec: number
  processed_per_sec: number
  received_10s: number
  processed_10s: number
  received_total: number
  processed_total: number
  accounts: {
    total: number
    online: number
    connected: number
    offline: number
    items: RuntimeAccount[]
  }
  kill_switch: { enabled: boolean }
  features: FeaturesResponse
  server_time: string
}

// ---------------- 系统：紧急开关 / 调度 tick ----------------

export interface KillSwitchResponse {
  ok: boolean
  enabled: boolean
}

export interface SchedulerTickDetail {
  taskId: string
  from: string
  to: string
  reason: string
}

export interface SchedulerTickResult {
  humanized: number
  repliedAbnormal: number
  requeuedOutbound: number
  details: SchedulerTickDetail[]
}

// ---------------- 账号（§5.3） ----------------

export type AccountStatus = 'ACTIVE' | 'PAUSED' | 'FLOOD_PAUSED' | 'BANNED'

export const ACCOUNT_STATUSES: AccountStatus[] = ['ACTIVE', 'PAUSED', 'FLOOD_PAUSED', 'BANNED']

export interface AccountAdmin {
  account_id: string
  phone_masked: string
  proxy_url: string
  max_groups: number
  status: AccountStatus
  flood_until: string | null
  last_heartbeat_at: string | null
  last_event_at: string | null
  online: boolean
  connected: boolean
  transport: string | null
  unacked_outbound: number
  client_version: string
  last_error: string
  has_token: boolean
  created_at: string | null
  updated_at: string | null
}

export interface AccountsResponse {
  accounts: AccountAdmin[]
}

export interface AccountResponse {
  account: AccountAdmin
}

export interface AccountCreateInput {
  account_id: string
  phone_masked?: string
  proxy_url?: string
  max_groups?: number
}

export interface AccountPatchInput {
  phone_masked?: string
  proxy_url?: string
  max_groups?: number
  status?: AccountStatus
}

export interface AccountTokenResponse {
  ok: boolean
  /** 旧接口返回 accountId（camelCase）；兼容蛇形命名 */
  accountId?: string
  account_id?: string
}

// ---------------- 群策略（§5.3） ----------------

export type TriggerMode = 'all' | 'keyword' | 'mention'

export const TRIGGER_MODES: TriggerMode[] = ['all', 'keyword', 'mention']

export interface GroupPolicy {
  chat_id: number
  account_id: string
  title: string
  enabled: boolean
  test_recognize: boolean
  human_takeover: boolean
  trigger_mode: TriggerMode
  keywords: string[]
  cooldown_sec: number
  max_message_age_sec: number
  handled_look_ahead: number
  reply_without_quote: boolean
  reply_delay_min_ms: number
  reply_delay_max_ms: number
  reply_no_eid_enabled: boolean
  reply_bot_abnormal_enabled: boolean
  reply_blurry_enabled: boolean
  support_accounts: string[]
  query_bots: string[]
  test_reply_from: string[]
  source_ask_bot: string
  policy_version: number
}

/** PUT /v1/admin/groups/:chatId 的全量策略字段（不含 chat_id） */
export type GroupPolicyInput = Omit<GroupPolicy, 'chat_id' | 'policy_version'>

export interface GroupListParams extends PageParams {
  account_id?: string
  q?: string
}

export interface GroupListResponse extends PageResponse<GroupPolicy> {}

export interface GroupResponse {
  group: GroupPolicy
}

export interface GroupCreateInput {
  chat_id: number
  account_id: string
  title?: string
}

export interface WatchedGroup {
  chat_id: number
  title: string
  account_id: string
}

export interface WatchedGroupListResponse {
  items: WatchedGroup[]
}

export interface GroupBulkFlagsInput {
  enabled?: boolean
  test_recognize?: boolean
  human_takeover?: boolean
  account_id?: string
}

export interface GroupBulkFlagsResponse {
  ok: boolean
  updated: number
  total: number
}

// ---------------- 工单（§5.3） ----------------

export interface Ticket {
  ticket_id: number
  chat_id: number
  chat_title: string
  anchor_msg_id: number
  task_id: string
  sender_name: string
  number: string
  reason: string
  detail: string
  resolved: boolean
  resolved_by: string
  created_at: string
  resolved_at: string | null
}

export interface TicketListParams extends PageParams {
  /** 省略 = 全部 */
  resolved?: boolean
  chat_id?: string | number
  reason?: string
}

export interface TicketListResponse extends PageResponse<Ticket> {}

export interface SimpleOkResponse {
  ok: boolean
}

// ---------------- 消息日志（§5.3） ----------------

export type LogStatus = 'REPLIED' | 'SKIPPED' | 'HUMAN' | 'SHADOW' | 'TIMEOUT' | 'FAILED'

export const LOG_STATUSES: LogStatus[] = ['REPLIED', 'SKIPPED', 'HUMAN', 'SHADOW', 'TIMEOUT', 'FAILED']

export interface LogRow {
  id: number
  task_id: string
  chat_id: number
  account_id: string
  user_id: number
  batch_id: string
  anchor_msg_id: number
  from_bot: boolean
  tier_used: string
  user_text: string
  image_meta: unknown
  media_keys: string[]
  reply_to_msg_id: number
  reply_to_text: string
  command_sent: string
  bot_reply_text: string
  final_reply: string
  model_used: string
  prompt_version: string
  ai_raw_json: string
  latency_ms: number
  status: LogStatus
  reason: string
  msg_ts_ms: number
  created_at: string
}

export interface LogListParams extends PageParams {
  chat_id?: string | number
  account_id?: string
  status?: string
  reason?: string
  anchor_msg_id?: string | number
  /** RFC3339（闭区间） */
  from?: string
  to?: string
}

export interface LogListResponse extends PageResponse<LogRow> {}

export interface LiveMessage {
  chat_id: number
  chat_title?: string
  msg_id: number
  user_id: number
  account_id: string
  sender_name: string
  sender_username: string
  sender_kind?: string
  from_bot?: boolean
  msg_type: string
  text: string
  reply_to_msg_id: number
  reply_to_text: string
  media_keys: string[]
  keyboard?: string[]
  keyboard_buttons?: Array<{ text: string; type?: string }>
  related_msg_ids?: number[]
  msg_ts_ms: number
  received_at_ms: number
}

export interface LiveMessageListResponse {
  items: LiveMessage[]
}

export interface LiveClickInput {
  chat_id: number
  msg_id: number
  button: string
}

export interface LiveClickResponse {
  ok: boolean
  key: string
}

// ---------------- 下行队列（§5.3） ----------------

export type OutboundState = 'PENDING' | 'DISPATCHED' | 'SENT' | 'RETRY' | 'FAILED' | 'ABORTED'

export const OUTBOUND_STATES: OutboundState[] = ['PENDING', 'DISPATCHED', 'SENT', 'RETRY', 'FAILED', 'ABORTED']

export interface OutboundRow {
  id: number
  task_id: string
  idempotency_key: string
  account_id: string
  chat_id: number
  topic_root_id: number
  reply_to_msg_id: number
  action_type: string
  payload: Record<string, unknown>
  state: OutboundState
  attempts: number
  max_attempts: number
  lease_until: string | null
  sent_msg_id: number | null
  last_error: string
  next_run_at: string | null
  created_at: string | null
  updated_at: string | null
}

export interface OutboundListParams extends PageParams {
  state?: string
  account_id?: string
  chat_id?: string | number
}

export interface OutboundListResponse extends PageResponse<OutboundRow> {}

export interface OutboundRetryResponse {
  ok: boolean
  state: OutboundState
}

// ---------------- 审计（§5.3） ----------------

export interface AuditItem {
  id: number
  action: string
  detail: unknown
  actor: string
  created_at: string
}

export interface AuditListParams extends PageParams {
  action?: string
}

export interface AuditListResponse extends PageResponse<AuditItem> {}

// ---------------- 设置元信息（§5.1，旧接口） ----------------

/** settings/meta 里的 audit 项沿用 TS 版 camelCase 视图（views.go auditView） */
export interface LegacyAuditEntry {
  id: number
  tenantId?: string
  action: string
  detail: unknown
  actor: string
  createdAt: string
}

export interface SettingsMetaResponse {
  version: number
  updated_by: string
  updated_at: string
  audit: LegacyAuditEntry[]
}

/** 旧接口 metaView（camelCase：views.go） */
export interface MetaView {
  version: number
  updatedBy: string
  updatedAt: string
}

// ---------------- 汇率（§5.1，旧接口 camelCase） ----------------

export type RateScope = 'NORMAL' | 'VIP'

export const RATE_SCOPES: RateScope[] = ['NORMAL', 'VIP']

export type RateMode = 'MANUAL' | 'BOT'

export const RATE_MODES: RateMode[] = ['MANUAL', 'BOT']

export interface RateView {
  scope: RateScope
  rate: number
  mode: RateMode
  updatedBy: string
  updatedAt: string
}

export interface RatesResponse {
  NORMAL: RateView
  VIP: RateView
  version: number
}

export interface UpdateRateInput {
  scope: RateScope
  rate: number
  mode: RateMode
}

export interface UpdateRateResponse {
  ok: boolean
  meta: MetaView
  rates: Record<RateScope, RateView>
}

// ---------------- 费率（§5.1，旧接口 camelCase） ----------------

export interface FeeView {
  scope: RateScope
  collectPct: number
  payoutPct: number
  updatedBy: string
  updatedAt: string
}

export interface FeesResponse {
  NORMAL: FeeView
  VIP: FeeView
  version: number
}

export interface UpdateFeeInput {
  scope: RateScope
  collect_pct: number
  payout_pct: number
}

export interface UpdateFeeResponse {
  ok: boolean
  meta: MetaView
  fees: Record<RateScope, FeeView>
}

// ---------------- VIP 群（§5.1） ----------------

export interface VipGroupsResponse {
  chat_ids: number[]
  version?: number
}

export interface VipGroupsMutationResponse {
  ok: boolean
  meta: MetaView
  chat_ids: number[]
}

// ---------------- 通道关键词组（§5.1，响应 camelCase，请求 snake_case） ----------------

export interface KeywordPreset {
  label: string
  text: string
  sort: number
}

export interface KeywordGroup {
  groupKey: string
  name: string
  priority: number
  enabled: boolean
  activeReplyText: string
  keywords: string[]
  presets: KeywordPreset[]
  updatedBy: string
  updatedAt: string
}

export interface KeywordGroupsResponse {
  groups: KeywordGroup[]
  version: number
}

export interface KeywordGroupResponse {
  group: KeywordGroup
  version: number
}

export interface KeywordGroupMutationResponse {
  ok: boolean
  meta: MetaView
  group: KeywordGroup | null
}

export interface KeywordPresetInput {
  label?: string
  text: string
  sort?: number
}

export interface KeywordGroupSaveInput {
  name?: string
  priority?: number
  enabled?: boolean
  active_reply_text?: string
  keywords: string[]
  presets: KeywordPresetInput[]
}

// ---------------- 话术模板（§5.1 + §5.3） ----------------

export type TemplateSource = 'db' | 'pack'

export interface ReplyTemplateItem {
  key: string
  text: string
  source: TemplateSource
  updated_at: string | null
  updated_by: string
}

export interface ReplyTemplateListResponse {
  templates: ReplyTemplateItem[]
  version: number
}

export interface ReplyTemplateGetResponse {
  key: string
  text: string
  version: number
}

export interface ReplyTemplateUpdateResponse {
  ok: boolean
  meta: MetaView
  key: string
  text: string
}

// ---------------- 功能开关（GET/PUT /v1/admin/features） ----------------

export type FeatureId =
  | 'trx'
  | 'query'
  | 'ask_order'
  | 'payout_receipt'
  | 'rate'
  | 'fee'
  | 'channel'

export interface FeatureItem {
  id: FeatureId | string
  name: string
  desc: string
  enabled: boolean
}

export interface FeaturesResponse {
  features: Record<string, boolean>
  items: FeatureItem[]
}

export interface FeaturesUpdateInput {
  persist?: boolean
  trx?: boolean
  query?: boolean
  ask_order?: boolean
  payout_receipt?: boolean
  rate?: boolean
  fee?: boolean
  channel?: boolean
}

export interface DebounceResponse {
  seconds: number
}

export interface BotReplyTimeoutResponse {
  seconds: number
}

export interface OpsRolesResponse {
  query_bots: string[]
  support_accounts: string[]
  support_nick_prefixes: string[]
}
