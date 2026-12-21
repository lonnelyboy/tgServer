package service

import (
	"context"
	"testing"

	"telegram-cs-go/internal/domain"
)

func schedulerTestTask(t *testing.T, h *harness, taskID string) *domain.TaskRecord {
	t.Helper()
	task, err := h.repo.GetTask(context.Background(), taskID)
	if err != nil {
		t.Fatalf("GetTask(%s): %v", taskID, err)
	}
	return task
}

func schedulerTestAck(t *testing.T, h *harness, key string, sentMsgID int64) {
	t.Helper()
	id := sentMsgID
	res, err := h.outbound.Ack(context.Background(), key, OutboundAckInput{OK: true, SentMsgID: &id})
	if err != nil {
		t.Fatalf("Ack(%s): %v", key, err)
	}
	if res.Outcome != "SENT" {
		t.Fatalf("Ack(%s) outcome = %s", key, res.Outcome)
	}
}

// AWAITING_ORDER_NO 超时 → HUMAN + 工单；未到期不动。
func TestSchedulerAwaitingOrderNoTimeoutHumanizes(t *testing.T) {
	h := makeHarness()
	r := h.handle(t, h.userEvent(func(ev *domain.InboundEvent) {
		ev.Text = "退款 D18236120202612150438s145daaa6f8"
	}))
	if r.NextState != domain.StateAwaitingOrderNo {
		t.Fatalf("nextState = %q", r.NextState)
	}

	h.advance(60_000)
	tick := h.tick(t)
	if tick.Humanized != 0 {
		t.Fatalf("humanized before deadline = %d", tick.Humanized)
	}
	if task := schedulerTestTask(t, h, r.TaskID); task == nil || task.State != domain.StateAwaitingOrderNo {
		t.Fatalf("task before deadline = %+v", task)
	}

	h.advance(61_000) // 超过默认 120s
	tick = h.tick(t)
	if tick.Humanized != 1 {
		t.Fatalf("humanized = %d", tick.Humanized)
	}
	task := schedulerTestTask(t, h, r.TaskID)
	if task == nil || task.State != domain.StateHuman {
		t.Fatalf("task = %+v", task)
	}
	if task.DeadlineAt != nil {
		t.Fatalf("deadlineAt should be cleared: %v", task.DeadlineAt)
	}
	tickets := h.repo.Tickets()
	if len(tickets) != 1 || tickets[0].Input.Reason != "await_order_no_timeout" {
		t.Fatalf("tickets = %+v", tickets)
	}
}

// WAITING_BOT_REPLY 超时 + 异常话术开 → 回 bot_abnormal 并 REPLIED。
func TestSchedulerWaitingBotReplyTimeoutAbnormalReply(t *testing.T) {
	h := makeHarness()
	r := h.handle(t, h.userEvent(func(ev *domain.InboundEvent) { ev.Text = "下发汇率多少" }))
	items := pullAll(t, h, "acc1")
	if len(items) != 1 {
		t.Fatalf("pull = %d items", len(items))
	}
	schedulerTestAck(t, h, items[0].IdempotencyKey, 7001)
	h.advance(91_000)

	tick := h.tick(t)
	if tick.RepliedAbnormal != 1 {
		t.Fatalf("repliedAbnormal = %d", tick.RepliedAbnormal)
	}
	task := schedulerTestTask(t, h, r.TaskID)
	if task == nil || task.State != domain.StateReplied {
		t.Fatalf("task = %+v", task)
	}
	outs := pullAll(t, h, "acc1")
	if len(outs) != 1 {
		t.Fatalf("outs = %d", len(outs))
	}
	if outs[0].ActionType != domain.OutboundSendReply {
		t.Fatalf("actionType = %s", outs[0].ActionType)
	}
	if outs[0].Payload["text"] != "当前群内查询机器人存在异常，请稍后重试。" {
		t.Fatalf("text = %v", outs[0].Payload["text"])
	}
	if outs[0].ReplyToMsgID != task.AnchorMsgID {
		t.Fatalf("replyToMsgId = %d, anchor = %d", outs[0].ReplyToMsgID, task.AnchorMsgID)
	}
	if len(h.repo.Tickets()) != 0 {
		t.Fatalf("tickets = %+v", h.repo.Tickets())
	}
}

// WAITING_BOT_REPLY 超时 + 异常话术关 → HUMAN + 工单。
func TestSchedulerWaitingBotReplyTimeoutAbnormalDisabled(t *testing.T) {
	h := makeHarness(harnessOpts{Policy: func(p *domain.GroupPolicy) { p.ReplyBotAbnormalEnabled = false }})
	r := h.handle(t, h.userEvent(func(ev *domain.InboundEvent) { ev.Text = "订单号：TX12345678" }))
	items := pullAll(t, h, "acc1")
	if len(items) != 1 {
		t.Fatalf("pull = %d items", len(items))
	}
	schedulerTestAck(t, h, items[0].IdempotencyKey, 7002)
	h.advance(91_000)

	tick := h.tick(t)
	if tick.Humanized != 1 {
		t.Fatalf("humanized = %d", tick.Humanized)
	}
	if task := schedulerTestTask(t, h, r.TaskID); task == nil || task.State != domain.StateHuman {
		t.Fatalf("task = %+v", task)
	}
	tickets := h.repo.Tickets()
	if len(tickets) != 1 || tickets[0].Input.Reason != "bot_reply_timeout" {
		t.Fatalf("tickets = %+v", tickets)
	}
}

// CMD_PENDING 一直未被分片确认 → 超时后按异常话术处理；同群 FIFO：先原命令，ack 后才轮到异常话术。
func TestSchedulerCmdPendingTimeoutAbnormalAndFIFO(t *testing.T) {
	h := makeHarness()
	r := h.handle(t, h.userEvent(func(ev *domain.InboundEvent) { ev.Text = "订单号：TX12345678" }))
	if r.NextState != domain.StateCmdPending {
		t.Fatalf("nextState = %q", r.NextState)
	}
	h.advance(91_000)
	tick := h.tick(t)
	if tick.RepliedAbnormal != 1 {
		t.Fatalf("repliedAbnormal = %d", tick.RepliedAbnormal)
	}
	if task := schedulerTestTask(t, h, r.TaskID); task == nil || task.State != domain.StateReplied {
		t.Fatalf("task = %+v", task)
	}
	first := pullAll(t, h, "acc1")
	if len(first) != 1 {
		t.Fatalf("first pull = %d", len(first))
	}
	if first[0].ActionType != domain.OutboundSendCmd {
		t.Fatalf("first actionType = %s", first[0].ActionType)
	}
	schedulerTestAck(t, h, first[0].IdempotencyKey, 7003)
	outs := pullAll(t, h, "acc1")
	if len(outs) != 1 {
		t.Fatalf("second pull = %d", len(outs))
	}
	found := false
	for _, o := range outs {
		if o.ActionType == domain.OutboundSendReply && o.Payload["text"] == "当前群内查询机器人存在异常，请稍后重试。" {
			found = true
		}
	}
	if !found {
		t.Fatalf("abnormal reply not found: %+v", outs)
	}
}

// 租约过期的下行由 scheduler 顺带回收。
func TestSchedulerRequeuesExpiredOutbound(t *testing.T) {
	h := makeHarness()
	h.handle(t, h.userEvent(func(ev *domain.InboundEvent) { ev.Text = "费率多少" }))
	pullAll(t, h, "acc1")
	h.advance(31_000)
	tick := h.tick(t)
	if tick.RequeuedOutbound != 1 {
		t.Fatalf("requeuedOutbound = %d", tick.RequeuedOutbound)
	}
	if again := pullAll(t, h, "acc1"); len(again) != 1 {
		t.Fatalf("re-pull = %d", len(again))
	}
}

// 群策略单独配置异常话术开关（覆盖 defaultPolicy）。
func TestSchedulerPolicyOverrideAbnormalDisabled(t *testing.T) {
	h := makeHarness()
	p := domain.NewGroupPolicy(1001, "acc1")
	p.Enabled = true
	p.ReplyBotAbnormalEnabled = false
	p.CooldownSec = 0
	if err := h.repo.UpsertPolicy(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	r := h.handle(t, h.userEvent(func(ev *domain.InboundEvent) { ev.Text = "下发汇率多少" }))
	items := pullAll(t, h, "acc1")
	if len(items) != 1 {
		t.Fatalf("pull = %d items", len(items))
	}
	schedulerTestAck(t, h, items[0].IdempotencyKey, 7003)
	h.advance(91_000)
	tick := h.tick(t)
	if tick.Humanized != 1 {
		t.Fatalf("humanized = %d", tick.Humanized)
	}
	if task := schedulerTestTask(t, h, r.TaskID); task == nil || task.State != domain.StateHuman {
		t.Fatalf("task = %+v", task)
	}
}
