package core_test

import (
	"testing"

	"telegram-cs-go/internal/core"
)

func quickCfg(t *testing.T) core.QuickConfig {
	t.Helper()
	return loadPixPack(t).Config.Quick
}

func TestNormalizeForMatch(t *testing.T) {
	if got := core.NormalizeForMatch("通道 正常么？"); got != "通道正常么" {
		t.Fatalf("got %q", got)
	}
	if got := core.NormalizeForMatch("VIP 汇率是多少?"); got != "vip汇率是多少" {
		t.Fatalf("got %q", got)
	}
}

func TestQuickIntentRate(t *testing.T) {
	cfg := quickCfg(t)
	a := core.MatchQuickIntent("下发汇率多少", cfg, false)
	if a == nil || a.Intent != "RATE_QUERY" || a.IsVip {
		t.Fatalf("a = %+v", a)
	}
	b := core.MatchQuickIntent("vip汇率多少", cfg, false)
	if b == nil || b.Intent != "RATE_QUERY" || !b.IsVip {
		t.Fatalf("b = %+v", b)
	}
	c := core.MatchQuickIntent("汇率多少", cfg, true)
	if c == nil || c.Intent != "RATE_QUERY" || !c.IsVip {
		t.Fatalf("c = %+v", c)
	}
}

func TestQuickIntentFee(t *testing.T) {
	cfg := quickCfg(t)
	for _, text := range []string{"费率多少", "费率更新", "现在的价格是多少？", "当前费率", "费率有变化吗"} {
		m := core.MatchQuickIntent(text, cfg, false)
		if m == nil || m.Intent != "FEE_QUERY" {
			t.Fatalf("text=%q got %+v", text, m)
		}
	}
}

func TestQuickIntentChannelStatus(t *testing.T) {
	cfg := quickCfg(t)
	for _, text := range []string{"银行有波动吗？", "通道正常吗？", "通道是否正常？", "还在波动吗", "正常了吗", "通道 正常么？"} {
		m := core.MatchQuickIntent(text, cfg, false)
		if m == nil || m.Intent != "CHANNEL_STATUS" || m.GroupKey != "channel_status" {
			t.Fatalf("text=%q got %+v", text, m)
		}
	}
}

func TestQuickIntentChannelStuck(t *testing.T) {
	cfg := quickCfg(t)
	for _, text := range []string{"卡单了", "代付卡单怎么时候给解决", "那么久么", "这一笔什么情况", "这笔看下能出吗", "加急下", "卡很久了", "代付正常吗", "出不了就退回", "可以帮取消吗", "代付卡单的加急处理下", "代付卡单先处理下"} {
		m := core.MatchQuickIntent(text, cfg, false)
		if m == nil || m.Intent != "CHANNEL_STUCK" {
			t.Fatalf("text=%q got %+v", text, m)
		}
	}
}

func TestQuickIntentChannelSuccess(t *testing.T) {
	cfg := quickCfg(t)
	for _, text := range []string{"成功率麻烦都优化一下", "成功率很低", "成功率", "代收成功率很低", "优化下", "充值成功率很低"} {
		m := core.MatchQuickIntent(text, cfg, false)
		if m == nil || m.Intent != "CHANNEL_SUCCESS" {
			t.Fatalf("text=%q got %+v", text, m)
		}
	}
}

func TestQuickIntentChitchatNoMatch(t *testing.T) {
	cfg := quickCfg(t)
	for _, text := range []string{"你好", "今天天气不错", ""} {
		if m := core.MatchQuickIntent(text, cfg, false); m != nil {
			t.Fatalf("%q should not match: %+v", text, m)
		}
	}
}

func TestQuickIntentLongestKeywordWins(t *testing.T) {
	m := core.MatchQuickIntent("代收成功率很低", quickCfg(t), false)
	if m == nil || m.MatchedKeyword != "代收成功率很低" {
		t.Fatalf("got %+v", m)
	}
}

func TestQuickIntentCrossGroupConflict(t *testing.T) {
	cfg := quickCfg(t)
	a := core.MatchQuickIntent("代付正常吗", cfg, false)
	if a == nil || a.Intent != "CHANNEL_STUCK" {
		t.Fatalf("a = %+v", a)
	}
	b := core.MatchQuickIntent("通道正常吗", cfg, false)
	if b == nil || b.Intent != "CHANNEL_STATUS" {
		t.Fatalf("b = %+v", b)
	}
}
