package service

import (
	"context"
	"fmt"
	"testing"
	"time"

	"telegram-cs-go/internal/domain"
	"telegram-cs-go/internal/repo"
	"telegram-cs-go/internal/scenario"
)

// 说明：TS 版 tests/outbound.test.ts 通过共享 harness（makeHarness）走 IntakeService 造任务/下行；
// Go 版 IntakeService 由并行任务实现，本文件不依赖它，改为按 TS intake 同一事件（「下发汇率多少」/「费率多少」）
// 产生的记录结构直接写入仓储（seedRateCmd / seedFeeReply），断言与 TS 用例逐条一致。
// 所有本地辅助类型/函数都以 outboundTest 为前缀，避免与同包其他测试文件冲突。

const (
	outboundTestAccountID = "acc1"
	outboundTestTenantID  = "default"
	outboundTestChatID    = int64(1001)
	outboundTestUserID    = int64(777)
	outboundTestMsgID     = int64(5001)

	// TS intake enqueueCmd: `cmd:${taskId}:${n}`（taskId = "1001:5001"）。
	outboundTestCmdKey = "cmd:1001:5001:1"
	// TS intake applyQuickPlan: `reply:${taskId}:quick`。
	outboundTestReplyKey = "reply:1001:5001:quick"
)

// outboundTestClock 可控时钟（对应 TS harness 的 clock + advance）。
type outboundTestClock struct{ t time.Time }

func (c *outboundTestClock) now() time.Time { return c.t }

func (c *outboundTestClock) advance(ms int64) {
	c.t = c.t.Add(time.Duration(ms) * time.Millisecond)
}

// outboundTestHarness 本文件专用的最小测试脚手架（不共享）。
type outboundTestHarness struct {
	pack     *scenario.ScenarioPack
	repo     *repo.MemoryRepository
	outbound *OutboundService
	clock    *outboundTestClock
}

func outboundTestNewHarness(t *testing.T) *outboundTestHarness {
	t.Helper()
	pack, err := scenario.LoadDir("../../scenario-packs/pix")
	if err != nil {
		t.Fatalf("加载场景包失败: %v", err)
	}
	clk := &outboundTestClock{t: time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC)}
	r := repo.NewMemory(pack, &repo.MemoryOptions{Now: clk.now})
	return &outboundTestHarness{
		pack:     pack,
		repo:     r,
		outbound: NewOutboundService(r, &OutboundOptions{Now: clk.now}),
		clock:    clk,
	}
}

func outboundTestPullAll(t *testing.T, h *outboundTestHarness, accountID string) []domain.OutboundRecord {
	t.Helper()
	items, err := h.outbound.Pull(context.Background(), accountID, 50)
	if err != nil {
		t.Fatalf("Pull(%s): %v", accountID, err)
	}
	return items
}

func outboundTestGetTask(t *testing.T, h *outboundTestHarness, taskID string) *domain.TaskRecord {
	t.Helper()
	task, err := h.repo.GetTask(context.Background(), taskID)
	if err != nil {
		t.Fatalf("GetTask(%s): %v", taskID, err)
	}
	if task == nil {
		t.Fatalf("任务 %s 不存在", taskID)
	}
	return task
}

func outboundTestGetOutbound(t *testing.T, h *outboundTestHarness, key string) *domain.OutboundRecord {
	t.Helper()
	rec, err := h.repo.GetOutbound(context.Background(), key)
	if err != nil {
		t.Fatalf("GetOutbound(%s): %v", key, err)
	}
	return rec
}

// outboundTestPayloadInt 读取任务/下行 payload 中的数值（int64 / int / *int64 / float64 均可）。
func outboundTestPayloadInt(t *testing.T, payload map[string]any, key string) (int64, bool) {
	t.Helper()
	v, ok := payload[key]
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
	case *int64:
		if n == nil {
			return 0, false
		}
		return *n, true
	case nil:
		return 0, false
	}
	t.Fatalf("payload[%q] 类型 %T 不是数字", key, v)
	return 0, false
}

// seedRateCmd 复刻 TS intake 处理用户消息「下发汇率多少」写入仓储的状态：
// 任务 CMD_PENDING（等待 /cu 回包）+ SEND_CMD 下行（idempotencyKey = cmd:1001:5001:1）。
func (h *outboundTestHarness) seedRateCmd(t *testing.T) string {
	t.Helper()
	nowMs := h.clock.t.UnixMilli()
	taskID := fmt.Sprintf("%d:%d", outboundTestChatID, outboundTestMsgID)
	deadline := h.clock.t.Add(30 * time.Second) // TS intake 默认 cuReplyTimeoutSec = 30
	err := h.repo.SaveTask(context.Background(), domain.TaskRecord{
		TaskID:      taskID,
		BatchID:     fmt.Sprintf("%d:%d:%d", outboundTestChatID, outboundTestMsgID, nowMs),
		TenantID:    outboundTestTenantID,
		ChatID:      outboundTestChatID,
		AccountID:   outboundTestAccountID,
		TopicRootID: 0,
		UserID:      outboundTestUserID,
		AnchorMsgID: outboundTestMsgID,
		FromBot:     false,
		SkipSendCmd: false,
		Source:      domain.SourceNone,
		State:       domain.StateCmdPending,
		Payload: map[string]any{
			"intent":      "RATE_QUERY",
			"isVip":       false,
			"cmd":         "cu",
			"userText":    "下发汇率多少",
			"command":     "/cu@OnepayBrNotifyBot",
			"updatedAtMs": nowMs,
		},
		DeadlineAt: &deadline,
	})
	if err != nil {
		t.Fatalf("SaveTask: %v", err)
	}
	if err := h.enqueue(t, domain.OutboundDraft{
		TaskID:         taskID,
		IdempotencyKey: outboundTestCmdKey,
		ReplyToMsgID:   outboundTestMsgID,
		ActionType:     domain.OutboundSendCmd,
		Payload: map[string]any{
			"command":      "/cu@OnepayBrNotifyBot",
			"replyToMsgId": outboundTestMsgID,
		},
	}); err != nil {
		t.Fatalf("EnqueueOutbound: %v", err)
	}
	return taskID
}

// seedFeeReply 复刻 TS intake 处理用户消息「费率多少」（QUICK_REPLY）写入仓储的状态：
// 任务 REPLIED + SEND_REPLY 下行（idempotencyKey = reply:1001:5001:quick）。
func (h *outboundTestHarness) seedFeeReply(t *testing.T) string {
	t.Helper()
	nowMs := h.clock.t.UnixMilli()
	taskID := fmt.Sprintf("%d:%d", outboundTestChatID, outboundTestMsgID)
	err := h.repo.SaveTask(context.Background(), domain.TaskRecord{
		TaskID:      taskID,
		BatchID:     fmt.Sprintf("%d:%d:%d", outboundTestChatID, outboundTestMsgID, nowMs),
		TenantID:    outboundTestTenantID,
		ChatID:      outboundTestChatID,
		AccountID:   outboundTestAccountID,
		TopicRootID: 0,
		UserID:      outboundTestUserID,
		AnchorMsgID: outboundTestMsgID,
		Source:      domain.SourceNone,
		State:       domain.StateReplied,
		Payload: map[string]any{
			"intent":         "FEE_QUERY",
			"replyKey":       "fee_reply",
			"replyText":      "当前费率",
			"userText":       "费率多少",
			"groupKey":       "",
			"matchedKeyword": "",
			"receiptKind":    "",
			"updatedAtMs":    nowMs,
		},
	})
	if err != nil {
		t.Fatalf("SaveTask: %v", err)
	}
	if err := h.enqueue(t, domain.OutboundDraft{
		TaskID:         taskID,
		IdempotencyKey: outboundTestReplyKey,
		ReplyToMsgID:   outboundTestMsgID,
		ActionType:     domain.OutboundSendReply,
		Payload: map[string]any{
			"text":         "当前费率",
			"replyToMsgId": outboundTestMsgID,
		},
	}); err != nil {
		t.Fatalf("EnqueueOutbound: %v", err)
	}
	return taskID
}

// enqueue 以默认 tenant/account/chat/topic 入队一条下行（MaxAttempts 0 → 5）。
func (h *outboundTestHarness) enqueue(t *testing.T, draft domain.OutboundDraft) error {
	t.Helper()
	if draft.TenantID == "" {
		draft.TenantID = outboundTestTenantID
	}
	if draft.AccountID == "" {
		draft.AccountID = outboundTestAccountID
	}
	if draft.ChatID == 0 {
		draft.ChatID = outboundTestChatID
	}
	_, err := h.repo.EnqueueOutbound(context.Background(), domain.NewOutbound(draft))
	if err != nil {
		t.Fatalf("EnqueueOutbound(%s): %v", draft.IdempotencyKey, err)
	}
	return err
}

func outboundTestIntPtr(v int) *int { return &v }

func TestOutboundClassifySendError(t *testing.T) {
	cases := []struct {
		name        string
		errMsg      string
		attempt     int
		wantOutcome domain.OutboundOutcome
		wantRetry   *int
	}{
		// TS 原用例
		{"FLOOD_WAIT_30", "FLOOD_WAIT_30", 1, domain.OutcomeRetry, outboundTestIntPtr(31000)},
		{"终态 CHAT_WRITE_FORBIDDEN", "CHAT_WRITE_FORBIDDEN", 1, domain.OutcomeFailed, nil},
		{"RPC 失败 attempt=1", "RPC_CALL_FAILED: timeout", 1, domain.OutcomeRetry, outboundTestIntPtr(1000)},
		{"RPC 失败 attempt=3", "RPC_CALL_FAILED: timeout", 3, domain.OutcomeRetry, outboundTestIntPtr(4000)},
		{"RPC 失败 attempt=20 封顶", "RPC_CALL_FAILED: timeout", 20, domain.OutcomeRetry, outboundTestIntPtr(60000)},

		// 边界与额外分支
		{"FLOOD_WAIT_0", "FLOOD_WAIT_0", 1, domain.OutcomeRetry, outboundTestIntPtr(1000)},
		{"FLOOD_WAIT 非锚定且带前缀", "RPC_CALL_FAILED: FLOOD_WAIT_5", 4, domain.OutcomeRetry, outboundTestIntPtr(6000)},
		{"FLOOD_WAIT 包围文本", "telegram: FLOOD_WAIT_1 (retry)", 1, domain.OutcomeRetry, outboundTestIntPtr(2000)},
		{"终态码带冒号后缀", "USER_IS_BLOCKED: nope", 1, domain.OutcomeFailed, nil},
		{"终态码两侧空白", "  CHAT_RESTRICTED  : denied", 1, domain.OutcomeFailed, nil},
		{"非终态码中嵌终态码", "OTHER_CODE: CHAT_WRITE_FORBIDDEN", 1, domain.OutcomeRetry, outboundTestIntPtr(1000)},
		{"空串", "", 1, domain.OutcomeRetry, outboundTestIntPtr(1000)},
		{"attempt=0 视为 1", "RPC_CALL_FAILED", 0, domain.OutcomeRetry, outboundTestIntPtr(1000)},
		{"attempt=-3 视为 1", "RPC_CALL_FAILED", -3, domain.OutcomeRetry, outboundTestIntPtr(1000)},
		{"attempt=2", "RPC_CALL_FAILED", 2, domain.OutcomeRetry, outboundTestIntPtr(2000)},
		{"attempt=6", "RPC_CALL_FAILED", 6, domain.OutcomeRetry, outboundTestIntPtr(32000)},
		{"attempt=7 封顶", "RPC_CALL_FAILED", 7, domain.OutcomeRetry, outboundTestIntPtr(60000)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			outcome, retryAfter := classifySendError(tc.errMsg, tc.attempt)
			if outcome != tc.wantOutcome {
				t.Fatalf("classifySendError(%q, %d).outcome = %q, want %q", tc.errMsg, tc.attempt, outcome, tc.wantOutcome)
			}
			if tc.wantRetry == nil {
				if retryAfter != nil {
					t.Fatalf("classifySendError(%q, %d).retryAfterMs = %d, want nil", tc.errMsg, tc.attempt, *retryAfter)
				}
				return
			}
			if retryAfter == nil {
				t.Fatalf("classifySendError(%q, %d).retryAfterMs = nil, want %d", tc.errMsg, tc.attempt, *tc.wantRetry)
			}
			if *retryAfter != *tc.wantRetry {
				t.Fatalf("classifySendError(%q, %d).retryAfterMs = %d, want %d", tc.errMsg, tc.attempt, *retryAfter, *tc.wantRetry)
			}
		})
	}

	// 全部终态错误码都判 FAILED 且不带 retryAfterMs
	terminal := []string{
		"CHAT_WRITE_FORBIDDEN", "CHAT_SEND_PLAIN_FORBIDDEN", "USER_BANNED_IN_CHANNEL",
		"USER_IS_BLOCKED", "CHAT_ID_INVALID", "PEER_ID_INVALID", "CHANNEL_PRIVATE",
		"YOU_BLOCKED_USER", "MESSAGE_TOO_LONG", "CHAT_RESTRICTED",
	}
	for _, code := range terminal {
		outcome, retryAfter := classifySendError(code, 1)
		if outcome != domain.OutcomeFailed || retryAfter != nil {
			t.Fatalf("classifySendError(%q, 1) = (%q, %v), want (FAILED, nil)", code, outcome, retryAfter)
		}
	}
}

// 对应 TS「pull → ack SENT：下行置 SENT，命令任务进入 WAITING_BOT_REPLY」。
func TestOutboundPullAckSentCmdTaskWaitingBotReply(t *testing.T) {
	h := outboundTestNewHarness(t)
	taskID := h.seedRateCmd(t)
	ctx := context.Background()
	startMs := h.clock.t.UnixMilli()

	items := outboundTestPullAll(t, h, "acc1")
	if len(items) != 1 {
		t.Fatalf("首次 pull 条数 = %d, want 1", len(items))
	}
	if items[0].State != domain.OutboundDispatched {
		t.Fatalf("state = %q, want DISPATCHED", items[0].State)
	}
	if items[0].Attempts != 1 {
		t.Fatalf("attempts = %d, want 1", items[0].Attempts)
	}

	// 再拉一次不会被重复分配（租约期内）
	if got := outboundTestPullAll(t, h, "acc1"); len(got) != 0 {
		t.Fatalf("租约期内再次 pull 条数 = %d, want 0", len(got))
	}

	sentMsgID := int64(555)
	ack, err := h.outbound.Ack(ctx, items[0].IdempotencyKey, OutboundAckInput{OK: true, SentMsgID: &sentMsgID})
	if err != nil {
		t.Fatalf("Ack: %v", err)
	}
	if ack.Outcome != "SENT" {
		t.Fatalf("ack.Outcome = %q, want SENT", ack.Outcome)
	}
	rec := outboundTestGetOutbound(t, h, items[0].IdempotencyKey)
	if rec == nil || rec.State != domain.OutboundSent {
		t.Fatalf("outbound 记录 state = %v, want SENT", rec)
	}
	if rec.SentMsgID == nil || *rec.SentMsgID != 555 {
		t.Fatalf("rec.SentMsgID = %v, want 555", rec.SentMsgID)
	}

	task := outboundTestGetTask(t, h, taskID)
	if task.State != domain.StateWaitingBotReply {
		t.Fatalf("task.State = %q, want WAITING_BOT_REPLY", task.State)
	}
	if v, ok := outboundTestPayloadInt(t, task.Payload, "cmdMsgId"); !ok || v != 555 {
		t.Fatalf("task.Payload[cmdMsgId] = %v (ok=%v), want 555", task.Payload["cmdMsgId"], ok)
	}
	if v, ok := outboundTestPayloadInt(t, task.Payload, "updatedAtMs"); !ok || v != startMs {
		t.Fatalf("task.Payload[updatedAtMs] = %v (ok=%v), want %d", task.Payload["updatedAtMs"], ok, startMs)
	}
	if task.DeadlineAt == nil {
		t.Fatalf("task.DeadlineAt = nil, want non-nil")
	}
	wantDeadline := h.clock.t.Add(90 * time.Second)
	if !task.DeadlineAt.Equal(wantDeadline) {
		t.Fatalf("task.DeadlineAt = %s, want %s", task.DeadlineAt.UTC().Format(time.RFC3339Nano), wantDeadline.Format(time.RFC3339Nano))
	}
}

// 对应 TS「FLOOD_WAIT → RETRY 并按秒数退避，到期后可再次拉起」。
func TestOutboundFloodWaitRetryBackoffAndRepull(t *testing.T) {
	h := outboundTestNewHarness(t)
	h.seedFeeReply(t)
	ctx := context.Background()

	first := outboundTestPullAll(t, h, "acc1")
	if len(first) != 1 {
		t.Fatalf("首次 pull 条数 = %d, want 1", len(first))
	}
	res, err := h.outbound.Ack(ctx, first[0].IdempotencyKey, OutboundAckInput{OK: false, Error: "FLOOD_WAIT_30"})
	if err != nil {
		t.Fatalf("Ack: %v", err)
	}
	if res.Outcome != "RETRY" {
		t.Fatalf("res.Outcome = %q, want RETRY", res.Outcome)
	}
	if res.RetryAfterMs == nil || *res.RetryAfterMs != 31000 {
		t.Fatalf("res.RetryAfterMs = %v, want 31000", res.RetryAfterMs)
	}
	if rec := outboundTestGetOutbound(t, h, first[0].IdempotencyKey); rec == nil || rec.State != domain.OutboundRetry {
		t.Fatalf("outbound 记录 state = %v, want RETRY", rec)
	}

	h.clock.advance(30_000)
	if got := outboundTestPullAll(t, h, "acc1"); len(got) != 0 {
		t.Fatalf("30s 时 pull 条数 = %d, want 0", len(got))
	}
	h.clock.advance(2_000)
	again := outboundTestPullAll(t, h, "acc1")
	if len(again) != 1 {
		t.Fatalf("32s 时 pull 条数 = %d, want 1", len(again))
	}
	if again[0].Attempts != 2 {
		t.Fatalf("again[0].Attempts = %d, want 2", again[0].Attempts)
	}
	sentMsgID := int64(888)
	ok, err := h.outbound.Ack(ctx, again[0].IdempotencyKey, OutboundAckInput{OK: true, SentMsgID: &sentMsgID})
	if err != nil {
		t.Fatalf("Ack: %v", err)
	}
	if ok.Outcome != "SENT" {
		t.Fatalf("ok.Outcome = %q, want SENT", ok.Outcome)
	}
}

// 对应 TS「终态错误 → FAILED，SEND_CMD 失败时任务转 HUMAN 并建工单」。
func TestOutboundTerminalErrorFailedTaskHumanTicket(t *testing.T) {
	h := outboundTestNewHarness(t)
	taskID := h.seedRateCmd(t)
	ctx := context.Background()

	items := outboundTestPullAll(t, h, "acc1")
	if len(items) != 1 {
		t.Fatalf("pull 条数 = %d, want 1", len(items))
	}
	res, err := h.outbound.Ack(ctx, items[0].IdempotencyKey, OutboundAckInput{OK: false, Error: "CHAT_WRITE_FORBIDDEN"})
	if err != nil {
		t.Fatalf("Ack: %v", err)
	}
	if res.Outcome != "FAILED" {
		t.Fatalf("res.Outcome = %q, want FAILED", res.Outcome)
	}
	if rec := outboundTestGetOutbound(t, h, items[0].IdempotencyKey); rec == nil || rec.State != domain.OutboundFailed {
		t.Fatalf("outbound 记录 state = %v, want FAILED", rec)
	}

	task := outboundTestGetTask(t, h, taskID)
	if task.State != domain.StateHuman {
		t.Fatalf("task.State = %q, want HUMAN", task.State)
	}
	if task.DeadlineAt != nil {
		t.Fatalf("task.DeadlineAt = %v, want nil", task.DeadlineAt)
	}
	if task.Payload["reason"] != "cmd_send_failed" {
		t.Fatalf("task.Payload[reason] = %v, want cmd_send_failed", task.Payload["reason"])
	}
	if task.Payload["lastError"] != "CHAT_WRITE_FORBIDDEN" {
		t.Fatalf("task.Payload[lastError] = %v, want CHAT_WRITE_FORBIDDEN", task.Payload["lastError"])
	}
	if v, ok := outboundTestPayloadInt(t, task.Payload, "updatedAtMs"); !ok || v != h.clock.t.UnixMilli() {
		t.Fatalf("task.Payload[updatedAtMs] = %v (ok=%v), want %d", task.Payload["updatedAtMs"], ok, h.clock.t.UnixMilli())
	}

	tickets := h.repo.Tickets()
	if len(tickets) != 1 {
		t.Fatalf("工单数 = %d, want 1", len(tickets))
	}
	tk := tickets[0].Input
	if tk.Reason != "cmd_send_failed" {
		t.Fatalf("ticket.Reason = %q, want cmd_send_failed", tk.Reason)
	}
	if tk.Detail != "CHAT_WRITE_FORBIDDEN" {
		t.Fatalf("ticket.Detail = %q, want CHAT_WRITE_FORBIDDEN", tk.Detail)
	}
	if tk.ChatID != outboundTestChatID || tk.AnchorMsgID != outboundTestMsgID || tk.TaskID != taskID {
		t.Fatalf("ticket = %+v, want chat=%d anchor=%d task=%s", tk, outboundTestChatID, outboundTestMsgID, taskID)
	}
}

// 对应 TS「达到 max_attempts → FAILED」。
func TestOutboundMaxAttemptsFailed(t *testing.T) {
	h := outboundTestNewHarness(t)
	ctx := context.Background()
	if err := h.enqueue(t, domain.OutboundDraft{
		TaskID:         "t-max",
		IdempotencyKey: "reply:t-max:1",
		ReplyToMsgID:   0,
		ActionType:     domain.OutboundSendReply,
		Payload:        map[string]any{"text": "hi"},
		MaxAttempts:    2,
	}); err != nil {
		t.Fatalf("enqueue: %v", err)
	}

	for i := 0; i < 2; i++ {
		items := outboundTestPullAll(t, h, "acc1")
		if len(items) != 1 {
			t.Fatalf("第 %d 次应拉到 1 条，实际 %d", i+1, len(items))
		}
		res, err := h.outbound.Ack(ctx, items[0].IdempotencyKey, OutboundAckInput{OK: false, Error: "RPC_CALL_FAILED"})
		if err != nil {
			t.Fatalf("Ack(%d): %v", i, err)
		}
		if i == 0 {
			if res.Outcome != "RETRY" {
				t.Fatalf("第 1 次 ack outcome = %q, want RETRY", res.Outcome)
			}
			if res.RetryAfterMs == nil || *res.RetryAfterMs != 1000 {
				t.Fatalf("第 1 次 retryAfterMs = %v, want 1000", res.RetryAfterMs)
			}
			h.clock.advance(5000)
		} else if res.Outcome != "FAILED" {
			t.Fatalf("第 2 次 ack outcome = %q, want FAILED", res.Outcome)
		}
	}
	if rec := outboundTestGetOutbound(t, h, "reply:t-max:1"); rec == nil || rec.State != domain.OutboundFailed {
		t.Fatalf("outbound 记录 state = %v, want FAILED", rec)
	}
	// 任务不存在：onFailed 直接返回，不建工单
	if n := len(h.repo.Tickets()); n != 0 {
		t.Fatalf("工单数 = %d, want 0", n)
	}
}

// 对应 TS「按账号隔离 + 未知幂等键 ack 返回 NOT_FOUND」。
func TestOutboundAccountIsolationAndNotFound(t *testing.T) {
	h := outboundTestNewHarness(t)
	h.seedFeeReply(t)
	ctx := context.Background()

	if got := outboundTestPullAll(t, h, "other-account"); len(got) != 0 {
		t.Fatalf("other-account pull 条数 = %d, want 0", len(got))
	}
	if got := outboundTestPullAll(t, h, "acc1"); len(got) != 1 {
		t.Fatalf("acc1 pull 条数 = %d, want 1", len(got))
	}
	res, err := h.outbound.Ack(ctx, "nope", OutboundAckInput{OK: true})
	if err != nil {
		t.Fatalf("Ack: %v", err)
	}
	if res.Outcome != "NOT_FOUND" {
		t.Fatalf("res.Outcome = %q, want NOT_FOUND", res.Outcome)
	}
	if res.State != "" || res.RetryAfterMs != nil {
		t.Fatalf("res = %+v, want 仅 Outcome=NOT_FOUND", res)
	}
}

// 对应 TS「租约过期的 DISPATCHED 会被 requeueExpiredOutbound 回收」。
func TestOutboundLeaseExpiryRequeue(t *testing.T) {
	h := outboundTestNewHarness(t)
	h.seedFeeReply(t)
	ctx := context.Background()

	items := outboundTestPullAll(t, h, "acc1")
	if len(items) != 1 || items[0].State != domain.OutboundDispatched {
		t.Fatalf("pull 结果 = %+v, want 1 条 DISPATCHED", items)
	}
	h.clock.advance(31_000) // 默认 lease 30s
	n, err := h.repo.RequeueExpiredOutbound(ctx, h.clock.t)
	if err != nil {
		t.Fatalf("RequeueExpiredOutbound: %v", err)
	}
	if n != 1 {
		t.Fatalf("requeue 条数 = %d, want 1", n)
	}
	again := outboundTestPullAll(t, h, "acc1")
	if len(again) != 1 {
		t.Fatalf("requeue 后 pull 条数 = %d, want 1", len(again))
	}
	if again[0].Attempts != 2 {
		t.Fatalf("requeue 后 attempts = %d, want 2", again[0].Attempts)
	}
}

// 额外：终态（SENT / FAILED / ABORTED）重复 ack 幂等，不再推进任务/建工单。
func TestOutboundAckIdempotentOnTerminalStates(t *testing.T) {
	ctx := context.Background()

	t.Run("SENT", func(t *testing.T) {
		h := outboundTestNewHarness(t)
		taskID := h.seedRateCmd(t)
		items := outboundTestPullAll(t, h, "acc1")
		sentMsgID := int64(555)
		if _, err := h.outbound.Ack(ctx, items[0].IdempotencyKey, OutboundAckInput{OK: true, SentMsgID: &sentMsgID}); err != nil {
			t.Fatalf("首次 Ack: %v", err)
		}
		// 第二次 ack 失败：直接返回 SENT，不再把任务转 HUMAN，也不建工单
		res, err := h.outbound.Ack(ctx, items[0].IdempotencyKey, OutboundAckInput{OK: false, Error: "CHAT_WRITE_FORBIDDEN"})
		if err != nil {
			t.Fatalf("重复 Ack: %v", err)
		}
		if res.Outcome != "SENT" || res.State != "SENT" {
			t.Fatalf("res = %+v, want Outcome=SENT State=SENT", res)
		}
		if task := outboundTestGetTask(t, h, taskID); task.State != domain.StateWaitingBotReply {
			t.Fatalf("task.State = %q, want WAITING_BOT_REPLY", task.State)
		}
		if n := len(h.repo.Tickets()); n != 0 {
			t.Fatalf("工单数 = %d, want 0", n)
		}
	})

	t.Run("FAILED", func(t *testing.T) {
		h := outboundTestNewHarness(t)
		taskID := h.seedRateCmd(t)
		items := outboundTestPullAll(t, h, "acc1")
		if _, err := h.outbound.Ack(ctx, items[0].IdempotencyKey, OutboundAckInput{OK: false, Error: "CHAT_WRITE_FORBIDDEN"}); err != nil {
			t.Fatalf("首次 Ack: %v", err)
		}
		res, err := h.outbound.Ack(ctx, items[0].IdempotencyKey, OutboundAckInput{OK: true, SentMsgID: domain.Ptr(int64(9))})
		if err != nil {
			t.Fatalf("重复 Ack: %v", err)
		}
		if res.Outcome != "FAILED" || res.State != "FAILED" {
			t.Fatalf("res = %+v, want Outcome=FAILED State=FAILED", res)
		}
		if rec := outboundTestGetOutbound(t, h, items[0].IdempotencyKey); rec.State != domain.OutboundFailed || rec.SentMsgID != nil {
			t.Fatalf("outbound 记录被改动: %+v", rec)
		}
		if task := outboundTestGetTask(t, h, taskID); task.State != domain.StateHuman {
			t.Fatalf("task.State = %q, want HUMAN", task.State)
		}
		if n := len(h.repo.Tickets()); n != 1 {
			t.Fatalf("工单数 = %d, want 1", n)
		}
	})

	t.Run("ABORTED", func(t *testing.T) {
		h := outboundTestNewHarness(t)
		rec := domain.NewOutbound(domain.OutboundDraft{
			TaskID:         "t-abort",
			IdempotencyKey: "reply:t-abort:1",
			ActionType:     domain.OutboundSendReply,
			Payload:        map[string]any{"text": "hi"},
		})
		rec.State = domain.OutboundAborted
		if _, err := h.repo.EnqueueOutbound(ctx, rec); err != nil {
			t.Fatalf("EnqueueOutbound: %v", err)
		}
		res, err := h.outbound.Ack(ctx, "reply:t-abort:1", OutboundAckInput{OK: true})
		if err != nil {
			t.Fatalf("Ack: %v", err)
		}
		if res.Outcome != "ABORTED" || res.State != "ABORTED" {
			t.Fatalf("res = %+v, want Outcome=ABORTED State=ABORTED", res)
		}
		if rec := outboundTestGetOutbound(t, h, "reply:t-abort:1"); rec.State != domain.OutboundAborted {
			t.Fatalf("outbound state = %q, want ABORTED", rec.State)
		}
	})
}

// 额外：SEND_REPLY(ask=true) 成功 → 置 askMsgId / askPending=false 并按 askTimeout 重置 deadline，不改状态。
func TestOutboundAskReplyOnSentResetsAskDeadline(t *testing.T) {
	h := outboundTestNewHarness(t)
	ctx := context.Background()
	taskID := "1001:5001"
	initialDeadline := h.clock.t.Add(120 * time.Second)
	if err := h.repo.SaveTask(ctx, domain.TaskRecord{
		TaskID:      taskID,
		TenantID:    outboundTestTenantID,
		ChatID:      outboundTestChatID,
		AccountID:   outboundTestAccountID,
		UserID:      outboundTestUserID,
		AnchorMsgID: outboundTestMsgID,
		State:       domain.StateAwaitingOrderNo,
		Payload: map[string]any{
			"askPending":  true,
			"updatedAtMs": h.clock.t.UnixMilli(),
		},
		DeadlineAt: &initialDeadline,
	}); err != nil {
		t.Fatalf("SaveTask: %v", err)
	}
	key := "reply:1001:5001:R01:ask"
	h.enqueue(t, domain.OutboundDraft{
		TaskID:         taskID,
		IdempotencyKey: key,
		ReplyToMsgID:   outboundTestMsgID,
		ActionType:     domain.OutboundSendReply,
		Payload:        map[string]any{"text": "请提供正确的订单号", "replyToMsgId": outboundTestMsgID, "ask": true},
	})

	items := outboundTestPullAll(t, h, "acc1")
	if len(items) != 1 {
		t.Fatalf("pull 条数 = %d, want 1", len(items))
	}
	// 发送成功前继续推进时钟，验证 deadline 以 ack 时刻为基准
	h.clock.advance(5_000)
	sentMsgID := int64(777)
	res, err := h.outbound.Ack(ctx, key, OutboundAckInput{OK: true, SentMsgID: &sentMsgID})
	if err != nil {
		t.Fatalf("Ack: %v", err)
	}
	if res.Outcome != "SENT" {
		t.Fatalf("res.Outcome = %q, want SENT", res.Outcome)
	}
	task := outboundTestGetTask(t, h, taskID)
	if task.State != domain.StateAwaitingOrderNo {
		t.Fatalf("task.State = %q, want AWAITING_ORDER_NO（不改状态）", task.State)
	}
	if v, ok := outboundTestPayloadInt(t, task.Payload, "askMsgId"); !ok || v != 777 {
		t.Fatalf("task.Payload[askMsgId] = %v (ok=%v), want 777", task.Payload["askMsgId"], ok)
	}
	if v, ok := task.Payload["askPending"].(bool); !ok || v {
		t.Fatalf("task.Payload[askPending] = %v, want false", task.Payload["askPending"])
	}
	if v, ok := outboundTestPayloadInt(t, task.Payload, "updatedAtMs"); !ok || v != h.clock.t.UnixMilli() {
		t.Fatalf("task.Payload[updatedAtMs] = %v (ok=%v), want %d", task.Payload["updatedAtMs"], ok, h.clock.t.UnixMilli())
	}
	wantDeadline := h.clock.t.Add(120 * time.Second)
	if task.DeadlineAt == nil || !task.DeadlineAt.Equal(wantDeadline) {
		t.Fatalf("task.DeadlineAt = %v, want %s", task.DeadlineAt, wantDeadline.Format(time.RFC3339Nano))
	}
}

// 额外：SEND_REPLY(ask=true) 终态失败 → 任务 HUMAN + 工单 ask_send_failed；非 ask 的回复失败不转人工。
func TestOutboundAskReplyFailedHumanTicket(t *testing.T) {
	ctx := context.Background()
	seed := func(t *testing.T, h *outboundTestHarness, ask bool) string {
		t.Helper()
		taskID := "1001:5001"
		dl := h.clock.t.Add(120 * time.Second)
		if err := h.repo.SaveTask(ctx, domain.TaskRecord{
			TaskID:      taskID,
			TenantID:    outboundTestTenantID,
			ChatID:      outboundTestChatID,
			AccountID:   outboundTestAccountID,
			UserID:      outboundTestUserID,
			AnchorMsgID: outboundTestMsgID,
			State:       domain.StateAwaitingOrderNo,
			Payload:     map[string]any{"askPending": ask, "updatedAtMs": h.clock.t.UnixMilli()},
			DeadlineAt:  &dl,
		}); err != nil {
			t.Fatalf("SaveTask: %v", err)
		}
		payload := map[string]any{"text": "hi", "replyToMsgId": outboundTestMsgID}
		key := "reply:1001:5001:plain"
		if ask {
			payload["ask"] = true
			key = "reply:1001:5001:R01:ask"
		}
		h.enqueue(t, domain.OutboundDraft{
			TaskID:         taskID,
			IdempotencyKey: key,
			ReplyToMsgID:   outboundTestMsgID,
			ActionType:     domain.OutboundSendReply,
			Payload:        payload,
		})
		return key
	}

	t.Run("ask=true 失败转人工", func(t *testing.T) {
		h := outboundTestNewHarness(t)
		key := seed(t, h, true)
		items := outboundTestPullAll(t, h, "acc1")
		res, err := h.outbound.Ack(ctx, key, OutboundAckInput{OK: false, Error: "CHAT_WRITE_FORBIDDEN"})
		if err != nil {
			t.Fatalf("Ack: %v", err)
		}
		if res.Outcome != "FAILED" {
			t.Fatalf("res.Outcome = %q, want FAILED", res.Outcome)
		}
		if len(items) != 1 || items[0].IdempotencyKey != key {
			t.Fatalf("pull 结果不符: %+v", items)
		}
		task := outboundTestGetTask(t, h, "1001:5001")
		if task.State != domain.StateHuman {
			t.Fatalf("task.State = %q, want HUMAN", task.State)
		}
		if task.DeadlineAt != nil {
			t.Fatalf("task.DeadlineAt = %v, want nil", task.DeadlineAt)
		}
		if task.Payload["reason"] != "ask_send_failed" {
			t.Fatalf("task.Payload[reason] = %v, want ask_send_failed", task.Payload["reason"])
		}
		if task.Payload["lastError"] != "CHAT_WRITE_FORBIDDEN" {
			t.Fatalf("task.Payload[lastError] = %v, want CHAT_WRITE_FORBIDDEN", task.Payload["lastError"])
		}
		tickets := h.repo.Tickets()
		if len(tickets) != 1 {
			t.Fatalf("工单数 = %d, want 1", len(tickets))
		}
		if tickets[0].Input.Reason != "ask_send_failed" || tickets[0].Input.Detail != "CHAT_WRITE_FORBIDDEN" {
			t.Fatalf("ticket = %+v, want reason=ask_send_failed detail=CHAT_WRITE_FORBIDDEN", tickets[0].Input)
		}
		if tickets[0].Input.TaskID != "1001:5001" || tickets[0].Input.ChatID != outboundTestChatID || tickets[0].Input.AnchorMsgID != outboundTestMsgID {
			t.Fatalf("ticket 关联字段不符: %+v", tickets[0].Input)
		}
	})

	t.Run("ask=false 失败不转人工", func(t *testing.T) {
		h := outboundTestNewHarness(t)
		key := seed(t, h, false)
		outboundTestPullAll(t, h, "acc1")
		res, err := h.outbound.Ack(ctx, key, OutboundAckInput{OK: false, Error: "CHAT_WRITE_FORBIDDEN"})
		if err != nil {
			t.Fatalf("Ack: %v", err)
		}
		if res.Outcome != "FAILED" {
			t.Fatalf("res.Outcome = %q, want FAILED", res.Outcome)
		}
		if task := outboundTestGetTask(t, h, "1001:5001"); task.State != domain.StateAwaitingOrderNo || task.DeadlineAt == nil {
			t.Fatalf("task 不应被改写: state=%q deadline=%v", task.State, task.DeadlineAt)
		}
		if n := len(h.repo.Tickets()); n != 0 {
			t.Fatalf("工单数 = %d, want 0", n)
		}
	})
}

// 额外：普通 SEND_REPLY 成功 → 写 sentMsgId / sentAt / updatedAtMs，不改状态与 deadline。
func TestOutboundReplyOnSentWritesSentFields(t *testing.T) {
	h := outboundTestNewHarness(t)
	taskID := h.seedFeeReply(t)
	ctx := context.Background()

	items := outboundTestPullAll(t, h, "acc1")
	if len(items) != 1 {
		t.Fatalf("pull 条数 = %d, want 1", len(items))
	}
	h.clock.advance(1_500)
	sentMsgID := int64(888)
	res, err := h.outbound.Ack(ctx, items[0].IdempotencyKey, OutboundAckInput{OK: true, SentMsgID: &sentMsgID})
	if err != nil {
		t.Fatalf("Ack: %v", err)
	}
	if res.Outcome != "SENT" || res.State != "SENT" {
		t.Fatalf("res = %+v, want SENT/SENT", res)
	}
	task := outboundTestGetTask(t, h, taskID)
	if task.State != domain.StateReplied {
		t.Fatalf("task.State = %q, want REPLIED（不变）", task.State)
	}
	if task.DeadlineAt != nil {
		t.Fatalf("task.DeadlineAt = %v, want nil", task.DeadlineAt)
	}
	if v, ok := outboundTestPayloadInt(t, task.Payload, "sentMsgId"); !ok || v != 888 {
		t.Fatalf("task.Payload[sentMsgId] = %v (ok=%v), want 888", task.Payload["sentMsgId"], ok)
	}
	if task.Payload["sentAt"] != domain.FormatISO(h.clock.t) {
		t.Fatalf("task.Payload[sentAt] = %v, want %s", task.Payload["sentAt"], domain.FormatISO(h.clock.t))
	}
	if v, ok := outboundTestPayloadInt(t, task.Payload, "updatedAtMs"); !ok || v != h.clock.t.UnixMilli() {
		t.Fatalf("task.Payload[updatedAtMs] = %v (ok=%v), want %d", task.Payload["updatedAtMs"], ok, h.clock.t.UnixMilli())
	}
}

// 额外：SEND_CMD 成功但任务已不在 CMD_PENDING → 不改任务。
func TestOutboundCmdSentIgnoredWhenTaskNotCmdPending(t *testing.T) {
	h := outboundTestNewHarness(t)
	ctx := context.Background()
	taskID := "1001:5001"
	if err := h.repo.SaveTask(ctx, domain.TaskRecord{
		TaskID:      taskID,
		TenantID:    outboundTestTenantID,
		ChatID:      outboundTestChatID,
		AccountID:   outboundTestAccountID,
		AnchorMsgID: outboundTestMsgID,
		State:       domain.StateL1Processing,
		Payload:     map[string]any{"updatedAtMs": h.clock.t.UnixMilli()},
	}); err != nil {
		t.Fatalf("SaveTask: %v", err)
	}
	h.enqueue(t, domain.OutboundDraft{
		TaskID:         taskID,
		IdempotencyKey: outboundTestCmdKey,
		ReplyToMsgID:   outboundTestMsgID,
		ActionType:     domain.OutboundSendCmd,
		Payload:        map[string]any{"command": "/cu@OnepayBrNotifyBot", "replyToMsgId": outboundTestMsgID},
	})
	items := outboundTestPullAll(t, h, "acc1")
	sentMsgID := int64(555)
	res, err := h.outbound.Ack(ctx, items[0].IdempotencyKey, OutboundAckInput{OK: true, SentMsgID: &sentMsgID})
	if err != nil {
		t.Fatalf("Ack: %v", err)
	}
	if res.Outcome != "SENT" {
		t.Fatalf("res.Outcome = %q, want SENT", res.Outcome)
	}
	task := outboundTestGetTask(t, h, taskID)
	if task.State != domain.StateL1Processing {
		t.Fatalf("task.State = %q, want L1_PROCESSING（不变）", task.State)
	}
	if _, exists := task.Payload["cmdMsgId"]; exists {
		t.Fatalf("task.Payload 不应写入 cmdMsgId: %+v", task.Payload)
	}
	if task.DeadlineAt != nil {
		t.Fatalf("task.DeadlineAt = %v, want nil", task.DeadlineAt)
	}
}

// 额外：OK 但未带 sentMsgId → payload 中 cmdMsgId 为 null（nil），记录 sentMsgId 为 nil。
func TestOutboundSentWithoutMsgIDStoresNull(t *testing.T) {
	h := outboundTestNewHarness(t)
	taskID := h.seedRateCmd(t)
	ctx := context.Background()
	items := outboundTestPullAll(t, h, "acc1")
	res, err := h.outbound.Ack(ctx, items[0].IdempotencyKey, OutboundAckInput{OK: true})
	if err != nil {
		t.Fatalf("Ack: %v", err)
	}
	if res.Outcome != "SENT" {
		t.Fatalf("res.Outcome = %q, want SENT", res.Outcome)
	}
	rec := outboundTestGetOutbound(t, h, items[0].IdempotencyKey)
	if rec.SentMsgID != nil {
		t.Fatalf("rec.SentMsgID = %v, want nil", *rec.SentMsgID)
	}
	task := outboundTestGetTask(t, h, taskID)
	v, exists := task.Payload["cmdMsgId"]
	if !exists {
		t.Fatalf("task.Payload 缺少 cmdMsgId 键: %+v", task.Payload)
	}
	if v != nil {
		t.Fatalf("task.Payload[cmdMsgId] = %#v, want nil（JSON null）", v)
	}
}

// 额外：ok=false 未带 error → 按 UNKNOWN_ERROR 走指数退避 RETRY。
func TestOutboundAckFailureWithoutErrorUsesUnknownError(t *testing.T) {
	h := outboundTestNewHarness(t)
	h.seedFeeReply(t)
	ctx := context.Background()
	items := outboundTestPullAll(t, h, "acc1")
	res, err := h.outbound.Ack(ctx, items[0].IdempotencyKey, OutboundAckInput{OK: false})
	if err != nil {
		t.Fatalf("Ack: %v", err)
	}
	if res.Outcome != "RETRY" {
		t.Fatalf("res.Outcome = %q, want RETRY", res.Outcome)
	}
	if res.RetryAfterMs == nil || *res.RetryAfterMs != 1000 {
		t.Fatalf("res.RetryAfterMs = %v, want 1000", res.RetryAfterMs)
	}
	rec := outboundTestGetOutbound(t, h, items[0].IdempotencyKey)
	if rec.LastError != "UNKNOWN_ERROR" {
		t.Fatalf("rec.LastError = %q, want UNKNOWN_ERROR", rec.LastError)
	}
}

// 额外：Pull limit <= 0 默认 20；每群 FIFO 只拉最早一条，不同群可并行拉取。
func TestOutboundPullDefaultLimitAndPerChatFIFO(t *testing.T) {
	h := outboundTestNewHarness(t)
	ctx := context.Background()
	for i := 0; i < 25; i++ {
		chatID := int64(2000 + i)
		h.enqueue(t, domain.OutboundDraft{
			TaskID:         fmt.Sprintf("%d:1", chatID),
			IdempotencyKey: fmt.Sprintf("reply:%d:1:quick", chatID),
			ChatID:         chatID,
			ActionType:     domain.OutboundSendReply,
			Payload:        map[string]any{"text": "hi"},
		})
	}
	// 同群第二条：即使 limit 足够也不应在第一条 DISPATCHED 未 ack 前下发
	h.enqueue(t, domain.OutboundDraft{
		TaskID:         fmt.Sprintf("%d:2", 2000),
		IdempotencyKey: "reply:2000:2:quick",
		ChatID:         2000,
		ActionType:     domain.OutboundSendReply,
		Payload:        map[string]any{"text": "hi2"},
	})

	first, err := h.outbound.Pull(ctx, "acc1", 0)
	if err != nil {
		t.Fatalf("Pull(limit=0): %v", err)
	}
	if len(first) != 20 {
		t.Fatalf("limit<=0 时 pull 条数 = %d, want 20", len(first))
	}
	seenChat := map[int64]int{}
	for _, it := range first {
		seenChat[it.ChatID]++
	}
	for chatID, n := range seenChat {
		if n > 1 {
			t.Fatalf("群 %d 同批拉出 %d 条，违反同群 FIFO", chatID, n)
		}
	}

	second, err := h.outbound.Pull(ctx, "acc1", 50)
	if err != nil {
		t.Fatalf("Pull(limit=50): %v", err)
	}
	// 剩余 5 个群（2020~2024）各 1 条；群 2000 的第二条被其 DISPATCHED 的第一条阻塞
	if len(second) != 5 {
		t.Fatalf("第二次 pull 条数 = %d, want 5", len(second))
	}
	for _, it := range second {
		if it.ChatID == 2000 {
			t.Fatalf("群 2000 首条未 ack 时不应拉出其第二条")
		}
	}
}

// 额外：零值选项取默认（lease 30s / botReply 90s）。
func TestOutboundDefaultLeaseAndTimeouts(t *testing.T) {
	h := outboundTestNewHarness(t)
	ctx := context.Background()
	svc := NewOutboundService(h.repo, &OutboundOptions{Now: h.clock.now}) // Lease/BotReply/Ask 均取默认值

	taskID := h.seedRateCmd(t)
	items, err := svc.Pull(ctx, "acc1", 50)
	if err != nil {
		t.Fatalf("Pull: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("pull 条数 = %d, want 1", len(items))
	}
	// 29s 时租约仍有效
	h.clock.advance(29_000)
	if got, _ := svc.Pull(ctx, "acc1", 50); len(got) != 0 {
		t.Fatalf("29s 时 pull 条数 = %d, want 0", len(got))
	}
	// 30s 后租约过期可回收
	h.clock.advance(1_000)
	n, err := h.repo.RequeueExpiredOutbound(ctx, h.clock.t)
	if err != nil {
		t.Fatalf("RequeueExpiredOutbound: %v", err)
	}
	if n != 1 {
		t.Fatalf("requeue 条数 = %d, want 1", n)
	}
	again, err := svc.Pull(ctx, "acc1", 50)
	if err != nil {
		t.Fatalf("Pull 再次: %v", err)
	}
	if len(again) != 1 {
		t.Fatalf("requeue 后 pull 条数 = %d, want 1", len(again))
	}
	sentMsgID := int64(555)
	if _, err := svc.Ack(ctx, again[0].IdempotencyKey, OutboundAckInput{OK: true, SentMsgID: &sentMsgID}); err != nil {
		t.Fatalf("Ack: %v", err)
	}
	task := outboundTestGetTask(t, h, taskID)
	if task.DeadlineAt == nil || !task.DeadlineAt.Equal(h.clock.t.Add(90*time.Second)) {
		t.Fatalf("默认 botReply 超时后 DeadlineAt = %v, want %s", task.DeadlineAt, h.clock.t.Add(90*time.Second))
	}
}

// 额外：自定义 botReplyTimeoutSec / askTimeoutSec 生效。
func TestOutboundCustomTimeouts(t *testing.T) {
	h := outboundTestNewHarness(t)
	ctx := context.Background()
	svc := NewOutboundService(h.repo, &OutboundOptions{
		Now:                h.clock.now,
		BotReplyTimeoutSec: 45,
		AskTimeoutSec:      60,
	})
	taskID := h.seedRateCmd(t)
	items, err := svc.Pull(ctx, "acc1", 50)
	if err != nil {
		t.Fatalf("Pull: %v", err)
	}
	sentMsgID := int64(555)
	if _, err := svc.Ack(ctx, items[0].IdempotencyKey, OutboundAckInput{OK: true, SentMsgID: &sentMsgID}); err != nil {
		t.Fatalf("Ack: %v", err)
	}
	task := outboundTestGetTask(t, h, taskID)
	want := h.clock.t.Add(45 * time.Second)
	if task.DeadlineAt == nil || !task.DeadlineAt.Equal(want) {
		t.Fatalf("task.DeadlineAt = %v, want %s", task.DeadlineAt, want)
	}

	// ask 超时
	askTaskID := "1001:6001"
	dl := h.clock.t.Add(120 * time.Second)
	if err := h.repo.SaveTask(ctx, domain.TaskRecord{
		TaskID:      askTaskID,
		TenantID:    outboundTestTenantID,
		ChatID:      outboundTestChatID,
		AccountID:   outboundTestAccountID,
		AnchorMsgID: 6001,
		State:       domain.StateAwaitingOrderNo,
		Payload:     map[string]any{"askPending": true},
		DeadlineAt:  &dl,
	}); err != nil {
		t.Fatalf("SaveTask: %v", err)
	}
	h.enqueue(t, domain.OutboundDraft{
		TaskID:         askTaskID,
		IdempotencyKey: "reply:1001:6001:ask",
		ReplyToMsgID:   6001,
		ActionType:     domain.OutboundSendReply,
		Payload:        map[string]any{"text": "请提供订单号", "replyToMsgId": int64(6001), "ask": true},
	})
	askItems, err := svc.Pull(ctx, "acc1", 50)
	if err != nil {
		t.Fatalf("Pull(ask): %v", err)
	}
	if len(askItems) != 1 {
		t.Fatalf("ask pull 条数 = %d, want 1", len(askItems))
	}
	if _, err := svc.Ack(ctx, askItems[0].IdempotencyKey, OutboundAckInput{OK: true, SentMsgID: domain.Ptr(int64(6002))}); err != nil {
		t.Fatalf("Ack(ask): %v", err)
	}
	askTask := outboundTestGetTask(t, h, askTaskID)
	wantAsk := h.clock.t.Add(60 * time.Second)
	if askTask.DeadlineAt == nil || !askTask.DeadlineAt.Equal(wantAsk) {
		t.Fatalf("askTask.DeadlineAt = %v, want %s", askTask.DeadlineAt, wantAsk)
	}
}
