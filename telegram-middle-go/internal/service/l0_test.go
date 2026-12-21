package service

import (
	"context"
	"testing"

	"telegram-cs-go/internal/domain"
)

func TestL0SlashCommandSkipped(t *testing.T) {
	h := makeHarness()
	r := h.handle(t, h.userEvent(intakeWithText("/trx E123")))
	intakeExpectEq(t, "action", r.Action, IntakeIgnored)
	intakeExpectEq(t, "reason", r.Reason, "slash_command")
	logs := h.repo.Logs()
	if len(logs) != 1 || logs[0].Reason != "slash_command" || logs[0].TierUsed != "L0" {
		t.Fatalf("log = %+v", logs)
	}
}

func TestL0SupportSpeechResolvesTicket(t *testing.T) {
	ctx := context.Background()
	h := makeHarness()
	policy := domain.NewGroupPolicy(1001, "acc1")
	policy.Enabled = true
	policy.SupportAccounts = []string{"ops_tr"}
	if err := h.repo.UpsertPolicy(ctx, policy); err != nil {
		t.Fatal(err)
	}
	if err := h.repo.InsertTicket(ctx, domain.HumanTicketInput{
		ChatID: 1001, ChatTitle: "g", AnchorMsgID: 55, TaskID: "t1",
		SenderName: "u", Number: "TX1", Reason: "blurry", Detail: "x",
	}); err != nil {
		t.Fatal(err)
	}

	ev := h.userEvent(func(e *domain.InboundEvent) {
		e.Text = "已人工处理"
		e.SenderUsername = "ops_tr"
		e.SenderName = "支付运营TR-001"
		e.ReplyToMsgID = 55
	})
	r := h.handle(t, ev)
	intakeExpectEq(t, "action", r.Action, IntakeIgnored)
	intakeExpectEq(t, "reason", r.Reason, "support_speech")

	tickets := h.repo.Tickets()
	if len(tickets) != 1 || !tickets[0].Resolved || tickets[0].ResolvedBy != "support" {
		t.Fatalf("ticket = %+v", tickets)
	}
	logs := h.repo.Logs()
	if len(logs) != 1 || logs[0].TierUsed != "L0" || logs[0].Reason != "support_speech" {
		t.Fatalf("log = %+v", logs)
	}
}

func TestL0LooksLikeBusiness(t *testing.T) {
	h := makeHarness()
	if !l0LooksLikeBusiness("费率多少", h.pack) {
		t.Fatal("fee keyword should look like business")
	}
	if !l0LooksLikeBusiness("TX12345678 查一下", h.pack) {
		t.Fatal("order no should look like business")
	}
	if l0LooksLikeBusiness("今天天气不错", h.pack) {
		t.Fatal("chitchat should not look like business")
	}
}

func TestL0SupportNickPrefix(t *testing.T) {
	h := makeHarness()
	policy := domain.NewGroupPolicy(1001, "acc1")
	policy.Enabled = true
	_ = h.repo.UpsertPolicy(context.Background(), policy)
	ev := h.userEvent(func(e *domain.InboundEvent) {
		e.Text = "人工回了"
		e.SenderName = "支付运营TR-88"
		e.SenderUsername = ""
	})
	r := h.handle(t, ev)
	intakeExpectEq(t, "reason", r.Reason, "support_speech")
}

func TestL0SourceAskKeyboardCaptured(t *testing.T) {
	h := makeHarness(harnessOpts{Policy: func(p *domain.GroupPolicy) {
		p.SourceAskBot = "AtmPayAdminBot"
		p.QueryBots = []string{"CL_bot"}
	}})
	ev := h.botEvent(func(e *domain.InboundEvent) {
		e.SenderUsername = "AtmPayAdminBot"
		e.SenderName = "AtmPayAdminBot"
		e.Text = "请选择来源"
		e.Keyboard = []string{
			"是我们的渠道已收到",
			"是我们的渠道未收到",
			"不是我们的",
			"无法识别",
		}
	})
	r := h.handle(t, ev)
	intakeExpectEq(t, "reason", r.Reason, "source_ask_keyboard")
	mark, ok := h.intake.sourceAsk.get(1001)
	if !ok || mark.msgID != ev.MsgID || len(mark.buttons) != 4 {
		t.Fatalf("sourceAsk mark = %+v ok=%v", mark, ok)
	}
}

func TestL0QueryBotGoesToHandleBot(t *testing.T) {
	h := makeHarness(harnessOpts{Policy: func(p *domain.GroupPolicy) {
		p.QueryBots = []string{"CL_bot"}
	}})
	// 无等待任务 → no_waiting_task（证明走进了 handleBot 而非 other_bot）
	ev := h.botEvent(func(e *domain.InboundEvent) {
		e.SenderUsername = "CL_bot"
		e.Text = "订单状态：成功"
	})
	r := h.handle(t, ev)
	intakeExpectEq(t, "reason", r.Reason, "no_waiting_task")
}

func TestL0OtherBotSkipSendCmdDeferred(t *testing.T) {
	h := makeHarness(harnessOpts{Policy: func(p *domain.GroupPolicy) {
		p.QueryBots = []string{"CL_bot"}
	}})
	ev := h.botEvent(func(e *domain.InboundEvent) {
		e.SenderUsername = "SomeOtherBot"
		e.MsgType = domain.MsgPhoto
		e.Media = []domain.MediaRef{{MediaKey: "m1"}}
		e.Text = "回单"
	})
	r := h.handle(t, ev)
	intakeExpectEq(t, "action", r.Action, IntakeDeferred)
	task, err := h.repo.GetTask(context.Background(), r.TaskID)
	if err != nil || task == nil || !task.SkipSendCmd {
		t.Fatalf("task = %+v err=%v", task, err)
	}
}

func TestL0SupportAlreadyHandledGate(t *testing.T) {
	h := makeHarness(harnessOpts{Policy: func(p *domain.GroupPolicy) {
		p.TestRecognize = false
		p.SupportAccounts = []string{"ops_tr"}
		p.HandledLookAhead = 5
	}})
	photo := h.userEvent(func(e *domain.InboundEvent) {
		e.MsgType = domain.MsgPhoto
		e.Media = []domain.MediaRef{{MediaKey: "p1"}}
		e.Text = ""
	})
	// 无图注单图先进防抖
	r1 := h.handle(t, photo)
	intakeExpectEq(t, "action", r1.Action, IntakeBuffered)

	// 客服引用该图回复
	_ = h.handle(t, h.userEvent(func(e *domain.InboundEvent) {
		e.Text = "已处理"
		e.SenderUsername = "ops_tr"
		e.SenderName = "支付运营TR-1"
		e.ReplyToMsgID = photo.MsgID
	}))

	h.advance(debounceBarePhotoMs + 10)
	n, err := h.intake.FlushDebounce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("flushed = %d", n)
	}
	logs := h.repo.Logs()
	found := false
	for _, l := range logs {
		if l.Reason == "support_already_handled" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected support_already_handled in logs: %+v", logs)
	}
}

func TestL0DebounceBarePhotoMergeText(t *testing.T) {
	h := makeHarness()
	photo := h.userEvent(func(e *domain.InboundEvent) {
		e.MsgType = domain.MsgPhoto
		e.Media = []domain.MediaRef{{MediaKey: "p1"}}
		e.Text = ""
	})
	r1 := h.handle(t, photo)
	intakeExpectEq(t, "action", r1.Action, IntakeBuffered)

	r2 := h.handle(t, h.userEvent(intakeWithText("TX12345678")))
	// 同人补文字应立刻弹出合并
	if r2.Action != IntakeDeferred && r2.Action != IntakeQueryCmdQueued && r2.Action != IntakeIgnored {
		t.Fatalf("unexpected action after early flush: %+v", r2)
	}
}

func TestL0DebounceAlbumBuffered(t *testing.T) {
	h := makeHarness()
	r := h.handle(t, h.userEvent(func(e *domain.InboundEvent) {
		e.MsgType = domain.MsgPhoto
		e.MediaGroupID = "album-9"
		e.Media = []domain.MediaRef{{MediaKey: "a1"}}
		e.Text = ""
	}))
	intakeExpectEq(t, "action", r.Action, IntakeBuffered)
	h.advance(debounceAlbumMs + 5)
	n, err := h.intake.FlushDebounce(context.Background())
	if err != nil || n != 1 {
		t.Fatalf("flush n=%d err=%v", n, err)
	}
}
