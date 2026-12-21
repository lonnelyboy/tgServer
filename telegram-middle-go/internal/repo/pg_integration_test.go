package repo

import (
	"context"
	"fmt"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"telegram-cs-go/internal/domain"
	"telegram-cs-go/internal/migrate"
)

// 这些用例需要真实 PostgreSQL 16：设置 TEST_DATABASE_URL=postgres://... 后运行，否则跳过。
// 会先执行内嵌 sql/001~006（幂等），再使用带时间戳后缀的独立 tenant/account/task 键，结束时清理。

func openIntegrationRepo(t *testing.T) (*PgRepository, *pgxpool.Pool) {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL 未设置，跳过 PostgreSQL 集成测试")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatalf("pgxpool.New: %v", err)
	}
	t.Cleanup(pool.Close)
	if err := migrate.Run(ctx, migrate.PgExecer{Pool: pool}, nil); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	r := NewPgWithPool(pool)
	fixed := time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC)
	r.SetNow(func() time.Time { return fixed })
	return r, pool
}

func TestPgIntegrationSettings(t *testing.T) {
	r, pool := openIntegrationRepo(t)
	ctx := context.Background()
	tenant := fmt.Sprintf("it_%d", time.Now().UnixNano())
	t.Cleanup(func() {
		for _, q := range []string{
			`DELETE FROM tg_settings_audit WHERE tenant_id = $1`,
			`DELETE FROM tg_settings_version WHERE tenant_id = $1`,
			`DELETE FROM tg_rate_settings WHERE tenant_id = $1`,
			`DELETE FROM tg_fee_settings WHERE tenant_id = $1`,
			`DELETE FROM tg_vip_groups WHERE tenant_id = $1`,
			`DELETE FROM tg_keyword_groups WHERE tenant_id = $1`,
			`DELETE FROM tg_keyword_rules WHERE tenant_id = $1`,
			`DELETE FROM tg_reply_presets WHERE tenant_id = $1`,
		} {
			_, _ = pool.Exec(context.Background(), q, tenant)
		}
	})

	now := time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC)
	v, err := r.BumpSettingsVersion(ctx, tenant, "alice")
	if err != nil || v != 2 {
		t.Fatalf("BumpSettingsVersion = %d, %v", v, err)
	}
	if err := r.SaveRate(ctx, tenant, domain.RateSetting{Scope: domain.ScopeVIP, Rate: 6.1234, Mode: domain.ModeBot, UpdatedBy: "alice", UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := r.SaveRate(ctx, tenant, domain.RateSetting{Scope: domain.ScopeVIP, Rate: 6.2, Mode: domain.ModeManual, UpdatedBy: "bob", UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := r.SaveFee(ctx, tenant, domain.FeeSetting{Scope: domain.ScopeNormal, CollectPct: 2.5, PayoutPct: 0.75, UpdatedBy: "alice", UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := r.AddVipGroups(ctx, tenant, []int64{300, 100, 300}, "alice"); err != nil {
		t.Fatal(err)
	}
	if err := r.AddVipGroups(ctx, tenant, []int64{200}, "alice"); err != nil {
		t.Fatal(err)
	}
	if err := r.RemoveVipGroup(ctx, tenant, 200, "alice"); err != nil {
		t.Fatal(err)
	}
	kg := domain.KeywordGroupSetting{
		GroupKey: "channel_status", Name: "通道", Priority: 10, Enabled: true, ActiveReplyText: "正常",
		Keywords:  []string{"银行有波动吗", "通道 正常吗"},
		Presets:   []domain.KeywordPreset{{Label: "a", Text: "正常", Sort: 0}, {Label: "b", Text: "ok", Sort: 1}},
		UpdatedBy: "alice", UpdatedAt: now,
	}
	if err := r.SaveKeywordGroup(ctx, tenant, kg); err != nil {
		t.Fatal(err)
	}
	// 覆盖同一组：旧关键词/预设被替换
	kg.Keywords = []string{"通道正常吗"}
	kg.Presets = []domain.KeywordPreset{{Label: "c", Text: "通畅", Sort: 0}}
	if err := r.SaveKeywordGroup(ctx, tenant, kg); err != nil {
		t.Fatal(err)
	}
	if err := r.SaveTemplate(ctx, tenant, "it_tpl_key", "模板内容", "alice"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM tg_reply_templates WHERE chat_id = 0 AND template_key = 'it_tpl_key'`)
	})
	if err := r.AppendAudit(ctx, tenant, "rate.update", map[string]any{"scope": "VIP"}, "alice"); err != nil {
		t.Fatal(err)
	}
	if err := r.AppendAudit(ctx, tenant, "noop", nil, "bob"); err != nil {
		t.Fatal(err)
	}

	s, err := r.LoadSettings(ctx, tenant)
	if err != nil {
		t.Fatal(err)
	}
	if s.Version != 2 || s.UpdatedBy != "alice" {
		t.Fatalf("version meta wrong: %+v", s)
	}
	if got := s.Rates[domain.ScopeVIP]; got.Rate != 6.2 || got.Mode != domain.ModeManual || got.UpdatedBy != "bob" {
		t.Fatalf("rate wrong: %+v", got)
	}
	if got := s.Fees[domain.ScopeNormal]; got.CollectPct != 2.5 || got.PayoutPct != 0.75 {
		t.Fatalf("fee wrong: %+v", got)
	}
	if !reflect.DeepEqual(s.VipGroups, []int64{100, 300}) {
		t.Fatalf("vip groups = %v", s.VipGroups)
	}
	if len(s.KeywordGroups) != 1 {
		t.Fatalf("keyword groups = %+v", s.KeywordGroups)
	}
	g := s.KeywordGroups[0]
	if g.GroupKey != "channel_status" || g.ActiveReplyText != "正常" || !reflect.DeepEqual(g.Keywords, []string{"通道正常吗"}) || len(g.Presets) != 1 || g.Presets[0].Text != "通畅" {
		t.Fatalf("keyword group wrong: %+v", g)
	}
	if s.Templates["it_tpl_key"] != "模板内容" {
		t.Fatalf("template not saved: %q", s.Templates["it_tpl_key"])
	}
	audit, err := r.ListAudit(ctx, tenant, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(audit) != 2 || audit[0].Action != "noop" || audit[1].Action != "rate.update" || audit[1].Actor != "alice" {
		t.Fatalf("audit wrong: %+v", audit)
	}
	meta, err := r.GetSettingsMeta(ctx, tenant)
	if err != nil || meta.Version != 2 || meta.UpdatedBy != "alice" {
		t.Fatalf("meta wrong: %+v %v", meta, err)
	}
}

func TestPgIntegrationPolicyAccountTaskOutbound(t *testing.T) {
	r, pool := openIntegrationRepo(t)
	ctx := context.Background()
	ts := time.Now().UnixNano()
	suffix := fmt.Sprintf("%d", ts)
	acc := "it_acc_" + suffix
	chatID := ts % 1_000_000_000_000
	if chatID < 0 {
		chatID = -chatID
	}
	now := time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = pool.Exec(bg, `DELETE FROM tg_outbound_tasks WHERE account_id = $1`, acc)
		_, _ = pool.Exec(bg, `DELETE FROM tg_tasks WHERE account_id = $1`, acc)
		_, _ = pool.Exec(bg, `DELETE FROM tg_groups WHERE account_id = $1`, acc)
		_, _ = pool.Exec(bg, `DELETE FROM tg_accounts WHERE account_id = $1`, acc)
		_, _ = pool.Exec(bg, `DELETE FROM tg_message_logs WHERE account_id = $1`, acc)
		_, _ = pool.Exec(bg, `DELETE FROM tg_human_tickets WHERE task_id LIKE $1`, "it-"+suffix+"-%")
	})

	// ---- policy ----
	p := domain.NewGroupPolicy(chatID, acc)
	p.Keywords = []string{"k1", "k2"}
	p.CooldownSec = 7
	p.ReplyDelayMinMs = 100
	p.ReplyDelayMaxMs = 900
	p.SourceAskBot = "BotX"
	if err := r.UpsertPolicy(ctx, p); err != nil {
		t.Fatal(err)
	}
	gotP, err := r.GetPolicy(ctx, chatID)
	if err != nil || gotP == nil {
		t.Fatalf("GetPolicy: %v %v", gotP, err)
	}
	if gotP.AccountID != acc || !gotP.Enabled || gotP.CooldownSec != 7 || gotP.ReplyDelayMaxMs != 900 ||
		!reflect.DeepEqual(gotP.Keywords, []string{"k1", "k2"}) || gotP.SourceAskBot != "BotX" || !gotP.ReplyBotAbnormalEnabled || gotP.PolicyVersion != 1 {
		t.Fatalf("policy roundtrip wrong: %+v", gotP)
	}
	gids, err := r.ListGroupsByAccount(ctx, acc)
	if err != nil || !reflect.DeepEqual(gids, []int64{chatID}) {
		t.Fatalf("ListGroupsByAccount = %v %v", gids, err)
	}
	// upsert 更新
	p.Enabled = false
	if err := r.UpsertPolicy(ctx, p); err != nil {
		t.Fatal(err)
	}
	if gids, _ := r.ListGroupsByAccount(ctx, acc); len(gids) != 0 {
		t.Fatalf("disabled group should not be listed: %v", gids)
	}

	// ---- account ----
	if a, err := r.GetAccount(ctx, acc); err != nil || a != nil {
		t.Fatalf("missing account should be nil: %v %v", a, err)
	}
	hash := "hash_" + suffix
	if err := r.SetAccountToken(ctx, acc, hash); err != nil {
		t.Fatal(err)
	}
	found, err := r.FindAccountByTokenHash(ctx, hash)
	if err != nil || found == nil || found.AccountID != acc || found.Status != domain.AccountActive || found.MaxGroups != 500 {
		t.Fatalf("FindAccountByTokenHash: %+v %v", found, err)
	}
	if found, _ := r.FindAccountByTokenHash(ctx, ""); found != nil {
		t.Fatal("empty hash must not match")
	}
	if err := r.HeartbeatAccount(ctx, acc, now); err != nil {
		t.Fatal(err)
	}
	if err := r.TouchAccountEvent(ctx, acc, now); err != nil {
		t.Fatal(err)
	}
	a, _ := r.GetAccount(ctx, acc)
	if a == nil || a.LastHeartbeatAt == nil || !a.LastHeartbeatAt.Equal(now) || a.LastEventAt == nil || !a.LastEventAt.Equal(now) || a.TokenHash != hash {
		t.Fatalf("account after heartbeat/touch wrong: %+v", a)
	}
	if err := r.UpsertAccount(ctx, domain.AccountRow{AccountID: acc, PhoneMasked: "55**", MaxGroups: 123, Status: domain.AccountPaused}); err != nil {
		t.Fatal(err)
	}
	a, _ = r.GetAccount(ctx, acc)
	if a.TokenHash != hash || a.PhoneMasked != "55**" || a.MaxGroups != 123 || a.Status != domain.AccountPaused {
		t.Fatalf("upsertAccount should keep token_hash: %+v", a)
	}
	all, err := r.ListAccounts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	foundInList := false
	for _, x := range all {
		if x.AccountID == acc {
			foundInList = true
		}
	}
	if !foundInList {
		t.Fatal("ListAccounts missing created account")
	}

	// ---- tasks ----
	taskID := "it-" + suffix + "-t1"
	dl := now.Add(time.Minute)
	task := domain.TaskRecord{
		TaskID: taskID, BatchID: "b1", TenantID: "default", ChatID: chatID, AccountID: acc, UserID: 777, AnchorMsgID: 5001,
		State: domain.StateNew, Payload: map[string]any{"cmd": "trx"}, DeadlineAt: &dl,
	}
	if err := r.SaveTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	gotT, err := r.GetTask(ctx, taskID)
	if err != nil || gotT == nil || gotT.State != domain.StateNew || gotT.Payload["cmd"] != "trx" || gotT.DeadlineAt == nil || !gotT.DeadlineAt.Equal(dl) {
		t.Fatalf("task roundtrip wrong: %+v %v", gotT, err)
	}
	st := domain.StateCmdPending
	if err := r.PatchTask(ctx, taskID, domain.TaskPatch{State: &st, Payload: map[string]any{"cmdMsgId": int64(61001), "updatedAtMs": now.UnixMilli()}}); err != nil {
		t.Fatal(err)
	}
	gotT, _ = r.GetTask(ctx, taskID)
	if gotT.State != domain.StateCmdPending || gotT.Payload["cmd"] != "trx" || gotT.Payload["cmdMsgId"] != float64(61001) {
		t.Fatalf("PatchTask merge wrong (JSON number decodes as float64): %+v", gotT.Payload)
	}
	if w, err := r.FindWaitingTask(ctx, chatID, "trx"); err != nil || w == nil || w.TaskID != taskID {
		t.Fatalf("FindWaitingTask: %+v %v", w, err)
	}
	if w, err := r.FindWaitingTaskByCmdMsg(ctx, chatID, 61001); err != nil || w == nil || w.TaskID != taskID {
		t.Fatalf("FindWaitingTaskByCmdMsg: %+v %v", w, err)
	}
	if ok, err := r.ClaimTask(ctx, taskID, domain.StateCmdPending, domain.StateWaitingBotReply); err != nil || !ok {
		t.Fatalf("ClaimTask: %v %v", ok, err)
	}
	if ok, _ := r.ClaimTask(ctx, taskID, domain.StateCmdPending, domain.StateWaitingBotReply); ok {
		t.Fatal("second ClaimTask should fail")
	}
	gotT, _ = r.GetTask(ctx, taskID)
	if gotT.State != domain.StateWaitingBotReply || gotT.Payload["updatedAtMs"] != float64(now.UnixMilli()) {
		t.Fatalf("ClaimTask result wrong: %+v", gotT)
	}
	if latest, _ := r.FindLatestTaskInState(ctx, chatID, domain.StateWaitingBotReply); latest == nil || latest.TaskID != taskID {
		t.Fatalf("FindLatestTaskInState wrong: %+v", latest)
	}
	if due, err := r.ListDueTasks(ctx, now.Add(2*time.Minute), 1000); err != nil || !containsTask(due, taskID) {
		t.Fatalf("ListDueTasks should include our task: err=%v", err)
	}
	if lst, err := r.ListTasksByState(ctx, domain.StateWaitingBotReply, 1000); err != nil || !containsTask(lst, taskID) {
		t.Fatalf("ListTasksByState should include our task: err=%v", err)
	}
	// 清 deadline
	if err := r.PatchTask(ctx, taskID, domain.TaskPatch{SetDeadline: true}); err != nil {
		t.Fatal(err)
	}
	if gotT, _ = r.GetTask(ctx, taskID); gotT.DeadlineAt != nil {
		t.Fatalf("deadline should be cleared: %v", gotT.DeadlineAt)
	}
	_ = dl

	// ---- outbound ----
	var notified []string
	r.SubscribeOutboundEnqueued(func(accountID string) { notified = append(notified, accountID) })
	chatA, chatB := chatID+1, chatID+2
	mk := func(key string, chat int64, action domain.OutboundActionType) domain.OutboundRecord {
		rec := domain.NewOutbound(domain.OutboundDraft{
			TaskID: taskID, IdempotencyKey: key, TenantID: "default", AccountID: acc, ChatID: chat,
			ActionType: action, Payload: map[string]any{"text": key},
		})
		return rec
	}
	k1, k2, kb := "it:"+suffix+":a1", "it:"+suffix+":a2", "it:"+suffix+":b1"
	if ok, err := r.EnqueueOutbound(ctx, mk(k1, chatA, domain.OutboundSendCmd)); err != nil || !ok {
		t.Fatalf("enqueue k1: %v %v", ok, err)
	}
	if ok, _ := r.EnqueueOutbound(ctx, mk(k1, chatA, domain.OutboundSendCmd)); ok {
		t.Fatal("duplicate enqueue should return false")
	}
	if ok, err := r.EnqueueOutbound(ctx, mk(k2, chatA, domain.OutboundSendReply)); err != nil || !ok {
		t.Fatalf("enqueue k2: %v %v", ok, err)
	}
	if ok, err := r.EnqueueOutbound(ctx, mk(kb, chatB, domain.OutboundSendReply)); err != nil || !ok {
		t.Fatalf("enqueue kb: %v %v", ok, err)
	}
	if len(notified) != 3 {
		t.Fatalf("listener should fire 3 times, got %d", len(notified))
	}
	if n, err := r.CountUnackedOutbound(ctx, acc); err != nil || n != 3 {
		t.Fatalf("CountUnackedOutbound = %d %v", n, err)
	}
	pulled, err := r.PullOutbound(ctx, acc, 10, 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if len(pulled) != 2 {
		t.Fatalf("same-chat FIFO: want 2, got %d", len(pulled))
	}
	firstByChat := map[int64]string{}
	for _, o := range pulled {
		if o.State != domain.OutboundDispatched || o.Attempts != 1 {
			t.Fatalf("pulled record wrong: %+v", o)
		}
		firstByChat[o.ChatID] = o.IdempotencyKey
	}
	if firstByChat[chatA] != k1 || firstByChat[chatB] != kb {
		t.Fatalf("FIFO first item wrong: %+v", firstByChat)
	}
	if again, _ := r.PullOutbound(ctx, acc, 10, 30*time.Second); len(again) != 0 {
		t.Fatalf("dispatched chat must block next item: %+v", again)
	}
	// ack k1 SENT → k2 可拉
	if err := r.AckOutbound(ctx, k1, domain.OutboundAck{Outcome: domain.OutcomeSent, SentMsgID: domain.Ptr(int64(90001))}); err != nil {
		t.Fatal(err)
	}
	o1, _ := r.GetOutbound(ctx, k1)
	if o1.State != domain.OutboundSent || o1.SentMsgID == nil || *o1.SentMsgID != 90001 {
		t.Fatalf("ack SENT wrong: %+v", o1)
	}
	// 终态幂等
	_ = r.AckOutbound(ctx, k1, domain.OutboundAck{Outcome: domain.OutcomeFailed, Error: "late"})
	if o1, _ = r.GetOutbound(ctx, k1); o1.State != domain.OutboundSent {
		t.Fatalf("terminal ack not idempotent: %+v", o1)
	}
	pulled, _ = r.PullOutbound(ctx, acc, 10, 30*time.Second)
	if len(pulled) != 1 || pulled[0].IdempotencyKey != k2 || pulled[0].Attempts != 1 {
		t.Fatalf("after ack k1, k2 should be pullable: %+v", pulled)
	}
	// RETRY：k2 第二次尝试（attempts=1 < 5）
	if err := r.AckOutbound(ctx, k2, domain.OutboundAck{Outcome: domain.OutcomeRetry, Error: "FLOOD_WAIT_5", RetryAfterMs: domain.Ptr(60_000)}); err != nil {
		t.Fatal(err)
	}
	if o2, _ := r.GetOutbound(ctx, k2); o2.State != domain.OutboundRetry || o2.LastError != "FLOOD_WAIT_5" {
		t.Fatalf("ack RETRY wrong: %+v", o2)
	}
	if again, _ := r.PullOutbound(ctx, acc, 10, 30*time.Second); len(again) != 0 {
		t.Fatalf("RETRY with future next_run_at should not be pulled: %+v", again)
	}
	// 租约回收：kb 是 DISPATCHED，租约 30s 尚未到期 → 回收 0 条
	if n, err := r.RequeueExpiredOutbound(ctx, time.Now()); err != nil || n != 0 {
		t.Fatalf("lease not expired yet: n=%d err=%v", n, err)
	}
	// 模拟租约到期后调度器回收（DISPATCHED → RETRY，next_run_at=now）
	_, err = pool.Exec(ctx, `UPDATE tg_outbound_tasks SET lease_until = NOW() - INTERVAL '1 second' WHERE idempotency_key = $1`, kb)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := r.RequeueExpiredOutbound(ctx, time.Now()); err != nil || n < 1 {
		t.Fatalf("RequeueExpiredOutbound = %d, %v", n, err)
	}
	if okb, _ := r.GetOutbound(ctx, kb); okb.State != domain.OutboundRetry {
		t.Fatalf("kb should be RETRY after lease expiry: %+v", okb)
	}
	pulled, _ = r.PullOutbound(ctx, acc, 10, 30*time.Second)
	if len(pulled) != 1 || pulled[0].IdempotencyKey != kb || pulled[0].Attempts != 2 {
		t.Fatalf("requeued kb should be pullable with attempts=2: %+v", pulled)
	}
	// FAILED 终态
	if err := r.AckOutbound(ctx, kb, domain.OutboundAck{Outcome: domain.OutcomeFailed, Error: "CHAT_WRITE_FORBIDDEN"}); err != nil {
		t.Fatal(err)
	}
	if okb, _ := r.GetOutbound(ctx, kb); okb.State != domain.OutboundFailed || okb.LastError != "CHAT_WRITE_FORBIDDEN" {
		t.Fatalf("ack FAILED wrong: %+v", okb)
	}
	// ListOutboundByTask
	lst, err := r.ListOutboundByTask(ctx, taskID)
	if err != nil || len(lst) != 3 {
		t.Fatalf("ListOutboundByTask = %d %v", len(lst), err)
	}
	if lst[0].IdempotencyKey != k1 || lst[1].IdempotencyKey != k2 || lst[2].IdempotencyKey != kb {
		t.Fatalf("ListOutboundByTask order wrong: %v %v %v", lst[0].IdempotencyKey, lst[1].IdempotencyKey, lst[2].IdempotencyKey)
	}

	// ---- logs / tickets ----
	if err := r.InsertLog(ctx, domain.MessageLogInput{
		TaskID: taskID, ChatID: chatID, AccountID: acc, UserID: 777, BatchID: "b1", AnchorMsgID: 5001,
		TierUsed: "L0", UserText: "费率多少", FinalReply: "代收3.2% 代付1%", LatencyMs: 5, Status: domain.LogReplied, Reason: "quick",
	}); err != nil {
		t.Fatal(err)
	}
	var logCount int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM tg_message_logs WHERE account_id = $1 AND task_id = $2`, acc, taskID).Scan(&logCount); err != nil || logCount != 1 {
		t.Fatalf("message log not inserted: %d %v", logCount, err)
	}
	if err := r.InsertTicket(ctx, domain.HumanTicketInput{ChatID: chatID, ChatTitle: "测试群", AnchorMsgID: 5001, TaskID: taskID, SenderName: "user", Number: "TX1", Reason: "low_conf", Detail: "d"}); err != nil {
		t.Fatal(err)
	}
	// 同一锚点未解决工单重复插入 → ON CONFLICT DO NOTHING
	if err := r.InsertTicket(ctx, domain.HumanTicketInput{ChatID: chatID, AnchorMsgID: 5001, TaskID: taskID, Reason: "dup"}); err != nil {
		t.Fatal(err)
	}
	var ticketCount int
	var title string
	if err := pool.QueryRow(ctx, `SELECT count(*), max(chat_title) FROM tg_human_tickets WHERE chat_id = $1 AND anchor_msg_id = 5001 AND resolved = FALSE`, chatID).Scan(&ticketCount, &title); err != nil || ticketCount != 1 || title != "测试群" {
		t.Fatalf("ticket insert wrong: count=%d title=%q err=%v", ticketCount, title, err)
	}
	if err := r.ResolveTicketsByAnchor(ctx, chatID, 5001, "ops"); err != nil {
		t.Fatal(err)
	}
	var resolved int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM tg_human_tickets WHERE chat_id = $1 AND anchor_msg_id = 5001 AND resolved = TRUE AND resolved_by = 'ops' AND resolved_at IS NOT NULL`, chatID).Scan(&resolved)
	if resolved != 1 {
		t.Fatalf("ticket not resolved: %d", resolved)
	}
}

func containsTask(list []domain.TaskRecord, taskID string) bool {
	for _, x := range list {
		if x.TaskID == taskID {
			return true
		}
	}
	return false
}
