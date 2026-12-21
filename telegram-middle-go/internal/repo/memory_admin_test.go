package repo

import (
	"errors"
	"testing"
	"time"

	"telegram-cs-go/internal/domain"
)

// ---------------- 账号 ----------------

func TestMemoryAdminAccounts(t *testing.T) {
	r, clk := newTestRepo()
	// CreateAccount 默认值 + 时间戳
	if err := r.CreateAccount(ctx, domain.AccountRow{AccountID: "acc2"}); err != nil {
		t.Fatal(err)
	}
	if err := r.CreateAccount(ctx, domain.AccountRow{AccountID: "acc2"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate CreateAccount err = %v, want ErrConflict", err)
	}
	if err := r.CreateAccount(ctx, domain.AccountRow{AccountID: "acc1", PhoneMasked: "55**1", ProxyURL: "http://p", MaxGroups: 20, Status: domain.AccountPaused, TokenHash: "ignored"}); err != nil {
		t.Fatal(err)
	}
	row, err := r.GetAccountRow(ctx, "acc2")
	if err != nil || row == nil {
		t.Fatalf("GetAccountRow acc2 = %+v, %v", row, err)
	}
	if row.MaxGroups != 500 || row.Status != domain.AccountActive || !row.CreatedAt.Equal(clk.t) || !row.UpdatedAt.Equal(clk.t) {
		t.Fatalf("defaults wrong: %+v", row)
	}
	if row.HasToken() {
		t.Fatal("CreateAccount must not set token hash")
	}
	row1, _ := r.GetAccountRow(ctx, "acc1")
	if row1.PhoneMasked != "55**1" || row1.ProxyURL != "http://p" || row1.MaxGroups != 20 || row1.Status != domain.AccountPaused || row1.HasToken() {
		t.Fatalf("acc1 wrong: %+v", row1)
	}
	if missing, err := r.GetAccountRow(ctx, "nope"); missing != nil || err != nil {
		t.Fatalf("missing GetAccountRow = %+v, %v", missing, err)
	}

	// UpdateAccount 局部更新
	clk.advance(time.Minute)
	phone := "55**9"
	status := domain.AccountBanned
	upd, err := r.UpdateAccount(ctx, "acc1", domain.AccountPatch{PhoneMasked: &phone, Status: &status})
	if err != nil {
		t.Fatal(err)
	}
	if upd.PhoneMasked != "55**9" || upd.Status != domain.AccountBanned || upd.ProxyURL != "http://p" || upd.MaxGroups != 20 {
		t.Fatalf("UpdateAccount patch wrong: %+v", upd)
	}
	row1, _ = r.GetAccountRow(ctx, "acc1")
	if !row1.CreatedAt.Equal(clk.t.Add(-time.Minute)) || !row1.UpdatedAt.Equal(clk.t) {
		t.Fatalf("updated_at not bumped: created=%v updated=%v", row1.CreatedAt, row1.UpdatedAt)
	}
	if _, err := r.UpdateAccount(ctx, "nope", domain.AccountPatch{PhoneMasked: &phone}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("UpdateAccount missing err = %v, want ErrNotFound", err)
	}

	// CountAccountsByStatus
	counts, err := r.CountAccountsByStatus(ctx)
	if err != nil || counts["ACTIVE"] != 1 || counts["BANNED"] != 1 || counts["PAUSED"] != 0 {
		t.Fatalf("CountAccountsByStatus = %v, %v", counts, err)
	}

	// ListAccountRows 按 account_id 排序
	rows, err := r.ListAccountRows(ctx)
	if err != nil || len(rows) != 2 || rows[0].AccountID != "acc1" || rows[1].AccountID != "acc2" {
		t.Fatalf("ListAccountRows = %+v, %v", rows, err)
	}

	// 已有方法也要维护 created_at / updated_at
	clk.advance(time.Minute)
	_ = r.HeartbeatAccount(ctx, "acc3", clk.t)
	row3, _ := r.GetAccountRow(ctx, "acc3")
	if row3 == nil || !row3.CreatedAt.Equal(clk.t) || !row3.UpdatedAt.Equal(clk.t) {
		t.Fatalf("HeartbeatAccount meta wrong: %+v", row3)
	}
	clk.advance(time.Minute)
	_ = r.SetAccountToken(ctx, "acc3", "hash")
	row3, _ = r.GetAccountRow(ctx, "acc3")
	if !row3.HasToken() || !row3.CreatedAt.Equal(clk.t.Add(-time.Minute)) || !row3.UpdatedAt.Equal(clk.t) {
		t.Fatalf("SetAccountToken meta wrong: %+v", row3)
	}
}

// ---------------- 群策略 ----------------

func TestMemoryAdminPolicies(t *testing.T) {
	r, _ := newTestRepo()
	p1 := domain.NewGroupPolicy(2001, "acc1")
	p2 := domain.NewGroupPolicy(2002, "acc1")
	p3 := domain.NewGroupPolicy(3001, "acc2")
	for _, p := range []domain.GroupPolicy{p1, p2, p3} {
		if err := r.SavePolicyRow(ctx, domain.GroupPolicyRow{GroupPolicy: p, Title: "Group " + itoa64(p.ChatID)}); err != nil {
			t.Fatal(err)
		}
	}
	if ok, _ := r.PolicyExists(ctx, 2001); !ok {
		t.Fatal("PolicyExists(2001) should be true")
	}
	if ok, _ := r.PolicyExists(ctx, 9999); ok {
		t.Fatal("PolicyExists(9999) should be false")
	}
	row, err := r.GetPolicyRow(ctx, 2001)
	if err != nil || row == nil || row.Title != "Group 2001" || row.AccountID != "acc1" {
		t.Fatalf("GetPolicyRow = %+v, %v", row, err)
	}
	if missing, _ := r.GetPolicyRow(ctx, 9999); missing != nil {
		t.Fatalf("missing GetPolicyRow = %+v", missing)
	}
	// GetPolicy 不含 title；UpsertPolicy 不破坏 title
	got, _ := r.GetPolicy(ctx, 2001)
	if got == nil || got.AccountID != "acc1" {
		t.Fatalf("GetPolicy = %+v", got)
	}
	row.Keywords = []string{"kw"}
	row.Title = "mutated"
	_ = r.SavePolicyRow(ctx, *row)
	again, _ := r.GetPolicyRow(ctx, 2001)
	if again.Title != "mutated" || len(again.Keywords) != 1 {
		t.Fatalf("SavePolicyRow roundtrip wrong: %+v", again)
	}

	// 过滤：account_id / q（chat_id 前缀或 title 模糊）/ 分页
	all, total, err := r.ListPolicies(ctx, domain.PolicyFilter{Limit: 50})
	if err != nil || total != 3 || len(all) != 3 || all[0].ChatID != 2001 || all[2].ChatID != 3001 {
		t.Fatalf("ListPolicies all = %+v total=%d err=%v", all, total, err)
	}
	acc1, total, _ := r.ListPolicies(ctx, domain.PolicyFilter{AccountID: "acc1"})
	if total != 2 || len(acc1) != 2 || acc1[0].AccountID != "acc1" {
		t.Fatalf("ListPolicies account filter = %+v total=%d", acc1, total)
	}
	prefix, total, _ := r.ListPolicies(ctx, domain.PolicyFilter{Q: "200"})
	if total != 2 || len(prefix) != 2 {
		t.Fatalf("ListPolicies q prefix = %+v total=%d", prefix, total)
	}
	byTitle, total, _ := r.ListPolicies(ctx, domain.PolicyFilter{Q: "group 3001"})
	if total != 1 || len(byTitle) != 1 || byTitle[0].ChatID != 3001 {
		t.Fatalf("ListPolicies q title = %+v total=%d", byTitle, total)
	}
	page2, total, _ := r.ListPolicies(ctx, domain.PolicyFilter{Limit: 2, Offset: 2})
	if total != 3 || len(page2) != 1 || page2[0].ChatID != 3001 {
		t.Fatalf("ListPolicies paging = %+v total=%d", page2, total)
	}
	beyond, total, _ := r.ListPolicies(ctx, domain.PolicyFilter{Limit: 2, Offset: 10})
	if total != 3 || len(beyond) != 0 {
		t.Fatalf("ListPolicies beyond = %+v total=%d", beyond, total)
	}
}

// ---------------- 工单 ----------------

func TestMemoryAdminTickets(t *testing.T) {
	r, clk := newTestRepo()
	_ = r.InsertTicket(ctx, domain.HumanTicketInput{ChatID: 1001, ChatTitle: "A", AnchorMsgID: 1, TaskID: "t1", Reason: "low_conf", Number: "N1", SenderName: "u1", Detail: "d1"})
	clk.advance(time.Second)
	_ = r.InsertTicket(ctx, domain.HumanTicketInput{ChatID: 1002, ChatTitle: "B", AnchorMsgID: 2, TaskID: "t2", Reason: "Timeout", Number: "N2"})
	clk.advance(time.Second)
	_ = r.InsertTicket(ctx, domain.HumanTicketInput{ChatID: 1001, ChatTitle: "A", AnchorMsgID: 3, TaskID: "t3", Reason: "low_conf", Number: "N3"})

	all, total, err := r.ListTickets(ctx, domain.TicketFilter{Limit: 20})
	if err != nil || total != 3 || len(all) != 3 {
		t.Fatalf("ListTickets all = %+v total=%d err=%v", all, total, err)
	}
	// 默认 created_at DESC：最新在前
	if all[0].TicketID != 3 || all[0].ChatTitle != "A" || all[2].TicketID != 1 || all[2].SenderName != "u1" || all[2].Detail != "d1" {
		t.Fatalf("ListTickets order/fields wrong: %+v", all)
	}
	open := false
	openList, total, _ := r.ListTickets(ctx, domain.TicketFilter{Resolved: &open})
	if total != 3 || len(openList) != 3 {
		t.Fatalf("ListTickets open = %+v total=%d", openList, total)
	}
	chat := int64(1001)
	byChat, total, _ := r.ListTickets(ctx, domain.TicketFilter{ChatID: &chat})
	if total != 2 || len(byChat) != 2 {
		t.Fatalf("ListTickets chat filter = %+v total=%d", byChat, total)
	}
	byReason, total, _ := r.ListTickets(ctx, domain.TicketFilter{Reason: "timeout"})
	if total != 1 || byReason[0].TicketID != 2 {
		t.Fatalf("ListTickets reason filter (case-insensitive) = %+v total=%d", byReason, total)
	}
	page, total, _ := r.ListTickets(ctx, domain.TicketFilter{Limit: 2, Offset: 2})
	if total != 3 || len(page) != 1 || page[0].TicketID != 1 {
		t.Fatalf("ListTickets paging = %+v total=%d", page, total)
	}

	// ResolveTicket
	clk.advance(time.Minute)
	changed, err := r.ResolveTicket(ctx, 1, "ops", clk.t)
	if err != nil || !changed {
		t.Fatalf("ResolveTicket = %v, %v", changed, err)
	}
	resolved := true
	resList, total, _ := r.ListTickets(ctx, domain.TicketFilter{Resolved: &resolved})
	if total != 1 || resList[0].TicketID != 1 || !resList[0].Resolved || resList[0].ResolvedBy != "ops" || resList[0].ResolvedAt == nil || !resList[0].ResolvedAt.Equal(clk.t) {
		t.Fatalf("resolved ticket wrong: %+v", resList)
	}
	// 幂等：再次 resolve 返回 changed=false，不改写 resolvedBy / resolvedAt
	clk.advance(time.Minute)
	changed, err = r.ResolveTicket(ctx, 1, "other", clk.t)
	if err != nil || changed {
		t.Fatalf("idempotent ResolveTicket = %v, %v", changed, err)
	}
	resList, _, _ = r.ListTickets(ctx, domain.TicketFilter{Resolved: &resolved})
	if resList[0].ResolvedBy != "ops" || !resList[0].ResolvedAt.Equal(clk.t.Add(-time.Minute)) {
		t.Fatalf("idempotent resolve must not overwrite: %+v", resList[0])
	}
	// 不存在 → ErrNotFound
	if changed, err := r.ResolveTicket(ctx, 999, "ops", clk.t); !errors.Is(err, ErrNotFound) || changed {
		t.Fatalf("ResolveTicket missing = %v, %v", changed, err)
	}
	if n, _ := r.CountOpenTickets(ctx); n != 2 {
		t.Fatalf("CountOpenTickets = %d, want 2", n)
	}
}

// ---------------- 日志 ----------------

func TestMemoryAdminLogs(t *testing.T) {
	r, clk := newTestRepo()
	base := clk.t
	_ = r.InsertLog(ctx, domain.MessageLogInput{TaskID: "t1", ChatID: 1001, AccountID: "acc1", AnchorMsgID: 11, TierUsed: "L0", UserText: "hi", Status: domain.LogReplied, Reason: "quick", ImageMeta: []any{}})
	clk.advance(time.Second)
	_ = r.InsertLog(ctx, domain.MessageLogInput{TaskID: "t2", ChatID: 1002, AccountID: "acc2", AnchorMsgID: 22, TierUsed: "L2_VISION", UserText: "img", ImageMeta: map[string]any{"w": 1}, Status: domain.LogHuman, Reason: "low_conf"})
	clk.advance(time.Second)
	_ = r.InsertLog(ctx, domain.MessageLogInput{TaskID: "t3", ChatID: 1001, AccountID: "acc1", AnchorMsgID: 33, TierUsed: "L1", Status: domain.LogSkipped, Reason: "no_trigger"})

	all, total, err := r.ListLogs(ctx, domain.LogFilter{})
	if err != nil || total != 3 || len(all) != 3 {
		t.Fatalf("ListLogs all = %+v total=%d err=%v", all, total, err)
	}
	// created_at DESC：最新在前；id 递增
	if all[0].TaskID != "t3" || all[2].TaskID != "t1" || all[0].ID <= all[2].ID {
		t.Fatalf("ListLogs order wrong: %+v", all)
	}
	if all[2].CreatedAt.Before(base) || !all[2].CreatedAt.Equal(base) {
		t.Fatalf("log created_at wrong: %v", all[2].CreatedAt)
	}
	if _, ok := all[1].ImageMeta.(map[string]any); !ok {
		t.Fatalf("image_meta wrong: %#v", all[1].ImageMeta)
	}
	chat := int64(1001)
	byChat, total, _ := r.ListLogs(ctx, domain.LogFilter{ChatID: &chat})
	if total != 2 || len(byChat) != 2 {
		t.Fatalf("ListLogs chat = %+v total=%d", byChat, total)
	}
	byAcc, total, _ := r.ListLogs(ctx, domain.LogFilter{AccountID: "acc2"})
	if total != 1 || byAcc[0].TaskID != "t2" {
		t.Fatalf("ListLogs account = %+v total=%d", byAcc, total)
	}
	byStatus, total, _ := r.ListLogs(ctx, domain.LogFilter{Status: "HUMAN"})
	if total != 1 || byStatus[0].TaskID != "t2" {
		t.Fatalf("ListLogs status = %+v total=%d", byStatus, total)
	}
	byReason, total, _ := r.ListLogs(ctx, domain.LogFilter{Reason: "TRIGGER"})
	if total != 1 || byReason[0].TaskID != "t3" {
		t.Fatalf("ListLogs reason = %+v total=%d", byReason, total)
	}
	anchor := int64(22)
	byAnchor, total, _ := r.ListLogs(ctx, domain.LogFilter{AnchorMsgID: &anchor})
	if total != 1 || byAnchor[0].TaskID != "t2" {
		t.Fatalf("ListLogs anchor = %+v total=%d", byAnchor, total)
	}
	from := base.Add(1500 * time.Millisecond)
	byFrom, total, _ := r.ListLogs(ctx, domain.LogFilter{From: &from})
	if total != 1 || byFrom[0].TaskID != "t3" {
		t.Fatalf("ListLogs from = %+v total=%d", byFrom, total)
	}
	to := base.Add(500 * time.Millisecond)
	byTo, total, _ := r.ListLogs(ctx, domain.LogFilter{To: &to})
	if total != 1 || byTo[0].TaskID != "t1" {
		t.Fatalf("ListLogs to = %+v total=%d", byTo, total)
	}
	page, total, _ := r.ListLogs(ctx, domain.LogFilter{Limit: 1, Offset: 1})
	if total != 3 || len(page) != 1 || page[0].TaskID != "t2" {
		t.Fatalf("ListLogs paging = %+v total=%d", page, total)
	}

	// LogStatusCountsSince
	counts, err := r.LogStatusCountsSince(ctx, base.Add(time.Second))
	if err != nil || counts["HUMAN"] != 1 || counts["SKIPPED"] != 1 || counts["REPLIED"] != 0 {
		t.Fatalf("LogStatusCountsSince = %v, %v", counts, err)
	}
}

// ---------------- 下行 ----------------

func TestMemoryAdminOutbound(t *testing.T) {
	r, clk := newTestRepo()
	enqueue := func(key, account string, chat int64) {
		rec := domain.NewOutbound(domain.OutboundDraft{TaskID: "t-" + key, IdempotencyKey: key, AccountID: account, ChatID: chat, ActionType: domain.OutboundSendReply, Payload: map[string]any{"text": key}})
		if _, err := r.EnqueueOutbound(ctx, rec); err != nil {
			t.Fatal(err)
		}
		clk.advance(time.Second)
	}
	enqueue("k1", "acc1", 1001)
	enqueue("k2", "acc1", 1001)
	enqueue("k3", "acc2", 1002)

	all, total, err := r.ListOutbound(ctx, domain.OutboundFilter{})
	if err != nil || total != 3 || len(all) != 3 {
		t.Fatalf("ListOutbound all = %+v total=%d err=%v", all, total, err)
	}
	// 按 updated_at DESC：k3 最后入队且未被更新 → 最新在前
	if all[0].IdempotencyKey != "k3" || all[2].IdempotencyKey != "k1" || all[0].ID <= all[2].ID {
		t.Fatalf("ListOutbound order wrong: %+v", all)
	}
	if all[2].Payload["text"] != "k1" || all[2].NextRunAt.IsZero() || all[2].UpdatedAt.IsZero() || all[2].MaxAttempts != 5 || all[2].State != domain.OutboundPending {
		t.Fatalf("ListOutbound fields wrong: %+v", all[2])
	}
	byState, total, _ := r.ListOutbound(ctx, domain.OutboundFilter{State: "PENDING"})
	if total != 3 || len(byState) != 3 {
		t.Fatalf("ListOutbound state = %d", total)
	}
	byAcc, total, _ := r.ListOutbound(ctx, domain.OutboundFilter{AccountID: "acc2"})
	if total != 1 || byAcc[0].IdempotencyKey != "k3" {
		t.Fatalf("ListOutbound account = %+v total=%d", byAcc, total)
	}
	chat := int64(1001)
	byChat, total, _ := r.ListOutbound(ctx, domain.OutboundFilter{ChatID: &chat})
	if total != 2 || len(byChat) != 2 {
		t.Fatalf("ListOutbound chat = %+v total=%d", byChat, total)
	}
	page, total, _ := r.ListOutbound(ctx, domain.OutboundFilter{Limit: 2, Offset: 2})
	if total != 3 || len(page) != 1 || page[0].IdempotencyKey != "k1" {
		t.Fatalf("ListOutbound paging = %+v total=%d", page, total)
	}

	// 状态统计
	stats, _ := r.CountOutboundByState(ctx)
	if stats["PENDING"] != 3 {
		t.Fatalf("CountOutboundByState = %v", stats)
	}

	// RetryOutbound：PENDING 不允许
	if _, err := r.RetryOutbound(ctx, "k1", clk.t); !errors.Is(err, ErrInvalidState) {
		t.Fatalf("retry PENDING err = %v, want ErrInvalidState", err)
	}
	if _, err := r.RetryOutbound(ctx, "nope", clk.t); !errors.Is(err, ErrNotFound) {
		t.Fatalf("retry missing err = %v, want ErrNotFound", err)
	}

	// k1 → FAILED（ack 失败）→ retry 重置为 PENDING、attempts=0、next_run_at=now
	if err := r.AckOutbound(ctx, "k1", domain.OutboundAck{Outcome: domain.OutcomeFailed, Error: "boom"}); err != nil {
		t.Fatal(err)
	}
	clk.advance(time.Minute)
	now := clk.t
	state, err := r.RetryOutbound(ctx, "k1", now)
	if err != nil || state != "PENDING" {
		t.Fatalf("retry FAILED = %q, %v", state, err)
	}
	rec, _ := r.GetOutbound(ctx, "k1")
	if rec == nil || rec.State != domain.OutboundPending || rec.Attempts != 0 || rec.LastError != "" {
		t.Fatalf("after retry record = %+v", rec)
	}
	rows, _, _ := r.ListOutbound(ctx, domain.OutboundFilter{AccountID: "acc1"})
	for _, row := range rows {
		if row.IdempotencyKey == "k1" && !row.NextRunAt.Equal(now) {
			t.Fatalf("next_run_at = %v, want %v", row.NextRunAt, now)
		}
	}

	// k2 → DISPATCHED（pull 抢到）→ retry 释放租约（lease_until = now-1s），之后 RequeueExpiredOutbound 回收为 RETRY
	pulled, err := r.PullOutbound(ctx, "acc1", 10, time.Hour)
	if err != nil || len(pulled) != 1 || pulled[0].IdempotencyKey != "k1" {
		t.Fatalf("pull = %+v, %v", pulled, err)
	}
	// k1 现为 DISPATCHED，尝试释放租约
	clk.advance(time.Second)
	now2 := clk.t
	state, err = r.RetryOutbound(ctx, "k1", now2)
	if err != nil || state != "DISPATCHED" {
		t.Fatalf("retry DISPATCHED = %q, %v", state, err)
	}
	rows, _, _ = r.ListOutbound(ctx, domain.OutboundFilter{State: "DISPATCHED"})
	if len(rows) != 1 || rows[0].LeaseUntil == nil || !rows[0].LeaseUntil.Equal(now2.Add(-time.Second)) {
		t.Fatalf("lease_until after release = %+v", rows)
	}
	// 租约已被置为过去 → 回收成 RETRY
	n, err := r.RequeueExpiredOutbound(ctx, now2)
	if err != nil || n != 1 {
		t.Fatalf("RequeueExpiredOutbound = %d, %v", n, err)
	}
	rec, _ = r.GetOutbound(ctx, "k1")
	if rec.State != domain.OutboundRetry {
		t.Fatalf("requeued state = %s", rec.State)
	}

	// SENT 不允许 retry
	if err := r.AckOutbound(ctx, "k3", domain.OutboundAck{Outcome: domain.OutcomeSent}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.RetryOutbound(ctx, "k3", clk.t); !errors.Is(err, ErrInvalidState) {
		t.Fatalf("retry SENT err = %v, want ErrInvalidState", err)
	}
}

// ---------------- 审计 / 模板 ----------------

func TestMemoryAdminAuditPage(t *testing.T) {
	r, clk := newTestRepo()
	_ = r.AppendAudit(ctx, "default", "group.update", map[string]any{"chatId": 1}, "admin")
	clk.advance(time.Second)
	_ = r.AppendAudit(ctx, "default", "account.create", map[string]any{"accountId": "acc1"}, "admin")
	clk.advance(time.Second)
	_ = r.AppendAudit(ctx, "other", "group.update", nil, "x")
	clk.advance(time.Second)
	_ = r.AppendAudit(ctx, "default", "group.update", map[string]any{"chatId": 2}, "token")

	all, total, err := r.ListAuditPage(ctx, "default", "", 50, 0)
	if err != nil || total != 3 || len(all) != 3 {
		t.Fatalf("ListAuditPage all = %+v total=%d err=%v", all, total, err)
	}
	// id DESC
	if all[0].Action != "group.update" || all[0].Actor != "token" || all[2].Action != "group.update" || all[2].Actor != "admin" {
		t.Fatalf("ListAuditPage order wrong: %+v", all)
	}
	onlyGroup, total, _ := r.ListAuditPage(ctx, "default", "group.update", 50, 0)
	if total != 2 || len(onlyGroup) != 2 || onlyGroup[0].Actor != "token" {
		t.Fatalf("ListAuditPage action filter = %+v total=%d", onlyGroup, total)
	}
	page, total, _ := r.ListAuditPage(ctx, "default", "", 2, 1)
	if total != 3 || len(page) != 2 || page[0].Action != "account.create" || page[1].Action != "group.update" {
		t.Fatalf("ListAuditPage paging = %+v total=%d", page, total)
	}
	if beyond, total, _ := r.ListAuditPage(ctx, "default", "", 2, 10); total != 3 || len(beyond) != 0 {
		t.Fatalf("ListAuditPage beyond = %+v total=%d", beyond, total)
	}
	// detail 深拷贝隔离
	page[0].Detail.(map[string]any)["accountId"] = "mutated"
	again, _, _ := r.ListAuditPage(ctx, "default", "account.create", 50, 0)
	if again[0].Detail.(map[string]any)["accountId"] != "acc1" {
		t.Fatal("audit detail must be cloned")
	}
}

func TestMemoryAdminTemplateOverrides(t *testing.T) {
	r, clk := newTestRepo()
	// 初始没有覆盖
	ov, err := r.ListTemplateOverrides(ctx)
	if err != nil || len(ov) != 0 {
		t.Fatalf("initial overrides = %+v, %v", ov, err)
	}
	_ = r.SaveTemplate(ctx, "default", "refunded", "已退款", "alice")
	clk.advance(time.Second)
	_ = r.SaveTemplate(ctx, "default", "refunded", "退了2", "bob")
	_ = r.SaveTemplate(ctx, "default", "ask_order_number", "给单号", "alice")
	ov, err = r.ListTemplateOverrides(ctx)
	if err != nil || len(ov) != 2 {
		t.Fatalf("overrides = %+v, %v", ov, err)
	}
	// 按 key 排序
	if ov[0].Key != "ask_order_number" || ov[0].Text != "给单号" || ov[0].UpdatedBy != "alice" {
		t.Fatalf("override[0] = %+v", ov[0])
	}
	if ov[1].Key != "refunded" || ov[1].Text != "退了2" || ov[1].UpdatedBy != "bob" || !ov[1].UpdatedAt.Equal(clk.t) {
		t.Fatalf("override[1] = %+v", ov[1])
	}
	// 设置快照同步更新
	s, _ := r.LoadSettings(ctx, "default")
	if s.Templates["refunded"] != "退了2" {
		t.Fatalf("settings template = %q", s.Templates["refunded"])
	}
}
