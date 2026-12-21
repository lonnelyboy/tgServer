// AI 输出 4 道硬护栏（与 5 道协议门禁分离：门禁在 ai/gateway，护栏在这里）。
// 1) 折行铁律  2) 流水号格式  3) 防幻觉订单号  4) OCR×VLM 交叉核对
// 对应 TS src/core/guardrails.ts。
package core

import (
	"fmt"
	"strings"
)

// AIDocTypes / AIIntents 枚举白名单（与 TS AI_DOC_TYPES / AI_INTENTS 一致）。
var (
	AIDocTypes = []string{"pix_receipt", "refund_receipt", "isbp", "text_only", "irrelevant"}
	AIIntents  = []string{"query_order", "query_trx", "ask_order_no", "skip", "human"}
)

// AiIntent AI 抽取意图（白名单取值）。
type AiIntent string

const (
	AiIntentQueryOrder AiIntent = "query_order"
	AiIntentQueryTrx   AiIntent = "query_trx"
	AiIntentAskOrderNo AiIntent = "ask_order_no"
	AiIntentSkip       AiIntent = "skip"
	AiIntentHuman      AiIntent = "human"
)

// AiExtraction 模型结构化抽取结果（字段名与 Prompt 约定一致，snake_case）。
type AiExtraction struct {
	DocType         string `json:"doc_type"`
	Intent          string `json:"intent"`
	OrderNo         string `json:"order_no"`
	PaymentEID      string `json:"payment_eid"`
	RefundEID       string `json:"refund_eid"`
	UncertainReason string `json:"uncertain_reason"`
}

// EmptyExtraction 空抽取结果。
func EmptyExtraction() AiExtraction { return AiExtraction{} }

// GuardrailInput 护栏输入。
type GuardrailInput struct {
	Extraction AiExtraction
	UserText   string
	// OcrLineLen L1 OCR 计算的首行字符数；无图/无法计算时为 nil。
	OcrLineLen *int
	// OcrCandidateEid L1 OCR 的低置信度候选流水号；无则为空串。
	OcrCandidateEid string
	OrderNoCfg      OrderNoConfig
	// EidCfg 为 nil 时使用 DefaultEidConfig。
	EidCfg *EidConfig
}

// GuardrailResult 护栏结果。
type GuardrailResult struct {
	OK         bool     `json:"ok"`
	Violations []string `json:"violations"`
	Intent     AiIntent `json:"intent"`
	OrderNo    string   `json:"orderNo"`
	PaymentEid string   `json:"paymentEid"`
	RefundEid  string   `json:"refundEid"`
	Corrected  *string  `json:"corrected"`
}

// ApplyGuardrails 依次执行 4 道硬护栏。
func ApplyGuardrails(input GuardrailInput) GuardrailResult {
	eidCfg := DefaultEidConfig
	if input.EidCfg != nil {
		eidCfg = *input.EidCfg
	}
	ex := input.Extraction
	violations := []string{}

	intent := AiIntent(strings.TrimSpace(ex.Intent))
	paymentEid := strings.TrimSpace(ex.PaymentEID)
	refundEid := strings.TrimSpace(ex.RefundEID)
	orderNo := strings.TrimSpace(ex.OrderNo)
	var corrected *string

	// 0) 枚举白名单
	if !containsString(AIDocTypes, ex.DocType) {
		violations = append(violations, "enum_doc_type:"+ex.DocType)
	}
	if !containsString(AIIntents, string(intent)) {
		violations = append(violations, "enum_intent:"+ex.Intent)
	}

	// 1) 折行铁律护栏（首行字符数来自 L1 OCR 行坐标，不信任模型自报）
	eidLen := jsLen(paymentEid)
	if n := jsLen(refundEid); n > eidLen {
		eidLen = n
	}
	if ViolatesLineJoinRule(input.OcrLineLen, eidLen, eidCfg) {
		violations = append(violations, "line_join_rule")
	}

	// 2) 流水号格式护栏
	if paymentEid != "" {
		v := ValidateEid(paymentEid)
		if !v.OK || v.Kind != EidKindE {
			reason := v.Reason
			if reason == "" {
				reason = "kind"
			}
			violations = append(violations, "payment_eid_invalid:"+reason)
			paymentEid = ""
		}
	}
	if refundEid != "" {
		v := ValidateEid(refundEid)
		if !v.OK || v.Kind != EidKindD {
			reason := v.Reason
			if reason == "" {
				reason = "kind"
			}
			violations = append(violations, "refund_eid_invalid:"+reason)
			refundEid = ""
		}
	}
	if intent == AiIntentQueryTrx && paymentEid == "" && refundEid != "" {
		// 只有有效 D 号却要查 /trx → 自动纠偏为问订单号
		intent = AiIntentAskOrderNo
		corrected = PtrString("ask_order_no")
	}

	// 3) 防幻觉订单号护栏
	if intent == AiIntentQueryOrder {
		if !OrderNoExistsInText(orderNo, input.UserText, input.OrderNoCfg) {
			violations = append(violations, "order_no_not_in_user_text")
		}
	}

	// 4) OCR×VLM 交叉核对护栏
	aiEid := paymentEid
	if aiEid == "" {
		aiEid = refundEid
	}
	if input.OcrCandidateEid != "" && aiEid != "" {
		if ValidateEid(input.OcrCandidateEid).OK {
			if dist := EidFoldedDistance(input.OcrCandidateEid, aiEid); dist > 2 {
				violations = append(violations, fmt.Sprintf("ocr_vlm_mismatch:%d", dist))
			}
		}
	}

	return GuardrailResult{
		OK:         len(violations) == 0,
		Violations: violations,
		Intent:     intent,
		OrderNo:    orderNo,
		PaymentEid: paymentEid,
		RefundEid:  refundEid,
		Corrected:  corrected,
	}
}

// PtrString 返回字符串指针（护栏 corrected 字段用）。
func PtrString(s string) *string { return &s }
