package core_test

import (
	"strings"
	"testing"

	"telegram-cs-go/internal/core"
)

// guardEx 对应 TS 的 ex(over)：空抽取 + doc_type=pix_receipt + 覆盖字段。
func guardEx(over core.AiExtraction) core.AiExtraction {
	if over.DocType == "" {
		over.DocType = "pix_receipt"
	}
	return over
}

func intPtr(v int) *int { return &v }

func TestGuardrailsQueryOrderValid(t *testing.T) {
	cfg := loadPixPack(t).Config.OrderNo
	r := core.ApplyGuardrails(core.GuardrailInput{
		Extraction: guardEx(core.AiExtraction{Intent: "query_order", OrderNo: "TX12345678"}),
		UserText:   "订单号：TX12345678 帮忙查下",
		OrderNoCfg: cfg,
	})
	if !r.OK || r.Intent != core.AiIntentQueryOrder || r.OrderNo != "TX12345678" {
		t.Fatalf("got %+v", r)
	}
}

func TestGuardrailsQueryOrderHallucinated(t *testing.T) {
	cfg := loadPixPack(t).Config.OrderNo
	r := core.ApplyGuardrails(core.GuardrailInput{
		Extraction: guardEx(core.AiExtraction{Intent: "query_order", OrderNo: "TX99999999"}),
		UserText:   "订单号：TX12345678",
		OrderNoCfg: cfg,
	})
	if r.OK || !contains(r.Violations, "order_no_not_in_user_text") {
		t.Fatalf("got %+v", r)
	}
}

func TestGuardrailsQueryOrderPhoneRejected(t *testing.T) {
	cfg := loadPixPack(t).Config.OrderNo
	r := core.ApplyGuardrails(core.GuardrailInput{
		Extraction: guardEx(core.AiExtraction{Intent: "query_order", OrderNo: "5511987654321"}),
		UserText:   "电话 5511987654321",
		OrderNoCfg: cfg,
	})
	if r.OK || !contains(r.Violations, "order_no_not_in_user_text") {
		t.Fatalf("got %+v", r)
	}
}

func TestGuardrailsQueryTrxValidEid(t *testing.T) {
	cfg := loadPixPack(t).Config.OrderNo
	r := core.ApplyGuardrails(core.GuardrailInput{
		Extraction: guardEx(core.AiExtraction{Intent: "query_trx", PaymentEID: eidE}),
		OcrLineLen: intPtr(32),
		OrderNoCfg: cfg,
	})
	if !r.OK || r.PaymentEid != eidE {
		t.Fatalf("got %+v", r)
	}
}

func TestGuardrailsQueryTrxOnlyDCorrected(t *testing.T) {
	cfg := loadPixPack(t).Config.OrderNo
	r := core.ApplyGuardrails(core.GuardrailInput{
		Extraction: guardEx(core.AiExtraction{Intent: "query_trx", RefundEID: eidD}),
		OcrLineLen: intPtr(32),
		OrderNoCfg: cfg,
	})
	if !r.OK || r.Intent != core.AiIntentAskOrderNo || r.Corrected == nil || *r.Corrected != "ask_order_no" {
		t.Fatalf("got %+v", r)
	}
}

func TestGuardrailsInvalidPaymentEid(t *testing.T) {
	cfg := loadPixPack(t).Config.OrderNo
	r := core.ApplyGuardrails(core.GuardrailInput{
		Extraction: guardEx(core.AiExtraction{Intent: "query_trx", PaymentEID: "E123"}),
		OrderNoCfg: cfg,
	})
	if r.OK || !hasPrefix(r.Violations, "payment_eid_invalid") || r.PaymentEid != "" {
		t.Fatalf("got %+v", r)
	}
}

func TestGuardrailsLineJoinRule(t *testing.T) {
	cfg := loadPixPack(t).Config.OrderNo
	bad := core.ApplyGuardrails(core.GuardrailInput{
		Extraction: guardEx(core.AiExtraction{Intent: "query_trx", PaymentEID: eidE}),
		OcrLineLen: intPtr(30),
		OrderNoCfg: cfg,
	})
	if bad.OK || !contains(bad.Violations, "line_join_rule") {
		t.Fatalf("bad = %+v", bad)
	}
	ok := core.ApplyGuardrails(core.GuardrailInput{
		Extraction: guardEx(core.AiExtraction{Intent: "query_trx", PaymentEID: eidE}),
		OcrLineLen: intPtr(29),
		OrderNoCfg: cfg,
	})
	if !ok.OK {
		t.Fatalf("ok = %+v", ok)
	}
}

func TestGuardrailsOcrVlmCrossCheck(t *testing.T) {
	cfg := loadPixPack(t).Config.OrderNo
	far := core.ApplyGuardrails(core.GuardrailInput{
		Extraction:      guardEx(core.AiExtraction{Intent: "query_trx", PaymentEID: eidE}),
		OcrLineLen:      intPtr(32),
		OcrCandidateEid: "E99999920202612150438s145daaa6f8",
		OrderNoCfg:      cfg,
	})
	if far.OK || !hasPrefix(far.Violations, "ocr_vlm_mismatch") {
		t.Fatalf("far = %+v", far)
	}
	near := core.ApplyGuardrails(core.GuardrailInput{
		Extraction:      guardEx(core.AiExtraction{Intent: "query_trx", PaymentEID: eidE}),
		OcrLineLen:      intPtr(32),
		OcrCandidateEid: strings.Replace(eidE, "s145daaa", "5145daaa", 1),
		OrderNoCfg:      cfg,
	})
	if !near.OK {
		t.Fatalf("near = %+v", near)
	}
}

func TestGuardrailsEnumWhitelist(t *testing.T) {
	cfg := loadPixPack(t).Config.OrderNo
	r := core.ApplyGuardrails(core.GuardrailInput{
		Extraction: core.AiExtraction{DocType: "weird", Intent: "query_order", OrderNo: "TX12345678"},
		UserText:   "TX12345678",
		OrderNoCfg: cfg,
	})
	if r.OK || !contains(r.Violations, "enum_doc_type:weird") {
		t.Fatalf("got %+v", r)
	}
	// 空 doc_type / 空 intent 都要报
	r2 := core.ApplyGuardrails(core.GuardrailInput{Extraction: core.EmptyExtraction(), OrderNoCfg: cfg})
	if r2.OK || !contains(r2.Violations, "enum_doc_type:") || !contains(r2.Violations, "enum_intent:") {
		t.Fatalf("empty extraction: %+v", r2)
	}
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func hasPrefix(list []string, p string) bool {
	for _, x := range list {
		if strings.HasPrefix(x, p) {
			return true
		}
	}
	return false
}
