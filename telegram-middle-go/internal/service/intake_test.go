package service

import (
	"context"
	"reflect"
	"testing"

	"telegram-cs-go/internal/domain"
)

// 对应 TS tests/intake.test.ts。

const (
	intakeTestEID   = "E18236120202612150438s145daaa6f8"
	intakeTestDID   = "D18236120202612150438s145daaa6f8"
	intakeTestCuMsg = "USDT价格\n今日雷亚尔（BRL）下发 USDT价格：5.605\n以上报价仅供参考"
)

func intakeWithText(text string) func(*domain.InboundEvent) {
	return func(e *domain.InboundEvent) { e.Text = text }
}

func intakeWithReplyTo(id int64) func(*domain.InboundEvent) {
	return func(e *domain.InboundEvent) { e.ReplyToMsgID = id }
}

func intakeTestTask(t *testing.T, h *harness, taskID string) domain.TaskRecord {
	t.Helper()
	task, err := h.repo.GetTask(context.Background(), taskID)
	if err != nil {
		t.Fatalf("GetTask(%s): %v", taskID, err)
	}
	if task == nil {
		t.Fatalf("GetTask(%s): not found", taskID)
	}
	return *task
}

// intakeTestMsgID 读取 payload 中的消息 id（int64 / *int64 / float64 均可），要求是数字。
func intakeTestMsgID(t *testing.T, payload map[string]any, key string) int64 {
	t.Helper()
	v, ok := payload[key]
	if !ok || v == nil {
		t.Fatalf("payload[%s] 缺失: %#v", key, payload)
	}
	id := payloadInt64(v)
	if id == 0 {
		t.Fatalf("payload[%s] 不是数字: %#v", key, v)
	}
	return id
}

func intakeExpectEq[T comparable](t *testing.T, name string, got, want T) {
	t.Helper()
	if got != want {
		t.Fatalf("%s = %v, want %v", name, got, want)
	}
}

func TestIntakeDedupSameEventID(t *testing.T) {
	h := makeHarness()
	ev := h.userEvent(intakeWithText("费率多少"))
	r1 := h.handle(t, ev)
	r2 := h.handle(t, ev)
	intakeExpectEq(t, "r1.action", r1.Action, IntakeQuickReplied)
	intakeExpectEq(t, "r2.action", r2.Action, IntakeDuplicate)
	intakeExpectEq(t, "outbound count", len(pullAll(t, h, "acc1")), 1)
}

func TestIntakeGroupPolicyDisabledTakeoverSelf(t *testing.T) {
	ctx := context.Background()
	h := makeHarness()
	// 无 defaultPolicy 的 intake → 群未启用
	noDefault, err := NewIntakeService(IntakeOptions{Repo: h.repo, Settings: h.settings, Pack: h.pack, Now: h.clock.now})
	if err != nil {
		t.Fatalf("NewIntakeService: %v", err)
	}
	handle := func(ev domain.InboundEvent) IntakeResult {
		t.Helper()
		r, err := noDefault.Handle(ctx, ev)
		if err != nil {
			t.Fatalf("Handle: %v", err)
		}
		return r
	}
	if r := handle(h.userEvent(intakeWithText("费率多少"))); !reflect.DeepEqual(r, IntakeResult{Action: IntakeIgnored, Reason: "group_disabled"}) {
		t.Fatalf("r = %+v, want IGNORED group_disabled", r)
	}

	stats := NewRuntimeStats(h.clock.now)
	gated, err := NewIntakeService(IntakeOptions{Repo: h.repo, Settings: h.settings, Pack: h.pack, Now: h.clock.now, Stats: stats})
	if err != nil {
		t.Fatalf("NewIntakeService stats: %v", err)
	}
	if _, err := gated.Handle(ctx, h.userEvent(intakeWithText("功能开着也不处理"))); err != nil {
		t.Fatalf("gated Handle: %v", err)
	}
	snap := stats.Snapshot()
	if snap.ReceivedTotal != 1 || snap.ProcessedTotal != 0 {
		t.Fatalf("unchecked group stats=%+v, want received=1 processed=0", snap)
	}
	logs := h.repo.Logs()
	if len(logs) != 2 || logs[0].Status != domain.LogSkipped || logs[0].Reason != "group_disabled" || logs[1].Reason != "group_disabled" {
		t.Fatalf("skip log group_disabled = %+v", logs)
	}

	takeover := domain.NewGroupPolicy(1001, "acc1")
	takeover.Enabled = true
	takeover.HumanTakeover = true
	if err := h.repo.UpsertPolicy(ctx, takeover); err != nil {
		t.Fatal(err)
	}
	if r := handle(h.userEvent(intakeWithText("费率多少"))); !reflect.DeepEqual(r, IntakeResult{Action: IntakeIgnored, Reason: "human_takeover"}) {
		t.Fatalf("r = %+v, want IGNORED human_takeover", r)
	}
	logs = h.repo.Logs()
	if len(logs) != 3 || logs[2].Status != domain.LogSkipped || logs[2].Reason != "human_takeover" {
		t.Fatalf("skip log human_takeover = %+v", logs)
	}

	enabled := domain.NewGroupPolicy(1001, "acc1")
	enabled.Enabled = true
	if err := h.repo.UpsertPolicy(ctx, enabled); err != nil {
		t.Fatal(err)
	}
	flags := h.pack.Features()
	flags.ProcessSelf = false
	if err := h.pack.SetFeatures(flags, false); err != nil {
		t.Fatal(err)
	}
	self := h.userEvent(func(e *domain.InboundEvent) {
		e.Text = "费率多少"
		e.IsOut = true
		e.SenderKind = domain.SenderSelfOut
	})
	if r := handle(self); !reflect.DeepEqual(r, IntakeResult{Action: IntakeIgnored, Reason: "self_or_channel"}) {
		t.Fatalf("r = %+v, want IGNORED self_or_channel", r)
	}
	logs = h.repo.Logs()
	if len(logs) != 4 || logs[3].Status != domain.LogSkipped || logs[3].Reason != "self_or_channel" {
		t.Fatalf("skip log self_or_channel = %+v", logs)
	}
}

func TestIntakeProcessSelfEnabled(t *testing.T) {
	h := makeHarness()
	self := h.userEvent(func(e *domain.InboundEvent) {
		e.Text = "费率多少"
		e.IsOut = true
		e.SenderKind = domain.SenderSelfOut
	})
	r := h.handle(t, self)
	if r.Action == IntakeIgnored && (r.Reason == "self_or_channel" || r.Reason == "self_echo") {
		t.Fatalf("process_self on should handle self message, got %+v", r)
	}
	out := pullAll(t, h, "acc1")
	if len(out) == 0 {
		t.Fatalf("want outbound reply for self fee question, result=%+v", r)
	}
	echoText, _ := out[0].Payload["text"].(string)
	if echoText == "" {
		echoText, _ = out[0].Payload["command"].(string)
	}
	echo := h.userEvent(func(e *domain.InboundEvent) {
		e.Text = echoText
		e.IsOut = true
		e.SenderKind = domain.SenderSelfOut
	})
	got := h.handle(t, echo)
	if got.Action != IntakeIgnored || got.Reason != "self_echo" {
		t.Fatalf("bot echo = %+v, want IGNORED self_echo", got)
	}
}

func TestIntakeSkipLogsNoRuleAndNoWaiting(t *testing.T) {
	h := makeHarness()
	r := h.handle(t, h.userEvent(intakeWithText("随便聊聊天气")))
	intakeExpectEq(t, "action", r.Action, IntakeIgnored)
	intakeExpectEq(t, "reason", r.Reason, "chitchat")
	logs := h.repo.Logs()
	if len(logs) != 1 || logs[0].Status != domain.LogSkipped || logs[0].Reason != "chitchat" || logs[0].TierUsed != "L0" {
		t.Fatalf("skip log chitchat = %+v", logs)
	}
	if logs[0].UserText != "随便聊聊天气" {
		t.Fatalf("user_text = %q", logs[0].UserText)
	}
	if logs[0].MsgTsMs <= 0 {
		t.Fatalf("msg_ts_ms = %d", logs[0].MsgTsMs)
	}

	bot := h.botEvent(intakeWithText("无关机器人回包"))
	r2 := h.handle(t, bot)
	intakeExpectEq(t, "bot action", r2.Action, IntakeIgnored)
	intakeExpectEq(t, "bot reason", r2.Reason, "no_waiting_task")
	logs = h.repo.Logs()
	if len(logs) != 2 || logs[1].Status != domain.LogSkipped || logs[1].Reason != "no_waiting_task" {
		t.Fatalf("skip log no_waiting_task = %+v", logs)
	}
}

func TestIntakeScenarioCPayoutSuccessReceipt(t *testing.T) {
	h := makeHarness()
	bot := h.botEvent(intakeWithText("提现/转账申请成功\n商户名称：van\n订单金额：28,025.00 (BRL)"))
	r := h.handle(t, bot)
	intakeExpectEq(t, "action", r.Action, IntakeQuickReplied)
	intakeExpectEq(t, "replyKey", r.ReplyKey, "payout_success_prompt")
	out := pullAll(t, h, "acc1")
	intakeExpectEq(t, "outbound count", len(out), 1)
	intakeExpectEq(t, "actionType", out[0].ActionType, domain.OutboundSendReply)
	intakeExpectEq(t, "replyToMsgId", out[0].ReplyToMsgID, bot.MsgID)
	intakeExpectEq(t, "payload.text", out[0].Payload["text"], any("请群内不低于两位 “确认下发”，我们安排即时出款，感谢理解"))
	intakeExpectEq(t, "task.state", intakeTestTask(t, h, r.TaskID).State, domain.StateReplied)
	live := h.liveFeed.List(bot.ChatID, 10)
	foundReply := false
	for _, msg := range live {
		if msg.SenderKind == SenderKindReply && msg.Text == "请群内不低于两位 “确认下发”，我们安排即时出款，感谢理解" {
			foundReply = true
			break
		}
	}
	if !foundReply {
		t.Fatalf("live feed missing processed reply: %+v", live)
	}
}

func TestIntakeScenarioCPayoutFailureReceipt(t *testing.T) {
	h := makeHarness()
	r := h.handle(t, h.botEvent(intakeWithText("提现/转账申请失败\n商户名称：van\n原因：U地址未备案")))
	intakeExpectEq(t, "action", r.Action, IntakeQuickReplied)
	intakeExpectEq(t, "replyText", r.ReplyText, "原因：U地址未备案")
	out := pullAll(t, h, "acc1")
	intakeExpectEq(t, "outbound count", len(out), 1)
	intakeExpectEq(t, "payload.text", out[0].Payload["text"], any("原因：U地址未备案"))
}

func TestIntakeScenarioDBotRateViaCu(t *testing.T) {
	h := makeHarness()
	r := h.handle(t, h.userEvent(intakeWithText("下发汇率多少")))
	intakeExpectEq(t, "action", r.Action, IntakeCuCmdQueued)
	intakeExpectEq(t, "nextState", r.NextState, domain.StateCmdPending)

	sent := pullAndAck(t, h, "acc1", 90000)
	intakeExpectEq(t, "sent count", len(sent), 1)
	intakeExpectEq(t, "actionType", sent[0].ActionType, domain.OutboundSendCmd)
	intakeExpectEq(t, "command", sent[0].Payload["command"], any("/cu@OnepayBrNotifyBot"))

	task := intakeTestTask(t, h, r.TaskID)
	intakeExpectEq(t, "task.state", task.State, domain.StateWaitingBotReply)
	cmdMsgID := intakeTestMsgID(t, task.Payload, "cmdMsgId")

	cuReply := h.botEvent(intakeWithText(intakeTestCuMsg), intakeWithReplyTo(cmdMsgID))
	r2 := h.handle(t, cuReply)
	intakeExpectEq(t, "r2.action", r2.Action, IntakeCuReplied)
	intakeExpectEq(t, "r2.replyKey", r2.ReplyKey, "rate_reply")
	intakeExpectEq(t, "r2.replyText", r2.ReplyText, "今日雷亚尔（BRL）下发 USDT价格：5.605")
	intakeExpectEq(t, "task.state", intakeTestTask(t, h, r.TaskID).State, domain.StateReplied)

	out := pullAll(t, h, "acc1")
	intakeExpectEq(t, "outbound count", len(out), 1)
	intakeExpectEq(t, "actionType", out[0].ActionType, domain.OutboundSendReply)
	intakeExpectEq(t, "payload.text", out[0].Payload["text"], any("今日雷亚尔（BRL）下发 USDT价格：5.605"))
	intakeExpectEq(t, "replyToMsgId", out[0].ReplyToMsgID, cuReply.MsgID)
}

func TestIntakeScenarioDManualVipGroup(t *testing.T) {
	h := makeHarness()
	if _, err := h.settings.AddVipGroups(context.Background(), []int64{20001}, "ops"); err != nil {
		t.Fatal(err)
	}
	r := h.handle(t, h.userEvent(func(e *domain.InboundEvent) {
		e.ChatID = 20001
		e.Text = "汇率多少"
	}))
	intakeExpectEq(t, "action", r.Action, IntakeQuickReplied)
	intakeExpectEq(t, "replyText", r.ReplyText, "今日雷亚尔（BRL）下发 USDT价格：5.603")
	out := pullAll(t, h, "acc1")
	intakeExpectEq(t, "outbound count", len(out), 1)
	intakeExpectEq(t, "actionType", out[0].ActionType, domain.OutboundSendReply)
}

func TestIntakeScenarioEFFeeAndChannel(t *testing.T) {
	h := makeHarness()
	r1 := h.handle(t, h.userEvent(intakeWithText("费率多少")))
	intakeExpectEq(t, "r1.replyText", r1.ReplyText, "代收3.2% 代付1%")
	r2 := h.handle(t, h.userEvent(intakeWithText("代付卡单了")))
	intakeExpectEq(t, "r2.replyText", r2.ReplyText, "催促银行了")

	// 同群 FIFO：第一条未 ack 前第二条不出队
	first := pullAll(t, h, "acc1")
	if len(first) != 1 || first[0].Payload["text"] != "代收3.2% 代付1%" {
		t.Fatalf("first pull = %+v", first)
	}
	sent := int64(90001)
	if _, err := h.outbound.Ack(context.Background(), first[0].IdempotencyKey, OutboundAckInput{OK: true, SentMsgID: &sent}); err != nil {
		t.Fatal(err)
	}
	second := pullAll(t, h, "acc1")
	if len(second) != 1 || second[0].Payload["text"] != "催促银行了" {
		t.Fatalf("second pull = %+v", second)
	}
}

func TestIntakeChatCooldown(t *testing.T) {
	h := makeHarness(harnessOpts{Policy: func(p *domain.GroupPolicy) { p.CooldownSec = 3 }})
	intakeExpectEq(t, "r1.action", h.handle(t, h.userEvent(intakeWithText("费率多少"))).Action, IntakeQuickReplied)
	h.advance(1000)
	intakeExpectEq(t, "r2.action", h.handle(t, h.userEvent(intakeWithText("费率多少"))).Action, IntakeCooldown)
	h.advance(2000)
	intakeExpectEq(t, "r3.action", h.handle(t, h.userEvent(intakeWithText("费率多少"))).Action, IntakeQuickReplied)
}

func TestIntakeShadowMode(t *testing.T) {
	h := makeHarness(harnessOpts{Policy: func(p *domain.GroupPolicy) { p.TestRecognize = true }})
	r := h.handle(t, h.userEvent(intakeWithText("费率多少")))
	intakeExpectEq(t, "action", r.Action, IntakeShadow)
	intakeExpectEq(t, "outbound count", len(pullAll(t, h, "acc1")), 0)
	intakeExpectEq(t, "task.state", intakeTestTask(t, h, r.TaskID).State, domain.StateSkipped)
}

func TestIntakeScenarioAEidTrxQuery(t *testing.T) {
	h := makeHarness()
	r := h.handle(t, h.userEvent(intakeWithText("查一下 "+intakeTestEID)))
	intakeExpectEq(t, "action", r.Action, IntakeQueryCmdQueued)
	intakeExpectEq(t, "intent", r.Intent, "TRX_IMAGE_QUERY")

	sent := pullAndAck(t, h, "acc1", 90000)
	intakeExpectEq(t, "sent count", len(sent), 1)
	intakeExpectEq(t, "command", sent[0].Payload["command"], any("/trx "+intakeTestEID))
	task := intakeTestTask(t, h, r.TaskID)
	intakeExpectEq(t, "task.state", task.State, domain.StateWaitingBotReply)
	cmdMsgID := intakeTestMsgID(t, task.Payload, "cmdMsgId")

	bot := h.botEvent(
		intakeWithText("商户单号：408411304269713408\n银行流水号："+intakeTestEID+"\n订单状态：SUCCESS 回调成功"),
		intakeWithReplyTo(cmdMsgID),
	)
	r2 := h.handle(t, bot)
	intakeExpectEq(t, "r2.action", r2.Action, IntakeBotDecided)
	intakeExpectEq(t, "r2.ruleId", r2.RuleID, "R12a")
	intakeExpectEq(t, "r2.replyText", r2.ReplyText, "408411304269713408")
	intakeExpectEq(t, "r2.nextState", r2.NextState, domain.StateReplied)

	out := pullAll(t, h, "acc1")
	intakeExpectEq(t, "outbound count", len(out), 1)
	intakeExpectEq(t, "actionType", out[0].ActionType, domain.OutboundSendReply)
	intakeExpectEq(t, "replyToMsgId", out[0].ReplyToMsgID, bot.MsgID)
}

func TestIntakeCaptionPhotoDefersToVision(t *testing.T) {
	h := makeHarness()
	r := h.handle(t, h.userEvent(func(e *domain.InboundEvent) {
		e.MsgType = domain.MsgPhoto
		e.Media = []domain.MediaRef{{MediaKey: "photo:caption"}}
		e.Text = "hello " + intakeTestEID
	}))
	intakeExpectEq(t, "action", r.Action, IntakeDeferred)
	intakeExpectEq(t, "reason", r.Reason, "needs_l1_l2")
	intakeExpectEq(t, "outbound", len(pullAll(t, h, "acc1")), 0)
}

func TestIntakeScenarioANotFoundAndR12c(t *testing.T) {
	// 未找到 → R05c 未收到
	{
		h := makeHarness()
		r := h.handle(t, h.userEvent(intakeWithText(intakeTestEID)))
		pullAndAck(t, h, "acc1", 90000)
		cmdMsgID := intakeTestMsgID(t, intakeTestTask(t, h, r.TaskID).Payload, "cmdMsgId")
		notFound := h.botEvent(intakeWithText("未找到订单\n\n通过银行流水查订单格式：/trx 银行流水 /UTR"), intakeWithReplyTo(cmdMsgID))
		r2 := h.handle(t, notFound)
		intakeExpectEq(t, "ruleId", r2.RuleID, "R05c")
		intakeExpectEq(t, "replyText", r2.ReplyText, "未收到")
		out := pullAll(t, h, "acc1")
		intakeExpectEq(t, "outbound count", len(out), 1)
		intakeExpectEq(t, "payload.text", out[0].Payload["text"], any("未收到"))
		intakeExpectEq(t, "replyToMsgId", out[0].ReplyToMsgID, notFound.MsgID)
	}
	// 回包缺流水号 → R12c 机器人异常
	{
		h := makeHarness()
		r := h.handle(t, h.userEvent(intakeWithText(intakeTestEID)))
		pullAndAck(t, h, "acc1", 90000)
		cmdMsgID := intakeTestMsgID(t, intakeTestTask(t, h, r.TaskID).Payload, "cmdMsgId")
		r2 := h.handle(t, h.botEvent(
			intakeWithText("查询成功\n银行流水号：-\n商户单号：-\n订单状态：SUCCESS 回调成功\n订单类型：代收"),
			intakeWithReplyTo(cmdMsgID),
		))
		intakeExpectEq(t, "ruleId", r2.RuleID, "R12c")
		intakeExpectEq(t, "replyText", r2.ReplyText, "当前群内查询机器人存在异常，请稍后重试。")
	}
	// 关闭机器人异常回复 → R12c 转人工 + 工单
	{
		h := makeHarness(harnessOpts{Policy: func(p *domain.GroupPolicy) { p.ReplyBotAbnormalEnabled = false }})
		r := h.handle(t, h.userEvent(intakeWithText(intakeTestEID)))
		pullAndAck(t, h, "acc1", 90000)
		cmdMsgID := intakeTestMsgID(t, intakeTestTask(t, h, r.TaskID).Payload, "cmdMsgId")
		r2 := h.handle(t, h.botEvent(
			intakeWithText("查询成功\n银行流水号：-\n商户单号：-\n订单状态：SUCCESS 回调成功\n订单类型：代收"),
			intakeWithReplyTo(cmdMsgID),
		))
		intakeExpectEq(t, "ruleId", r2.RuleID, "R12c")
		intakeExpectEq(t, "decisionAction", r2.DecisionAction, "HUMAN")
		intakeExpectEq(t, "nextState", r2.NextState, domain.StateHuman)
		tickets := h.repo.Tickets()
		intakeExpectEq(t, "tickets", len(tickets), 1)
		intakeExpectEq(t, "ticket.reason", tickets[0].Input.Reason, "bot_abnormal")
	}
}

func TestIntakeScenarioBOrderNoPayout(t *testing.T) {
	h := makeHarness()
	r := h.handle(t, h.userEvent(intakeWithText("订单号：TX12345678 帮忙查一下")))
	intakeExpectEq(t, "action", r.Action, IntakeQueryCmdQueued)
	sent := pullAndAck(t, h, "acc1", 90000)
	intakeExpectEq(t, "sent count", len(sent), 1)
	intakeExpectEq(t, "command", sent[0].Payload["command"], any("/query TX12345678"))
	task := intakeTestTask(t, h, r.TaskID)
	intakeExpectEq(t, "payload.source", task.Payload["source"], any("OrderNumber"))
	cmdMsgID := intakeTestMsgID(t, task.Payload, "cmdMsgId")

	r2 := h.handle(t, h.botEvent(
		intakeWithText("商户单号：TX12345678\n银行流水号：-\n订单状态：SUCCESS 回调成功\n订单类型：代付"),
		intakeWithReplyTo(cmdMsgID),
	))
	intakeExpectEq(t, "ruleId", r2.RuleID, "R10c")
	intakeExpectEq(t, "replyText", r2.ReplyText, "没有退款")
}

func TestIntakeScenarioB21DigitOrderNo(t *testing.T) {
	h := makeHarness()
	r := h.handle(t, h.userEvent(intakeWithText("订单号 210880125020484498137")))
	intakeExpectEq(t, "action", r.Action, IntakeQueryCmdQueued)
	sent := pullAndAck(t, h, "acc1", 90000)
	intakeExpectEq(t, "sent count", len(sent), 1)
	intakeExpectEq(t, "command", sent[0].Payload["command"], any("/query 210880125020484498137"))
}

func TestIntakeScenarioBOnlyDAsksOrderNo(t *testing.T) {
	h := makeHarness()
	r := h.handle(t, h.userEvent(intakeWithText("退款 "+intakeTestDID)))
	intakeExpectEq(t, "action", r.Action, IntakeQueryCmdQueued)
	intakeExpectEq(t, "ruleId", r.RuleID, "R01")
	intakeExpectEq(t, "replyText", r.ReplyText, "请提供正确的订单号")
	intakeExpectEq(t, "nextState", r.NextState, domain.StateAwaitingOrderNo)

	sent := pullAndAck(t, h, "acc1", 90000)
	intakeExpectEq(t, "sent count", len(sent), 1)
	intakeExpectEq(t, "payload.ask", sent[0].Payload["ask"], any(true))
	task := intakeTestTask(t, h, r.TaskID)
	intakeExpectEq(t, "task.state", task.State, domain.StateAwaitingOrderNo)
	askMsgID := intakeTestMsgID(t, task.Payload, "askMsgId")

	r2 := h.handle(t, h.userEvent(intakeWithText("THRP1234567890"), intakeWithReplyTo(askMsgID)))
	intakeExpectEq(t, "r2.action", r2.Action, IntakeOrderProvided)
	intakeExpectEq(t, "r2.taskId", r2.TaskID, r.TaskID)
	out := pullAll(t, h, "acc1")
	intakeExpectEq(t, "outbound count", len(out), 1)
	intakeExpectEq(t, "actionType", out[0].ActionType, domain.OutboundSendCmd)
	intakeExpectEq(t, "command", out[0].Payload["command"], any("/query THRP1234567890"))
	intakeExpectEq(t, "task.state", intakeTestTask(t, h, r.TaskID).State, domain.StateCmdPending)
}

func TestIntakeScenarioBAskOrderNumber(t *testing.T) {
	h := makeHarness()
	r := h.handle(t, h.userEvent(intakeWithText("订单号：TX12345678 帮忙查一下")))
	pullAndAck(t, h, "acc1", 90000)
	cmdMsgID := intakeTestMsgID(t, intakeTestTask(t, h, r.TaskID).Payload, "cmdMsgId")

	r2 := h.handle(t, h.botEvent(
		intakeWithText("商户单号：TX12345678\n订单状态：SUCCESS 回调成功\n订单类型：代收"),
		intakeWithReplyTo(cmdMsgID),
	))
	intakeExpectEq(t, "ruleId", r2.RuleID, "R10e")
	intakeExpectEq(t, "decisionAction", r2.DecisionAction, "ASK_ORDER_NO")
	intakeExpectEq(t, "replyText", r2.ReplyText, "请提供正确的订单号")
	intakeExpectEq(t, "nextState", r2.NextState, domain.StateAwaitingOrderNo)

	ask := pullAll(t, h, "acc1")
	intakeExpectEq(t, "ask count", len(ask), 1)
	intakeExpectEq(t, "payload.ask", ask[0].Payload["ask"], any(true))

	r3 := h.handle(t, h.userEvent(intakeWithText("订单号 TX99990001"), intakeWithReplyTo(0)))
	intakeExpectEq(t, "r3.action", r3.Action, IntakeOrderProvided)

	sent := int64(90010)
	if _, err := h.outbound.Ack(context.Background(), ask[0].IdempotencyKey, OutboundAckInput{OK: true, SentMsgID: &sent}); err != nil {
		t.Fatal(err)
	}
	out := pullAll(t, h, "acc1")
	intakeExpectEq(t, "outbound count", len(out), 1)
	intakeExpectEq(t, "command", out[0].Payload["command"], any("/query TX99990001"))
}

// 同群串行 + 跨群并发：并发处理不报错、锁表在全部完成后清空、同群冷却生效只放行一条。
func TestIntakeConcurrentPerChatSerialization(t *testing.T) {
	h := makeHarness(harnessOpts{Policy: func(p *domain.GroupPolicy) { p.CooldownSec = 3 }})
	var evs []domain.InboundEvent
	for i := 0; i < 10; i++ {
		evs = append(evs, h.userEvent(intakeWithText("费率多少")))
		evs = append(evs, h.userEvent(func(e *domain.InboundEvent) { e.ChatID = int64(2000 + i); e.Text = "费率多少" }))
	}
	results := make([]IntakeResult, len(evs))
	errs := make([]error, len(evs))
	done := make(chan int)
	for i, ev := range evs {
		go func(i int, ev domain.InboundEvent) {
			results[i], errs[i] = h.intake.Handle(context.Background(), ev)
			done <- i
		}(i, ev)
	}
	for range evs {
		<-done
	}
	quick1001 := 0
	for i, r := range results {
		if errs[i] != nil {
			t.Fatalf("Handle(%d): %v", i, errs[i])
		}
		if evs[i].ChatID == 1001 && r.Action == IntakeQuickReplied {
			quick1001++
		}
		if evs[i].ChatID != 1001 && r.Action != IntakeQuickReplied {
			t.Fatalf("chat %d action = %s", evs[i].ChatID, r.Action)
		}
	}
	intakeExpectEq(t, "chat 1001 quick replies", quick1001, 1)
	h.intake.chatMu.Lock()
	n := len(h.intake.chatLocks)
	h.intake.chatMu.Unlock()
	intakeExpectEq(t, "chatLocks left", n, 0)
}
