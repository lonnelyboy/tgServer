// 场景 C：下发回执解析（机器人消息：「提现/转账申请成功」「提现/转账申请失败」）。
// 成功 → 模板 payout_success_prompt；失败 → 抽取「原因：xxx」并按 payout_failure_reason 回复。
// 对应 TS src/core/payoutReceipt.ts。
package core

import (
	"regexp"
	"strings"
)

// PayoutReceiptConfig 下发回执关键词配置（来自场景包 quick.payoutSuccessKeywords / payoutFailureKeywords）。
type PayoutReceiptConfig struct {
	SuccessKeywords []string
	FailureKeywords []string
}

// PayoutReceipt 下发回执解析结果。
type PayoutReceipt struct {
	Kind   string            `json:"kind"` // SUCCESS | FAILURE
	Reason string            `json:"reason"`
	Fields map[string]string `json:"fields"`
}

var knownPayoutLabels = []string{
	"商户名称", "商户编号", "转账类型", "订单金额", "可用余额", "申请时间",
	"提现账户", "原因", "订单汇率", "订单数量", "平台订单号", "描述",
}

// 对应 TS /^\s*([^\s:：]{2,12})\s*[:：]\s*(.*)$/（JS 的 \s 与 Go 不同，这里用显式空白集合）。
var payoutReceiptLineRe = regexp.MustCompile(`^\s*([^\s:：]{2,12})\s*[:：]\s*(.*)$`)

func cleanPayoutValue(v string) string {
	s := strings.TrimSpace(v)
	if dashOnlyRe.MatchString(s) {
		return ""
	}
	return s
}

// ParsePayoutReceipt 解析下发回执；不含成功/失败关键词返回 nil。
func ParsePayoutReceipt(text string, cfg PayoutReceiptConfig) *PayoutReceipt {
	norm := nfkc(text)
	isSuccess := false
	for _, k := range cfg.SuccessKeywords {
		if strings.Contains(norm, nfkc(k)) {
			isSuccess = true
			break
		}
	}
	isFailure := false
	for _, k := range cfg.FailureKeywords {
		if strings.Contains(norm, nfkc(k)) {
			isFailure = true
			break
		}
	}
	if !isSuccess && !isFailure {
		return nil
	}

	fields := map[string]string{}
	for _, line := range crlfRe.Split(norm, -1) {
		m := payoutReceiptLineRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		label := strings.TrimSpace(m[1])
		if !containsString(knownPayoutLabels, label) {
			continue
		}
		value := cleanPayoutValue(m[2])
		if value != "" {
			if _, exists := fields[label]; !exists {
				fields[label] = value
			}
		}
	}

	kind := "FAILURE"
	if isSuccess {
		kind = "SUCCESS"
	}
	return &PayoutReceipt{Kind: kind, Reason: fields["原因"], Fields: fields}
}
