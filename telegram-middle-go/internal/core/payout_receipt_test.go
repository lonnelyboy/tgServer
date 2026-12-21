package core_test

import (
	"testing"

	"telegram-cs-go/internal/core"
)

const payoutSuccessText = `提现/转账申请成功
商户名称：van
商户编号：11427
转账类型：USDT 转账
订单金额：28,025.00 (BRL)
可用余额：12,345.67 (BRL)
申请时间：2026-12-17 10:23:45
提现账户：TQn9Y2khEsLJW1ChVWFMSMeRDow5KcbLSE`

const payoutFailureText = `提现/转账申请失败
商户名称：van
商户编号：11427
转账类型：USDT 转账
订单金额：28,025.00 (BRL)
原因：U地址未备案
申请时间：2026-12-17 10:23:45`

func payoutCfg(t *testing.T) core.PayoutReceiptConfig {
	t.Helper()
	q := loadPixPack(t).Config.Quick
	return core.PayoutReceiptConfig{SuccessKeywords: q.PayoutSuccessKeywords, FailureKeywords: q.PayoutFailureKeywords}
}

func TestParsePayoutReceiptSuccess(t *testing.T) {
	r := core.ParsePayoutReceipt(payoutSuccessText, payoutCfg(t))
	if r == nil || r.Kind != "SUCCESS" || r.Reason != "" {
		t.Fatalf("got %+v", r)
	}
	if r.Fields["商户名称"] != "van" || r.Fields["商户编号"] != "11427" ||
		r.Fields["订单金额"] != "28,025.00 (BRL)" || r.Fields["提现账户"] != "TQn9Y2khEsLJW1ChVWFMSMeRDow5KcbLSE" {
		t.Fatalf("fields = %+v", r.Fields)
	}
}

func TestParsePayoutReceiptFailure(t *testing.T) {
	r := core.ParsePayoutReceipt(payoutFailureText, payoutCfg(t))
	if r == nil || r.Kind != "FAILURE" || r.Reason != "U地址未备案" {
		t.Fatalf("got %+v", r)
	}
}

func TestParsePayoutReceiptFullWidthColonNFKC(t *testing.T) {
	r := core.ParsePayoutReceipt("提现/转账申请失败\n原因：余额不足", payoutCfg(t))
	if r == nil || r.Kind != "FAILURE" || r.Reason != "余额不足" {
		t.Fatalf("got %+v", r)
	}
}

func TestParsePayoutReceiptDashIsEmpty(t *testing.T) {
	r := core.ParsePayoutReceipt("提现/转账申请失败\n原因：-\n商户名称：van", payoutCfg(t))
	if r == nil || r.Kind != "FAILURE" || r.Reason != "" {
		t.Fatalf("got %+v", r)
	}
	if _, exists := r.Fields["原因"]; exists {
		t.Fatalf("dash value should not be stored: %+v", r.Fields)
	}
	if r.Fields["商户名称"] != "van" {
		t.Fatalf("fields = %+v", r.Fields)
	}
}

func TestParsePayoutReceiptIrrelevant(t *testing.T) {
	cfg := payoutCfg(t)
	if r := core.ParsePayoutReceipt("你好，在吗", cfg); r != nil {
		t.Fatalf("got %+v", r)
	}
	if r := core.ParsePayoutReceipt("订单号：TX12345678 帮忙查一下", cfg); r != nil {
		t.Fatalf("got %+v", r)
	}
}
