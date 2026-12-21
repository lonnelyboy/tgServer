package core_test

import (
	"testing"

	"telegram-cs-go/internal/core"
	"telegram-cs-go/internal/domain"
)

func TestParseReplyFoundCallbackOkCollect(t *testing.T) {
	r := core.ParseReply("商户单号：TX12345678\n银行流水：E18236120202612150438s145daaa6f8\n订单状态：回调成功\n订单类型：代收")
	if r.Kind != domain.ReplyFound || !r.ParseOk || !r.Flags.CallbackOk || r.OrderType != domain.OrderCollect {
		t.Fatalf("parsed wrong: %+v", r)
	}
	if r.MerchantOrderNo != "TX12345678" || r.BankFlow != "E18236120202612150438s145daaa6f8" {
		t.Fatalf("fields wrong: %+v", r)
	}
}

func TestParseReplyRefundedPriorityAndBracketStrip(t *testing.T) {
	r := core.ParseReply("订单状态：REFUNDED [退款成功]\n订单类型：代付\n银行流水：-")
	if r.Kind != domain.ReplyRefunded || !r.Flags.Refunded || r.BankFlow != "" || r.OrderType != domain.OrderPayout {
		t.Fatalf("parsed wrong: %+v", r)
	}
}

func TestParseReplyFailedDoesNotTriggerPending(t *testing.T) {
	r := core.ParseReply("订单状态：FAILED\n失败原因：PENDING 超时\n订单类型：代收")
	if r.Kind != domain.ReplyFailed || !r.Flags.Failed || r.Flags.Pending {
		t.Fatalf("parsed wrong: %+v", r)
	}
}

func TestParseReplyPendingPayout(t *testing.T) {
	r := core.ParseReply("订单状态：PENDING\n订单类型：代付")
	if r.Kind != domain.ReplyPending || r.OrderType != domain.OrderPayout {
		t.Fatalf("parsed wrong: %+v", r)
	}
}

func TestParseReplyNotFound(t *testing.T) {
	r := core.ParseReply("未找到该订单")
	if r.Kind != domain.ReplyNotFound || !r.Flags.NotFound {
		t.Fatalf("parsed wrong: %+v", r)
	}
}

func TestParseReplyContradictionUnknown(t *testing.T) {
	r := core.ParseReply("未查询到该订单\n商户单号：TX12345678")
	if r.Kind != domain.ReplyUnknown || !r.Contradiction || r.ParseOk {
		t.Fatalf("parsed wrong: %+v", r)
	}
}

func TestParseReplyIntermediateUnknown(t *testing.T) {
	for _, text := range []string{"请稍候，正在查询…", "获取失败，请重试"} {
		r := core.ParseReply(text)
		if r.Kind != domain.ReplyUnknown || !r.Intermediate {
			t.Fatalf("%q → %+v", text, r)
		}
	}
}

func TestParseReplyValueOnNextLine(t *testing.T) {
	r := core.ParseReply("订单状态:\n回调成功\n订单类型:\n代收\n商户单号:\nTX12345678")
	if r.Kind != domain.ReplyFound || !r.Flags.CallbackOk || r.OrderType != domain.OrderCollect || r.MerchantOrderNo != "TX12345678" {
		t.Fatalf("parsed wrong: %+v", r)
	}
}

func TestParseReplyDashOrHintIsEmpty(t *testing.T) {
	r := core.ParseReply("商户单号：- \n银行流水：未回传\n订单状态：FOUND")
	if r.MerchantOrderNo != "" || r.BankFlow != "" || r.Kind != domain.ReplyFound {
		t.Fatalf("parsed wrong: %+v", r)
	}
}

func TestParseReplyPlainTextUnknown(t *testing.T) {
	r := core.ParseReply("你好，这是一条普通消息")
	if r.Kind != domain.ReplyUnknown || r.ParseOk {
		t.Fatalf("parsed wrong: %+v", r)
	}
}

func TestParseReplyUnknownOrderType(t *testing.T) {
	r := core.ParseReply("订单状态：PENDING\n订单类型：其他")
	if r.OrderType != domain.OrderUnknown || r.Kind != domain.ReplyPending {
		t.Fatalf("parsed wrong: %+v", r)
	}
}

func TestParseReplyWithPackConfigMatchesDefault(t *testing.T) {
	cfg := loadPixPack(t).Config.ReplyParser
	r := core.ParseReplyWithConfig("订单状态：FOUND\n订单类型：代付", cfg)
	if r.Kind != domain.ReplyFound || r.OrderType != domain.OrderPayout {
		t.Fatalf("parsed wrong: %+v", r)
	}
}
