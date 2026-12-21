package repo

import (
	"context"
	"reflect"
	"testing"
	"time"

	"telegram-cs-go/internal/domain"
	"telegram-cs-go/internal/scenario"
)

var testPack = mustLoadTestPack()

func mustLoadTestPack() *scenario.ScenarioPack {
	p, err := scenario.LoadDir("../../scenario-packs/pix")
	if err != nil {
		panic(err)
	}
	return p
}

type testClock struct{ t time.Time }

func (c *testClock) now() time.Time          { return c.t }
func (c *testClock) advance(d time.Duration) { c.t = c.t.Add(d) }

func newTestRepo() (*MemoryRepository, *testClock) {
	clk := &testClock{t: time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC)}
	return NewMemory(testPack, &MemoryOptions{Now: clk.now}), clk
}

var ctx = context.Background()

// ---------------- settings ----------------

func TestMemorySettingsDefaults(t *testing.T) {
	r, clk := newTestRepo()
	s, err := r.LoadSettings(ctx, "default")
	if err != nil {
		t.Fatal(err)
	}
	if s.Version != 1 || s.UpdatedBy != "seed" || !s.UpdatedAt.Equal(clk.t) {
		t.Fatalf("meta wrong: %+v", s)
	}
	if s.Rates[domain.ScopeNormal].Rate != 5.605 || s.Rates[domain.ScopeNormal].Mode != domain.ModeBot {
		t.Fatalf("normal rate wrong: %+v", s.Rates[domain.ScopeNormal])
	}
	if s.Rates[domain.ScopeVIP].Rate != 5.603 || s.Rates[domain.ScopeVIP].Mode != domain.ModeManual {
		t.Fatalf("vip rate wrong: %+v", s.Rates[domain.ScopeVIP])
	}
	if len(s.KeywordGroups) != 3 || len(s.Templates) == 0 || s.VipGroups == nil || len(s.VipGroups) != 0 {
		t.Fatalf("settings content wrong: %+v", s)
	}
	// 返回副本隔离
	s.KeywordGroups[0].Keywords[0] = "mutated"
	s.Rates[domain.ScopeNormal] = domain.RateSetting{}
	s2, _ := r.LoadSettings(ctx, "default")
	if s2.KeywordGroups[0].Keywords[0] == "mutated" || s2.Rates[domain.ScopeNormal].Rate != 5.605 {
		t.Fatal("LoadSettings must return a deep copy")
	}
}

func TestMemorySettingsMutations(t *testing.T) {
	r, clk := newTestRepo()

	// bump version
	clk.advance(time.Minute)
	v, err := r.BumpSettingsVersion(ctx, "default", "alice")
	if err != nil || v != 2 {
		t.Fatalf("BumpSettingsVersion = %d, %v", v, err)
	}
	meta, _ := r.GetSettingsMeta(ctx, "default")
	if meta.Version != 2 || meta.UpdatedBy != "alice" || !meta.UpdatedAt.Equal(clk.t) {
		t.Fatalf("meta after bump wrong: %+v", meta)
	}

	// rates / fees
	if err := r.SaveRate(ctx, "default", domain.RateSetting{Scope: domain.ScopeVIP, Rate: 6.1, Mode: domain.ModeBot, UpdatedBy: "alice", UpdatedAt: clk.t}); err != nil {
		t.Fatal(err)
	}
	if err := r.SaveFee(ctx, "default", domain.FeeSetting{Scope: domain.ScopeNormal, CollectPct: 2.5, PayoutPct: 0.8, UpdatedBy: "alice", UpdatedAt: clk.t}); err != nil {
		t.Fatal(err)
	}
	s, _ := r.LoadSettings(ctx, "default")
	if s.Rates[domain.ScopeVIP].Rate != 6.1 || s.Rates[domain.ScopeVIP].Mode != domain.ModeBot {
		t.Fatalf("SaveRate not applied: %+v", s.Rates[domain.ScopeVIP])
	}
	if s.Fees[domain.ScopeNormal].CollectPct != 2.5 || s.Fees[domain.ScopeNormal].PayoutPct != 0.8 {
		t.Fatalf("SaveFee not applied: %+v", s.Fees[domain.ScopeNormal])
	}

	// vip groups: dedupe + sort asc
	_ = r.AddVipGroups(ctx, "default", []int64{300, 100, 300}, "alice")
	_ = r.AddVipGroups(ctx, "default", []int64{200}, "alice")
	s, _ = r.LoadSettings(ctx, "default")
	if !reflect.DeepEqual(s.VipGroups, []int64{100, 200, 300}) {
		t.Fatalf("vip groups = %v", s.VipGroups)
	}
	_ = r.RemoveVipGroup(ctx, "default", 200, "alice")
	_ = r.RemoveVipGroup(ctx, "default", 999, "alice")
	s, _ = r.LoadSettings(ctx, "default")
	if !reflect.DeepEqual(s.VipGroups, []int64{100, 300}) {
		t.Fatalf("vip groups after remove = %v", s.VipGroups)
	}

	// keyword group: replace existing / append new
	g := domain.KeywordGroupSetting{GroupKey: "channel_status", Name: "新名字", Priority: 11, Enabled: false, ActiveReplyText: "新话术",
		Keywords: []string{"k1"}, Presets: []domain.KeywordPreset{{Label: "l", Text: "新话术", Sort: 0}}, UpdatedBy: "alice", UpdatedAt: clk.t}
	_ = r.SaveKeywordGroup(ctx, "default", g)
	g2 := domain.KeywordGroupSetting{GroupKey: "brand_new", Name: "新组", Priority: 5, Enabled: true, ActiveReplyText: "t", Keywords: []string{"a"}, UpdatedBy: "alice", UpdatedAt: clk.t}
	_ = r.SaveKeywordGroup(ctx, "default", g2)
	g.Keywords[0] = "mutated-after-save"
	s, _ = r.LoadSettings(ctx, "default")
	if len(s.KeywordGroups) != 4 {
		t.Fatalf("keyword groups len = %d", len(s.KeywordGroups))
	}
	if s.KeywordGroups[0].Name != "新名字" || s.KeywordGroups[0].Priority != 11 || s.KeywordGroups[0].Enabled || s.KeywordGroups[0].ActiveReplyText != "新话术" {
		t.Fatalf("keyword group replace wrong: %+v", s.KeywordGroups[0])
	}
	if s.KeywordGroups[0].Keywords[0] != "k1" {
		t.Fatal("SaveKeywordGroup must clone input")
	}
	if s.KeywordGroups[3].GroupKey != "brand_new" {
		t.Fatalf("new keyword group not appended: %+v", s.KeywordGroups[3])
	}

	// templates
	_ = r.SaveTemplate(ctx, "default", "refunded", "已退款", "alice")
	_ = r.SaveTemplate(ctx, "default", "brand_new_tpl", "x", "alice")
	s, _ = r.LoadSettings(ctx, "default")
	if s.Templates["refunded"] != "已退款" || s.Templates["brand_new_tpl"] != "x" {
		t.Fatalf("templates wrong: %q %q", s.Templates["refunded"], s.Templates["brand_new_tpl"])
	}
}

func TestMemoryAudit(t *testing.T) {
	r, clk := newTestRepo()
	_ = r.AppendAudit(ctx, "default", "a1", map[string]any{"x": 1}, "alice")
	clk.advance(time.Second)
	_ = r.AppendAudit(ctx, "default", "a2", nil, "bob")
	_ = r.AppendAudit(ctx, "other", "a3", nil, "eve")
	_ = r.AppendAudit(ctx, "default", "a4", map[string]any{"y": "z"}, "carol")

	got, _ := r.ListAudit(ctx, "default", 2)
	if len(got) != 2 || got[0].Action != "a4" || got[1].Action != "a2" {
		t.Fatalf("ListAudit limit/order wrong: %+v", got)
	}
	if got[0].ID <= got[1].ID || got[0].Actor != "carol" || !got[0].CreatedAt.Equal(clk.t) {
		t.Fatalf("audit entry fields wrong: %+v", got[0])
	}
	all, _ := r.ListAudit(ctx, "default", 0) // limit<=0: 与 JS slice(-0) 一致返回全部（倒序）
	if len(all) != 3 || all[0].Action != "a4" || all[2].Action != "a1" {
		t.Fatalf("ListAudit all wrong: %+v", all)
	}
	if got[1].Detail != nil {
		t.Fatalf("nil detail should stay nil, got %#v", got[1].Detail)
	}
	// detail clone isolation
	got1, _ := r.ListAudit(ctx, "default", 1)
	got1[0].Detail.(map[string]any)["y"] = "changed"
	again, _ := r.ListAudit(ctx, "default", 1)
	if again[0].Detail.(map[string]any)["y"] != "z" {
		t.Fatal("audit detail must be cloned")
	}
}

// ---------------- policy / account ----------------

func TestMemoryPolicy(t *testing.T) {
	r, _ := newTestRepo()
	if p, err := r.GetPolicy(ctx, 1); p != nil || err != nil {
		t.Fatalf("missing policy should be nil: %v %v", p, err)
	}
	p := domain.NewGroupPolicy(1001, "acc1")
	p.Keywords = []string{"kw"}
	if err := r.UpsertPolicy(ctx, p); err != nil {
		t.Fatal(err)
	}
	p.Keywords[0] = "mutated"
	got, _ := r.GetPolicy(ctx, 1001)
	if got == nil || got.AccountID != "acc1" || got.Keywords[0] != "kw" {
		t.Fatalf("UpsertPolicy clone wrong: %+v", got)
	}
	got.Keywords[0] = "mutated2"
	again, _ := r.GetPolicy(ctx, 1001)
	if again.Keywords[0] != "kw" {
		t.Fatal("GetPolicy must return clone")
	}

	p2 := domain.NewGroupPolicy(1002, "acc1")
	p2.Enabled = false
	_ = r.UpsertPolicy(ctx, p2)
	p3 := domain.NewGroupPolicy(1003, "acc2")
	_ = r.UpsertPolicy(ctx, p3)
	ids, _ := r.ListGroupsByAccount(ctx, "acc1")
	if !reflect.DeepEqual(ids, []int64{1001}) {
		t.Fatalf("ListGroupsByAccount should only include enabled groups of account: %v", ids)
	}
}

func TestMemoryAccounts(t *testing.T) {
	r, clk := newTestRepo()
	if a, _ := r.GetAccount(ctx, "acc1"); a != nil {
		t.Fatal("missing account should be nil")
	}
	// heartbeat 创建缺省行
	_ = r.HeartbeatAccount(ctx, "acc1", clk.t)
	a, _ := r.GetAccount(ctx, "acc1")
	if a == nil || a.MaxGroups != 500 || a.Status != domain.AccountActive || a.PhoneMasked != "" || a.TokenHash != "" || a.LastEventAt != nil {
		t.Fatalf("heartbeat-created account wrong: %+v", a)
	}
	if a.LastHeartbeatAt == nil || !a.LastHeartbeatAt.Equal(clk.t) {
		t.Fatalf("lastHeartbeatAt wrong: %+v", a.LastHeartbeatAt)
	}

	// token：空 hash 不匹配任何账号
	if a, _ := r.FindAccountByTokenHash(ctx, ""); a != nil {
		t.Fatal("empty token hash must not match")
	}
	_ = r.SetAccountToken(ctx, "acc1", "hash-1")
	_ = r.SetAccountToken(ctx, "acc2", "hash-2") // 不存在 → 创建
	found, _ := r.FindAccountByTokenHash(ctx, "hash-1")
	if found == nil || found.AccountID != "acc1" {
		t.Fatalf("FindAccountByTokenHash wrong: %+v", found)
	}
	acc2, _ := r.GetAccount(ctx, "acc2")
	if acc2 == nil || acc2.TokenHash != "hash-2" || acc2.MaxGroups != 500 || acc2.Status != domain.AccountActive {
		t.Fatalf("SetAccountToken-created account wrong: %+v", acc2)
	}

	// touch event
	_ = r.TouchAccountEvent(ctx, "acc1", clk.t)
	_ = r.TouchAccountEvent(ctx, "nope", clk.t) // 不存在：无操作
	a, _ = r.GetAccount(ctx, "acc1")
	if a.LastEventAt == nil || !a.LastEventAt.Equal(clk.t) {
		t.Fatalf("TouchAccountEvent not applied: %+v", a)
	}

	// upsertAccount 保留 tokenHash / lastEventAt
	_ = r.UpsertAccount(ctx, domain.AccountRow{AccountID: "acc1", PhoneMasked: "55**", MaxGroups: 200, Status: domain.AccountPaused})
	a, _ = r.GetAccount(ctx, "acc1")
	if a.TokenHash != "hash-1" || a.LastEventAt == nil || a.PhoneMasked != "55**" || a.Status != domain.AccountPaused || a.MaxGroups != 200 {
		t.Fatalf("upsertAccount should preserve tokenHash/lastEventAt: %+v", a)
	}
	// 显式传 tokenHash 则覆盖
	_ = r.UpsertAccount(ctx, domain.AccountRow{AccountID: "acc1", TokenHash: "hash-new", Status: domain.AccountActive})
	a, _ = r.GetAccount(ctx, "acc1")
	if a.TokenHash != "hash-new" {
		t.Fatalf("explicit tokenHash should overwrite: %+v", a)
	}

	list, _ := r.ListAccounts(ctx)
	if len(list) != 2 || list[0].AccountID != "acc1" || list[1].AccountID != "acc2" {
		t.Fatalf("ListAccounts order wrong: %+v", list)
	}
}

// ---------------- tasks ----------------

func TestMemoryTasksCRUDAndPatch(t *testing.T) {
	r, clk := newTestRepo()
	if tk, _ := r.GetTask(ctx, "t1"); tk != nil {
		t.Fatal("missing task should be nil")
	}
	dl := clk.t.Add(time.Minute)
	task := domain.TaskRecord{
		TaskID: "t1", BatchID: "b1", TenantID: "default", ChatID: 1001, AccountID: "acc1", UserID: 777, AnchorMsgID: 5001,
		State: domain.StateNew, Payload: map[string]any{"cmd": "trx", "nested": map[string]any{"k": "v"}}, DeadlineAt: &dl,
	}
	_ = r.SaveTask(ctx, task)
	task.Payload["cmd"] = "mutated"
	got, _ := r.GetTask(ctx, "t1")
	if got == nil || got.Payload["cmd"] != "trx" || got.State != domain.StateNew || got.DeadlineAt == nil || !got.DeadlineAt.Equal(dl) {
		t.Fatalf("SaveTask/GetTask wrong: %+v", got)
	}
	got.Payload["nested"].(map[string]any)["k"] = "mutated"
	again, _ := r.GetTask(ctx, "t1")
	if again.Payload["nested"].(map[string]any)["k"] != "v" {
		t.Fatal("GetTask must deep clone payload")
	}

	// patch: shallow merge, state, deadline
	st := domain.StateCmdPending
	newDl := clk.t.Add(2 * time.Minute)
	_ = r.PatchTask(ctx, "t1", domain.TaskPatch{State: &st, Payload: map[string]any{"cmdMsgId": int64(61001)}, SetDeadline: true, DeadlineAt: &newDl})
	got, _ = r.GetTask(ctx, "t1")
	if got.State != domain.StateCmdPending || got.Payload["cmd"] != "trx" || got.Payload["cmdMsgId"] != int64(61001) {
		t.Fatalf("PatchTask merge wrong: %+v", got)
	}
	if got.DeadlineAt == nil || !got.DeadlineAt.Equal(newDl) {
		t.Fatalf("PatchTask deadline wrong: %v", got.DeadlineAt)
	}
	// clear deadline
	_ = r.PatchTask(ctx, "t1", domain.TaskPatch{SetDeadline: true, DeadlineAt: nil})
	got, _ = r.GetTask(ctx, "t1")
	if got.DeadlineAt != nil {
		t.Fatalf("deadline should be cleared: %v", got.DeadlineAt)
	}
	// patch missing task: no-op
	if err := r.PatchTask(ctx, "nope", domain.TaskPatch{State: &st}); err != nil {
		t.Fatal(err)
	}
}

func TestMemoryTasksLookups(t *testing.T) {
	r, clk := newTestRepo()
	mk := func(id string, chat int64, cmd string, upd int64) domain.TaskRecord {
		return domain.TaskRecord{
			TaskID: id, ChatID: chat, AccountID: "acc1", State: domain.StateCmdPending,
			Payload: map[string]any{"cmd": cmd, "updatedAtMs": upd},
		}
	}
	_ = r.SaveTask(ctx, mk("t1", 1001, "trx", 100))
	_ = r.SaveTask(ctx, mk("t2", 1001, "trx", 200))
	_ = r.SaveTask(ctx, mk("t3", 1001, "query", 150))
	t4 := mk("t4", 1001, "trx", 300)
	t4.State = domain.StateWaitingBotReply
	t4.Payload["cmdMsgId"] = int64(61001)
	_ = r.SaveTask(ctx, t4)
	t5 := mk("t5", 1001, "trx", 999) // 非等待状态，不应命中
	t5.State = domain.StateReplied
	_ = r.SaveTask(ctx, t5)
	t6 := mk("t6", 2002, "trx", 500)
	t6.State = domain.StateWaitingBotReply
	t6.Payload["cmdMsgId"] = int64(61001)
	_ = r.SaveTask(ctx, t6)

	w, _ := r.FindWaitingTask(ctx, 1001, "trx")
	if w == nil || w.TaskID != "t4" {
		t.Fatalf("FindWaitingTask should pick latest waiting trx: %+v", w)
	}
	if w, _ := r.FindWaitingTask(ctx, 1001, "cu"); w != nil {
		t.Fatalf("FindWaitingTask cu should be nil: %+v", w)
	}
	byMsg, _ := r.FindWaitingTaskByCmdMsg(ctx, 1001, 61001)
	if byMsg == nil || byMsg.TaskID != "t4" {
		t.Fatalf("FindWaitingTaskByCmdMsg wrong: %+v", byMsg)
	}
	latest, _ := r.FindLatestTaskInState(ctx, 1001, domain.StateReplied)
	if latest == nil || latest.TaskID != "t5" {
		t.Fatalf("FindLatestTaskInState wrong: %+v", latest)
	}

	// claimTask: conditional
	ok, _ := r.ClaimTask(ctx, "t1", domain.StateNew, domain.StateL1Processing)
	if ok {
		t.Fatal("ClaimTask should fail when state differs")
	}
	ok, _ = r.ClaimTask(ctx, "t1", domain.StateCmdPending, domain.StateWaitingBotReply)
	if !ok {
		t.Fatal("ClaimTask should succeed on expected state")
	}
	got, _ := r.GetTask(ctx, "t1")
	if got.State != domain.StateWaitingBotReply || got.Payload["updatedAtMs"] != clk.t.UnixMilli() {
		t.Fatalf("ClaimTask result wrong: %+v", got)
	}
	if ok, _ := r.ClaimTask(ctx, "missing", domain.StateNew, domain.StateFailed); ok {
		t.Fatal("ClaimTask on missing task should be false")
	}

	// listTasksByState
	lst, _ := r.ListTasksByState(ctx, domain.StateWaitingBotReply, 10)
	if len(lst) != 3 || lst[0].TaskID != "t1" || lst[1].TaskID != "t4" || lst[2].TaskID != "t6" {
		t.Fatalf("ListTasksByState wrong: %+v", lst)
	}
	lst, _ = r.ListTasksByState(ctx, domain.StateWaitingBotReply, 2)
	if len(lst) != 2 {
		t.Fatalf("ListTasksByState limit not applied: %d", len(lst))
	}
}

func TestMemoryListDueTasks(t *testing.T) {
	r, clk := newTestRepo()
	past := clk.t.Add(-time.Second)
	exact := clk.t
	future := clk.t.Add(time.Second)
	mk := func(id string, state domain.TaskState, dl *time.Time) {
		_ = r.SaveTask(ctx, domain.TaskRecord{TaskID: id, ChatID: 1001, State: state, Payload: map[string]any{}, DeadlineAt: dl})
	}
	mk("due-past", domain.StateCmdPending, &past)
	mk("due-exact", domain.StateWaitingBotReply, &exact)
	mk("future", domain.StateWaitingBotReply, &future)
	mk("no-deadline", domain.StateWaitingBotReply, nil)
	mk("human", domain.StateHuman, &past)
	mk("replied", domain.StateReplied, &past)
	mk("skipped", domain.StateSkipped, &past)
	mk("failed", domain.StateFailed, &past)

	got, _ := r.ListDueTasks(ctx, clk.t, 10)
	if len(got) != 2 || got[0].TaskID != "due-past" || got[1].TaskID != "due-exact" {
		t.Fatalf("ListDueTasks wrong: %+v", got)
	}
	got, _ = r.ListDueTasks(ctx, clk.t, 1)
	if len(got) != 1 || got[0].TaskID != "due-past" {
		t.Fatalf("ListDueTasks limit wrong: %+v", got)
	}
}

// ---------------- outbound ----------------

func newOut(key, account string, chat int64, action domain.OutboundActionType) domain.OutboundRecord {
	return domain.NewOutbound(domain.OutboundDraft{
		TaskID: "t1", IdempotencyKey: key, TenantID: "default", AccountID: account, ChatID: chat,
		ActionType: action, Payload: map[string]any{"text": key},
	})
}

func TestMemoryOutboundEnqueueIdempotentAndNotify(t *testing.T) {
	r, _ := newTestRepo()
	var notified []string
	r.SubscribeOutboundEnqueued(func(accountID string) { notified = append(notified, accountID) })
	// panic 的监听器不影响入队
	r.SubscribeOutboundEnqueued(func(string) { panic("boom") })

	ok, _ := r.EnqueueOutbound(ctx, newOut("k1", "acc1", 1001, domain.OutboundSendReply))
	if !ok {
		t.Fatal("first enqueue should insert")
	}
	ok, _ = r.EnqueueOutbound(ctx, newOut("k1", "acc1", 1001, domain.OutboundSendReply))
	if ok {
		t.Fatal("duplicate key should be ignored")
	}
	if !reflect.DeepEqual(notified, []string{"acc1"}) {
		t.Fatalf("listener notifications = %v", notified)
	}
	n, _ := r.CountUnackedOutbound(ctx, "acc1")
	if n != 1 {
		t.Fatalf("CountUnackedOutbound = %d", n)
	}
	if n, _ := r.CountUnackedOutbound(ctx, "acc2"); n != 0 {
		t.Fatalf("CountUnackedOutbound other account = %d", n)
	}
}

func TestMemoryOutboundPullFIFOSameChat(t *testing.T) {
	r, clk := newTestRepo()
	_, _ = r.EnqueueOutbound(ctx, newOut("a1", "acc1", 1001, domain.OutboundSendCmd))
	_, _ = r.EnqueueOutbound(ctx, newOut("a2", "acc1", 1001, domain.OutboundSendReply))
	_, _ = r.EnqueueOutbound(ctx, newOut("b1", "acc1", 2002, domain.OutboundSendReply))
	_, _ = r.EnqueueOutbound(ctx, newOut("x1", "acc2", 3003, domain.OutboundSendReply))

	pulled, _ := r.PullOutbound(ctx, "acc1", 10, 30*time.Second)
	if len(pulled) != 2 {
		t.Fatalf("same-chat FIFO: want 2 (one per chat), got %d: %+v", len(pulled), pulled)
	}
	if pulled[0].IdempotencyKey != "a1" || pulled[1].IdempotencyKey != "b1" {
		t.Fatalf("pull order wrong: %s, %s", pulled[0].IdempotencyKey, pulled[1].IdempotencyKey)
	}
	if pulled[0].State != domain.OutboundDispatched || pulled[0].Attempts != 1 {
		t.Fatalf("pulled record should be DISPATCHED attempts=1: %+v", pulled[0])
	}

	// 群 1001 有 DISPATCHED 未 ack → 后面的 a2 不下发；acc2 独立
	pulled, _ = r.PullOutbound(ctx, "acc1", 10, 30*time.Second)
	if len(pulled) != 0 {
		t.Fatalf("chat blocked by DISPATCHED should not pull: %+v", pulled)
	}
	pulled, _ = r.PullOutbound(ctx, "acc2", 10, 30*time.Second)
	if len(pulled) != 1 || pulled[0].IdempotencyKey != "x1" {
		t.Fatalf("acc2 pull wrong: %+v", pulled)
	}

	// ack a1 → a2 可下发（且是新一轮 attempts=1）
	_ = r.AckOutbound(ctx, "a1", domain.OutboundAck{Outcome: domain.OutcomeSent, SentMsgID: domain.Ptr(int64(90001))})
	pulled, _ = r.PullOutbound(ctx, "acc1", 10, 30*time.Second)
	if len(pulled) != 1 || pulled[0].IdempotencyKey != "a2" || pulled[0].Attempts != 1 {
		t.Fatalf("after ack, a2 should be pullable: %+v", pulled)
	}

	// ack a2 → 群 1001 无待发；b1 仍在等待转发端 ack → unacked=1
	_ = r.AckOutbound(ctx, "a2", domain.OutboundAck{Outcome: domain.OutcomeSent, SentMsgID: domain.Ptr(int64(90002))})
	pulled, _ = r.PullOutbound(ctx, "acc1", 10, 30*time.Second)
	if len(pulled) != 0 {
		t.Fatalf("nothing left for acc1: %+v", pulled)
	}
	n, _ := r.CountUnackedOutbound(ctx, "acc1")
	if n != 1 {
		t.Fatalf("b1 still dispatched, unacked = %d", n)
	}
	_ = r.AckOutbound(ctx, "b1", domain.OutboundAck{Outcome: domain.OutcomeSent, SentMsgID: domain.Ptr(int64(90003))})
	n, _ = r.CountUnackedOutbound(ctx, "acc1")
	if n != 0 {
		t.Fatalf("unacked after all sent = %d", n)
	}
	_ = clk
}

func TestMemoryOutboundAckIdempotentAndRetry(t *testing.T) {
	r, clk := newTestRepo()
	rec := newOut("k1", "acc1", 1001, domain.OutboundSendCmd)
	rec.MaxAttempts = 2
	_, _ = r.EnqueueOutbound(ctx, rec)
	pulled, _ := r.PullOutbound(ctx, "acc1", 10, 30*time.Second)
	if len(pulled) != 1 || pulled[0].Attempts != 1 {
		t.Fatalf("first pull wrong: %+v", pulled)
	}

	// RETRY：attempts=1 < 2 → RETRY，nextRunAt = now + retryAfterMs
	_ = r.AckOutbound(ctx, "k1", domain.OutboundAck{Outcome: domain.OutcomeRetry, Error: "FLOOD_WAIT_5", RetryAfterMs: domain.Ptr(6000)})
	o, _ := r.GetOutbound(ctx, "k1")
	if o.State != domain.OutboundRetry || o.LastError != "FLOOD_WAIT_5" {
		t.Fatalf("after retry ack wrong: %+v", o)
	}
	// 下一轮未到时间：不可拉取
	if p, _ := r.PullOutbound(ctx, "acc1", 10, 30*time.Second); len(p) != 0 {
		t.Fatalf("retry not due yet should not pull: %+v", p)
	}
	clk.advance(6000 * time.Millisecond)
	pulled, _ = r.PullOutbound(ctx, "acc1", 10, 30*time.Second)
	if len(pulled) != 1 || pulled[0].Attempts != 2 {
		t.Fatalf("retry due should pull with attempts=2: %+v", pulled)
	}
	// 再次 RETRY：attempts=2 >= max 2 → FAILED，lastError 保留 ack.error
	_ = r.AckOutbound(ctx, "k1", domain.OutboundAck{Outcome: domain.OutcomeRetry, Error: "FLOOD_WAIT_9"})
	o, _ = r.GetOutbound(ctx, "k1")
	if o.State != domain.OutboundFailed || o.LastError != "FLOOD_WAIT_9" {
		t.Fatalf("max attempts should FAILED: %+v", o)
	}

	// 终态幂等：之后 SENT / RETRY / FAILED 的 ack 都被忽略
	_ = r.AckOutbound(ctx, "k1", domain.OutboundAck{Outcome: domain.OutcomeSent, SentMsgID: domain.Ptr(int64(1))})
	_ = r.AckOutbound(ctx, "k1", domain.OutboundAck{Outcome: domain.OutcomeRetry, Error: "x"})
	_ = r.AckOutbound(ctx, "k1", domain.OutboundAck{Outcome: domain.OutcomeFailed, Error: "y"})
	o, _ = r.GetOutbound(ctx, "k1")
	if o.State != domain.OutboundFailed || o.LastError != "FLOOD_WAIT_9" || o.SentMsgID != nil {
		t.Fatalf("terminal state must be immutable: %+v", o)
	}

	// SENT 后终态幂等
	_, _ = r.EnqueueOutbound(ctx, newOut("k2", "acc1", 1001, domain.OutboundSendReply))
	_, _ = r.PullOutbound(ctx, "acc1", 10, 30*time.Second)
	_ = r.AckOutbound(ctx, "k2", domain.OutboundAck{Outcome: domain.OutcomeSent, SentMsgID: domain.Ptr(int64(70001))})
	_ = r.AckOutbound(ctx, "k2", domain.OutboundAck{Outcome: domain.OutcomeFailed, Error: "late"})
	o, _ = r.GetOutbound(ctx, "k2")
	if o.State != domain.OutboundSent || o.SentMsgID == nil || *o.SentMsgID != 70001 || o.LastError != "" {
		t.Fatalf("SENT record wrong or not idempotent: %+v", o)
	}
	// 非终态直接 FAILED
	_, _ = r.EnqueueOutbound(ctx, newOut("k3", "acc1", 1001, domain.OutboundSendReply))
	_, _ = r.PullOutbound(ctx, "acc1", 10, 30*time.Second)
	_ = r.AckOutbound(ctx, "k3", domain.OutboundAck{Outcome: domain.OutcomeFailed, Error: "CHAT_WRITE_FORBIDDEN"})
	o, _ = r.GetOutbound(ctx, "k3")
	if o.State != domain.OutboundFailed || o.LastError != "CHAT_WRITE_FORBIDDEN" {
		t.Fatalf("FAILED ack wrong: %+v", o)
	}
	// 未知 key 的 ack：无操作
	if err := r.AckOutbound(ctx, "nope", domain.OutboundAck{Outcome: domain.OutcomeSent}); err != nil {
		t.Fatal(err)
	}
}

func TestMemoryOutboundLeaseRequeueAndListByTask(t *testing.T) {
	r, clk := newTestRepo()
	_, _ = r.EnqueueOutbound(ctx, newOut("k1", "acc1", 1001, domain.OutboundSendReply))
	_, _ = r.EnqueueOutbound(ctx, newOut("k2", "acc2", 2002, domain.OutboundSendReply))

	if p, _ := r.PullOutbound(ctx, "acc1", 10, 30*time.Second); len(p) != 1 {
		t.Fatalf("pull k1 failed: %+v", p)
	}
	// 租约未过期：不回收
	if n, _ := r.RequeueExpiredOutbound(ctx, clk.t.Add(29*time.Second)); n != 0 {
		t.Fatalf("lease not expired yet, requeued=%d", n)
	}
	// 租约到期：DISPATCHED → RETRY，nextRunAt=now
	clk.advance(30 * time.Second)
	if n, _ := r.RequeueExpiredOutbound(ctx, clk.t); n != 1 {
		t.Fatalf("lease expired, requeued=%d", n)
	}
	o, _ := r.GetOutbound(ctx, "k1")
	if o.State != domain.OutboundRetry {
		t.Fatalf("requeued record should be RETRY: %+v", o)
	}
	pulled, _ := r.PullOutbound(ctx, "acc1", 10, 30*time.Second)
	if len(pulled) != 1 || pulled[0].IdempotencyKey != "k1" || pulled[0].Attempts != 2 {
		t.Fatalf("requeued record should be pullable with attempts=2: %+v", pulled)
	}

	list, _ := r.ListOutboundByTask(ctx, "t1")
	if len(list) != 2 || list[0].IdempotencyKey != "k1" || list[1].IdempotencyKey != "k2" {
		t.Fatalf("ListOutboundByTask wrong: %+v", list)
	}
	if got, _ := r.GetOutbound(ctx, "nope"); got != nil {
		t.Fatal("missing outbound should be nil")
	}
}

func TestMemoryOutboundPullDueAndLimit(t *testing.T) {
	r, clk := newTestRepo()
	for i, key := range []string{"k1", "k2", "k3"} {
		_, _ = r.EnqueueOutbound(ctx, newOut(key, "acc1", int64(1000+i), domain.OutboundSendReply))
	}
	// limit=2：每群一条，最多 2 条
	pulled, _ := r.PullOutbound(ctx, "acc1", 2, 30*time.Second)
	if len(pulled) != 2 || pulled[0].IdempotencyKey != "k1" || pulled[1].IdempotencyKey != "k2" {
		t.Fatalf("limit=2 wrong: %+v", pulled)
	}
	// 第三条群无 DISPATCHED → 可拉
	pulled, _ = r.PullOutbound(ctx, "acc1", 2, 30*time.Second)
	if len(pulled) != 1 || pulled[0].IdempotencyKey != "k3" {
		t.Fatalf("third chat should pull: %+v", pulled)
	}
	_ = clk
}

// ---------------- logs / tickets ----------------

func TestMemoryLogsAndTickets(t *testing.T) {
	r, clk := newTestRepo()
	_ = r.InsertLog(ctx, domain.MessageLogInput{TaskID: "t1", ChatID: 1001, AccountID: "acc1", BatchID: "b1", AnchorMsgID: 5001, TierUsed: "L0", Status: domain.LogReplied, Reason: "quick"})
	_ = r.InsertLog(ctx, domain.MessageLogInput{TaskID: "t2", ChatID: 1001, AccountID: "acc1", BatchID: "b2", AnchorMsgID: 5002, TierUsed: "L2_VISION", Status: domain.LogHuman, Reason: "low_conf"})
	if len(r.Logs()) != 2 || r.Logs()[0].TaskID != "t1" || r.Logs()[1].Status != domain.LogHuman {
		t.Fatalf("Logs wrong: %+v", r.Logs())
	}

	_ = r.InsertTicket(ctx, domain.HumanTicketInput{ChatID: 1001, AnchorMsgID: 5001, TaskID: "t1", Reason: "low_conf", Number: "TX1"})
	_ = r.InsertTicket(ctx, domain.HumanTicketInput{ChatID: 1002, AnchorMsgID: 6001, TaskID: "t2", Reason: "timeout"})
	if tk := r.Tickets(); len(tk) != 2 || tk[0].Resolved || tk[1].ResolvedBy != "" || tk[1].ResolvedAt != nil {
		t.Fatalf("Tickets wrong: %+v", tk)
	}
	clk.advance(time.Second)
	_ = r.ResolveTicketsByAnchor(ctx, 1001, 5001, "ops")
	tk := r.Tickets()
	if !tk[0].Resolved || tk[0].ResolvedBy != "ops" || tk[0].ResolvedAt == nil || !tk[0].ResolvedAt.Equal(clk.t) {
		t.Fatalf("resolve wrong: %+v", tk[0])
	}
	if tk[1].Resolved {
		t.Fatalf("other ticket should stay open: %+v", tk[1])
	}
	// 群/锚点不匹配 → 不影响
	_ = r.ResolveTicketsByAnchor(ctx, 1002, 9999, "ops")
	if r.Tickets()[1].Resolved {
		t.Fatal("non-matching anchor must not resolve")
	}
}
