package repo

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"telegram-cs-go/internal/domain"
)

// PgRepository 的管理后台扩展方法（M5，docs/05 §5.4）。SQL 对应 sql/001_schema.sql … 007_log_msg_ts.sql。
// 注意：本机无 PostgreSQL，仅做编译/vet 验证；集成测试见 pg_integration_test.go（TEST_DATABASE_URL）。

const adminDefaultTenant = "default"

// ============================ 账号 ============================

func (r *PgRepository) CountAccountsByStatus(ctx context.Context) (map[string]int, error) {
	rows, err := r.maps(ctx, `SELECT status, count(*)::int AS n FROM tg_accounts GROUP BY status`)
	if err != nil {
		return nil, err
	}
	out := map[string]int{}
	for _, m := range rows {
		out[m.str("status")] = m.i("n")
	}
	return out, nil
}

// CreateAccount 新建账号：主键冲突（23505）返回 ErrConflict。
func (r *PgRepository) CreateAccount(ctx context.Context, row domain.AccountRow) error {
	maxGroups := row.MaxGroups
	if maxGroups <= 0 {
		maxGroups = 500
	}
	_, err := r.pool.Exec(ctx,
		`INSERT INTO tg_accounts (account_id, phone_masked, proxy_url, max_groups, status, flood_until, created_at, updated_at)
		 VALUES ($1, $2, $3, $4, $5, $6, NOW(), NOW())`,
		row.AccountID, row.PhoneMasked, row.ProxyURL, maxGroups, string(firstNonEmptyStatus(row.Status)), row.FloodUntil)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return ErrConflict
		}
		return err
	}
	return nil
}

// UpdateAccount 局部更新账号：不存在（RowsAffected=0）返回 ErrNotFound。
func (r *PgRepository) UpdateAccount(ctx context.Context, accountID string, patch domain.AccountPatch) (domain.AccountRow, error) {
	sets := []string{"updated_at = NOW()"}
	vals := []any{accountID}
	if patch.PhoneMasked != nil {
		vals = append(vals, *patch.PhoneMasked)
		sets = append(sets, fmt.Sprintf("phone_masked = $%d", len(vals)))
	}
	if patch.ProxyURL != nil {
		vals = append(vals, *patch.ProxyURL)
		sets = append(sets, fmt.Sprintf("proxy_url = $%d", len(vals)))
	}
	if patch.MaxGroups != nil {
		vals = append(vals, *patch.MaxGroups)
		sets = append(sets, fmt.Sprintf("max_groups = $%d", len(vals)))
	}
	if patch.Status != nil {
		vals = append(vals, string(*patch.Status))
		sets = append(sets, fmt.Sprintf("status = $%d", len(vals)))
	}
	tag, err := r.pool.Exec(ctx, `UPDATE tg_accounts SET `+strings.Join(sets, ", ")+` WHERE account_id = $1`, vals...)
	if err != nil {
		return domain.AccountRow{}, err
	}
	if tag.RowsAffected() == 0 {
		return domain.AccountRow{}, ErrNotFound
	}
	row, err := r.GetAccountRow(ctx, accountID)
	if err != nil {
		return domain.AccountRow{}, err
	}
	if row == nil {
		return domain.AccountRow{}, ErrNotFound
	}
	return row.AccountRow, nil
}

func rowToAccountAdmin(m rowMap) domain.AccountAdminRow {
	return domain.AccountAdminRow{
		AccountRow: rowToAccount(m),
		CreatedAt:  derefTime(m.timePtr("created_at")),
		UpdatedAt:  derefTime(m.timePtr("updated_at")),
	}
}

func (r *PgRepository) ListAccountRows(ctx context.Context) ([]domain.AccountAdminRow, error) {
	rows, err := r.maps(ctx, `SELECT * FROM tg_accounts ORDER BY account_id`)
	if err != nil {
		return nil, err
	}
	out := make([]domain.AccountAdminRow, 0, len(rows))
	for _, m := range rows {
		out = append(out, rowToAccountAdmin(m))
	}
	return out, nil
}

func (r *PgRepository) GetAccountRow(ctx context.Context, accountID string) (*domain.AccountAdminRow, error) {
	rows, err := r.maps(ctx, `SELECT * FROM tg_accounts WHERE account_id = $1`, accountID)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	row := rowToAccountAdmin(rows[0])
	return &row, nil
}

// ============================ 群策略 ============================

func rowToPolicyRow(m rowMap) domain.GroupPolicyRow {
	return domain.GroupPolicyRow{GroupPolicy: rowToPolicy(m), Title: m.str("title")}
}

// ListPolicies 群策略分页列表。有 q 时按 chat_id 精确/前缀或 title ILIKE 过滤；无 q 时走主键顺序。
func (r *PgRepository) ListPolicies(ctx context.Context, filter domain.PolicyFilter) ([]domain.GroupPolicyRow, int, error) {
	where := []string{"1=1"}
	args := []any{}
	q := strings.TrimSpace(filter.Q)
	if filter.AccountID != "" {
		args = append(args, filter.AccountID)
		where = append(where, fmt.Sprintf("account_id = $%d", len(args)))
	}
	if q != "" {
		args = append(args, escapeLike(q)+"%")
		qIdx := len(args)
		args = append(args, "%"+escapeLike(q)+"%")
		likeIdx := len(args)
		where = append(where, fmt.Sprintf("(chat_id::text LIKE $%d ESCAPE '\\' OR title ILIKE $%d ESCAPE '\\')", qIdx, likeIdx))
	}
	whereSQL := strings.Join(where, " AND ")

	var total int
	if err := r.pool.QueryRow(ctx, `SELECT count(*)::int FROM tg_groups WHERE `+whereSQL, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	if total == 0 {
		return []domain.GroupPolicyRow{}, 0, nil
	}

	limit := filter.Limit
	if limit <= 0 {
		limit = 50
	}
	offset := filter.Offset
	if offset < 0 {
		offset = 0
	}
	args = append(args, limit, offset)
	rows, err := r.maps(ctx,
		`SELECT * FROM tg_groups WHERE `+whereSQL+fmt.Sprintf(` ORDER BY chat_id ASC LIMIT $%d OFFSET $%d`, len(args)-1, len(args)),
		args...)
	if err != nil {
		return nil, 0, err
	}
	out := make([]domain.GroupPolicyRow, 0, len(rows))
	for _, m := range rows {
		out = append(out, rowToPolicyRow(m))
	}
	return out, total, nil
}

// escapeLike 转义 LIKE/ILIKE 模式中的通配符（\ % _），配合 ESCAPE '\'。
func escapeLike(s string) string {
	replacer := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return replacer.Replace(s)
}

func (r *PgRepository) PolicyExists(ctx context.Context, chatID int64) (bool, error) {
	var one int
	err := r.pool.QueryRow(ctx, `SELECT 1 FROM tg_groups WHERE chat_id = $1`, chatID).Scan(&one)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func (r *PgRepository) GetPolicyRow(ctx context.Context, chatID int64) (*domain.GroupPolicyRow, error) {
	rows, err := r.maps(ctx, `SELECT * FROM tg_groups WHERE chat_id = $1`, chatID)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	row := rowToPolicyRow(rows[0])
	return &row, nil
}

// SavePolicyRow 整行保存群策略（含 title）。
func (r *PgRepository) SavePolicyRow(ctx context.Context, row domain.GroupPolicyRow) error {
	p := row.GroupPolicy
	_, err := r.pool.Exec(ctx,
		`INSERT INTO tg_groups (chat_id, account_id, title, enabled, test_recognize, human_takeover, trigger_mode, keywords,
		   cooldown_sec, max_message_age_sec, handled_look_ahead, reply_without_quote, reply_delay_min_ms, reply_delay_max_ms,
		   reply_no_eid_enabled, reply_bot_abnormal_enabled, reply_blurry_enabled, support_accounts, query_bots, test_reply_from,
		   source_ask_bot, policy_version, updated_at)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8::jsonb,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18::jsonb,$19::jsonb,$20::jsonb,$21,$22,NOW())
		 ON CONFLICT (chat_id) DO UPDATE SET
		   account_id = EXCLUDED.account_id, title = EXCLUDED.title, enabled = EXCLUDED.enabled,
		   test_recognize = EXCLUDED.test_recognize, human_takeover = EXCLUDED.human_takeover,
		   trigger_mode = EXCLUDED.trigger_mode, keywords = EXCLUDED.keywords, cooldown_sec = EXCLUDED.cooldown_sec,
		   max_message_age_sec = EXCLUDED.max_message_age_sec, handled_look_ahead = EXCLUDED.handled_look_ahead,
		   reply_without_quote = EXCLUDED.reply_without_quote, reply_delay_min_ms = EXCLUDED.reply_delay_min_ms,
		   reply_delay_max_ms = EXCLUDED.reply_delay_max_ms, reply_no_eid_enabled = EXCLUDED.reply_no_eid_enabled,
		   reply_bot_abnormal_enabled = EXCLUDED.reply_bot_abnormal_enabled, reply_blurry_enabled = EXCLUDED.reply_blurry_enabled,
		   support_accounts = EXCLUDED.support_accounts, query_bots = EXCLUDED.query_bots,
		   test_reply_from = EXCLUDED.test_reply_from, source_ask_bot = EXCLUDED.source_ask_bot,
		   policy_version = EXCLUDED.policy_version, updated_at = NOW()`,
		p.ChatID, p.AccountID, row.Title, p.Enabled, p.TestRecognize, p.HumanTakeover, p.TriggerMode,
		mustJSON(nonNilStrings(p.Keywords)),
		p.CooldownSec, p.MaxMessageAgeSec, p.HandledLookAhead, p.ReplyWithoutQuote, p.ReplyDelayMinMs, p.ReplyDelayMaxMs,
		p.ReplyNoEidEnabled, p.ReplyBotAbnormalEnabled, p.ReplyBlurryEnabled, mustJSON(nonNilStrings(p.SupportAccounts)),
		mustJSON(nonNilStrings(p.QueryBots)), mustJSON(nonNilStrings(p.TestReplyFrom)), p.SourceAskBot, p.PolicyVersion)
	return err
}

// ============================ 工单 ============================

func rowToTicket(m rowMap) domain.TicketRow {
	return domain.TicketRow{
		TicketID:    m.i64("ticket_id"),
		ChatID:      m.i64("chat_id"),
		ChatTitle:   m.str("chat_title"),
		AnchorMsgID: m.i64("anchor_msg_id"),
		TaskID:      m.str("task_id"),
		SenderName:  m.str("sender_name"),
		Number:      m.str("number"),
		Reason:      m.str("reason"),
		Detail:      m.str("detail"),
		Resolved:    m.bool("resolved"),
		ResolvedBy:  m.str("resolved_by"),
		CreatedAt:   derefTime(m.timePtr("created_at")),
		ResolvedAt:  m.timePtr("resolved_at"),
	}
}

// ListTickets 工单分页列表：走 idx_tg_human_tickets_resolved (resolved, created_at DESC)。
func (r *PgRepository) ListTickets(ctx context.Context, filter domain.TicketFilter) ([]domain.TicketRow, int, error) {
	where := []string{"1=1"}
	args := []any{}
	if filter.Resolved != nil {
		args = append(args, *filter.Resolved)
		where = append(where, fmt.Sprintf("resolved = $%d", len(args)))
	}
	if filter.ChatID != nil {
		args = append(args, *filter.ChatID)
		where = append(where, fmt.Sprintf("chat_id = $%d", len(args)))
	}
	if reason := strings.TrimSpace(filter.Reason); reason != "" {
		args = append(args, "%"+escapeLike(reason)+"%")
		where = append(where, fmt.Sprintf("reason ILIKE $%d ESCAPE '\\'", len(args)))
	}
	whereSQL := strings.Join(where, " AND ")

	var total int
	if err := r.pool.QueryRow(ctx, `SELECT count(*)::int FROM tg_human_tickets WHERE `+whereSQL, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	if total == 0 {
		return []domain.TicketRow{}, 0, nil
	}
	limit := filter.Limit
	if limit <= 0 {
		limit = 20
	}
	offset := filter.Offset
	if offset < 0 {
		offset = 0
	}
	args = append(args, limit, offset)
	rows, err := r.maps(ctx,
		`SELECT ticket_id, chat_id, chat_title, anchor_msg_id, task_id, sender_name, number, reason, detail,
		        resolved, resolved_by, created_at, resolved_at
		 FROM tg_human_tickets WHERE `+whereSQL+
			fmt.Sprintf(` ORDER BY created_at DESC, ticket_id DESC LIMIT $%d OFFSET $%d`, len(args)-1, len(args)),
		args...)
	if err != nil {
		return nil, 0, err
	}
	out := make([]domain.TicketRow, 0, len(rows))
	for _, m := range rows {
		out = append(out, rowToTicket(m))
	}
	return out, total, nil
}

// ResolveTicket 按 ticket_id 标记已解决（幂等：已解决不改写 resolved_by / resolved_at）。
// 返回值 changed 表示本次是否真正变更；工单不存在返回 ErrNotFound。
func (r *PgRepository) ResolveTicket(ctx context.Context, ticketID int64, resolvedBy string, at time.Time) (bool, error) {
	var id int64
	err := r.pool.QueryRow(ctx,
		`UPDATE tg_human_tickets SET resolved = TRUE, resolved_by = $2, resolved_at = $3
		 WHERE ticket_id = $1 AND resolved = FALSE
		 RETURNING ticket_id`,
		ticketID, resolvedBy, at).Scan(&id)
	if err == nil {
		return true, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return false, err
	}
	// 未更新：已解决（幂等 → changed=false）或不存在（→ ErrNotFound）。
	var exists int64
	err = r.pool.QueryRow(ctx, `SELECT ticket_id FROM tg_human_tickets WHERE ticket_id = $1`, ticketID).Scan(&exists)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, ErrNotFound
	}
	if err != nil {
		return false, err
	}
	return false, nil
}

// ============================ 日志 ============================

func rowToLog(m rowMap) domain.LogRow {
	return domain.LogRow{
		ID:            m.i64("id"),
		TaskID:        m.str("task_id"),
		ChatID:        m.i64("chat_id"),
		AccountID:     m.str("account_id"),
		UserID:        m.i64("user_id"),
		BatchID:       m.str("batch_id"),
		AnchorMsgID:   m.i64("anchor_msg_id"),
		FromBot:       m.bool("from_bot"),
		TierUsed:      m.str("tier_used"),
		UserText:      m.str("user_text"),
		ImageMeta:     m.anyVal("image_meta"),
		CommandSent:   m.str("command_sent"),
		BotReplyText:  m.str("bot_reply_text"),
		FinalReply:    m.str("final_reply"),
		ModelUsed:     m.str("model_used"),
		PromptVersion: m.str("prompt_version"),
		AiRawJSON:     m.str("ai_raw_json"),
		LatencyMs:     m.i("latency_ms"),
		Status:        domain.LogStatus(m.str("status")),
		Reason:        m.str("reason"),
		MsgTsMs:       m.i64("msg_ts_ms"),
		CreatedAt:     derefTime(m.timePtr("created_at")),
	}
}

// ListLogs 消息日志分页列表：带 from/to 时走 tg_message_logs (created_at DESC) 分区裁剪。
func (r *PgRepository) ListLogs(ctx context.Context, filter domain.LogFilter) ([]domain.LogRow, int, error) {
	where := []string{"1=1"}
	args := []any{}
	if filter.ChatID != nil {
		args = append(args, *filter.ChatID)
		where = append(where, fmt.Sprintf("chat_id = $%d", len(args)))
	}
	if filter.AccountID != "" {
		args = append(args, filter.AccountID)
		where = append(where, fmt.Sprintf("account_id = $%d", len(args)))
	}
	if filter.Status != "" {
		args = append(args, filter.Status)
		where = append(where, fmt.Sprintf("status = $%d", len(args)))
	}
	if reason := strings.TrimSpace(filter.Reason); reason != "" {
		args = append(args, "%"+escapeLike(reason)+"%")
		where = append(where, fmt.Sprintf("reason ILIKE $%d ESCAPE '\\'", len(args)))
	}
	if filter.AnchorMsgID != nil {
		args = append(args, *filter.AnchorMsgID)
		where = append(where, fmt.Sprintf("anchor_msg_id = $%d", len(args)))
	}
	if filter.From != nil {
		args = append(args, *filter.From)
		where = append(where, fmt.Sprintf("created_at >= $%d", len(args)))
	}
	if filter.To != nil {
		args = append(args, *filter.To)
		where = append(where, fmt.Sprintf("created_at <= $%d", len(args)))
	}
	whereSQL := strings.Join(where, " AND ")

	var total int
	if err := r.pool.QueryRow(ctx, `SELECT count(*)::int FROM tg_message_logs WHERE `+whereSQL, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	if total == 0 {
		return []domain.LogRow{}, 0, nil
	}
	limit := filter.Limit
	if limit <= 0 {
		limit = 50
	}
	offset := filter.Offset
	if offset < 0 {
		offset = 0
	}
	args = append(args, limit, offset)
	rows, err := r.maps(ctx,
		`SELECT id, task_id, chat_id, account_id, user_id, batch_id, anchor_msg_id, from_bot, tier_used, user_text,
		        image_meta, command_sent, bot_reply_text, final_reply, model_used, prompt_version, ai_raw_json,
		        latency_ms, status, reason, msg_ts_ms, created_at
		 FROM tg_message_logs WHERE `+whereSQL+
			fmt.Sprintf(` ORDER BY created_at DESC, id DESC LIMIT $%d OFFSET $%d`, len(args)-1, len(args)),
		args...)
	if err != nil {
		return nil, 0, err
	}
	out := make([]domain.LogRow, 0, len(rows))
	for _, m := range rows {
		out = append(out, rowToLog(m))
	}
	return out, total, nil
}

// ============================ 下行 ============================

func rowToOutboundAdmin(m rowMap) domain.OutboundAdminRow {
	action := domain.OutboundActionType(m.str("action_type"))
	if action == "" {
		action = domain.OutboundSendReply
	}
	state := domain.OutboundState(m.str("state"))
	if state == "" {
		state = domain.OutboundPending
	}
	var sent *int64
	if v, ok := m["sent_msg_id"]; ok && v != nil {
		id := m.i64("sent_msg_id")
		sent = &id
	}
	return domain.OutboundAdminRow{
		ID:             m.i64("id"),
		TaskID:         m.str("task_id"),
		IdempotencyKey: m.str("idempotency_key"),
		AccountID:      m.str("account_id"),
		ChatID:         m.i64("chat_id"),
		TopicRootID:    m.i64("topic_root_id"),
		ReplyToMsgID:   m.i64("reply_to_msg_id"),
		ActionType:     action,
		Payload:        m.mapAny("payload"),
		State:          state,
		Attempts:       m.i("attempts"),
		MaxAttempts:    m.i("max_attempts"),
		LeaseUntil:     m.timePtr("lease_until"),
		SentMsgID:      sent,
		LastError:      m.str("last_error"),
		NextRunAt:      derefTime(m.timePtr("next_run_at")),
		CreatedAt:      derefTime(m.timePtr("created_at")),
		UpdatedAt:      derefTime(m.timePtr("updated_at")),
	}
}

// ListOutbound 下行队列分页列表：按 updated_at DESC, id DESC；带 state 时走 idx_tg_outbound_state (state, updated_at DESC)。
func (r *PgRepository) ListOutbound(ctx context.Context, filter domain.OutboundFilter) ([]domain.OutboundAdminRow, int, error) {
	where := []string{"1=1"}
	args := []any{}
	if filter.State != "" {
		args = append(args, filter.State)
		where = append(where, fmt.Sprintf("state = $%d", len(args)))
	}
	if filter.AccountID != "" {
		args = append(args, filter.AccountID)
		where = append(where, fmt.Sprintf("account_id = $%d", len(args)))
	}
	if filter.ChatID != nil {
		args = append(args, *filter.ChatID)
		where = append(where, fmt.Sprintf("chat_id = $%d", len(args)))
	}
	whereSQL := strings.Join(where, " AND ")

	var total int
	if err := r.pool.QueryRow(ctx, `SELECT count(*)::int FROM tg_outbound_tasks WHERE `+whereSQL, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	if total == 0 {
		return []domain.OutboundAdminRow{}, 0, nil
	}
	limit := filter.Limit
	if limit <= 0 {
		limit = 50
	}
	offset := filter.Offset
	if offset < 0 {
		offset = 0
	}
	args = append(args, limit, offset)
	rows, err := r.maps(ctx,
		`SELECT id, task_id, idempotency_key, account_id, chat_id, topic_root_id, reply_to_msg_id, action_type, payload,
		        state, attempts, max_attempts, lease_until, sent_msg_id, last_error, next_run_at, created_at, updated_at
		 FROM tg_outbound_tasks WHERE `+whereSQL+
			fmt.Sprintf(` ORDER BY updated_at DESC, id DESC LIMIT $%d OFFSET $%d`, len(args)-1, len(args)),
		args...)
	if err != nil {
		return nil, 0, err
	}
	out := make([]domain.OutboundAdminRow, 0, len(rows))
	for _, m := range rows {
		out = append(out, rowToOutboundAdmin(m))
	}
	return out, total, nil
}

// RetryOutbound 重试/释放租约（条件更新，防并发）：
//   - FAILED → PENDING，attempts=0，next_run_at=now，清 last_error/lease_until
//   - DISPATCHED → lease_until = now-1s（由 RequeueExpiredOutbound 回收成 RETRY）
//
// 其它状态 → ErrInvalidState；不存在 → ErrNotFound。
func (r *PgRepository) RetryOutbound(ctx context.Context, key string, now time.Time) (string, error) {
	// 先取当前状态，决定走哪条条件更新。
	var state string
	err := r.pool.QueryRow(ctx, `SELECT state FROM tg_outbound_tasks WHERE idempotency_key = $1`, key).Scan(&state)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	switch domain.OutboundState(state) {
	case domain.OutboundFailed:
		tag, err := r.pool.Exec(ctx,
			`UPDATE tg_outbound_tasks
			 SET state = 'PENDING', attempts = 0, last_error = '', lease_until = NULL, next_run_at = $2, updated_at = NOW()
			 WHERE idempotency_key = $1 AND state = 'FAILED'`, key, now)
		if err != nil {
			return "", err
		}
		if tag.RowsAffected() == 0 {
			return "", ErrInvalidState // 并发下状态已变化
		}
		return string(domain.OutboundPending), nil
	case domain.OutboundDispatched:
		tag, err := r.pool.Exec(ctx,
			`UPDATE tg_outbound_tasks
			 SET lease_until = $2, updated_at = NOW()
			 WHERE idempotency_key = $1 AND state = 'DISPATCHED'`, key, now.Add(-time.Second))
		if err != nil {
			return "", err
		}
		if tag.RowsAffected() == 0 {
			return "", ErrInvalidState
		}
		return string(domain.OutboundDispatched), nil
	default:
		return "", ErrInvalidState
	}
}

func (r *PgRepository) CountOutboundByState(ctx context.Context) (map[string]int, error) {
	rows, err := r.maps(ctx, `SELECT state, count(*)::int AS n FROM tg_outbound_tasks GROUP BY state`)
	if err != nil {
		return nil, err
	}
	out := map[string]int{}
	for _, m := range rows {
		out[m.str("state")] = m.i("n")
	}
	return out, nil
}

func (r *PgRepository) CountOpenTickets(ctx context.Context) (int, error) {
	var n int
	err := r.pool.QueryRow(ctx, `SELECT count(*)::int FROM tg_human_tickets WHERE resolved = FALSE`).Scan(&n)
	return n, err
}

func (r *PgRepository) LogStatusCountsSince(ctx context.Context, since time.Time) (map[string]int, error) {
	rows, err := r.maps(ctx,
		`SELECT status, count(*)::int AS n FROM tg_message_logs WHERE created_at >= $1 GROUP BY status`, since)
	if err != nil {
		return nil, err
	}
	out := map[string]int{}
	for _, m := range rows {
		out[m.str("status")] = m.i("n")
	}
	return out, nil
}

// ============================ 审计 ============================

// ListAuditPage 审计分页（id DESC）：走 idx_tg_settings_audit_tenant (tenant_id, id DESC)。
func (r *PgRepository) ListAuditPage(ctx context.Context, tenantID, action string, limit, offset int) ([]domain.SettingsAuditEntry, int, error) {
	if tenantID == "" {
		tenantID = adminDefaultTenant
	}
	where := "tenant_id = $1"
	args := []any{tenantID}
	if action != "" {
		args = append(args, action)
		where += fmt.Sprintf(" AND action = $%d", len(args))
	}
	var total int
	if err := r.pool.QueryRow(ctx, `SELECT count(*)::int FROM tg_settings_audit WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	if total == 0 {
		return []domain.SettingsAuditEntry{}, 0, nil
	}
	if limit <= 0 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	args = append(args, limit, offset)
	rows, err := r.maps(ctx,
		`SELECT id, tenant_id, action, detail, actor, created_at FROM tg_settings_audit WHERE `+where+
			fmt.Sprintf(` ORDER BY id DESC LIMIT $%d OFFSET $%d`, len(args)-1, len(args)),
		args...)
	if err != nil {
		return nil, 0, err
	}
	out := make([]domain.SettingsAuditEntry, 0, len(rows))
	for _, m := range rows {
		out = append(out, domain.SettingsAuditEntry{
			ID:        m.i64("id"),
			TenantID:  m.str("tenant_id"),
			Action:    m.str("action"),
			Detail:    m.anyVal("detail"),
			Actor:     m.str("actor"),
			CreatedAt: derefTime(m.timePtr("created_at")),
		})
	}
	return out, total, nil
}

// ============================ 模板 ============================

// ListTemplateOverrides 读 tg_reply_templates chat_id=0 的全部行（全局默认覆盖）。
// 表结构没有 updated_by 列（见 sql/001_schema.sql），UpdatedBy 返回空串。
func (r *PgRepository) ListTemplateOverrides(ctx context.Context) ([]domain.TemplateOverride, error) {
	rows, err := r.maps(ctx,
		`SELECT template_key, text, updated_at FROM tg_reply_templates WHERE chat_id = 0 ORDER BY template_key`)
	if err != nil {
		return nil, err
	}
	out := make([]domain.TemplateOverride, 0, len(rows))
	for _, m := range rows {
		out = append(out, domain.TemplateOverride{
			Key:       m.str("template_key"),
			Text:      m.str("text"),
			UpdatedAt: derefTime(m.timePtr("updated_at")),
		})
	}
	return out, nil
}
