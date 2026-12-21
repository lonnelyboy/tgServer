// 快速意图路由：把 xmind 场景 C~F 的确定性规则落到「事件 → 计划」的纯函数。
// 不碰数据库、不调 AI，便于单测与回放。
// 对应 TS src/services/quickRouter.ts。
package service

import (
	"telegram-cs-go/internal/core"
	"telegram-cs-go/internal/domain"
	"telegram-cs-go/internal/scenario"
)

func quickRouterKeywordGroupToConfig(g domain.KeywordGroupSetting) core.ChannelGroupConfig {
	presets := make([]string, 0, len(g.Presets))
	for _, p := range g.Presets {
		presets = append(presets, p.Text)
	}
	return core.ChannelGroupConfig{
		GroupKey:    g.GroupKey,
		Name:        g.Name,
		Priority:    g.Priority,
		Keywords:    append([]string(nil), g.Keywords...),
		Presets:     presets,
		ActiveReply: g.ActiveReplyText,
	}
}

func quickRouterCopyStrings(s []string) []string {
	if s == nil {
		return []string{}
	}
	return append([]string(nil), s...)
}

func quickRouterCopyChannelGroups(groups []core.ChannelGroupConfig) []core.ChannelGroupConfig {
	out := make([]core.ChannelGroupConfig, 0, len(groups))
	for _, g := range groups {
		out = append(out, core.ChannelGroupConfig{
			GroupKey:    g.GroupKey,
			Name:        g.Name,
			Priority:    g.Priority,
			Keywords:    quickRouterCopyStrings(g.Keywords),
			Presets:     quickRouterCopyStrings(g.Presets),
			ActiveReply: g.ActiveReply,
		})
	}
	return out
}

// effectiveQuickConfig 合并场景包默认值 + 后台配置（后台配置优先；停用的组不参与匹配）。
func effectiveQuickConfig(pack *scenario.ScenarioPack, snapshot domain.SettingsData) core.QuickConfig {
	var base core.QuickConfig
	if pack != nil {
		base = pack.Config.Quick
	}
	var groups []core.ChannelGroupConfig
	if len(snapshot.KeywordGroups) > 0 {
		groups = make([]core.ChannelGroupConfig, 0, len(snapshot.KeywordGroups))
		for _, g := range snapshot.KeywordGroups {
			if !g.Enabled {
				continue
			}
			groups = append(groups, quickRouterKeywordGroupToConfig(g))
		}
	} else {
		groups = quickRouterCopyChannelGroups(base.ChannelGroups)
	}
	return core.QuickConfig{
		Commands:              base.Commands,
		VipKeywords:           quickRouterCopyStrings(base.VipKeywords),
		RateKeywords:          quickRouterCopyStrings(base.RateKeywords),
		FeeKeywords:           quickRouterCopyStrings(base.FeeKeywords),
		PayoutSuccessKeywords: quickRouterCopyStrings(base.PayoutSuccessKeywords),
		PayoutFailureKeywords: quickRouterCopyStrings(base.PayoutFailureKeywords),
		ChannelGroups:         groups,
	}
}

func quickRouterIsVipGroup(snapshot domain.SettingsData, chatID int64) bool {
	for _, id := range snapshot.VipGroups {
		if id == chatID {
			return true
		}
	}
	return false
}

// planQuickResponse 判断一条消息是否命中快速场景（命中即停，顺序与 v3 文档 §2 一致）：
//
//  1. 机器人回执「提现/转账申请成功|失败」→ 场景 C
//  2. 群内问汇率（含 VIP 词或 VIP 群）→ 场景 D（手工直接回 / 机器人则发 /cu）
//  3. 群内问费率 → 场景 E
//  4. 通道问题三组关键词 → 场景 F
//
// 未命中返回 nil（交回防抖 / L1 / L2 主流水线）。
func planQuickResponse(ev domain.InboundEvent, snapshot domain.SettingsData, pack *scenario.ScenarioPack) *QuickPlan {
	quick := effectiveQuickConfig(pack, snapshot)

	// 1) 场景 C：机器人下发回执（只认机器人消息）
	if ev.FromBot || ev.SenderKind == domain.SenderBot {
		if pack == nil || !pack.FeatureEnabled(core.FeaturePayoutReceipt) {
			return nil
		}
		receipt := core.ParsePayoutReceipt(ev.Text, core.PayoutReceiptConfig{
			SuccessKeywords: quick.PayoutSuccessKeywords,
			FailureKeywords: quick.PayoutFailureKeywords,
		})
		if receipt == nil {
			return nil
		}
		if receipt.Kind == "SUCCESS" {
			const replyKey = "payout_success_prompt"
			return &QuickPlan{
				Kind:        QuickKindPayoutReceipt,
				Intent:      "PAYOUT_RECEIPT",
				ReceiptKind: "SUCCESS",
				ReplyKey:    replyKey,
				ReplyText:   templateText(snapshot, pack, replyKey),
			}
		}
		const replyKey = "payout_failure_reason"
		reason := receipt.Reason
		if reason == "" {
			reason = "未知原因"
		}
		return &QuickPlan{
			Kind:        QuickKindPayoutReceipt,
			Intent:      "PAYOUT_RECEIPT",
			ReceiptKind: "FAILURE",
			ReplyKey:    replyKey,
			ReplyText:   core.RenderTemplate(templateText(snapshot, pack, replyKey), core.TemplateVars{"reason": reason}),
		}
	}

	// 2)~4) 群内用户提问
	m := core.MatchQuickIntent(ev.Text, quick, quickRouterIsVipGroup(snapshot, ev.ChatID))
	if m == nil {
		return nil
	}

	switch m.Intent {
	case core.IntentRateQuery:
		if pack == nil || !pack.FeatureEnabled(core.FeatureRate) {
			return nil
		}
		scope := domain.ScopeNormal
		if m.IsVip {
			scope = domain.ScopeVIP
		}
		setting := snapshot.Rates[scope]
		if setting.Mode == domain.ModeBot {
			return &QuickPlan{
				Kind:    QuickKindSendCuCmd,
				Intent:  core.IntentRateQuery,
				Command: quick.Commands.Cu,
				IsVip:   m.IsVip,
			}
		}
		replyKey := "rate_reply"
		if m.IsVip {
			replyKey = "vip_rate_reply"
		}
		replyText := core.RenderTemplate(templateText(snapshot, pack, replyKey), core.TemplateVars{
			"rate": formatRate(setting.Rate),
		})
		return &QuickPlan{
			Kind:           QuickKindQuickReply,
			Intent:         core.IntentRateQuery,
			ReplyKey:       replyKey,
			ReplyText:      replyText,
			GroupKey:       "",
			MatchedKeyword: m.MatchedKeyword,
		}

	case core.IntentFeeQuery:
		if pack == nil || !pack.FeatureEnabled(core.FeatureFee) {
			return nil
		}
		scope := domain.ScopeNormal
		if m.IsVip {
			scope = domain.ScopeVIP
		}
		fee := snapshot.Fees[scope]
		replyKey := "fee_reply"
		if m.IsVip {
			replyKey = "vip_fee_reply"
		}
		replyText := core.RenderTemplate(templateText(snapshot, pack, replyKey), core.TemplateVars{
			"collect": core.FormatPercent(fee.CollectPct),
			"payout":  core.FormatPercent(fee.PayoutPct),
		})
		return &QuickPlan{
			Kind:           QuickKindQuickReply,
			Intent:         core.IntentFeeQuery,
			ReplyKey:       replyKey,
			ReplyText:      replyText,
			GroupKey:       "",
			MatchedKeyword: m.MatchedKeyword,
		}
	}

	// 5) 通道问题三组
	if pack == nil || !pack.FeatureEnabled(core.FeatureChannel) {
		return nil
	}
	var group *domain.KeywordGroupSetting
	for i := range snapshot.KeywordGroups {
		if snapshot.KeywordGroups[i].GroupKey == m.GroupKey {
			group = &snapshot.KeywordGroups[i]
			break
		}
	}
	replyText := ""
	if group != nil && group.Enabled {
		replyText = group.ActiveReplyText
	}
	if replyText == "" {
		for _, g := range quick.ChannelGroups {
			if g.GroupKey == m.GroupKey {
				replyText = g.ActiveReply
				break
			}
		}
	}
	if replyText == "" {
		return nil
	}
	return &QuickPlan{
		Kind:           QuickKindQuickReply,
		Intent:         m.Intent,
		ReplyKey:       "channel:" + m.GroupKey,
		ReplyText:      replyText,
		GroupKey:       m.GroupKey,
		MatchedKeyword: m.MatchedKeyword,
	}
}
