package service

import (
	"reflect"
	"testing"
	"time"

	"telegram-cs-go/internal/core"
	"telegram-cs-go/internal/domain"
	"telegram-cs-go/internal/scenario"
)

const (
	quickRouterSuccessText = "提现/转账申请成功\n商户名称：van\n订单金额：28,025.00 (BRL)"
	quickRouterFailureText = "提现/转账申请失败\n商户名称：van\n原因：U地址未备案"
)

func quickRouterLoadPack(t *testing.T) *scenario.ScenarioPack {
	t.Helper()
	pack, err := scenario.LoadDir("../../scenario-packs/pix")
	if err != nil {
		t.Fatalf("LoadDir: %v", err)
	}
	// 快回单测覆盖 C~F；生产包默认仅 trx
	pack.Config.Features = core.FeaturesAllOn()
	return pack
}

func TestPlanQuickResponseFeatureOff(t *testing.T) {
	pack := quickRouterLoadPack(t)
	pack.Config.Features = core.FeaturesTrxOnly()
	s := quickRouterDefaultSnapshot(pack)
	if plan := planQuickResponse(quickRouterBotEvent(func(e *domain.InboundEvent) { e.Text = quickRouterSuccessText }), s, pack); plan != nil {
		t.Fatalf("payout_receipt off → nil, got %+v", plan)
	}
	if plan := planQuickResponse(quickRouterUserEvent(func(e *domain.InboundEvent) { e.Text = "下发汇率多少？" }), s, pack); plan != nil {
		t.Fatalf("rate off → nil, got %+v", plan)
	}
	if plan := planQuickResponse(quickRouterUserEvent(func(e *domain.InboundEvent) { e.Text = "费率多少" }), s, pack); plan != nil {
		t.Fatalf("fee off → nil, got %+v", plan)
	}
	if plan := planQuickResponse(quickRouterUserEvent(func(e *domain.InboundEvent) { e.Text = "成功率很低" }), s, pack); plan != nil {
		t.Fatalf("channel off → nil, got %+v", plan)
	}
}

func quickRouterDefaultSnapshot(pack *scenario.ScenarioPack) domain.SettingsData {
	return scenario.DefaultSettings(pack, time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC))
}

func quickRouterUserEvent(over func(*domain.InboundEvent)) domain.InboundEvent {
	ev := domain.InboundEvent{
		TenantID:   "default",
		EventID:    "evt-1",
		AccountID:  "acc1",
		ChatID:     1001,
		MsgID:      5001,
		UserID:     777,
		SenderKind: domain.SenderUser,
		FromBot:    false,
		MsgType:    domain.MsgText,
		GroupID:    "1001",
	}
	if over != nil {
		over(&ev)
	}
	return ev
}

func quickRouterBotEvent(over func(*domain.InboundEvent)) domain.InboundEvent {
	ev := quickRouterUserEvent(over)
	ev.FromBot = true
	ev.SenderKind = domain.SenderBot
	ev.SenderName = "QueryBot"
	return ev
}

func quickRouterSetRate(s *domain.SettingsData, scope domain.RateScope, rate float64, mode domain.RateMode) {
	r := s.Rates[scope]
	r.Rate = rate
	r.Mode = mode
	s.Rates[scope] = r
}

func quickRouterAddVipGroups(s *domain.SettingsData, chatIDs ...int64) {
	s.VipGroups = append(s.VipGroups, chatIDs...)
}

func quickRouterMutateGroup(s *domain.SettingsData, groupKey string, fn func(g *domain.KeywordGroupSetting)) bool {
	for i := range s.KeywordGroups {
		if s.KeywordGroups[i].GroupKey == groupKey {
			fn(&s.KeywordGroups[i])
			return true
		}
	}
	return false
}

func TestQuickRouterPayoutSuccessReceipt(t *testing.T) {
	pack := quickRouterLoadPack(t)
	s := quickRouterDefaultSnapshot(pack)
	plan := planQuickResponse(quickRouterBotEvent(func(e *domain.InboundEvent) { e.Text = quickRouterSuccessText }), s, pack)
	if plan == nil || plan.Kind != QuickKindPayoutReceipt {
		t.Fatalf("plan = %+v, want KIND=PAYOUT_RECEIPT", plan)
	}
	if plan.ReceiptKind != "SUCCESS" {
		t.Fatalf("receiptKind = %q", plan.ReceiptKind)
	}
	if plan.ReplyText != "请群内不低于两位 “确认下发”，我们安排即时出款，感谢理解" {
		t.Fatalf("replyText = %q", plan.ReplyText)
	}
}

func TestQuickRouterPayoutFailureReceipt(t *testing.T) {
	pack := quickRouterLoadPack(t)
	s := quickRouterDefaultSnapshot(pack)
	plan := planQuickResponse(quickRouterBotEvent(func(e *domain.InboundEvent) { e.Text = quickRouterFailureText }), s, pack)
	if plan == nil || plan.Kind != QuickKindPayoutReceipt {
		t.Fatalf("plan = %+v, want KIND=PAYOUT_RECEIPT", plan)
	}
	if plan.ReceiptKind != "FAILURE" {
		t.Fatalf("receiptKind = %q", plan.ReceiptKind)
	}
	if plan.ReplyText != "原因：U地址未备案" {
		t.Fatalf("replyText = %q", plan.ReplyText)
	}
}

func TestQuickRouterPayoutUserSelfSuccessNotTriggered(t *testing.T) {
	pack := quickRouterLoadPack(t)
	s := quickRouterDefaultSnapshot(pack)
	plan := planQuickResponse(quickRouterUserEvent(func(e *domain.InboundEvent) { e.Text = quickRouterSuccessText }), s, pack)
	if plan != nil {
		t.Fatalf("plan = %+v, want nil", plan)
	}
}

func TestQuickRouterRateQueryNormalBot(t *testing.T) {
	pack := quickRouterLoadPack(t)
	s := quickRouterDefaultSnapshot(pack)
	plan := planQuickResponse(quickRouterUserEvent(func(e *domain.InboundEvent) { e.Text = "下发汇率多少？" }), s, pack)
	want := &QuickPlan{Kind: QuickKindSendCuCmd, Intent: "RATE_QUERY", Command: "/cu@OnepayBrNotifyBot", IsVip: false}
	if !reflect.DeepEqual(plan, want) {
		t.Fatalf("plan = %+v, want %+v", plan, want)
	}
}

func TestQuickRouterRateQueryNormalManual(t *testing.T) {
	pack := quickRouterLoadPack(t)
	s := quickRouterDefaultSnapshot(pack)
	quickRouterSetRate(&s, domain.ScopeNormal, 5.61, domain.ModeManual)
	plan := planQuickResponse(quickRouterUserEvent(func(e *domain.InboundEvent) { e.Text = "汇率多少" }), s, pack)
	if plan == nil || plan.Kind != QuickKindQuickReply {
		t.Fatalf("plan = %+v, want kind QUICK_REPLY", plan)
	}
	if plan.ReplyKey != "rate_reply" {
		t.Fatalf("replyKey = %q", plan.ReplyKey)
	}
	if plan.ReplyText != "今日雷亚尔（BRL）下发 USDT价格：5.61" {
		t.Fatalf("replyText = %q", plan.ReplyText)
	}
}

func TestQuickRouterRateQueryVipGroupAndKeyword(t *testing.T) {
	pack := quickRouterLoadPack(t)
	s := quickRouterDefaultSnapshot(pack)
	quickRouterAddVipGroups(&s, 20001)

	vipGroup := planQuickResponse(quickRouterUserEvent(func(e *domain.InboundEvent) {
		e.ChatID = 20001
		e.Text = "汇率多少"
	}), s, pack)
	if vipGroup == nil || vipGroup.Kind != QuickKindQuickReply {
		t.Fatalf("vipGroup plan = %+v, want kind QUICK_REPLY", vipGroup)
	}
	if vipGroup.ReplyText != "今日雷亚尔（BRL）下发 USDT价格：5.603" {
		t.Fatalf("vipGroup replyText = %q", vipGroup.ReplyText)
	}

	vipWord := planQuickResponse(quickRouterUserEvent(func(e *domain.InboundEvent) {
		e.ChatID = 1001
		e.Text = "vip 汇率多少"
	}), s, pack)
	if vipWord == nil || vipWord.Kind != QuickKindQuickReply {
		t.Fatalf("vipWord plan = %+v, want kind QUICK_REPLY", vipWord)
	}
	if vipWord.ReplyKey != "vip_rate_reply" {
		t.Fatalf("vipWord replyKey = %q", vipWord.ReplyKey)
	}
}

func TestQuickRouterFeeQueryNormalAndVip(t *testing.T) {
	pack := quickRouterLoadPack(t)
	s := quickRouterDefaultSnapshot(pack)
	quickRouterAddVipGroups(&s, 20001)

	normal := planQuickResponse(quickRouterUserEvent(func(e *domain.InboundEvent) { e.Text = "费率多少" }), s, pack)
	if normal == nil || normal.Kind != QuickKindQuickReply {
		t.Fatalf("normal plan = %+v, want kind QUICK_REPLY", normal)
	}
	if normal.ReplyKey != "fee_reply" {
		t.Fatalf("normal replyKey = %q", normal.ReplyKey)
	}
	if normal.ReplyText != "代收3.2% 代付1%" {
		t.Fatalf("normal replyText = %q", normal.ReplyText)
	}

	vip := planQuickResponse(quickRouterUserEvent(func(e *domain.InboundEvent) {
		e.ChatID = 20001
		e.Text = "费率更新了吗"
	}), s, pack)
	if vip == nil || vip.Kind != QuickKindQuickReply {
		t.Fatalf("vip plan = %+v, want kind QUICK_REPLY", vip)
	}
	if vip.ReplyKey != "vip_fee_reply" {
		t.Fatalf("vip replyKey = %q", vip.ReplyKey)
	}
	if vip.ReplyText != "代收3% 代付1%" {
		t.Fatalf("vip replyText = %q", vip.ReplyText)
	}
}

func TestQuickRouterChannelGroups(t *testing.T) {
	pack := quickRouterLoadPack(t)
	s := quickRouterDefaultSnapshot(pack)
	cases := []struct {
		text   string
		intent string
		reply  string
	}{
		{"银行有波动吗？", "CHANNEL_STATUS", "正常"},
		{"代付卡单了", "CHANNEL_STUCK", "催促银行了"},
		{"成功率很低", "CHANNEL_SUCCESS", "好的立即优化"},
	}
	for _, tc := range cases {
		plan := planQuickResponse(quickRouterUserEvent(func(e *domain.InboundEvent) { e.Text = tc.text }), s, pack)
		if plan == nil || plan.Kind != QuickKindQuickReply {
			t.Fatalf("text=%s plan = %+v, want kind QUICK_REPLY", tc.text, plan)
		}
		if plan.Intent != tc.intent {
			t.Fatalf("text=%s intent = %q, want %q", tc.text, plan.Intent, tc.intent)
		}
		if plan.ReplyText != tc.reply {
			t.Fatalf("text=%s replyText = %q, want %q", tc.text, plan.ReplyText, tc.reply)
		}
	}
}

func TestQuickRouterActivateReplyAndDisableGroup(t *testing.T) {
	pack := quickRouterLoadPack(t)
	s := quickRouterDefaultSnapshot(pack)

	if !quickRouterMutateGroup(&s, "channel_success", func(g *domain.KeywordGroupSetting) {
		g.ActiveReplyText = "已安排优化，请稍后观察"
	}) {
		t.Fatal("channel_success group not found")
	}
	plan := planQuickResponse(quickRouterUserEvent(func(e *domain.InboundEvent) { e.Text = "成功率很低" }), s, pack)
	got := ""
	if plan != nil && plan.Kind == QuickKindQuickReply {
		got = plan.ReplyText
	}
	if got != "已安排优化，请稍后观察" {
		t.Fatalf("replyText = %q, want 已安排优化，请稍后观察", got)
	}

	// 对应 TS saveKeywordGroup({ groupKey: 'channel_success', keywords: ['成功率很低'], enabled: false })
	if !quickRouterMutateGroup(&s, "channel_success", func(g *domain.KeywordGroupSetting) {
		g.Keywords = []string{"成功率很低"}
		g.Enabled = false
	}) {
		t.Fatal("channel_success group not found")
	}
	if plan := planQuickResponse(quickRouterUserEvent(func(e *domain.InboundEvent) { e.Text = "成功率很低" }), s, pack); plan != nil {
		t.Fatalf("disabled group plan = %+v, want nil", plan)
	}
}

func TestQuickRouterSaveKeywordGroupTakesEffectImmediately(t *testing.T) {
	pack := quickRouterLoadPack(t)
	s := quickRouterDefaultSnapshot(pack)

	// 对应 TS saveKeywordGroup({ groupKey: 'channel_status', keywords: ['通道今天稳吗'], activeReplyText: '稳定' })
	if !quickRouterMutateGroup(&s, "channel_status", func(g *domain.KeywordGroupSetting) {
		g.Keywords = []string{"通道今天稳吗"}
		g.ActiveReplyText = "稳定"
	}) {
		t.Fatal("channel_status group not found")
	}
	plan := planQuickResponse(quickRouterUserEvent(func(e *domain.InboundEvent) { e.Text = "通道今天稳吗" }), s, pack)
	got := ""
	if plan != nil && plan.Kind == QuickKindQuickReply {
		got = plan.ReplyText
	}
	if got != "稳定" {
		t.Fatalf("replyText = %q, want 稳定", got)
	}
	// 被移除的旧关键词不再命中
	if plan := planQuickResponse(quickRouterUserEvent(func(e *domain.InboundEvent) { e.Text = "银行有波动吗" }), s, pack); plan != nil {
		t.Fatalf("old keyword plan = %+v, want nil", plan)
	}
}

func TestQuickRouterChitchatNotMatched(t *testing.T) {
	pack := quickRouterLoadPack(t)
	s := quickRouterDefaultSnapshot(pack)
	if plan := planQuickResponse(quickRouterUserEvent(func(e *domain.InboundEvent) { e.Text = "你好" }), s, pack); plan != nil {
		t.Fatalf("plan = %+v, want nil", plan)
	}
}
