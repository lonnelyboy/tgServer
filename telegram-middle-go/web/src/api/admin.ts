// 管理后台 API 请求函数（集中定义；docs/05 §5 契约，以 Go 实现为准）。
// 每个接口一个函数，路径前缀 /v1 由 http 实例的 baseURL 提供。
import { del, get, patch, post, put } from './http'
import type {
  AccountCreateInput,
  AccountPatchInput,
  AccountResponse,
  AccountTokenResponse,
  AccountsResponse,
  AuditListParams,
  AuditListResponse,
  BotReplyTimeoutResponse,
  DebounceResponse,
  OpsRolesResponse,
  FeaturesResponse,
  FeaturesUpdateInput,
  FeesResponse,
  GroupBulkFlagsInput,
  GroupBulkFlagsResponse,
  GroupCreateInput,
  GroupListParams,
  WatchedGroupListResponse,
  GroupListResponse,
  GroupPolicyInput,
  GroupResponse,
  HealthResponse,
  KeywordGroupMutationResponse,
  KeywordGroupResponse,
  KeywordGroupSaveInput,
  KeywordGroupsResponse,
  KillSwitchResponse,
  LiveClickInput,
  LiveClickResponse,
  LiveMessageListResponse,
  LogListParams,
  LogListResponse,
  LoginInput,
  MeResponse,
  OutboundListParams,
  OutboundListResponse,
  OutboundRetryResponse,
  OverviewResponse,
  RuntimeResponse,
  RateScope,
  RatesResponse,
  ReplyTemplateGetResponse,
  ReplyTemplateListResponse,
  ReplyTemplateUpdateResponse,
  SchedulerTickResult,
  SettingsMetaResponse,
  SimpleOkResponse,
  TicketListParams,
  TicketListResponse,
  UpdateFeeInput,
  UpdateFeeResponse,
  UpdateRateInput,
  UpdateRateResponse,
  VipGroupsMutationResponse,
  VipGroupsResponse,
} from '@/types/admin'

const ADMIN = '/admin'
const ACTOR = 'admin'

// ---------------- 鉴权（§5.2） ----------------

/** POST /v1/admin/login {token} → 204 + Set-Cookie；失败 401/429/503 由调用方处理 */
export function login(input: LoginInput): Promise<void> {
  return post<void>(`${ADMIN}/login`, input, { silent: true, skipUnauthorizedHandler: true })
}

/** POST /v1/admin/logout → 204 */
export function logout(): Promise<void> {
  return post<void>(`${ADMIN}/logout`, undefined, { silent: true, skipUnauthorizedHandler: true })
}

/** GET /v1/admin/me → 200 {ok, actor, auth}；未登录 401 */
export function getMe(): Promise<MeResponse> {
  return get<MeResponse>(`${ADMIN}/me`, undefined, { silent: true, skipUnauthorizedHandler: true })
}

// ---------------- 健康检查 ----------------

/** GET /v1/health（公开） */
export function getHealth(): Promise<HealthResponse> {
  return get<HealthResponse>('/health', undefined, { silent: true, skipUnauthorizedHandler: true })
}

// ---------------- 总览（§5.3） ----------------

export function getOverview(): Promise<OverviewResponse> {
  return get<OverviewResponse>(`${ADMIN}/overview`)
}

export function getRuntime(): Promise<RuntimeResponse> {
  return get<RuntimeResponse>(`${ADMIN}/runtime`, undefined, { silent: true })
}

// ---------------- 系统（§5.1） ----------------

export function setKillSwitch(enabled: boolean): Promise<KillSwitchResponse> {
  return post<KillSwitchResponse>(`${ADMIN}/kill-switch`, { enabled, actor: ACTOR })
}

export function schedulerTick(): Promise<SchedulerTickResult> {
  return post<SchedulerTickResult>(`${ADMIN}/scheduler/tick`, { actor: ACTOR })
}

// ---------------- 账号（§5.3） ----------------

export function listAccounts(): Promise<AccountsResponse> {
  return get<AccountsResponse>(`${ADMIN}/accounts`)
}

export function createAccount(input: AccountCreateInput): Promise<AccountResponse> {
  return post<AccountResponse>(`${ADMIN}/accounts`, { ...input, actor: ACTOR })
}

export function patchAccount(accountId: string, input: AccountPatchInput): Promise<AccountResponse> {
  return patch<AccountResponse>(`${ADMIN}/accounts/${encodeURIComponent(accountId)}`, { ...input, actor: ACTOR })
}

/** 签发/重置账号 token（§5.1 旧接口；明文只显示一次） */
export function setAccountToken(accountId: string, token: string): Promise<AccountTokenResponse> {
  return put<AccountTokenResponse>(`${ADMIN}/gateway/accounts/${encodeURIComponent(accountId)}/token`, {
    token,
    actor: ACTOR,
  })
}

// ---------------- 群策略（§5.3） ----------------

export function listGroups(params: GroupListParams): Promise<GroupListResponse> {
  return get<GroupListResponse>(`${ADMIN}/groups`, { ...params })
}

export function listWatchedGroups(): Promise<WatchedGroupListResponse> {
  return get<WatchedGroupListResponse>(`${ADMIN}/watched-groups`)
}

export function getGroup(chatId: number | string): Promise<GroupResponse> {
  return get<GroupResponse>(`${ADMIN}/groups/${encodeURIComponent(String(chatId))}`)
}

export function createGroup(input: GroupCreateInput): Promise<GroupResponse> {
  return post<GroupResponse>(`${ADMIN}/groups`, { ...input, actor: ACTOR })
}

export function updateGroup(chatId: number | string, input: GroupPolicyInput): Promise<GroupResponse> {
  return put<GroupResponse>(`${ADMIN}/groups/${encodeURIComponent(String(chatId))}`, { ...input, actor: ACTOR })
}

export function bulkGroupFlags(input: GroupBulkFlagsInput): Promise<GroupBulkFlagsResponse> {
  return post<GroupBulkFlagsResponse>(`${ADMIN}/groups/bulk-flags`, { ...input, actor: ACTOR })
}

// ---------------- 工单（§5.3） ----------------

export function listTickets(params: TicketListParams): Promise<TicketListResponse> {
  return get<TicketListResponse>(`${ADMIN}/tickets`, { ...params })
}

export function resolveTicket(ticketId: number | string): Promise<SimpleOkResponse> {
  return post<SimpleOkResponse>(`${ADMIN}/tickets/${encodeURIComponent(String(ticketId))}/resolve`, { actor: ACTOR })
}

// ---------------- 消息日志（§5.3） ----------------

export function listLogs(params: LogListParams): Promise<LogListResponse> {
  return get<LogListResponse>(`${ADMIN}/logs`, { ...params })
}

export function listLiveMessages(params?: { chat_id?: number; limit?: number }): Promise<LiveMessageListResponse> {
  return get<LiveMessageListResponse>(`${ADMIN}/live-messages`, { ...(params ?? {}) })
}

export function clickLiveButton(input: LiveClickInput): Promise<LiveClickResponse> {
  return post<LiveClickResponse>(`${ADMIN}/live-messages/click`, { ...input, actor: ACTOR })
}

// ---------------- 下行队列（§5.3） ----------------

export function listOutbound(params: OutboundListParams): Promise<OutboundListResponse> {
  return get<OutboundListResponse>(`${ADMIN}/outbound`, { ...params })
}

/** FAILED → 重试（重置 PENDING）；DISPATCHED → 释放租约。其它状态 409 invalid_state */
export function retryOutbound(key: string): Promise<OutboundRetryResponse> {
  return post<OutboundRetryResponse>(`${ADMIN}/outbound/${encodeURIComponent(key)}/retry`, { actor: ACTOR })
}

// ---------------- 审计（§5.3） ----------------

export function listAudit(params: AuditListParams): Promise<AuditListResponse> {
  return get<AuditListResponse>(`${ADMIN}/audit`, { ...params })
}

// ---------------- 功能开关 ----------------

export function getFeatures(): Promise<FeaturesResponse> {
  return get<FeaturesResponse>(`${ADMIN}/features`)
}

/** PUT /v1/admin/features；缺省 persist=true（有 PACK_DIR 时写回 config.json） */
export function updateFeatures(input: FeaturesUpdateInput): Promise<FeaturesResponse> {
  return put<FeaturesResponse>(`${ADMIN}/features`, { persist: true, ...input, actor: ACTOR })
}

export function getDebounce(): Promise<DebounceResponse> {
  return get<DebounceResponse>(`${ADMIN}/debounce`)
}

export function updateDebounce(seconds: number): Promise<DebounceResponse> {
  return put<DebounceResponse>(`${ADMIN}/debounce`, { seconds, persist: true, actor: ACTOR })
}

export function getBotReplyTimeout(): Promise<BotReplyTimeoutResponse> {
  return get<BotReplyTimeoutResponse>(`${ADMIN}/bot-reply-timeout`)
}

export function updateBotReplyTimeout(seconds: number): Promise<BotReplyTimeoutResponse> {
  return put<BotReplyTimeoutResponse>(`${ADMIN}/bot-reply-timeout`, { seconds, persist: true, actor: ACTOR })
}

export function getOpsRoles(): Promise<OpsRolesResponse> {
  return get<OpsRolesResponse>(`${ADMIN}/ops-roles`)
}

export function updateOpsRoles(input: OpsRolesResponse): Promise<OpsRolesResponse> {
  return put<OpsRolesResponse>(`${ADMIN}/ops-roles`, { ...input, persist: true, actor: ACTOR })
}

// ---------------- 设置元信息（§5.1） ----------------

export function getSettingsMeta(): Promise<SettingsMetaResponse> {
  return get<SettingsMetaResponse>(`${ADMIN}/settings/meta`)
}

// ---------------- 汇率（§5.1） ----------------

export function getRates(): Promise<RatesResponse> {
  return get<RatesResponse>(`${ADMIN}/rates`)
}

export function updateRate(input: UpdateRateInput): Promise<UpdateRateResponse> {
  return put<UpdateRateResponse>(`${ADMIN}/rates`, { ...input, actor: ACTOR })
}

// ---------------- 费率（§5.1） ----------------

export function getFees(): Promise<FeesResponse> {
  return get<FeesResponse>(`${ADMIN}/fees`)
}

export function updateFee(input: UpdateFeeInput): Promise<UpdateFeeResponse> {
  return put<UpdateFeeResponse>(`${ADMIN}/fees`, { ...input, actor: ACTOR })
}

// ---------------- VIP 群（§5.1） ----------------

export function getVipGroups(): Promise<VipGroupsResponse> {
  return get<VipGroupsResponse>(`${ADMIN}/vip-groups`)
}

export function addVipGroups(chatIds: number[]): Promise<VipGroupsMutationResponse> {
  return post<VipGroupsMutationResponse>(`${ADMIN}/vip-groups`, { chat_ids: chatIds, actor: ACTOR })
}

export function removeVipGroup(chatId: number | string): Promise<VipGroupsMutationResponse> {
  return del<VipGroupsMutationResponse>(`${ADMIN}/vip-groups/${encodeURIComponent(String(chatId))}`, {
    actor: ACTOR,
  })
}

// ---------------- 通道关键词组（§5.1） ----------------

export function listKeywordGroups(): Promise<KeywordGroupsResponse> {
  return get<KeywordGroupsResponse>(`${ADMIN}/keyword-groups`)
}

export function getKeywordGroup(key: string): Promise<KeywordGroupResponse> {
  return get<KeywordGroupResponse>(`${ADMIN}/keyword-groups/${encodeURIComponent(key)}`)
}

export function saveKeywordGroup(key: string, input: KeywordGroupSaveInput): Promise<KeywordGroupMutationResponse> {
  return put<KeywordGroupMutationResponse>(`${ADMIN}/keyword-groups/${encodeURIComponent(key)}`, {
    ...input,
    actor: ACTOR,
  })
}

export function activateKeywordGroup(key: string, text: string): Promise<KeywordGroupMutationResponse> {
  return post<KeywordGroupMutationResponse>(`${ADMIN}/keyword-groups/${encodeURIComponent(key)}/activate`, {
    text,
    actor: ACTOR,
  })
}

// ---------------- 话术模板（§5.1 + §5.3） ----------------

export function listReplyTemplates(): Promise<ReplyTemplateListResponse> {
  return get<ReplyTemplateListResponse>(`${ADMIN}/reply-templates`)
}

export function getReplyTemplate(key: string): Promise<ReplyTemplateGetResponse> {
  return get<ReplyTemplateGetResponse>(`${ADMIN}/reply-templates/${encodeURIComponent(key)}`)
}

export function updateReplyTemplate(key: string, text: string): Promise<ReplyTemplateUpdateResponse> {
  return put<ReplyTemplateUpdateResponse>(`${ADMIN}/reply-templates/${encodeURIComponent(key)}`, {
    text,
    actor: ACTOR,
  })
}

/**
 * 恢复默认（删除数据库覆盖，P2 可选接口 DELETE /v1/admin/reply-templates/:key）。
 * 后端未实现时返回 404/405，由调用方给出可读提示。
 */
export function resetReplyTemplate(key: string): Promise<SimpleOkResponse> {
  return del<SimpleOkResponse>(`${ADMIN}/reply-templates/${encodeURIComponent(key)}`, { actor: ACTOR }, { silent: true })
}

// 便于页面引用 scope 常量
export type { RateScope }
