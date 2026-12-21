package repo

import (
	"context"
	"sort"
	"sync"
	"time"

	"telegram-cs-go/internal/domain"
	"telegram-cs-go/internal/scenario"
)

// MemoryRepository 内存仓储：测试 / 本地演示 / 单进程试用；语义与 PgRepository 一一对应
// （对应 TS src/repository/memory.ts）。集合按插入顺序遍历（与 JS Map 一致）。
type MemoryRepository struct {
	mu      sync.Mutex
	tenant  string
	nowFn   func() time.Time
	options MemoryOptions

	settings domain.SettingsData
	audit    []domain.SettingsAuditEntry
	auditSeq int64

	policies    *omap[int64, domain.GroupPolicy]
	policyTitle map[int64]string
	accounts    *omap[string, domain.AccountRow]
	accountMeta map[string]accountTimes
	tasks       *omap[string, domain.TaskRecord]
	outbound    *omap[string, *memoryOutbound]
	outboundSeq int64
	logs        []memoryLog
	logSeq      int64
	tickets     []*memoryTicket
	ticketSeq   int64

	// templateOverrides 后台保存过的话术模板覆盖（按保存顺序）；对应 PG 的 tg_reply_templates chat_id=0 行。
	templateOverrides []domain.TemplateOverride

	listeners      []func(accountID string)
	adminListeners []func(kind string, chatID int64)
}

// accountTimes 账号行的 created_at / updated_at（AccountRow 本身不带这两列）。
type accountTimes struct {
	createdAt time.Time
	updatedAt time.Time
}

// memoryLog 带 id 与写入时间的日志行（MessageLogInput 本身不含 id/created_at）。
type memoryLog struct {
	id        int64
	input     domain.MessageLogInput
	createdAt time.Time
}

type memoryOutbound struct {
	id         int64
	rec        domain.OutboundRecord
	nextRunAt  time.Time
	leaseUntil time.Time // 零值 = 无租约（对应 TS 的 0）
	createdAt  time.Time
	updatedAt  time.Time
}

type memoryTicket struct {
	ticketID   int64
	input      domain.HumanTicketInput
	resolved   bool
	resolvedBy string
	resolvedAt *time.Time
	createdAt  time.Time
}

// MemoryOptions 内存仓储选项。
type MemoryOptions struct {
	TenantID string
	// Now 时钟（测试用）；nil = time.Now。
	Now func() time.Time
}

// NewMemory 创建内存仓储，配置快照的初始值由场景包默认值生成（对应 TS new MemoryRepository(pack, opts)）。
func NewMemory(pack *scenario.ScenarioPack, opts *MemoryOptions) *MemoryRepository {
	var o MemoryOptions
	if opts != nil {
		o = *opts
	}
	if o.TenantID == "" {
		o.TenantID = "default"
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	return &MemoryRepository{
		tenant:      o.TenantID,
		nowFn:       o.Now,
		options:     o,
		settings:    scenario.DefaultSettings(pack, o.Now()),
		policies:    newOmap[int64, domain.GroupPolicy](),
		policyTitle: map[int64]string{},
		accounts:    newOmap[string, domain.AccountRow](),
		accountMeta: map[string]accountTimes{},
		tasks:       newOmap[string, domain.TaskRecord](),
		outbound:    newOmap[string, *memoryOutbound](),
	}
}

func (r *MemoryRepository) now() time.Time { return r.nowFn() }

// ============================ settings ============================

func (r *MemoryRepository) LoadSettings(_ context.Context, _ string) (domain.SettingsData, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return domain.CloneSettings(r.settings), nil
}

func (r *MemoryRepository) GetSettingsMeta(_ context.Context, _ string) (domain.SettingsMeta, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return domain.SettingsMeta{Version: r.settings.Version, UpdatedBy: r.settings.UpdatedBy, UpdatedAt: r.settings.UpdatedAt}, nil
}

func (r *MemoryRepository) BumpSettingsVersion(_ context.Context, _, actor string) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.settings.Version++
	r.settings.UpdatedBy = actor
	r.settings.UpdatedAt = r.now()
	return r.settings.Version, nil
}

func (r *MemoryRepository) SaveRate(_ context.Context, _ string, rt domain.RateSetting) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.settings.Rates[rt.Scope] = rt
	return nil
}

func (r *MemoryRepository) SaveFee(_ context.Context, _ string, f domain.FeeSetting) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.settings.Fees[f.Scope] = f
	return nil
}

func (r *MemoryRepository) AddVipGroups(_ context.Context, _ string, chatIDs []int64, _ string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	set := make(map[int64]struct{}, len(r.settings.VipGroups)+len(chatIDs))
	for _, id := range r.settings.VipGroups {
		set[id] = struct{}{}
	}
	for _, id := range chatIDs {
		set[id] = struct{}{}
	}
	out := make([]int64, 0, len(set))
	for id := range set {
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	r.settings.VipGroups = out
	return nil
}

func (r *MemoryRepository) RemoveVipGroup(_ context.Context, _ string, chatID int64, _ string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]int64, 0, len(r.settings.VipGroups))
	for _, id := range r.settings.VipGroups {
		if id != chatID {
			out = append(out, id)
		}
	}
	r.settings.VipGroups = out
	return nil
}

func (r *MemoryRepository) SaveKeywordGroup(_ context.Context, _ string, g domain.KeywordGroupSetting) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := domain.CloneKeywordGroup(g)
	if idx := findKeywordGroup(r.settings.KeywordGroups, g.GroupKey); idx >= 0 {
		r.settings.KeywordGroups[idx] = cp
	} else {
		r.settings.KeywordGroups = append(r.settings.KeywordGroups, cp)
	}
	return nil
}

func findKeywordGroup(groups []domain.KeywordGroupSetting, key string) int {
	for i := range groups {
		if groups[i].GroupKey == key {
			return i
		}
	}
	return -1
}

func (r *MemoryRepository) SaveTemplate(_ context.Context, _, key, text, actor string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.settings.Templates[key] = text
	now := r.now()
	found := false
	for i := range r.templateOverrides {
		if r.templateOverrides[i].Key == key {
			r.templateOverrides[i] = domain.TemplateOverride{Key: key, Text: text, UpdatedAt: now, UpdatedBy: actor}
			found = true
			break
		}
	}
	if !found {
		r.templateOverrides = append(r.templateOverrides, domain.TemplateOverride{Key: key, Text: text, UpdatedAt: now, UpdatedBy: actor})
	}
	return nil
}

func (r *MemoryRepository) AppendAudit(_ context.Context, tenantID, action string, detail any, actor string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.auditSeq++
	r.audit = append(r.audit, domain.SettingsAuditEntry{
		ID: r.auditSeq, TenantID: tenantID, Action: action, Detail: domain.CloneAny(detail), Actor: actor, CreatedAt: r.now(),
	})
	return nil
}

func (r *MemoryRepository) ListAudit(_ context.Context, tenantID string, limit int) ([]domain.SettingsAuditEntry, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	filtered := make([]domain.SettingsAuditEntry, 0, len(r.audit))
	for _, a := range r.audit {
		if a.TenantID == tenantID {
			filtered = append(filtered, a)
		}
	}
	// 与 TS `filter(...).slice(-limit).reverse()` 一致：取最后 limit 条并倒序；
	// limit <= 0 时按 JS slice(0) 语义返回全部（倒序）。
	if limit > 0 && len(filtered) > limit {
		filtered = filtered[len(filtered)-limit:]
	}
	out := make([]domain.SettingsAuditEntry, len(filtered))
	for i, a := range filtered {
		out[len(filtered)-1-i] = domain.SettingsAuditEntry{ID: a.ID, TenantID: a.TenantID, Action: a.Action, Detail: domain.CloneAny(a.Detail), Actor: a.Actor, CreatedAt: a.CreatedAt}
	}
	return out, nil
}

// ============================ policy / account ============================

func clonePolicy(p domain.GroupPolicy) domain.GroupPolicy {
	out := p
	out.Keywords = append([]string(nil), p.Keywords...)
	out.SupportAccounts = append([]string(nil), p.SupportAccounts...)
	out.QueryBots = append([]string(nil), p.QueryBots...)
	out.TestReplyFrom = append([]string(nil), p.TestReplyFrom...)
	return out
}

func (r *MemoryRepository) GetPolicy(_ context.Context, chatID int64) (*domain.GroupPolicy, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	p, ok := r.policies.get(chatID)
	if !ok {
		return nil, nil
	}
	cp := clonePolicy(p)
	return &cp, nil
}

func (r *MemoryRepository) UpsertPolicy(_ context.Context, p domain.GroupPolicy) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.policies.set(p.ChatID, clonePolicy(p))
	return nil
}

func (r *MemoryRepository) GetAccount(_ context.Context, accountID string) (*domain.AccountRow, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	a, ok := r.accounts.get(accountID)
	if !ok {
		return nil, nil
	}
	cp := a
	return &cp, nil
}

func (r *MemoryRepository) UpsertAccount(_ context.Context, a domain.AccountRow) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	prev, had := r.accounts.get(a.AccountID)
	if !had {
		prev = domain.AccountRow{TokenHash: "", LastEventAt: nil}
	}
	// 与 TS `{tokenHash: prev?.tokenHash ?? '', lastEventAt: prev?.lastEventAt ?? null, ...a}` 对应：
	// 传入 TokenHash 为空串时保留原 token_hash（token 只能通过 SetAccountToken 修改）。
	if a.TokenHash == "" {
		a.TokenHash = prev.TokenHash
	}
	if a.LastEventAt == nil {
		a.LastEventAt = prev.LastEventAt
	}
	r.accounts.set(a.AccountID, a)
	r.touchAccountMeta(a.AccountID, false)
	return nil
}

// touchAccountMeta 维护账号行 created_at / updated_at（不存在时补 created_at）。
func (r *MemoryRepository) touchAccountMeta(accountID string, isNew bool) {
	now := r.now()
	meta, ok := r.accountMeta[accountID]
	if !ok || isNew {
		meta.createdAt = now
	}
	meta.updatedAt = now
	r.accountMeta[accountID] = meta
}

func newAccountRow(accountID string) domain.AccountRow {
	return domain.AccountRow{
		AccountID: accountID, MaxGroups: 500, Status: domain.AccountActive,
	}
}

func (r *MemoryRepository) HeartbeatAccount(_ context.Context, accountID string, at time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if a, ok := r.accounts.get(accountID); ok {
		t := at
		a.LastHeartbeatAt = &t
		r.accounts.set(accountID, a)
		r.touchAccountMeta(accountID, false)
		return nil
	}
	a := newAccountRow(accountID)
	t := at
	a.LastHeartbeatAt = &t
	r.accounts.set(accountID, a)
	r.touchAccountMeta(accountID, true)
	return nil
}

func (r *MemoryRepository) ListGroupsByAccount(_ context.Context, accountID string) ([]int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := []int64{}
	r.policies.each(func(_ int64, p domain.GroupPolicy) bool {
		if p.AccountID == accountID && p.Enabled {
			out = append(out, p.ChatID)
		}
		return true
	})
	return out, nil
}

func (r *MemoryRepository) ListAccounts(_ context.Context) ([]domain.AccountRow, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]domain.AccountRow, 0, r.accounts.len())
	r.accounts.each(func(_ string, a domain.AccountRow) bool {
		out = append(out, a)
		return true
	})
	return out, nil
}

func (r *MemoryRepository) FindAccountByTokenHash(_ context.Context, tokenHash string) (*domain.AccountRow, error) {
	if tokenHash == "" {
		return nil, nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	var found *domain.AccountRow
	r.accounts.each(func(_ string, a domain.AccountRow) bool {
		if a.TokenHash == tokenHash {
			cp := a
			found = &cp
			return false
		}
		return true
	})
	return found, nil
}

func (r *MemoryRepository) SetAccountToken(_ context.Context, accountID, tokenHash string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if a, ok := r.accounts.get(accountID); ok {
		a.TokenHash = tokenHash
		r.accounts.set(accountID, a)
		r.touchAccountMeta(accountID, false)
		return nil
	}
	a := newAccountRow(accountID)
	a.TokenHash = tokenHash
	r.accounts.set(accountID, a)
	r.touchAccountMeta(accountID, true)
	return nil
}

func (r *MemoryRepository) TouchAccountEvent(_ context.Context, accountID string, at time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if a, ok := r.accounts.get(accountID); ok {
		t := at
		a.LastEventAt = &t
		r.accounts.set(accountID, a)
	}
	return nil
}

// ============================ tasks ============================

func cloneTask(t domain.TaskRecord) domain.TaskRecord {
	out := t
	out.Payload = domain.CloneMap(t.Payload)
	if t.DeadlineAt != nil {
		d := *t.DeadlineAt
		out.DeadlineAt = &d
	}
	return out
}

func payloadInt64(p map[string]any, key string) (int64, bool) {
	if p == nil {
		return 0, false
	}
	v, ok := p[key]
	if !ok {
		return 0, false
	}
	switch n := v.(type) {
	case int64:
		return n, true
	case int:
		return int64(n), true
	case int32:
		return int64(n), true
	case float64:
		return int64(n), true
	// 指针形态：outbound.go 把 cmdMsgId / askMsgId / sentMsgId 存为 *int64（nil = JSON null）。
	case *int64:
		if n != nil {
			return *n, true
		}
	case *int:
		if n != nil {
			return int64(*n), true
		}
	case *float64:
		if n != nil {
			return int64(*n), true
		}
	}
	return 0, false
}

func (r *MemoryRepository) SaveTask(_ context.Context, task domain.TaskRecord) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.tasks.set(task.TaskID, cloneTask(task))
	return nil
}

func (r *MemoryRepository) GetTask(_ context.Context, taskID string) (*domain.TaskRecord, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	t, ok := r.tasks.get(taskID)
	if !ok {
		return nil, nil
	}
	cp := cloneTask(t)
	return &cp, nil
}

func (r *MemoryRepository) PatchTask(_ context.Context, taskID string, patch domain.TaskPatch) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	t, ok := r.tasks.get(taskID)
	if !ok {
		return nil
	}
	if patch.State != nil {
		t.State = *patch.State
	}
	if patch.Payload != nil {
		merged := domain.CloneMap(t.Payload)
		if merged == nil {
			merged = map[string]any{}
		}
		for k, v := range patch.Payload {
			merged[k] = domain.CloneAny(v)
		}
		t.Payload = merged
	}
	if patch.SetDeadline {
		if patch.DeadlineAt != nil {
			d := *patch.DeadlineAt
			t.DeadlineAt = &d
		} else {
			t.DeadlineAt = nil
		}
	}
	r.tasks.set(taskID, t)
	return nil
}

func (r *MemoryRepository) FindWaitingTask(_ context.Context, chatID int64, cmdKind string) (*domain.TaskRecord, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var best *domain.TaskRecord
	var bestAt int64 = -1
	r.tasks.each(func(_ string, t domain.TaskRecord) bool {
		if t.ChatID != chatID || (t.State != domain.StateCmdPending && t.State != domain.StateWaitingBotReply) {
			return true
		}
		if cmd, _ := t.Payload["cmd"].(string); cmd != cmdKind {
			return true
		}
		at, _ := payloadInt64(t.Payload, "updatedAtMs")
		if at > bestAt {
			cp := cloneTask(t)
			best = &cp
			bestAt = at
		}
		return true
	})
	return best, nil
}

func (r *MemoryRepository) FindWaitingTaskByCmdMsg(_ context.Context, chatID, cmdMsgID int64) (*domain.TaskRecord, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var found *domain.TaskRecord
	r.tasks.each(func(_ string, t domain.TaskRecord) bool {
		if t.ChatID != chatID || (t.State != domain.StateCmdPending && t.State != domain.StateWaitingBotReply) {
			return true
		}
		if id, ok := payloadInt64(t.Payload, "cmdMsgId"); ok && id == cmdMsgID {
			cp := cloneTask(t)
			found = &cp
			return false
		}
		return true
	})
	return found, nil
}

func (r *MemoryRepository) FindLatestTaskInState(_ context.Context, chatID int64, state domain.TaskState) (*domain.TaskRecord, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var best *domain.TaskRecord
	var bestAt int64 = -1
	r.tasks.each(func(_ string, t domain.TaskRecord) bool {
		if t.ChatID != chatID || t.State != state {
			return true
		}
		at, _ := payloadInt64(t.Payload, "updatedAtMs")
		if at > bestAt {
			cp := cloneTask(t)
			best = &cp
			bestAt = at
		}
		return true
	})
	return best, nil
}

func (r *MemoryRepository) ListDueTasks(_ context.Context, now time.Time, limit int) ([]domain.TaskRecord, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := []domain.TaskRecord{}
	r.tasks.each(func(_ string, t domain.TaskRecord) bool {
		if t.DeadlineAt == nil {
			return true
		}
		if t.State == domain.StateReplied || t.State == domain.StateSkipped || t.State == domain.StateFailed || t.State == domain.StateHuman {
			return true
		}
		if !t.DeadlineAt.After(now) {
			out = append(out, cloneTask(t))
		}
		return true
	})
	if limit >= 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (r *MemoryRepository) ListTasksByState(_ context.Context, state domain.TaskState, limit int) ([]domain.TaskRecord, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := []domain.TaskRecord{}
	r.tasks.each(func(_ string, t domain.TaskRecord) bool {
		if t.State != state {
			return true
		}
		out = append(out, cloneTask(t))
		return len(out) < limit
	})
	return out, nil
}

func (r *MemoryRepository) ClaimTask(_ context.Context, taskID string, expectedState, nextState domain.TaskState) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	t, ok := r.tasks.get(taskID)
	if !ok || t.State != expectedState {
		return false, nil
	}
	t.State = nextState
	merged := domain.CloneMap(t.Payload)
	if merged == nil {
		merged = map[string]any{}
	}
	merged["updatedAtMs"] = r.now().UnixMilli()
	t.Payload = merged
	r.tasks.set(taskID, t)
	return true, nil
}

// ============================ outbound ============================

func (r *MemoryRepository) EnqueueOutbound(_ context.Context, rec domain.OutboundRecord) (bool, error) {
	r.mu.Lock()
	if _, exists := r.outbound.get(rec.IdempotencyKey); exists {
		r.mu.Unlock()
		return false, nil
	}
	now := r.now()
	cp := rec
	cp.Payload = domain.CloneMap(rec.Payload)
	if rec.SentMsgID != nil {
		s := *rec.SentMsgID
		cp.SentMsgID = &s
	}
	r.outboundSeq++
	r.outbound.set(rec.IdempotencyKey, &memoryOutbound{id: r.outboundSeq, rec: cp, nextRunAt: now, createdAt: now, updatedAt: now})
	listeners := append([]func(string){}, r.listeners...)
	adminListeners := append([]func(string, int64){}, r.adminListeners...)
	r.mu.Unlock()

	// 通知在锁外调用；回调 panic 不影响入队（对应 TS try/catch）。
	for _, fn := range listeners {
		notifyListener(fn, rec.AccountID)
	}
	for _, fn := range adminListeners {
		notifyAdminListener(fn, "outbound", rec.ChatID)
	}
	return true, nil
}

func notifyListener(fn func(string), accountID string) {
	defer func() { _ = recover() }()
	fn(accountID)
}

func notifyAdminListener(fn func(string, int64), kind string, chatID int64) {
	defer func() { _ = recover() }()
	fn(kind, chatID)
}

func (r *MemoryRepository) SubscribeOutboundEnqueued(listener func(accountID string)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.listeners = append(r.listeners, listener)
}

func (r *MemoryRepository) SubscribeAdminInvalidate(listener func(kind string, chatID int64)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.adminListeners = append(r.adminListeners, listener)
}

func (r *MemoryRepository) CountUnackedOutbound(_ context.Context, accountID string) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	r.outbound.each(func(_ string, row *memoryOutbound) bool {
		if row.rec.AccountID == accountID {
			switch row.rec.State {
			case domain.OutboundPending, domain.OutboundRetry, domain.OutboundDispatched:
				n++
			}
		}
		return true
	})
	return n, nil
}

// PullOutbound 同群 FIFO：该群有 DISPATCHED（未 ack）时整群跳过；否则只下发该群最早的一条待发消息。
func (r *MemoryRepository) PullOutbound(_ context.Context, accountID string, limit int, lease time.Duration) ([]domain.OutboundRecord, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	rows := make([]domain.OutboundRecord, 0, limit)
	blocked := map[int64]struct{}{}
	r.outbound.each(func(_ string, row *memoryOutbound) bool {
		if row.rec.AccountID == accountID && row.rec.State == domain.OutboundDispatched {
			blocked[row.rec.ChatID] = struct{}{}
		}
		return true
	})
	r.outbound.each(func(_ string, row *memoryOutbound) bool {
		if len(rows) >= limit {
			return false
		}
		if row.rec.AccountID != accountID {
			return true
		}
		if _, ok := blocked[row.rec.ChatID]; ok {
			return true
		}
		if (row.rec.State == domain.OutboundPending || row.rec.State == domain.OutboundRetry) && !row.nextRunAt.After(now) {
			row.rec.State = domain.OutboundDispatched
			row.leaseUntil = now.Add(lease)
			row.rec.Attempts++
			row.updatedAt = now
			blocked[row.rec.ChatID] = struct{}{}
			rows = append(rows, r.toOutbound(row))
		}
		return true
	})
	return rows, nil
}

func (r *MemoryRepository) toOutbound(row *memoryOutbound) domain.OutboundRecord {
	out := row.rec
	out.Payload = domain.CloneMap(row.rec.Payload)
	if row.rec.SentMsgID != nil {
		s := *row.rec.SentMsgID
		out.SentMsgID = &s
	}
	return out
}

func (r *MemoryRepository) AckOutbound(_ context.Context, idempotencyKey string, ack domain.OutboundAck) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	row, ok := r.outbound.get(idempotencyKey)
	if !ok {
		return nil
	}
	// 幂等：终态（SENT/FAILED/ABORTED）重复 ack 直接忽略。
	switch row.rec.State {
	case domain.OutboundSent, domain.OutboundFailed, domain.OutboundAborted:
		return nil
	}
	switch ack.Outcome {
	case domain.OutcomeSent:
		row.rec.State = domain.OutboundSent
		if ack.SentMsgID != nil {
			s := *ack.SentMsgID
			row.rec.SentMsgID = &s
		} else {
			row.rec.SentMsgID = nil
		}
		row.rec.LastError = ""
		row.leaseUntil = time.Time{}
	case domain.OutcomeRetry:
		if row.rec.Attempts >= row.rec.MaxAttempts {
			row.rec.State = domain.OutboundFailed
			if ack.Error != "" {
				row.rec.LastError = ack.Error
			} else {
				row.rec.LastError = "max_attempts"
			}
			row.leaseUntil = time.Time{}
		} else {
			row.rec.State = domain.OutboundRetry
			row.rec.LastError = ack.Error
			retryAfter := 1000
			if ack.RetryAfterMs != nil {
				retryAfter = *ack.RetryAfterMs
			}
			row.nextRunAt = r.now().Add(time.Duration(retryAfter) * time.Millisecond)
			row.leaseUntil = time.Time{}
		}
	default: // FAILED
		row.rec.State = domain.OutboundFailed
		row.rec.LastError = ack.Error
		row.leaseUntil = time.Time{}
	}
	row.updatedAt = r.now()
	return nil
}

func (r *MemoryRepository) GetOutbound(_ context.Context, idempotencyKey string) (*domain.OutboundRecord, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	row, ok := r.outbound.get(idempotencyKey)
	if !ok {
		return nil, nil
	}
	cp := r.toOutbound(row)
	return &cp, nil
}

func (r *MemoryRepository) ListOutboundByTask(_ context.Context, taskID string) ([]domain.OutboundRecord, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := []domain.OutboundRecord{}
	r.outbound.each(func(_ string, row *memoryOutbound) bool {
		if row.rec.TaskID == taskID {
			out = append(out, r.toOutbound(row))
		}
		return true
	})
	return out, nil
}

func (r *MemoryRepository) RequeueExpiredOutbound(_ context.Context, now time.Time) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	r.outbound.each(func(_ string, row *memoryOutbound) bool {
		if row.rec.State == domain.OutboundDispatched && !row.leaseUntil.IsZero() && !row.leaseUntil.After(now) {
			row.rec.State = domain.OutboundRetry
			row.leaseUntil = time.Time{}
			row.nextRunAt = now
			row.updatedAt = now
			n++
		}
		return true
	})
	return n, nil
}

// ============================ logs / tickets ============================

func (r *MemoryRepository) InsertLog(_ context.Context, log domain.MessageLogInput) error {
	r.mu.Lock()
	cp := log
	cp.ImageMeta = domain.CloneAny(log.ImageMeta)
	r.logSeq++
	r.logs = append(r.logs, memoryLog{id: r.logSeq, input: cp, createdAt: r.now()})
	adminListeners := append([]func(string, int64){}, r.adminListeners...)
	r.mu.Unlock()
	for _, fn := range adminListeners {
		notifyAdminListener(fn, "log", log.ChatID)
	}
	return nil
}

func (r *MemoryRepository) InsertTicket(_ context.Context, t domain.HumanTicketInput) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ticketSeq++
	r.tickets = append(r.tickets, &memoryTicket{ticketID: r.ticketSeq, input: t, createdAt: r.now()})
	return nil
}

func (r *MemoryRepository) ResolveTicketsByAnchor(_ context.Context, chatID, anchorMsgID int64, resolvedBy string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	for _, t := range r.tickets {
		if !t.resolved && t.input.ChatID == chatID && t.input.AnchorMsgID == anchorMsgID {
			t.resolved = true
			t.resolvedBy = resolvedBy
			n := now
			t.resolvedAt = &n
		}
	}
	return nil
}

// ============================ test helpers ============================

// Logs 返回已写入的消息日志（测试断言用；对应 TS getLogs）。
func (r *MemoryRepository) Logs() []domain.MessageLogInput {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]domain.MessageLogInput, 0, len(r.logs))
	for _, l := range r.logs {
		out = append(out, l.input)
	}
	return out
}

// MemoryTicket 工单（含解决状态）。
type MemoryTicket struct {
	Input      domain.HumanTicketInput
	Resolved   bool
	ResolvedBy string
	ResolvedAt *time.Time
}

// Tickets 返回已写入的工单（测试断言用；对应 TS getTickets）。
func (r *MemoryRepository) Tickets() []MemoryTicket {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]MemoryTicket, 0, len(r.tickets))
	for _, t := range r.tickets {
		var at *time.Time
		if t.resolvedAt != nil {
			n := *t.resolvedAt
			at = &n
		}
		out = append(out, MemoryTicket{Input: t.input, Resolved: t.resolved, ResolvedBy: t.resolvedBy, ResolvedAt: at})
	}
	return out
}

// ============================ ordered map ============================

// omap 保持插入顺序的 map（对应 JS Map 的迭代顺序）。
type omap[K comparable, V any] struct {
	m     map[K]V
	order []K
}

func newOmap[K comparable, V any]() *omap[K, V] {
	return &omap[K, V]{m: make(map[K]V)}
}

func (o *omap[K, V]) set(k K, v V) {
	if _, ok := o.m[k]; !ok {
		o.order = append(o.order, k)
	}
	o.m[k] = v
}

func (o *omap[K, V]) get(k K) (V, bool) {
	v, ok := o.m[k]
	return v, ok
}

func (o *omap[K, V]) len() int { return len(o.order) }

func (o *omap[K, V]) each(fn func(K, V) bool) {
	for _, k := range o.order {
		v, ok := o.m[k]
		if !ok {
			continue
		}
		if !fn(k, v) {
			return
		}
	}
}
