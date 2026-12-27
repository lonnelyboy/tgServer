package repo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"telegram-cs-go/internal/core"
	"telegram-cs-go/internal/domain"
)

// PgRepository PostgreSQL 16 实现（生产默认，对应 TS src/repository/pg.ts）。
// SQL 对应 sql/001_schema.sql … 005_gateway.sql；关键点：
//   - LoadSettings 一次拼出完整配置快照；变更走「写表 + tg_settings_version + 审计」。
//   - PullOutbound 用 FOR UPDATE SKIP LOCKED 做多实例安全抢占，同群 FIFO 用 NOT EXISTS 子查询。
//   - 任务 payload 用 JSONB 浅合并（payload || patch）。
type PgRepository struct {
	pool *pgxpool.Pool
	now  func() time.Time

	mu             sync.Mutex
	listeners      []func(accountID string)
	adminListeners []func(kind string, chatID int64)
}

// NewPg 连接 PostgreSQL 并 Ping 一次确认可用。
func NewPg(ctx context.Context, databaseURL string) (*PgRepository, error) {
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		return nil, err
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return &PgRepository{pool: pool, now: time.Now}, nil
}

// NewPgWithPool 复用已有连接池（测试/共享连接）。
func NewPgWithPool(pool *pgxpool.Pool) *PgRepository {
	return &PgRepository{pool: pool, now: time.Now}
}

// SetNow 替换仓库内使用的时钟（ClaimTask 的 updatedAtMs 用）；nil 恢复 time.Now。
func (r *PgRepository) SetNow(fn func() time.Time) {
	if fn == nil {
		fn = time.Now
	}
	r.now = fn
}

// Pool 暴露底层连接池（媒体存储等外围组件复用）。
func (r *PgRepository) Pool() *pgxpool.Pool { return r.pool }

// Close 关闭连接池。
func (r *PgRepository) Close() { r.pool.Close() }

// Ping 健康检查用。
func (r *PgRepository) Ping(ctx context.Context) error { return r.pool.Ping(ctx) }

func (r *PgRepository) notifyEnqueued(accountID string) {
	r.mu.Lock()
	listeners := append([]func(string){}, r.listeners...)
	r.mu.Unlock()
	for _, fn := range listeners {
		notifyListener(fn, accountID)
	}
}

func (r *PgRepository) SubscribeOutboundEnqueued(listener func(accountID string)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.listeners = append(r.listeners, listener)
}

func (r *PgRepository) SubscribeAdminInvalidate(listener func(kind string, chatID int64)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.adminListeners = append(r.adminListeners, listener)
}

func (r *PgRepository) notifyAdminInvalidate(kind string, chatID int64) {
	r.mu.Lock()
	listeners := append([]func(string, int64){}, r.adminListeners...)
	r.mu.Unlock()
	for _, fn := range listeners {
		notifyAdminListener(fn, kind, chatID)
	}
}

// ---------------- row helpers ----------------

type rowMap map[string]any

func readRowMaps(rows pgx.Rows) ([]rowMap, error) {
	fds := rows.FieldDescriptions()
	out := []rowMap{}
	for rows.Next() {
		vals, err := rows.Values()
		if err != nil {
			return nil, err
		}
		m := make(rowMap, len(fds))
		for i, fd := range fds {
			m[fd.Name] = vals[i]
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// maps 执行查询并把所有行读成「列名 → 值」映射（pgx 已解码为 Go 类型）。
func (r *PgRepository) maps(ctx context.Context, sql string, args ...any) ([]rowMap, error) {
	rows, err := r.pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return readRowMaps(rows)
}

func (m rowMap) str(k string) string {
	v, ok := m[k]
	if !ok || v == nil {
		return ""
	}
	switch s := v.(type) {
	case string:
		return s
	case []byte:
		return string(s)
	default:
		return fmt.Sprint(v)
	}
}

func (m rowMap) i64(k string) int64 {
	v, ok := m[k]
	if !ok || v == nil {
		return 0
	}
	switch n := v.(type) {
	case int64:
		return n
	case int32:
		return int64(n)
	case int:
		return int64(n)
	case float64:
		return int64(n)
	case float32:
		return int64(n)
	case string:
		x, _ := strconv.ParseInt(n, 10, 64)
		return x
	case []byte:
		x, _ := strconv.ParseInt(string(n), 10, 64)
		return x
	default:
		return 0
	}
}

func (m rowMap) i(k string) int { return int(m.i64(k)) }

func (m rowMap) f64(k string) float64 {
	v, ok := m[k]
	if !ok || v == nil {
		return 0
	}
	switch n := v.(type) {
	case float64:
		return n
	case float32:
		return float64(n)
	case int64:
		return float64(n)
	case int32:
		return float64(n)
	case int:
		return float64(n)
	case string:
		x, _ := strconv.ParseFloat(n, 64)
		return x
	case []byte:
		x, _ := strconv.ParseFloat(string(n), 64)
		return x
	default:
		return 0
	}
}

func (m rowMap) bool(k string) bool {
	v, ok := m[k]
	if !ok {
		return false
	}
	b, _ := v.(bool)
	return b
}

func (m rowMap) timePtr(k string) *time.Time {
	v, ok := m[k]
	if !ok || v == nil {
		return nil
	}
	switch t := v.(type) {
	case time.Time:
		tt := t
		return &tt
	case *time.Time:
		if t == nil {
			return nil
		}
		tt := *t
		return &tt
	default:
		return nil
	}
}

func (m rowMap) strings(k string) []string {
	v, ok := m[k]
	if !ok || v == nil {
		return []string{}
	}
	switch s := v.(type) {
	case []string:
		return append([]string(nil), s...)
	case []any:
		out := make([]string, 0, len(s))
		for _, e := range s {
			if str, ok := e.(string); ok {
				out = append(out, str)
			} else if e != nil {
				out = append(out, fmt.Sprint(e))
			}
		}
		return out
	case []byte:
		var out []string
		if err := json.Unmarshal(s, &out); err == nil {
			return out
		}
		return []string{}
	case string:
		var out []string
		if err := json.Unmarshal([]byte(s), &out); err == nil {
			return out
		}
		return []string{}
	default:
		return []string{}
	}
}

func (m rowMap) mapAny(k string) map[string]any {
	v, ok := m[k]
	if !ok || v == nil {
		return map[string]any{}
	}
	switch x := v.(type) {
	case map[string]any:
		return domain.CloneMap(x)
	case []byte:
		var out map[string]any
		if err := json.Unmarshal(x, &out); err == nil && out != nil {
			return out
		}
		return map[string]any{}
	case string:
		var out map[string]any
		if err := json.Unmarshal([]byte(x), &out); err == nil && out != nil {
			return out
		}
		return map[string]any{}
	default:
		return map[string]any{}
	}
}

func (m rowMap) anyVal(k string) any {
	v, ok := m[k]
	if !ok {
		return map[string]any{}
	}
	switch x := v.(type) {
	case []byte:
		var out any
		if err := json.Unmarshal(x, &out); err == nil {
			return out
		}
		return map[string]any{}
	case nil:
		return map[string]any{}
	default:
		return domain.CloneAny(x)
	}
}

func rowToPolicy(m rowMap) domain.GroupPolicy {
	return domain.GroupPolicy{
		TenantID:                "default",
		ChatID:                  m.i64("chat_id"),
		AccountID:               m.str("account_id"),
		Enabled:                 m.bool("enabled"),
		TestRecognize:           m.bool("test_recognize"),
		HumanTakeover:           m.bool("human_takeover"),
		TriggerMode:             firstNonEmpty(m.str("trigger_mode"), "all"),
		Keywords:                m.strings("keywords"),
		CooldownSec:             m.i("cooldown_sec"),
		MaxMessageAgeSec:        m.i("max_message_age_sec"),
		HandledLookAhead:        m.i("handled_look_ahead"),
		ReplyWithoutQuote:       m.bool("reply_without_quote"),
		ReplyDelayMinMs:         m.i("reply_delay_min_ms"),
		ReplyDelayMaxMs:         m.i("reply_delay_max_ms"),
		ReplyNoEidEnabled:       m.bool("reply_no_eid_enabled"),
		ReplyBotAbnormalEnabled: m.bool("reply_bot_abnormal_enabled"),
		ReplyBlurryEnabled:      m.bool("reply_blurry_enabled"),
		SupportAccounts:         m.strings("support_accounts"),
		QueryBots:               m.strings("query_bots"),
		TestReplyFrom:           m.strings("test_reply_from"),
		SourceAskBot:            firstNonEmpty(m.str("source_ask_bot"), "AtmPayAdminBot"),
		PolicyVersion:           m.i("policy_version"),
	}
}

func rowToTask(m rowMap) domain.TaskRecord {
	state := domain.TaskState(m.str("state"))
	if state == "" {
		state = domain.StateNew
	}
	return domain.TaskRecord{
		TaskID:      m.str("task_id"),
		BatchID:     m.str("batch_id"),
		TenantID:    "default",
		ChatID:      m.i64("chat_id"),
		AccountID:   m.str("account_id"),
		TopicRootID: m.i64("topic_root_id"),
		UserID:      m.i64("user_id"),
		AnchorMsgID: m.i64("anchor_msg_id"),
		FromBot:     m.bool("from_bot"),
		SkipSendCmd: m.bool("skip_send_cmd"),
		Source:      domain.Source(m.str("source")),
		State:       state,
		Payload:     m.mapAny("payload"),
		DeadlineAt:  m.timePtr("deadline_at"),
	}
}

func rowToOutbound(m rowMap) domain.OutboundRecord {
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
	return domain.OutboundRecord{
		TaskID:         m.str("task_id"),
		IdempotencyKey: m.str("idempotency_key"),
		TenantID:       "default",
		AccountID:      m.str("account_id"),
		ChatID:         m.i64("chat_id"),
		TopicRootID:    m.i64("topic_root_id"),
		ReplyToMsgID:   m.i64("reply_to_msg_id"),
		ActionType:     action,
		Payload:        m.mapAny("payload"),
		State:          state,
		Attempts:       m.i("attempts"),
		MaxAttempts:    m.i("max_attempts"),
		SentMsgID:      sent,
		LastError:      m.str("last_error"),
	}
}

func rowToAccount(m rowMap) domain.AccountRow {
	status := domain.AccountStatus(m.str("status"))
	if status == "" {
		status = domain.AccountActive
	}
	a := domain.AccountRow{
		AccountID:       m.str("account_id"),
		PhoneMasked:     m.str("phone_masked"),
		ProxyURL:        m.str("proxy_url"),
		MaxGroups:       m.i("max_groups"),
		Status:          status,
		FloodUntil:      m.timePtr("flood_until"),
		LastHeartbeatAt: m.timePtr("last_heartbeat_at"),
		TokenHash:       m.str("token_hash"),
		LastEventAt:     m.timePtr("last_event_at"),
	}
	return a
}

func firstNonEmpty(v, def string) string {
	if v != "" {
		return v
	}
	return def
}

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "{}"
	}
	return string(b)
}

// ============================ settings ============================

func (r *PgRepository) LoadSettings(ctx context.Context, tenantID string) (domain.SettingsData, error) {
	out := domain.SettingsData{
		Rates:     map[domain.RateScope]domain.RateSetting{},
		Fees:      map[domain.RateScope]domain.FeeSetting{},
		Templates: map[string]string{},
		VipGroups: []int64{},
	}

	rows, err := r.pool.Query(ctx, `SELECT version, updated_by, updated_at FROM tg_settings_version WHERE tenant_id = $1`, tenantID)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var version int
		var updatedBy string
		var updatedAt time.Time
		if err := rows.Scan(&version, &updatedBy, &updatedAt); err != nil {
			rows.Close()
			return out, err
		}
		out.Version, out.UpdatedBy, out.UpdatedAt = version, updatedBy, updatedAt
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return out, err
	}

	rows, err = r.pool.Query(ctx, `SELECT scope, rate, mode, updated_by, updated_at FROM tg_rate_settings WHERE tenant_id = $1`, tenantID)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var scope, mode, updatedBy string
		var rate float64
		var updatedAt time.Time
		if err := rows.Scan(&scope, &rate, &mode, &updatedBy, &updatedAt); err != nil {
			rows.Close()
			return out, err
		}
		sc := domain.RateScope(scope)
		out.Rates[sc] = domain.RateSetting{Scope: sc, Rate: rate, Mode: domain.RateMode(firstNonEmpty(mode, "MANUAL")), UpdatedBy: updatedBy, UpdatedAt: updatedAt}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return out, err
	}

	rows, err = r.pool.Query(ctx, `SELECT scope, collect_pct, payout_pct, updated_by, updated_at FROM tg_fee_settings WHERE tenant_id = $1`, tenantID)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var scope, updatedBy string
		var collect, payout float64
		var updatedAt time.Time
		if err := rows.Scan(&scope, &collect, &payout, &updatedBy, &updatedAt); err != nil {
			rows.Close()
			return out, err
		}
		sc := domain.RateScope(scope)
		out.Fees[sc] = domain.FeeSetting{Scope: sc, CollectPct: collect, PayoutPct: payout, UpdatedBy: updatedBy, UpdatedAt: updatedAt}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return out, err
	}

	vip, err := r.maps(ctx, `SELECT chat_id FROM tg_vip_groups WHERE tenant_id = $1 ORDER BY chat_id`, tenantID)
	if err != nil {
		return out, err
	}
	for _, m := range vip {
		out.VipGroups = append(out.VipGroups, m.i64("chat_id"))
	}

	groupRows, err := r.maps(ctx, `SELECT group_key, name, priority, enabled, active_reply_text, updated_by, updated_at FROM tg_keyword_groups WHERE tenant_id = $1 ORDER BY priority DESC, group_key`, tenantID)
	if err != nil {
		return out, err
	}
	kwRows, err := r.maps(ctx, `SELECT group_key, keyword FROM tg_keyword_rules WHERE tenant_id = $1 AND enabled = TRUE ORDER BY id`, tenantID)
	if err != nil {
		return out, err
	}
	presetRows, err := r.maps(ctx, `SELECT group_key, label, text, sort FROM tg_reply_presets WHERE tenant_id = $1 ORDER BY group_key, sort, id`, tenantID)
	if err != nil {
		return out, err
	}
	out.KeywordGroups = make([]domain.KeywordGroupSetting, 0, len(groupRows))
	for _, g := range groupRows {
		groupKey := g.str("group_key")
		kg := domain.KeywordGroupSetting{
			GroupKey:        groupKey,
			Name:            firstNonEmpty(g.str("name"), groupKey),
			Priority:        g.i("priority"),
			Enabled:         g.bool("enabled"),
			ActiveReplyText: g.str("active_reply_text"),
			Keywords:        []string{},
			Presets:         []domain.KeywordPreset{},
			UpdatedBy:       g.str("updated_by"),
			UpdatedAt:       derefTime(g.timePtr("updated_at")),
		}
		for _, k := range kwRows {
			if k.str("group_key") == groupKey {
				kg.Keywords = append(kg.Keywords, k.str("keyword"))
			}
		}
		for _, p := range presetRows {
			if p.str("group_key") == groupKey {
				kg.Presets = append(kg.Presets, domain.KeywordPreset{Label: p.str("label"), Text: p.str("text"), Sort: p.i("sort")})
			}
		}
		out.KeywordGroups = append(out.KeywordGroups, kg)
	}

	tplRows, err := r.maps(ctx, `SELECT template_key, text FROM tg_reply_templates WHERE chat_id = 0`)
	if err != nil {
		return out, err
	}
	for _, t := range tplRows {
		out.Templates[t.str("template_key")] = t.str("text")
	}
	return out, nil
}

func derefTime(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return *t
}

func (r *PgRepository) GetSettingsMeta(ctx context.Context, tenantID string) (domain.SettingsMeta, error) {
	var meta domain.SettingsMeta
	err := r.pool.QueryRow(ctx, `SELECT version, updated_by, updated_at FROM tg_settings_version WHERE tenant_id = $1`, tenantID).
		Scan(&meta.Version, &meta.UpdatedBy, &meta.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.SettingsMeta{}, nil
	}
	return meta, err
}

func (r *PgRepository) BumpSettingsVersion(ctx context.Context, tenantID, actor string) (int, error) {
	var version int
	err := r.pool.QueryRow(ctx,
		`INSERT INTO tg_settings_version (tenant_id, version, updated_by, updated_at)
		 VALUES ($1, 2, $2, NOW())
		 ON CONFLICT (tenant_id) DO UPDATE
		   SET version = tg_settings_version.version + 1, updated_by = EXCLUDED.updated_by, updated_at = NOW()
		 RETURNING version`,
		tenantID, actor).Scan(&version)
	return version, err
}

func (r *PgRepository) SaveRate(ctx context.Context, tenantID string, rt domain.RateSetting) error {
	_, err := r.pool.Exec(ctx,
		`INSERT INTO tg_rate_settings (tenant_id, scope, rate, mode, updated_by, updated_at)
		 VALUES ($1, $2, $3, $4, $5, NOW())
		 ON CONFLICT (tenant_id, scope) DO UPDATE SET rate = EXCLUDED.rate, mode = EXCLUDED.mode, updated_by = EXCLUDED.updated_by, updated_at = NOW()`,
		tenantID, string(rt.Scope), rt.Rate, string(rt.Mode), rt.UpdatedBy)
	return err
}

func (r *PgRepository) SaveFee(ctx context.Context, tenantID string, f domain.FeeSetting) error {
	_, err := r.pool.Exec(ctx,
		`INSERT INTO tg_fee_settings (tenant_id, scope, collect_pct, payout_pct, updated_by, updated_at)
		 VALUES ($1, $2, $3, $4, $5, NOW())
		 ON CONFLICT (tenant_id, scope) DO UPDATE SET collect_pct = EXCLUDED.collect_pct, payout_pct = EXCLUDED.payout_pct, updated_by = EXCLUDED.updated_by, updated_at = NOW()`,
		tenantID, string(f.Scope), f.CollectPct, f.PayoutPct, f.UpdatedBy)
	return err
}

func (r *PgRepository) AddVipGroups(ctx context.Context, tenantID string, chatIDs []int64, _ string) error {
	for _, id := range chatIDs {
		if _, err := r.pool.Exec(ctx, `INSERT INTO tg_vip_groups (tenant_id, chat_id) VALUES ($1, $2) ON CONFLICT (tenant_id, chat_id) DO NOTHING`, tenantID, id); err != nil {
			return err
		}
	}
	return nil
}

func (r *PgRepository) RemoveVipGroup(ctx context.Context, tenantID string, chatID int64, _ string) error {
	_, err := r.pool.Exec(ctx, `DELETE FROM tg_vip_groups WHERE tenant_id = $1 AND chat_id = $2`, tenantID, chatID)
	return err
}

func (r *PgRepository) SaveKeywordGroup(ctx context.Context, tenantID string, g domain.KeywordGroupSetting) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx,
		`INSERT INTO tg_keyword_groups (tenant_id, group_key, name, priority, enabled, active_reply_text, updated_by, updated_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, NOW())
		 ON CONFLICT (tenant_id, group_key) DO UPDATE
		   SET name = EXCLUDED.name, priority = EXCLUDED.priority, enabled = EXCLUDED.enabled,
		       active_reply_text = EXCLUDED.active_reply_text, updated_by = EXCLUDED.updated_by, updated_at = NOW()`,
		tenantID, g.GroupKey, g.Name, g.Priority, g.Enabled, g.ActiveReplyText, g.UpdatedBy); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM tg_keyword_rules WHERE tenant_id = $1 AND group_key = $2`, tenantID, g.GroupKey); err != nil {
		return err
	}
	for _, k := range g.Keywords {
		if _, err := tx.Exec(ctx,
			`INSERT INTO tg_keyword_rules (tenant_id, group_key, keyword, normalized, enabled)
			 VALUES ($1, $2, $3, $4, TRUE)
			 ON CONFLICT (tenant_id, group_key, normalized) DO NOTHING`,
			tenantID, g.GroupKey, k, core.NormalizeKeyword(k)); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `DELETE FROM tg_reply_presets WHERE tenant_id = $1 AND group_key = $2`, tenantID, g.GroupKey); err != nil {
		return err
	}
	for i, p := range g.Presets {
		sortVal := p.Sort
		if sortVal == 0 {
			// 对应 TS `p.sort ?? sort`：Go 零值视为未设置，用顺序索引兜底（sort 从 0 递增）。
			sortVal = i
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO tg_reply_presets (tenant_id, group_key, label, text, sort) VALUES ($1, $2, $3, $4, $5)`,
			tenantID, g.GroupKey, p.Label, p.Text, sortVal); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (r *PgRepository) SaveTemplate(ctx context.Context, _, key, text, _ string) error {
	_, err := r.pool.Exec(ctx,
		`INSERT INTO tg_reply_templates (chat_id, template_key, text) VALUES (0, $1, $2)
		 ON CONFLICT (chat_id, template_key) DO UPDATE SET text = EXCLUDED.text, updated_at = NOW()`,
		key, text)
	return err
}

func (r *PgRepository) AppendAudit(ctx context.Context, tenantID, action string, detail any, actor string) error {
	if detail == nil {
		detail = map[string]any{}
	}
	_, err := r.pool.Exec(ctx,
		`INSERT INTO tg_settings_audit (tenant_id, action, detail, actor) VALUES ($1, $2, $3::jsonb, $4)`,
		tenantID, action, mustJSON(detail), actor)
	return err
}

func (r *PgRepository) ListAudit(ctx context.Context, tenantID string, limit int) ([]domain.SettingsAuditEntry, error) {
	rows, err := r.pool.Query(ctx,
		`SELECT id, tenant_id, action, detail, actor, created_at FROM tg_settings_audit WHERE tenant_id = $1 ORDER BY id DESC LIMIT $2`,
		tenantID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.SettingsAuditEntry{}
	for rows.Next() {
		var e domain.SettingsAuditEntry
		var detail any
		if err := rows.Scan(&e.ID, &e.TenantID, &e.Action, &detail, &e.Actor, &e.CreatedAt); err != nil {
			return nil, err
		}
		if detail == nil {
			detail = map[string]any{}
		}
		e.Detail = detail
		out = append(out, e)
	}
	return out, rows.Err()
}

// ============================ policy / account ============================

func (r *PgRepository) GetPolicy(ctx context.Context, chatID int64) (*domain.GroupPolicy, error) {
	rows, err := r.maps(ctx, `SELECT * FROM tg_groups WHERE chat_id = $1`, chatID)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	p := rowToPolicy(rows[0])
	return &p, nil
}

func (r *PgRepository) UpsertPolicy(ctx context.Context, p domain.GroupPolicy) error {
	_, err := r.pool.Exec(ctx,
		`INSERT INTO tg_groups (chat_id, account_id, enabled, test_recognize, human_takeover, trigger_mode, keywords,
		   cooldown_sec, max_message_age_sec, handled_look_ahead, reply_without_quote, reply_delay_min_ms, reply_delay_max_ms,
		   reply_no_eid_enabled, reply_bot_abnormal_enabled, reply_blurry_enabled, support_accounts, query_bots, test_reply_from,
		   source_ask_bot, policy_version, updated_at)
		 VALUES ($1,$2,$3,$4,$5,$6,$7::jsonb,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17::jsonb,$18::jsonb,$19::jsonb,$20,$21,NOW())
		 ON CONFLICT (chat_id) DO UPDATE SET
		   account_id = EXCLUDED.account_id, enabled = EXCLUDED.enabled, test_recognize = EXCLUDED.test_recognize,
		   human_takeover = EXCLUDED.human_takeover, trigger_mode = EXCLUDED.trigger_mode, keywords = EXCLUDED.keywords,
		   cooldown_sec = EXCLUDED.cooldown_sec, max_message_age_sec = EXCLUDED.max_message_age_sec,
		   handled_look_ahead = EXCLUDED.handled_look_ahead, reply_without_quote = EXCLUDED.reply_without_quote,
		   reply_delay_min_ms = EXCLUDED.reply_delay_min_ms, reply_delay_max_ms = EXCLUDED.reply_delay_max_ms,
		   reply_no_eid_enabled = EXCLUDED.reply_no_eid_enabled, reply_bot_abnormal_enabled = EXCLUDED.reply_bot_abnormal_enabled,
		   reply_blurry_enabled = EXCLUDED.reply_blurry_enabled, support_accounts = EXCLUDED.support_accounts,
		   query_bots = EXCLUDED.query_bots, test_reply_from = EXCLUDED.test_reply_from, source_ask_bot = EXCLUDED.source_ask_bot,
		   policy_version = EXCLUDED.policy_version, updated_at = NOW()`,
		p.ChatID, p.AccountID, p.Enabled, p.TestRecognize, p.HumanTakeover, p.TriggerMode, mustJSON(nonNilStrings(p.Keywords)),
		p.CooldownSec, p.MaxMessageAgeSec, p.HandledLookAhead, p.ReplyWithoutQuote, p.ReplyDelayMinMs, p.ReplyDelayMaxMs,
		p.ReplyNoEidEnabled, p.ReplyBotAbnormalEnabled, p.ReplyBlurryEnabled, mustJSON(nonNilStrings(p.SupportAccounts)),
		mustJSON(nonNilStrings(p.QueryBots)), mustJSON(nonNilStrings(p.TestReplyFrom)), p.SourceAskBot, p.PolicyVersion)
	return err
}

func nonNilStrings(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func (r *PgRepository) GetAccount(ctx context.Context, accountID string) (*domain.AccountRow, error) {
	rows, err := r.maps(ctx, `SELECT * FROM tg_accounts WHERE account_id = $1`, accountID)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	a := rowToAccount(rows[0])
	return &a, nil
}

func (r *PgRepository) UpsertAccount(ctx context.Context, a domain.AccountRow) error {
	_, err := r.pool.Exec(ctx,
		`INSERT INTO tg_accounts (account_id, phone_masked, proxy_url, max_groups, status, flood_until, last_heartbeat_at, updated_at)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,NOW())
		 ON CONFLICT (account_id) DO UPDATE SET phone_masked = EXCLUDED.phone_masked, proxy_url = EXCLUDED.proxy_url,
		   max_groups = EXCLUDED.max_groups, status = EXCLUDED.status, flood_until = EXCLUDED.flood_until,
		   last_heartbeat_at = EXCLUDED.last_heartbeat_at, updated_at = NOW()`,
		a.AccountID, a.PhoneMasked, a.ProxyURL, a.MaxGroups, string(firstNonEmptyStatus(a.Status)), a.FloodUntil, a.LastHeartbeatAt)
	return err
}

func firstNonEmptyStatus(s domain.AccountStatus) domain.AccountStatus {
	if s == "" {
		return domain.AccountActive
	}
	return s
}

func (r *PgRepository) HeartbeatAccount(ctx context.Context, accountID string, at time.Time) error {
	tag, err := r.pool.Exec(ctx,
		`UPDATE tg_accounts SET last_heartbeat_at = $2, updated_at = NOW() WHERE account_id = $1`, accountID, at)
	if err != nil {
		return err
	}
	if tag.RowsAffected() > 0 {
		return nil
	}
	_, err = r.pool.Exec(ctx,
		`INSERT INTO tg_accounts (account_id, last_heartbeat_at) VALUES ($1, $2)
		 ON CONFLICT (account_id) DO UPDATE SET last_heartbeat_at = EXCLUDED.last_heartbeat_at, updated_at = NOW()`,
		accountID, at)
	return err
}

func (r *PgRepository) ListGroupsByAccount(ctx context.Context, accountID string) ([]int64, error) {
	rows, err := r.maps(ctx, `SELECT chat_id FROM tg_groups WHERE account_id = $1 AND enabled = TRUE`, accountID)
	if err != nil {
		return nil, err
	}
	out := make([]int64, 0, len(rows))
	for _, m := range rows {
		out = append(out, m.i64("chat_id"))
	}
	return out, nil
}

func (r *PgRepository) ListAccounts(ctx context.Context) ([]domain.AccountRow, error) {
	rows, err := r.maps(ctx, `SELECT * FROM tg_accounts ORDER BY account_id`)
	if err != nil {
		return nil, err
	}
	out := make([]domain.AccountRow, 0, len(rows))
	for _, m := range rows {
		out = append(out, rowToAccount(m))
	}
	return out, nil
}

func (r *PgRepository) FindAccountByTokenHash(ctx context.Context, tokenHash string) (*domain.AccountRow, error) {
	if tokenHash == "" {
		return nil, nil
	}
	rows, err := r.maps(ctx, `SELECT * FROM tg_accounts WHERE token_hash = $1 LIMIT 1`, tokenHash)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	a := rowToAccount(rows[0])
	return &a, nil
}

func (r *PgRepository) SetAccountToken(ctx context.Context, accountID, tokenHash string) error {
	tag, err := r.pool.Exec(ctx,
		`UPDATE tg_accounts SET token_hash = $2, updated_at = NOW() WHERE account_id = $1`, accountID, tokenHash)
	if err != nil {
		return err
	}
	if tag.RowsAffected() > 0 {
		return nil
	}
	_, err = r.pool.Exec(ctx, `INSERT INTO tg_accounts (account_id, token_hash) VALUES ($1, $2)`, accountID, tokenHash)
	return err
}

func (r *PgRepository) TouchAccountEvent(ctx context.Context, accountID string, at time.Time) error {
	_, err := r.pool.Exec(ctx, `UPDATE tg_accounts SET last_event_at = $2 WHERE account_id = $1`, accountID, at)
	return err
}

// ============================ tasks ============================

func (r *PgRepository) SaveTask(ctx context.Context, t domain.TaskRecord) error {
	_, err := r.pool.Exec(ctx,
		`INSERT INTO tg_tasks (task_id, batch_id, chat_id, account_id, topic_root_id, user_id, anchor_msg_id, from_bot, skip_send_cmd, source, state, payload, deadline_at)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12::jsonb,$13)
		 ON CONFLICT (task_id) DO UPDATE SET
		   state = EXCLUDED.state, payload = EXCLUDED.payload, deadline_at = EXCLUDED.deadline_at,
		   source = EXCLUDED.source, updated_at = NOW()`,
		t.TaskID, t.BatchID, t.ChatID, t.AccountID, t.TopicRootID, t.UserID, t.AnchorMsgID, t.FromBot, t.SkipSendCmd,
		string(t.Source), string(t.State), mustJSON(nonNilMap(t.Payload)), t.DeadlineAt)
	return err
}

func nonNilMap(m map[string]any) map[string]any {
	if m == nil {
		return map[string]any{}
	}
	return m
}

func (r *PgRepository) GetTask(ctx context.Context, taskID string) (*domain.TaskRecord, error) {
	rows, err := r.maps(ctx, `SELECT * FROM tg_tasks WHERE task_id = $1`, taskID)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	t := rowToTask(rows[0])
	return &t, nil
}

func (r *PgRepository) PatchTask(ctx context.Context, taskID string, patch domain.TaskPatch) error {
	sets := []string{"updated_at = NOW()"}
	vals := []any{taskID}
	if patch.State != nil {
		vals = append(vals, string(*patch.State))
		sets = append(sets, fmt.Sprintf("state = $%d", len(vals)))
	}
	if patch.Payload != nil {
		vals = append(vals, mustJSON(patch.Payload))
		sets = append(sets, fmt.Sprintf("payload = payload || $%d::jsonb", len(vals)))
	}
	if patch.SetDeadline {
		if patch.DeadlineAt != nil {
			vals = append(vals, *patch.DeadlineAt)
		} else {
			vals = append(vals, nil)
		}
		sets = append(sets, fmt.Sprintf("deadline_at = $%d", len(vals)))
	}
	_, err := r.pool.Exec(ctx, `UPDATE tg_tasks SET `+strings.Join(sets, ", ")+` WHERE task_id = $1`, vals...)
	return err
}

func (r *PgRepository) FindWaitingTask(ctx context.Context, chatID int64, cmdKind string) (*domain.TaskRecord, error) {
	rows, err := r.maps(ctx,
		`SELECT * FROM tg_tasks WHERE chat_id = $1 AND state IN ('CMD_PENDING', 'WAITING_BOT_REPLY') AND payload->>'cmd' = $2
		 ORDER BY updated_at DESC LIMIT 1`,
		chatID, cmdKind)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	t := rowToTask(rows[0])
	return &t, nil
}

func (r *PgRepository) FindWaitingTaskByCmdMsg(ctx context.Context, chatID, cmdMsgID int64) (*domain.TaskRecord, error) {
	rows, err := r.maps(ctx,
		`SELECT * FROM tg_tasks WHERE chat_id = $1 AND state IN ('CMD_PENDING', 'WAITING_BOT_REPLY') AND payload->>'cmdMsgId' = $2
		 ORDER BY updated_at DESC LIMIT 1`,
		chatID, strconv.FormatInt(cmdMsgID, 10))
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	t := rowToTask(rows[0])
	return &t, nil
}

func (r *PgRepository) FindLatestTaskInState(ctx context.Context, chatID int64, state domain.TaskState) (*domain.TaskRecord, error) {
	rows, err := r.maps(ctx,
		`SELECT * FROM tg_tasks WHERE chat_id = $1 AND state = $2 ORDER BY updated_at DESC LIMIT 1`, chatID, string(state))
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	t := rowToTask(rows[0])
	return &t, nil
}

func (r *PgRepository) ListDueTasks(ctx context.Context, now time.Time, limit int) ([]domain.TaskRecord, error) {
	rows, err := r.maps(ctx,
		`SELECT * FROM tg_tasks WHERE deadline_at IS NOT NULL AND deadline_at <= $1
		   AND state NOT IN ('REPLIED', 'SKIPPED', 'FAILED', 'HUMAN')
		 ORDER BY deadline_at ASC LIMIT $2`,
		now, limit)
	if err != nil {
		return nil, err
	}
	out := make([]domain.TaskRecord, 0, len(rows))
	for _, m := range rows {
		out = append(out, rowToTask(m))
	}
	return out, nil
}

func (r *PgRepository) ListTasksByState(ctx context.Context, state domain.TaskState, limit int) ([]domain.TaskRecord, error) {
	rows, err := r.maps(ctx, `SELECT * FROM tg_tasks WHERE state = $1 ORDER BY created_at ASC LIMIT $2`, string(state), limit)
	if err != nil {
		return nil, err
	}
	out := make([]domain.TaskRecord, 0, len(rows))
	for _, m := range rows {
		out = append(out, rowToTask(m))
	}
	return out, nil
}

func (r *PgRepository) ClaimTask(ctx context.Context, taskID string, expectedState, nextState domain.TaskState) (bool, error) {
	var id string
	err := r.pool.QueryRow(ctx,
		`UPDATE tg_tasks SET state = $3, payload = payload || jsonb_build_object('updatedAtMs', $4::bigint), updated_at = NOW()
		 WHERE task_id = $1 AND state = $2
		 RETURNING task_id`,
		taskID, string(expectedState), string(nextState), r.now().UnixMilli()).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// ============================ outbound ============================

func (r *PgRepository) EnqueueOutbound(ctx context.Context, rec domain.OutboundRecord) (bool, error) {
	var id int64
	err := r.pool.QueryRow(ctx,
		`INSERT INTO tg_outbound_tasks (task_id, idempotency_key, account_id, chat_id, topic_root_id, reply_to_msg_id, action_type, payload, state, attempts, max_attempts, next_run_at)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8::jsonb,'PENDING',0,$9,NOW())
		 ON CONFLICT (idempotency_key) DO NOTHING
		 RETURNING id`,
		rec.TaskID, rec.IdempotencyKey, rec.AccountID, rec.ChatID, rec.TopicRootID, rec.ReplyToMsgID,
		string(rec.ActionType), mustJSON(nonNilMap(rec.Payload)), rec.MaxAttempts).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	r.notifyEnqueued(rec.AccountID)
	r.notifyAdminInvalidate("outbound", rec.ChatID)
	return true, nil
}

func (r *PgRepository) CountUnackedOutbound(ctx context.Context, accountID string) (int, error) {
	var n int
	err := r.pool.QueryRow(ctx,
		`SELECT count(*)::int FROM tg_outbound_tasks WHERE account_id = $1 AND state IN ('PENDING','RETRY','DISPATCHED')`,
		accountID).Scan(&n)
	return n, err
}

// PullOutbound 同群 FIFO：某群有 DISPATCHED（未 ack）或更早的待发消息时，后面的不下发；每次每个群最多取一条。
func (r *PgRepository) PullOutbound(ctx context.Context, accountID string, limit int, lease time.Duration) ([]domain.OutboundRecord, error) {
	rows, err := r.maps(ctx,
		`WITH cte AS (
		   SELECT t.idempotency_key FROM tg_outbound_tasks t
		   WHERE t.account_id = $1 AND t.state IN ('PENDING', 'RETRY') AND t.next_run_at <= NOW()
		     AND NOT EXISTS (
		       SELECT 1 FROM tg_outbound_tasks b
		       WHERE b.account_id = t.account_id AND b.chat_id = t.chat_id
		         AND (b.state = 'DISPATCHED'
		              OR (b.state IN ('PENDING', 'RETRY') AND (b.next_run_at, b.id) < (t.next_run_at, t.id)))
		     )
		   ORDER BY t.next_run_at ASC, t.id ASC
		   LIMIT $2
		   FOR UPDATE SKIP LOCKED
		 )
		 UPDATE tg_outbound_tasks t
		 SET state = 'DISPATCHED', attempts = t.attempts + 1,
		     lease_until = NOW() + ($3::int * INTERVAL '1 millisecond'), updated_at = NOW()
		 FROM cte WHERE t.idempotency_key = cte.idempotency_key
		 RETURNING t.*`,
		accountID, limit, lease.Milliseconds())
	if err != nil {
		return nil, err
	}
	out := make([]domain.OutboundRecord, 0, len(rows))
	for _, m := range rows {
		out = append(out, rowToOutbound(m))
	}
	return out, nil
}

func (r *PgRepository) AckOutbound(ctx context.Context, idempotencyKey string, ack domain.OutboundAck) error {
	// 幂等：终态（SENT/FAILED/ABORTED）重复 ack 直接忽略。
	const guard = ` AND state NOT IN ('SENT','FAILED','ABORTED')`
	switch ack.Outcome {
	case domain.OutcomeSent:
		var sent any
		if ack.SentMsgID != nil {
			sent = *ack.SentMsgID
		}
		_, err := r.pool.Exec(ctx,
			`UPDATE tg_outbound_tasks SET state = 'SENT', sent_msg_id = $2, last_error = '', lease_until = NULL, updated_at = NOW()
			 WHERE idempotency_key = $1`+guard, idempotencyKey, sent)
		return err
	case domain.OutcomeRetry:
		retryAfter := 1000
		if ack.RetryAfterMs != nil {
			retryAfter = *ack.RetryAfterMs
		}
		_, err := r.pool.Exec(ctx,
			`UPDATE tg_outbound_tasks
			 SET state = CASE WHEN attempts >= max_attempts THEN 'FAILED' ELSE 'RETRY' END,
			     last_error = $2,
			     next_run_at = CASE WHEN attempts >= max_attempts THEN next_run_at
			                        ELSE NOW() + ($3::int * INTERVAL '1 millisecond') END,
			     lease_until = NULL, updated_at = NOW()
			 WHERE idempotency_key = $1`+guard, idempotencyKey, ack.Error, retryAfter)
		return err
	default: // FAILED
		_, err := r.pool.Exec(ctx,
			`UPDATE tg_outbound_tasks SET state = 'FAILED', last_error = $2, lease_until = NULL, updated_at = NOW()
			 WHERE idempotency_key = $1`+guard, idempotencyKey, ack.Error)
		return err
	}
}

func (r *PgRepository) GetOutbound(ctx context.Context, idempotencyKey string) (*domain.OutboundRecord, error) {
	rows, err := r.maps(ctx, `SELECT * FROM tg_outbound_tasks WHERE idempotency_key = $1`, idempotencyKey)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	o := rowToOutbound(rows[0])
	return &o, nil
}

func (r *PgRepository) ListOutboundByTask(ctx context.Context, taskID string) ([]domain.OutboundRecord, error) {
	rows, err := r.maps(ctx, `SELECT * FROM tg_outbound_tasks WHERE task_id = $1 ORDER BY id ASC`, taskID)
	if err != nil {
		return nil, err
	}
	out := make([]domain.OutboundRecord, 0, len(rows))
	for _, m := range rows {
		out = append(out, rowToOutbound(m))
	}
	return out, nil
}

func (r *PgRepository) RequeueExpiredOutbound(ctx context.Context, now time.Time) (int, error) {
	tag, err := r.pool.Exec(ctx,
		`UPDATE tg_outbound_tasks SET state = 'RETRY', lease_until = NULL, next_run_at = $1, updated_at = NOW()
		 WHERE state = 'DISPATCHED' AND lease_until IS NOT NULL AND lease_until <= $1`, now)
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}

// ============================ logs / tickets ============================

func (r *PgRepository) InsertLog(ctx context.Context, l domain.MessageLogInput) error {
	imageMeta := l.ImageMeta
	if imageMeta == nil {
		imageMeta = []any{}
	}
	_, err := r.pool.Exec(ctx,
		`INSERT INTO tg_message_logs (task_id, chat_id, account_id, user_id, batch_id, anchor_msg_id, from_bot, tier_used, user_text,
		   image_meta, command_sent, bot_reply_text, final_reply, model_used, prompt_version, ai_raw_json, latency_ms, status, reason, msg_ts_ms)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10::jsonb,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20)`,
		l.TaskID, l.ChatID, l.AccountID, l.UserID, l.BatchID, l.AnchorMsgID, l.FromBot, l.TierUsed, l.UserText,
		mustJSON(imageMeta), l.CommandSent, l.BotReplyText, l.FinalReply, l.ModelUsed, l.PromptVersion, l.AiRawJSON, l.LatencyMs, string(l.Status), l.Reason, l.MsgTsMs)
	if err != nil {
		return err
	}
	r.notifyAdminInvalidate("log", l.ChatID)
	return nil
}

func (r *PgRepository) InsertTicket(ctx context.Context, t domain.HumanTicketInput) error {
	// 与 TS 版差异：一并写入 chat_title（tg_human_tickets 有该列，管理后台工单列表需要；不影响幂等语义）。
	_, err := r.pool.Exec(ctx,
		`INSERT INTO tg_human_tickets (chat_id, chat_title, anchor_msg_id, task_id, sender_name, number, reason, detail)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8)
		 ON CONFLICT (chat_id, anchor_msg_id) WHERE resolved = FALSE DO NOTHING`,
		t.ChatID, t.ChatTitle, t.AnchorMsgID, t.TaskID, t.SenderName, t.Number, t.Reason, t.Detail)
	return err
}

func (r *PgRepository) ResolveTicketsByAnchor(ctx context.Context, chatID, anchorMsgID int64, resolvedBy string) error {
	_, err := r.pool.Exec(ctx,
		`UPDATE tg_human_tickets SET resolved = TRUE, resolved_by = $3, resolved_at = NOW()
		 WHERE chat_id = $1 AND anchor_msg_id = $2 AND resolved = FALSE`,
		chatID, anchorMsgID, resolvedBy)
	return err
}
