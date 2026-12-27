package repo

import (
	"context"
	"sort"
	"strings"
	"time"

	"telegram-cs-go/internal/domain"
)

// 内存仓储的管理后台扩展方法（M5，docs/05 §5.4）；语义与 PgRepository 对应方法一致。

// ============================ 账号 ============================

func (r *MemoryRepository) CountAccountsByStatus(_ context.Context) (map[string]int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := map[string]int{}
	r.accounts.each(func(_ string, a domain.AccountRow) bool {
		out[string(a.Status)]++
		return true
	})
	return out, nil
}

func (r *MemoryRepository) CreateAccount(_ context.Context, row domain.AccountRow) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.accounts.get(row.AccountID); exists {
		return ErrConflict
	}
	now := r.now()
	if row.MaxGroups <= 0 {
		row.MaxGroups = 500
	}
	if row.Status == "" {
		row.Status = domain.AccountActive
	}
	row.TokenHash = ""
	row.LastEventAt = nil
	r.accounts.set(row.AccountID, row)
	r.accountMeta[row.AccountID] = accountTimes{createdAt: now, updatedAt: now}
	return nil
}

func (r *MemoryRepository) UpdateAccount(_ context.Context, accountID string, patch domain.AccountPatch) (domain.AccountRow, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	a, ok := r.accounts.get(accountID)
	if !ok {
		return domain.AccountRow{}, ErrNotFound
	}
	if patch.PhoneMasked != nil {
		a.PhoneMasked = *patch.PhoneMasked
	}
	if patch.ProxyURL != nil {
		a.ProxyURL = *patch.ProxyURL
	}
	if patch.MaxGroups != nil {
		a.MaxGroups = *patch.MaxGroups
	}
	if patch.Status != nil {
		a.Status = *patch.Status
	}
	r.accounts.set(accountID, a)
	meta := r.accountMeta[accountID]
	meta.updatedAt = r.now()
	r.accountMeta[accountID] = meta
	return a, nil
}

func (r *MemoryRepository) ListAccountRows(_ context.Context) ([]domain.AccountAdminRow, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]domain.AccountAdminRow, 0, r.accounts.len())
	r.accounts.each(func(_ string, a domain.AccountRow) bool {
		meta := r.accountMeta[a.AccountID]
		out = append(out, domain.AccountAdminRow{AccountRow: a, CreatedAt: meta.createdAt, UpdatedAt: meta.updatedAt})
		return true
	})
	sort.Slice(out, func(i, j int) bool { return out[i].AccountID < out[j].AccountID })
	return out, nil
}

func (r *MemoryRepository) GetAccountRow(_ context.Context, accountID string) (*domain.AccountAdminRow, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	a, ok := r.accounts.get(accountID)
	if !ok {
		return nil, nil
	}
	meta := r.accountMeta[accountID]
	return &domain.AccountAdminRow{AccountRow: a, CreatedAt: meta.createdAt, UpdatedAt: meta.updatedAt}, nil
}

// ============================ 群策略 ============================

func (r *MemoryRepository) policyRow(chatID int64, p domain.GroupPolicy) domain.GroupPolicyRow {
	return domain.GroupPolicyRow{GroupPolicy: clonePolicy(p), Title: r.policyTitle[chatID]}
}

func (r *MemoryRepository) ListPolicies(_ context.Context, filter domain.PolicyFilter) ([]domain.GroupPolicyRow, int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	q := strings.ToLower(strings.TrimSpace(filter.Q))
	chatPrefix := strings.TrimSpace(filter.Q)
	matched := make([]domain.GroupPolicyRow, 0)
	r.policies.each(func(_ int64, p domain.GroupPolicy) bool {
		if filter.AccountID != "" && p.AccountID != filter.AccountID {
			return true
		}
		if q != "" {
			chatStr := itoa64(p.ChatID)
			title := strings.ToLower(r.policyTitle[p.ChatID])
			if !strings.HasPrefix(chatStr, chatPrefix) && !strings.Contains(title, q) {
				return true
			}
		}
		matched = append(matched, r.policyRow(p.ChatID, p))
		return true
	})
	sort.Slice(matched, func(i, j int) bool { return matched[i].ChatID < matched[j].ChatID })
	total := len(matched)
	matched = slicePage(matched, filter.Limit, filter.Offset)
	return matched, total, nil
}

func (r *MemoryRepository) PolicyExists(_ context.Context, chatID int64) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := r.policies.get(chatID)
	return ok, nil
}

func (r *MemoryRepository) GetPolicyRow(_ context.Context, chatID int64) (*domain.GroupPolicyRow, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	p, ok := r.policies.get(chatID)
	if !ok {
		return nil, nil
	}
	row := r.policyRow(chatID, p)
	return &row, nil
}

func (r *MemoryRepository) SavePolicyRow(_ context.Context, row domain.GroupPolicyRow) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.policies.set(row.ChatID, clonePolicy(row.GroupPolicy))
	r.policyTitle[row.ChatID] = row.Title
	return nil
}

// ============================ 工单 ============================

func (r *MemoryRepository) ListTickets(_ context.Context, filter domain.TicketFilter) ([]domain.TicketRow, int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	reason := strings.ToLower(strings.TrimSpace(filter.Reason))
	matched := make([]domain.TicketRow, 0, len(r.tickets))
	for _, t := range r.tickets {
		if filter.Resolved != nil && t.resolved != *filter.Resolved {
			continue
		}
		if filter.ChatID != nil && t.input.ChatID != *filter.ChatID {
			continue
		}
		if reason != "" && !strings.Contains(strings.ToLower(t.input.Reason), reason) {
			continue
		}
		row := domain.TicketRow{
			TicketID:    t.ticketID,
			ChatID:      t.input.ChatID,
			ChatTitle:   t.input.ChatTitle,
			AnchorMsgID: t.input.AnchorMsgID,
			TaskID:      t.input.TaskID,
			SenderName:  t.input.SenderName,
			Number:      t.input.Number,
			Reason:      t.input.Reason,
			Detail:      t.input.Detail,
			Resolved:    t.resolved,
			ResolvedBy:  t.resolvedBy,
			CreatedAt:   t.createdAt,
		}
		if t.resolvedAt != nil {
			at := *t.resolvedAt
			row.ResolvedAt = &at
		}
		matched = append(matched, row)
	}
	sort.SliceStable(matched, func(i, j int) bool {
		if !matched[i].CreatedAt.Equal(matched[j].CreatedAt) {
			return matched[i].CreatedAt.After(matched[j].CreatedAt)
		}
		return matched[i].TicketID > matched[j].TicketID
	})
	total := len(matched)
	matched = slicePage(matched, filter.Limit, filter.Offset)
	return matched, total, nil
}

func (r *MemoryRepository) ResolveTicket(_ context.Context, ticketID int64, resolvedBy string, at time.Time) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, t := range r.tickets {
		if t.ticketID != ticketID {
			continue
		}
		if t.resolved {
			return false, nil // 已解决：幂等，不改写 resolved_by / resolved_at
		}
		t.resolved = true
		t.resolvedBy = resolvedBy
		n := at
		t.resolvedAt = &n
		return true, nil
	}
	return false, ErrNotFound
}

// ============================ 日志 ============================

func (r *MemoryRepository) ListLogs(_ context.Context, filter domain.LogFilter) ([]domain.LogRow, int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	reason := strings.ToLower(strings.TrimSpace(filter.Reason))
	matched := make([]domain.LogRow, 0, len(r.logs))
	for _, l := range r.logs {
		in := l.input
		if filter.ChatID != nil && in.ChatID != *filter.ChatID {
			continue
		}
		if filter.AccountID != "" && in.AccountID != filter.AccountID {
			continue
		}
		if filter.Status != "" && string(in.Status) != filter.Status {
			continue
		}
		if reason != "" && !strings.Contains(strings.ToLower(in.Reason), reason) {
			continue
		}
		if filter.AnchorMsgID != nil && in.AnchorMsgID != *filter.AnchorMsgID {
			continue
		}
		if filter.From != nil && l.createdAt.Before(*filter.From) {
			continue
		}
		if filter.To != nil && l.createdAt.After(*filter.To) {
			continue
		}
		matched = append(matched, domain.LogRow{
			ID:            l.id,
			TaskID:        in.TaskID,
			ChatID:        in.ChatID,
			AccountID:     in.AccountID,
			UserID:        in.UserID,
			BatchID:       in.BatchID,
			AnchorMsgID:   in.AnchorMsgID,
			FromBot:       in.FromBot,
			TierUsed:      in.TierUsed,
			UserText:      in.UserText,
			ImageMeta:     domain.CloneAny(in.ImageMeta),
			CommandSent:   in.CommandSent,
			BotReplyText:  in.BotReplyText,
			FinalReply:    in.FinalReply,
			ModelUsed:     in.ModelUsed,
			PromptVersion: in.PromptVersion,
			AiRawJSON:     in.AiRawJSON,
			LatencyMs:     in.LatencyMs,
			Status:        in.Status,
			Reason:        in.Reason,
			MsgTsMs:       in.MsgTsMs,
			CreatedAt:     l.createdAt,
		})
	}
	sort.SliceStable(matched, func(i, j int) bool {
		if !matched[i].CreatedAt.Equal(matched[j].CreatedAt) {
			return matched[i].CreatedAt.After(matched[j].CreatedAt)
		}
		return matched[i].ID > matched[j].ID
	})
	total := len(matched)
	matched = slicePage(matched, filter.Limit, filter.Offset)
	return matched, total, nil
}

// ============================ 下行 ============================

func (r *MemoryRepository) toOutboundAdminRow(row *memoryOutbound) domain.OutboundAdminRow {
	out := domain.OutboundAdminRow{
		ID:             row.id,
		TaskID:         row.rec.TaskID,
		IdempotencyKey: row.rec.IdempotencyKey,
		AccountID:      row.rec.AccountID,
		ChatID:         row.rec.ChatID,
		TopicRootID:    row.rec.TopicRootID,
		ReplyToMsgID:   row.rec.ReplyToMsgID,
		ActionType:     row.rec.ActionType,
		Payload:        domain.CloneMap(row.rec.Payload),
		State:          row.rec.State,
		Attempts:       row.rec.Attempts,
		MaxAttempts:    row.rec.MaxAttempts,
		LastError:      row.rec.LastError,
		NextRunAt:      row.nextRunAt,
		CreatedAt:      row.createdAt,
		UpdatedAt:      row.updatedAt,
	}
	if !row.leaseUntil.IsZero() {
		t := row.leaseUntil
		out.LeaseUntil = &t
	}
	if row.rec.SentMsgID != nil {
		s := *row.rec.SentMsgID
		out.SentMsgID = &s
	}
	return out
}

func (r *MemoryRepository) ListOutbound(_ context.Context, filter domain.OutboundFilter) ([]domain.OutboundAdminRow, int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	matched := make([]domain.OutboundAdminRow, 0, r.outbound.len())
	r.outbound.each(func(_ string, row *memoryOutbound) bool {
		if filter.State != "" && string(row.rec.State) != filter.State {
			return true
		}
		if filter.AccountID != "" && row.rec.AccountID != filter.AccountID {
			return true
		}
		if filter.ChatID != nil && row.rec.ChatID != *filter.ChatID {
			return true
		}
		matched = append(matched, r.toOutboundAdminRow(row))
		return true
	})
	sort.SliceStable(matched, func(i, j int) bool {
		if !matched[i].UpdatedAt.Equal(matched[j].UpdatedAt) {
			return matched[i].UpdatedAt.After(matched[j].UpdatedAt)
		}
		return matched[i].ID > matched[j].ID
	})
	total := len(matched)
	matched = slicePage(matched, filter.Limit, filter.Offset)
	return matched, total, nil
}

func (r *MemoryRepository) RetryOutbound(_ context.Context, key string, now time.Time) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	row, ok := r.outbound.get(key)
	if !ok {
		return "", ErrNotFound
	}
	switch row.rec.State {
	case domain.OutboundFailed:
		row.rec.State = domain.OutboundPending
		row.rec.Attempts = 0
		row.rec.LastError = ""
		row.leaseUntil = time.Time{}
		row.nextRunAt = now
		row.updatedAt = now
		return string(domain.OutboundPending), nil
	case domain.OutboundDispatched:
		// 释放租约：置为过期，由 RequeueExpiredOutbound 回收成 RETRY。
		row.leaseUntil = now.Add(-time.Second)
		row.updatedAt = now
		return string(domain.OutboundDispatched), nil
	default:
		return "", ErrInvalidState
	}
}

func (r *MemoryRepository) CountOutboundByState(_ context.Context) (map[string]int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := map[string]int{}
	r.outbound.each(func(_ string, row *memoryOutbound) bool {
		out[string(row.rec.State)]++
		return true
	})
	return out, nil
}

func (r *MemoryRepository) CountOpenTickets(_ context.Context) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, t := range r.tickets {
		if !t.resolved {
			n++
		}
	}
	return n, nil
}

func (r *MemoryRepository) LogStatusCountsSince(_ context.Context, since time.Time) (map[string]int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := map[string]int{}
	for _, l := range r.logs {
		if !l.createdAt.Before(since) {
			out[string(l.input.Status)]++
		}
	}
	return out, nil
}

// ============================ 审计 ============================

func (r *MemoryRepository) ListAuditPage(_ context.Context, tenantID, action string, limit, offset int) ([]domain.SettingsAuditEntry, int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	matched := make([]domain.SettingsAuditEntry, 0, len(r.audit))
	for i := len(r.audit) - 1; i >= 0; i-- { // id DESC
		a := r.audit[i]
		if a.TenantID != tenantID {
			continue
		}
		if action != "" && a.Action != action {
			continue
		}
		matched = append(matched, domain.SettingsAuditEntry{ID: a.ID, TenantID: a.TenantID, Action: a.Action, Detail: domain.CloneAny(a.Detail), Actor: a.Actor, CreatedAt: a.CreatedAt})
	}
	total := len(matched)
	matched = slicePage(matched, limit, offset)
	return matched, total, nil
}

// ============================ 模板 ============================

func (r *MemoryRepository) ListTemplateOverrides(_ context.Context) ([]domain.TemplateOverride, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]domain.TemplateOverride, 0, len(r.templateOverrides))
	for _, o := range r.templateOverrides {
		out = append(out, o)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out, nil
}

// ============================ helpers ============================

// slicePage 按 limit/offset 切片；limit <= 0 表示不限制条数。
func slicePage[T any](items []T, limit, offset int) []T {
	if offset < 0 {
		offset = 0
	}
	if offset >= len(items) {
		return []T{}
	}
	items = items[offset:]
	if limit > 0 && len(items) > limit {
		items = items[:limit]
	}
	return items
}

func itoa64(n int64) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
