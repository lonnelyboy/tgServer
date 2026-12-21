// 查询机器人回包严格模板解析（纯代码，不进 AI）。
// 字段：商户单号 / 银行流水 / 订单状态 / 订单类型 / 失败原因（支持全半角冒号、同行值或下一行无冒号值）。
// 对应 TS src/core/replyParser.ts。
package core

import (
	"regexp"
	"sort"
	"strings"

	"telegram-cs-go/internal/domain"
)

// ReplyFlags 回包状态标记。
type ReplyFlags struct {
	Refunded   bool `json:"refunded"`
	Failed     bool `json:"failed"`
	Pending    bool `json:"pending"`
	CallbackOk bool `json:"callbackOk"`
	NotFound   bool `json:"notFound"`
}

// ParsedReply 回包解析结果。
type ParsedReply struct {
	Kind            domain.ReplyKind `json:"kind"`
	ParseOk         bool             `json:"parseOk"`
	Flags           ReplyFlags       `json:"flags"`
	MerchantOrderNo string           `json:"merchantOrderNo"`
	BankFlow        string           `json:"bankFlow"`
	StatusText      string           `json:"statusText"`
	OrderType       domain.OrderType `json:"orderType"`
	FailureReason   string           `json:"failureReason"`
	Intermediate    bool             `json:"intermediate"`
	Contradiction   bool             `json:"contradiction"`
	Raw             string           `json:"raw"`
}

// DefaultReplyParserConfig 与 TS PIX_REPLY_PARSER_CONFIG 一致（每次返回新副本）。
func DefaultReplyParserConfig() ReplyParserConfig {
	return ReplyParserConfig{
		NotFoundKeywords:     []string{"未找到", "不存在", "找不到", "无记录", "未查询到", "查询不到", "查无此单"},
		IntermediateKeywords: []string{"请稍候", "获取失败"},
		PayoutKeywords:       []string{"代付"},
		CollectKeywords:      []string{"代收"},
		FieldLabels: ReplyFieldLabels{
			Merchant:      []string{"商户单号", "商户订单号"},
			BankFlow:      []string{"银行流水", "银行流水号"},
			Status:        "订单状态",
			OrderType:     "订单类型",
			FailureReason: "失败原因",
		},
	}
}

var (
	bracketNoteSquareRe = regexp.MustCompile(`\[[^\]]*\]`)
	bracketNoteFullRe   = regexp.MustCompile(`［[^］]*］`)
	leadingColonRe      = regexp.MustCompile(`^[:：\s]+`)
	dashOnlyRe          = regexp.MustCompile(`^[-—－_]+$`)
	hasAlnumRe          = regexp.MustCompile(`[A-Za-z0-9]`)
	replyLineRe         = regexp.MustCompile(`^\s*([^:：]{1,12}?)\s*[:：]\s*(.*)$`)
	crlfRe              = regexp.MustCompile(`\r?\n`)
)

func stripBracketNotes(v string) string {
	v = bracketNoteSquareRe.ReplaceAllString(v, "")
	return bracketNoteFullRe.ReplaceAllString(v, "")
}

func cleanReplyValue(raw string, requireAlnum bool) string {
	v := strings.TrimSpace(stripBracketNotes(raw))
	v = strings.TrimSpace(leadingColonRe.ReplaceAllString(v, ""))
	if dashOnlyRe.MatchString(v) {
		return ""
	}
	// 单号/流水字段：含非字母数字的提示词（如「未回传」「无」）一律视为空值；
	// 状态/订单类型/失败原因字段允许纯中文（如「回调成功」「代收」）。
	if requireAlnum && !hasAlnumRe.MatchString(v) {
		return ""
	}
	return v
}

func replyAllLabels(cfg ReplyParserConfig) []string {
	labels := make([]string, 0, len(cfg.FieldLabels.Merchant)+len(cfg.FieldLabels.BankFlow)+3)
	labels = append(labels, cfg.FieldLabels.Merchant...)
	labels = append(labels, cfg.FieldLabels.BankFlow...)
	labels = append(labels, cfg.FieldLabels.Status, cfg.FieldLabels.OrderType, cfg.FieldLabels.FailureReason)
	sort.SliceStable(labels, func(i, j int) bool { return jsLen(labels[i]) > jsLen(labels[j]) })
	return labels
}

func isReplyFieldLine(line string, labels []string) bool {
	// 对应 TS：line.trim().replace('：', ':')（只替换第一个全角冒号）
	t := strings.Replace(strings.TrimSpace(line), "：", ":", 1)
	for _, l := range labels {
		if strings.HasPrefix(t, l+":") || strings.HasPrefix(t, l+" :") || strings.HasPrefix(t, l+"\t:") {
			return true
		}
	}
	return false
}

// ParseReply 用默认 PIX 配置解析回包原文。
func ParseReply(raw string) ParsedReply {
	return ParseReplyWithConfig(raw, DefaultReplyParserConfig())
}

// ParseReplyWithConfig 解析回包原文。未知/中间态/自相矛盾一律返回 kind=UNKNOWN，由上层保持等待或转人工。
func ParseReplyWithConfig(raw string, cfg ReplyParserConfig) ParsedReply {
	normalized := nfkc(raw)
	lines := crlfRe.Split(normalized, -1)
	labels := replyAllLabels(cfg)

	fields := map[string]string{}
	numericLabels := map[string]bool{}
	for _, k := range cfg.FieldLabels.Merchant {
		numericLabels[k] = true
	}
	for _, k := range cfg.FieldLabels.BankFlow {
		numericLabels[k] = true
	}

	for i := 0; i < len(lines); i++ {
		line := lines[i]
		m := replyLineRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		label := strings.TrimSpace(m[1])
		if !containsString(labels, label) {
			continue
		}
		value := strings.TrimSpace(m[2])
		if value == "" && i+1 < len(lines) {
			nextLine := lines[i+1]
			if !isReplyFieldLine(nextLine, labels) {
				value = strings.TrimSpace(nextLine)
				i++
			}
		}
		if prev, ok := fields[label]; !ok || prev == "" {
			fields[label] = cleanReplyValue(value, numericLabels[label])
		}
	}

	firstNonEmptyField := func(keys []string) string {
		for _, k := range keys {
			if v := fields[k]; v != "" {
				return v
			}
		}
		return ""
	}
	merchantOrderNo := firstNonEmptyField(cfg.FieldLabels.Merchant)
	bankFlow := firstNonEmptyField(cfg.FieldLabels.BankFlow)
	statusText := fields[cfg.FieldLabels.Status]
	orderTypeRaw := fields[cfg.FieldLabels.OrderType]
	failureReason := fields[cfg.FieldLabels.FailureReason]

	intermediate := false
	for _, k := range cfg.IntermediateKeywords {
		if strings.Contains(normalized, k) {
			intermediate = true
			break
		}
	}
	notFound := false
	for _, k := range cfg.NotFoundKeywords {
		if strings.Contains(normalized, k) {
			notFound = true
			break
		}
	}

	statusUpper := strings.ToUpper(statusText)
	flags := ReplyFlags{
		Refunded:   strings.Contains(statusUpper, "REFUND"),
		Failed:     strings.Contains(statusUpper, "FAILED"),
		Pending:    strings.Contains(statusUpper, "PENDING"),
		CallbackOk: strings.Contains(statusText, "回调成功"),
		NotFound:   notFound,
	}

	orderType := domain.OrderUnknown
	payoutHit, collectHit := false, false
	for _, k := range cfg.PayoutKeywords {
		if strings.Contains(orderTypeRaw, k) {
			payoutHit = true
			break
		}
	}
	if payoutHit {
		orderType = domain.OrderPayout
	} else {
		for _, k := range cfg.CollectKeywords {
			if strings.Contains(orderTypeRaw, k) {
				collectHit = true
				break
			}
		}
		if collectHit {
			orderType = domain.OrderCollect
		}
	}

	hasFields := merchantOrderNo != "" || bankFlow != ""
	contradiction := notFound && hasFields

	var kind domain.ReplyKind
	switch {
	case intermediate || contradiction:
		kind = domain.ReplyUnknown
	case flags.Refunded:
		kind = domain.ReplyRefunded
	case notFound:
		kind = domain.ReplyNotFound
	case flags.Failed:
		kind = domain.ReplyFailed
	case flags.Pending:
		kind = domain.ReplyPending
	case statusText != "" || merchantOrderNo != "" || bankFlow != "" || orderType != domain.OrderUnknown:
		kind = domain.ReplyFound
	default:
		kind = domain.ReplyUnknown
	}

	return ParsedReply{
		Kind:            kind,
		ParseOk:         kind != domain.ReplyUnknown,
		Flags:           flags,
		MerchantOrderNo: merchantOrderNo,
		BankFlow:        bankFlow,
		StatusText:      statusText,
		OrderType:       orderType,
		FailureReason:   failureReason,
		Intermediate:    intermediate,
		Contradiction:   contradiction,
		Raw:             raw,
	}
}
