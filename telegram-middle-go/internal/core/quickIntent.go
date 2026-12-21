// 快速意图路由（xmind 场景 C~F 的确定性规则，纯函数、<1ms）：
//   - 通道问题三组关键词（波动/通道状态、卡单、成功率）
//   - 费率关键词
//   - 汇率关键词（是否 VIP 由调用方传入的 VIP 群标记 + 文本 VIP 词共同决定）
//
// 规则：归一化后做「包含」匹配；多条命中时关键词最长者优先，等长按组 priority 高者优先。
// 对应 TS src/core/quickIntent.ts。
package core

import (
	"sort"
	"strings"
	"unicode"
)

// 快速意图类别。
const (
	IntentRateQuery      = "RATE_QUERY"
	IntentFeeQuery       = "FEE_QUERY"
	IntentChannelStatus  = "CHANNEL_STATUS"
	IntentChannelStuck   = "CHANNEL_STUCK"
	IntentChannelSuccess = "CHANNEL_SUCCESS"
)

// QuickMatch 快速意图命中结果。
type QuickMatch struct {
	Intent         string `json:"intent"`
	GroupKey       string `json:"groupKey"`
	MatchedKeyword string `json:"matchedKeyword"`
	IsVip          bool   `json:"isVip"`
}

// JS 正则 /[\s?？!！。.,，、;；:：~～'"“”‘’()（）【】\[\]「」《》]/g 中的非空白标点集合。
const quickStripPunct = "?？!！。.,，、;；:：~～'\"“”‘’()（）【】[]「」《》"

func isJSWhitespaceRune(r rune) bool {
	switch r {
	case '\t', '\n', '\v', '\f', '\r', ' ', 0x00A0, 0x1680, 0x2028, 0x2029, 0x202F, 0x205F, 0x3000, 0xFEFF:
		return true
	}
	return r >= 0x2000 && r <= 0x200A
}

// NormalizeForMatch 关键词/消息归一化：NFKC、转小写、去空白与常见标点。
func NormalizeForMatch(text string) string {
	s := strings.ToLower(nfkc(text))
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if unicode.IsSpace(r) && r < 0x80 {
			continue
		}
		if isJSWhitespaceRune(r) {
			continue
		}
		if strings.ContainsRune(quickStripPunct, r) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// ChannelGroupIntent 通道组按 groupKey 转大写作为 intent（如 channel_status → CHANNEL_STATUS）。
func ChannelGroupIntent(groupKey string) string {
	return strings.ToUpper(groupKey)
}

type quickCandidate struct {
	intent   string
	groupKey string
	keyword  string
	priority int
	length   int
}

// MatchQuickIntent 在归一化文本上做确定性快速意图匹配；未命中返回 nil。
func MatchQuickIntent(text string, cfg QuickConfig, vipGroup bool) *QuickMatch {
	norm := NormalizeForMatch(text)
	if norm == "" {
		return nil
	}

	vipKeywordHit := false
	for _, k := range cfg.VipKeywords {
		nk := NormalizeForMatch(k)
		if nk != "" && strings.Contains(norm, nk) {
			vipKeywordHit = true
			break
		}
	}
	isVip := vipGroup || vipKeywordHit

	cands := []quickCandidate{}
	push := func(intent, groupKey, keyword string, priority int) {
		nk := NormalizeForMatch(keyword)
		if nk == "" {
			return
		}
		if strings.Contains(norm, nk) {
			cands = append(cands, quickCandidate{intent: intent, groupKey: groupKey, keyword: keyword, priority: priority, length: jsLen(nk)})
		}
	}

	for _, k := range cfg.RateKeywords {
		push(IntentRateQuery, "", k, 10)
	}
	for _, k := range cfg.FeeKeywords {
		push(IntentFeeQuery, "", k, 10)
	}
	for _, g := range cfg.ChannelGroups {
		for _, k := range g.Keywords {
			push(ChannelGroupIntent(g.GroupKey), g.GroupKey, k, g.Priority)
		}
	}

	if len(cands) == 0 {
		return nil
	}
	sort.SliceStable(cands, func(i, j int) bool {
		if cands[i].length != cands[j].length {
			return cands[i].length > cands[j].length
		}
		return cands[i].priority > cands[j].priority
	})
	best := cands[0]
	return &QuickMatch{
		Intent:         best.intent,
		GroupKey:       best.groupKey,
		MatchedKeyword: best.keyword,
		IsVip:          isVip,
	}
}
