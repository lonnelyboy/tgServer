package core_test

import (
	"testing"

	"telegram-cs-go/internal/core"
	"telegram-cs-go/internal/domain"
)

func baseDecisionCtx() core.DecisionContext {
	return core.DecisionContext{
		Source:         domain.SourceNone,
		Reply:          core.DecisionReply{Kind: domain.ReplyFound},
		OrderType:      domain.OrderCollect,
		ImageState:     domain.ImageNone,
		ImageConfident: true,
		EidMatch:       domain.EidMatchNotApplicable,
		Cfg:            core.DecisionCfg{ReplyBotAbnormalEnabled: true, ReplyBlurryEnabled: false, ReplyNoEidEnabled: false},
	}
}

type decisionCase struct {
	name      string
	setup     func(c *core.DecisionContext)
	rule      string
	action    string
	replyKey  string
	nextState string
}

var decisionCases = []decisionCase{
	{"R01 仅D号先要订单号", func(c *core.DecisionContext) { c.Source = domain.SourceRefundAskOrderNumber }, "R01", "ASK_ORDER_NO", "ask_order_number", "AWAITING_ORDER_NO"},
	{"R02 已退款", func(c *core.DecisionContext) { c.Reply.Kind = domain.ReplyRefunded }, "R02", "REPLY", "refunded", "REPLIED"},
	{"R03 未知+异常话术开", func(c *core.DecisionContext) { c.Reply.Kind = domain.ReplyUnknown }, "R03", "REPLY", "bot_abnormal", ""},
	{"R03 未知+异常话术关", func(c *core.DecisionContext) {
		c.Reply.Kind = domain.ReplyUnknown
		c.Cfg.ReplyBotAbnormalEnabled = false
	}, "R03", "HUMAN", "", ""},
	{"R04 双号未找到", func(c *core.DecisionContext) {
		c.Source = domain.SourceBothFlows
		c.Reply.Kind = domain.ReplyNotFound
	}, "R04", "ASK_ORDER_NO", "", ""},
	{"R05a 未找到+图不自信+模糊话术开", func(c *core.DecisionContext) {
		c.Reply.Kind = domain.ReplyNotFound
		c.ImageConfident = false
		c.Cfg.ReplyBlurryEnabled = true
	}, "R05a", "REPLY", "incomplete_docs", ""},
	{"R05b 未找到+图不自信+模糊话术关", func(c *core.DecisionContext) {
		c.Reply.Kind = domain.ReplyNotFound
		c.ImageConfident = false
		c.Cfg.ReplyBlurryEnabled = false
	}, "R05b", "HUMAN", "", ""},
	{"R05c 未找到", func(c *core.DecisionContext) { c.Reply.Kind = domain.ReplyNotFound }, "R05c", "REPLY", "not_received", ""},
	{"R06 双号失败", func(c *core.DecisionContext) {
		c.Source = domain.SourceBothFlows
		c.Reply.Kind = domain.ReplyFailed
	}, "R06", "ASK_ORDER_NO", "", ""},
	{"R07 待处理代收", func(c *core.DecisionContext) {
		c.Reply.Kind = domain.ReplyPending
		c.OrderType = domain.OrderCollect
	}, "R07", "REPLY", "not_received", ""},
	{"R08 失败", func(c *core.DecisionContext) { c.Reply.Kind = domain.ReplyFailed }, "R08", "ASK_ORDER_NO", "", ""},
	{"R08 待处理代付", func(c *core.DecisionContext) {
		c.Reply.Kind = domain.ReplyPending
		c.OrderType = domain.OrderPayout
	}, "R08", "ASK_ORDER_NO", "", ""},
	{"R09a 双号已找到回调成功", func(c *core.DecisionContext) {
		c.Source = domain.SourceBothFlows
		c.Reply.Kind = domain.ReplyFound
		c.Reply.CallbackOk = true
	}, "R09a", "REPLY", "no_refund", ""},
	{"R09b 双号已找到未回调", func(c *core.DecisionContext) {
		c.Source = domain.SourceBothFlows
		c.Reply.Kind = domain.ReplyFound
		c.Reply.CallbackOk = false
	}, "R09b", "ASK_ORDER_NO", "", ""},
	{"R10-0 订单号+类型未知", func(c *core.DecisionContext) {
		c.Source = domain.SourceOrderNumber
		c.OrderType = domain.OrderUnknown
	}, "R10-0", "HUMAN", "", ""},
	{"R10a 订单号+仅D+代付", func(c *core.DecisionContext) {
		c.Source = domain.SourceOrderNumber
		c.ImageState = domain.ImageOnlyD
		c.OrderType = domain.OrderPayout
	}, "R10a", "REPLY", "no_refund", ""},
	{"R10b 订单号+仅D+代收", func(c *core.DecisionContext) {
		c.Source = domain.SourceOrderNumber
		c.ImageState = domain.ImageOnlyD
		c.OrderType = domain.OrderCollect
	}, "R10b", "ASK_ORDER_NO", "", ""},
	{"R10c 订单号+无图+代付", func(c *core.DecisionContext) {
		c.Source = domain.SourceOrderNumber
		c.ImageState = domain.ImageNone
		c.OrderType = domain.OrderPayout
	}, "R10c", "REPLY", "no_refund", ""},
	{"R10d 订单号+不可读图+代收+有流水", func(c *core.DecisionContext) {
		c.Source = domain.SourceOrderNumber
		c.ImageState = domain.ImageUnreadable
		c.OrderType = domain.OrderCollect
		c.Reply.BankFlow = eidE
	}, "R10d", "REPLY_WITH_FLOW", "bank_flow", ""},
	{"R10e 订单号+无图+代收+无流水", func(c *core.DecisionContext) {
		c.Source = domain.SourceOrderNumber
		c.ImageState = domain.ImageNone
		c.OrderType = domain.OrderCollect
	}, "R10e", "ASK_ORDER_NO", "", ""},
	{"R10f 订单号+有E图+代付", func(c *core.DecisionContext) {
		c.Source = domain.SourceOrderNumber
		c.ImageState = domain.ImageHasE
		c.OrderType = domain.OrderPayout
	}, "R10f", "REPLY", "no_refund", ""},
	{"R10g 订单号+有E图+代收+无流水", func(c *core.DecisionContext) {
		c.Source = domain.SourceOrderNumber
		c.ImageState = domain.ImageHasE
		c.OrderType = domain.OrderCollect
	}, "R10g", "ASK_ORDER_NO", "", ""},
	{"R10h1 一致", func(c *core.DecisionContext) {
		c.Source = domain.SourceOrderNumber
		c.ImageState = domain.ImageHasE
		c.OrderType = domain.OrderCollect
		c.EidMatch = domain.EidMatchMatch
		c.Reply.BankFlow = eidE
	}, "R10h1", "REPLY", "corresponding", ""},
	{"R10h2 自信不一致", func(c *core.DecisionContext) {
		c.Source = domain.SourceOrderNumber
		c.ImageState = domain.ImageHasE
		c.OrderType = domain.OrderCollect
		c.EidMatch = domain.EidMatchMismatchConf
		c.Reply.BankFlow = eidE
	}, "R10h2", "REPLY", "not_corresponding", ""},
	{"R10h3 不自信不一致", func(c *core.DecisionContext) {
		c.Source = domain.SourceOrderNumber
		c.ImageState = domain.ImageHasE
		c.OrderType = domain.OrderCollect
		c.EidMatch = domain.EidMatchMismatchUnsure
		c.Reply.BankFlow = eidE
	}, "R10h3", "REPLY_WITH_FLOW", "bank_flow", ""},
	{"R11-0 补单号+类型未知", func(c *core.DecisionContext) {
		c.Source = domain.SourceRefundQuestion
		c.OrderType = domain.OrderUnknown
	}, "R11-0", "HUMAN", "", ""},
	{"R11a 补单号+代付", func(c *core.DecisionContext) {
		c.Source = domain.SourceRefundQuestion
		c.OrderType = domain.OrderPayout
	}, "R11a", "REPLY", "no_refund", ""},
	{"R11b 补单号+代收", func(c *core.DecisionContext) {
		c.Source = domain.SourceRefundQuestion
		c.OrderType = domain.OrderCollect
	}, "R11b", "ASK_ORDER_NO", "", ""},
	{"R12a /trx 有商户单号", func(c *core.DecisionContext) {
		c.Source = domain.SourceBankFlow
		c.Reply.MerchantOrderNo = "408411304269713408"
	}, "R12a", "REPLY_WITH_TEXT", "merchant_order_no", ""},
	{"R12b /trx 有银行流水", func(c *core.DecisionContext) {
		c.Source = domain.SourceBankFlow
		c.Reply.BankFlow = eidE
	}, "R12b", "REPLY_WITH_FLOW", "bank_flow", ""},
	{"R12c /trx 两字段皆空+异常话术开", func(c *core.DecisionContext) { c.Source = domain.SourceBankFlow }, "R12c", "REPLY", "bot_abnormal", ""},
	{"R12c /trx 两字段皆空+异常话术关", func(c *core.DecisionContext) {
		c.Source = domain.SourceBankFlow
		c.Cfg.ReplyBotAbnormalEnabled = false
	}, "R12c", "HUMAN", "", ""},
	{"DEFAULT 无规则命中", func(c *core.DecisionContext) { c.Source = domain.SourceNone }, "DEFAULT", "HUMAN", "", ""},
}

func TestDecisionTableCases(t *testing.T) {
	pack := loadPixPack(t)
	engine, err := core.NewDecisionEngine(pack.DecisionTable)
	if err != nil {
		t.Fatalf("NewDecisionEngine: %v", err)
	}
	for _, c := range decisionCases {
		t.Run(c.name, func(t *testing.T) {
			ctx := baseDecisionCtx()
			c.setup(&ctx)
			r := engine.Decide(ctx)
			if r.RuleID != c.rule {
				t.Fatalf("ruleId = %s, want %s (result %+v)", r.RuleID, c.rule, r)
			}
			if c.action != "" && string(r.Action) != c.action {
				t.Fatalf("action = %s, want %s", r.Action, c.action)
			}
			if c.replyKey != "" && r.ReplyKey != c.replyKey {
				t.Fatalf("replyKey = %s, want %s", r.ReplyKey, c.replyKey)
			}
			if c.nextState != "" && string(r.NextState) != c.nextState {
				t.Fatalf("nextState = %s, want %s", r.NextState, c.nextState)
			}
		})
	}
}

func TestDecisionTableEveryRuleCovered(t *testing.T) {
	pack := loadPixPack(t)
	engine, err := core.NewDecisionEngine(pack.DecisionTable)
	if err != nil {
		t.Fatal(err)
	}
	hit := map[string]bool{}
	for _, c := range decisionCases {
		ctx := baseDecisionCtx()
		c.setup(&ctx)
		hit[engine.Decide(ctx).RuleID] = true
	}
	for _, rule := range pack.DecisionTable.Rules {
		if !hit[rule.ID] {
			t.Fatalf("规则 %s 无覆盖用例", rule.ID)
		}
	}
	if len(pack.DecisionTable.Rules) != 29 {
		t.Fatalf("rules = %d, want 29", len(pack.DecisionTable.Rules))
	}
	if pack.DecisionTable.Default.Action != "HUMAN" {
		t.Fatalf("default action = %s", pack.DecisionTable.Default.Action)
	}
}

func TestDecisionTableReplyKeysExist(t *testing.T) {
	pack := loadPixPack(t)
	for _, rule := range pack.DecisionTable.Rules {
		if rule.Reply == "" {
			continue
		}
		_, inTable := pack.DecisionTable.Templates[rule.Reply]
		_, inPack := pack.Templates[rule.Reply]
		if !inTable && !inPack {
			t.Fatalf("规则 %s 缺少模板: %s", rule.ID, rule.Reply)
		}
	}
}

func TestDecisionRenderReply(t *testing.T) {
	pack := loadPixPack(t)
	engine, err := core.NewDecisionEngine(pack.DecisionTable)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := engine.RenderReply("bank_flow", map[string]string{"bank_flow": eidE}); err != nil || got != eidE {
		t.Fatalf("bank_flow = %q, %v", got, err)
	}
	if got, err := engine.RenderReply("merchant_order_no", map[string]string{"merchant_order_no": "408411304269713408"}); err != nil || got != "408411304269713408" {
		t.Fatalf("merchant_order_no = %q, %v", got, err)
	}
	if got, err := engine.RenderReply("corresponding", nil); err != nil || got != "对应" {
		t.Fatalf("corresponding = %q, %v", got, err)
	}
	if _, err := engine.RenderReply("no_such_template", nil); err == nil {
		t.Fatal("missing template should error")
	}
}

func TestDecisionParseErrors(t *testing.T) {
	bad := []any{
		nil,
		map[string]any{},
		map[string]any{"rules": []any{map[string]any{"when": "source == 'x'", "action": "REPLY"}}},
		map[string]any{"rules": []any{map[string]any{"id": "A", "when": "source == 'x'", "action": "REPLY"}, map[string]any{"id": "A", "when": "source == 'x'", "action": "REPLY"}}},
		map[string]any{"rules": []any{map[string]any{"id": "A", "action": "REPLY"}}},
		map[string]any{"rules": []any{map[string]any{"id": "A", "when": "source ==== 'x'", "action": "REPLY"}}},
		map[string]any{"rules": []any{map[string]any{"id": "A", "when": "source == 'x'", "action": "NOPE"}}},
		map[string]any{"rules": []any{map[string]any{"id": "A", "when": "source == 'x'", "action": map[string]any{"then": "REPLY", "else": "HUMAN"}}}},
		map[string]any{"rules": []any{map[string]any{"id": "A", "when": "source == 'x'", "action": map[string]any{"if": "true", "then": "REPLY", "else": "NOPE"}}}},
		map[string]any{"rules": []any{}, "default": map[string]any{"action": "NOPE"}},
	}
	for i, raw := range bad {
		if tbl, err := core.ParseDecisionTable(raw); err == nil {
			t.Fatalf("case %d should error, got %+v", i, tbl)
		}
	}
	// 合法最小表：default 缺省 HUMAN / no_rule_matched，version 缺省 1
	tbl, err := core.ParseDecisionTable(map[string]any{"rules": []any{}})
	if err != nil {
		t.Fatalf("minimal table: %v", err)
	}
	if tbl.Version != 1 || tbl.Default.Action != "HUMAN" || tbl.Default.Reason != "no_rule_matched" {
		t.Fatalf("defaults wrong: %+v", tbl)
	}
}
