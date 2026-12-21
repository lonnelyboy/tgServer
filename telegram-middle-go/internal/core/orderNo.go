// 订单号确定性抽取（L1 文字侧 + 护栏 3 共用）。
// 规则：正面白名单前缀 + 排除正则，杜绝把手机号 / CPF / CNPJ / 钱包地址当订单号。
// 对应 TS src/core/orderNo.ts。
package core

import (
	"regexp"
	"strings"
)

// OrderNoCandidate 订单号候选（Labelled=true 表示来自「订单号：xxx」标签）。
type OrderNoCandidate struct {
	Value    string `json:"value"`
	Labelled bool   `json:"labelled"`
}

// OrderNoLabels 订单号字段标签（标签命中优先排在候选最前）。
var OrderNoLabels = []string{"商户单号", "商户订单号", "订单号"}

var (
	pixEidRe              = regexp.MustCompile(`^[EFD][A-Za-z0-9]{31}$`)
	orderNoTokenRe        = regexp.MustCompile(`[A-Za-z0-9_]+`)
	orderNoHasDigitRe     = regexp.MustCompile(`[0-9]`)
	orderNoNonWordCharRe  = regexp.MustCompile(`[^A-Za-z0-9_]`)
	labelOrderNoPatterns  = compileLabelOrderNoPatterns()
	labelOrderNoSpaceMark = `\s*[:：]\s*([A-Za-z0-9_]+)`
)

func compileLabelOrderNoPatterns() []*regexp.Regexp {
	out := make([]*regexp.Regexp, 0, len(OrderNoLabels))
	for _, label := range OrderNoLabels {
		out = append(out, regexp.MustCompile(label+labelOrderNoSpaceMark))
	}
	return out
}

// IsValidOrderNoToken 判断一个 token 是否是合法订单号（不做原文存在性校验）。
func IsValidOrderNoToken(tok string, cfg OrderNoConfig) bool {
	if len(tok) < cfg.MinLen || len(tok) > cfg.MaxLen {
		return false
	}
	if !orderNoHasDigitRe.MatchString(tok) {
		return false
	}
	if orderNoNonWordCharRe.MatchString(tok) {
		return false
	}
	if pixEidRe.MatchString(tok) {
		return false
	}
	for _, r := range cfg.ExcludeRegex {
		re, err := regexp.Compile(r)
		if err != nil {
			continue
		}
		if re.MatchString(tok) {
			return false
		}
	}
	lower := strings.ToLower(tok)
	for _, p := range cfg.WhitelistPrefixes {
		if strings.HasPrefix(lower, strings.ToLower(p)) {
			return true
		}
	}
	if cfg.NumericRegex != "" {
		if re, err := regexp.Compile(cfg.NumericRegex); err == nil && re.MatchString(tok) {
			return true
		}
	}
	return false
}

// ExtractOrderNoCandidates 从用户文字中抽取订单号候选。
//   - 标签优先（商户单号/商户订单号/订单号：xxx）排在前面；
//   - 忽略大小写去重，保留首次出现的原文写法。
func ExtractOrderNoCandidates(text string, cfg OrderNoConfig) []OrderNoCandidate {
	normalized := nfkc(text)
	result := []OrderNoCandidate{}
	seen := map[string]bool{}

	add := func(tok string, labelled bool) {
		key := strings.ToLower(tok)
		if seen[key] {
			return
		}
		seen[key] = true
		result = append(result, OrderNoCandidate{Value: tok, Labelled: labelled})
	}

	// 1) 标签优先
	for _, re := range labelOrderNoPatterns {
		for _, m := range re.FindAllStringSubmatch(normalized, -1) {
			if len(m) > 1 && m[1] != "" && IsValidOrderNoToken(m[1], cfg) {
				add(m[1], true)
			}
		}
	}

	// 2) 无标签 token
	for _, tok := range orderNoTokenRe.FindAllString(normalized, -1) {
		if IsValidOrderNoToken(tok, cfg) {
			add(tok, false)
		}
	}

	return result
}

// OrderNoExistsInText 护栏 3：订单号必须合法且逐字（忽略大小写）存在于用户原文。
func OrderNoExistsInText(orderNo, text string, cfg OrderNoConfig) bool {
	if !IsValidOrderNoToken(orderNo, cfg) {
		return false
	}
	haystack := strings.ToLower(nfkc(text))
	return strings.Contains(haystack, strings.ToLower(orderNo))
}
