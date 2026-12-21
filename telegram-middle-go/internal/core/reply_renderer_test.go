package core_test

import (
	"testing"

	"telegram-cs-go/internal/core"
)

func TestRenderTemplateReplaceProvided(t *testing.T) {
	if got := core.RenderTemplate("代收{collect}% 代付{payout}%", core.TemplateVars{"collect": 3.2, "payout": 1}); got != "代收3.2% 代付1%" {
		t.Fatalf("got %q", got)
	}
	if got := core.RenderTemplate("原因：{reason}", core.TemplateVars{"reason": "U地址未备案"}); got != "原因：U地址未备案" {
		t.Fatalf("got %q", got)
	}
	if got := core.RenderTemplate("{bank_flow}", core.TemplateVars{"bank_flow": "E123"}); got != "E123" {
		t.Fatalf("got %q", got)
	}
}

func TestRenderTemplateMissingPlaceholderKept(t *testing.T) {
	if got := core.RenderTemplate("原因：{reason}", core.TemplateVars{}); got != "原因：{reason}" {
		t.Fatalf("got %q", got)
	}
	if got := core.RenderTemplate("原因：{reason}", core.TemplateVars{"reason": nil}); got != "原因：{reason}" {
		t.Fatalf("got %q", got)
	}
}

func TestFormatPercent(t *testing.T) {
	cases := map[float64]string{3.2: "3.2", 3.0: "3", 0.95: "0.95"}
	for in, want := range cases {
		if got := core.FormatPercent(in); got != want {
			t.Fatalf("FormatPercent(%v) = %q, want %q", in, got, want)
		}
	}
}

func TestRenderPackTemplates(t *testing.T) {
	p := loadPixPack(t)
	tpl := p.Templates
	if got := core.RenderTemplate(tpl["fee_reply"], core.TemplateVars{"collect": core.FormatPercent(3.2), "payout": core.FormatPercent(1)}); got != "代收3.2% 代付1%" {
		t.Fatalf("fee_reply = %q", got)
	}
	if got := core.RenderTemplate(tpl["vip_fee_reply"], core.TemplateVars{"collect": core.FormatPercent(3), "payout": core.FormatPercent(1)}); got != "代收3% 代付1%" {
		t.Fatalf("vip_fee_reply = %q", got)
	}
	if got := core.RenderTemplate(tpl["rate_reply"], core.TemplateVars{"rate": "5.605"}); got != "今日雷亚尔（BRL）下发 USDT价格：5.605" {
		t.Fatalf("rate_reply = %q", got)
	}
	if got := core.RenderTemplate(tpl["vip_rate_reply"], core.TemplateVars{"rate": "5.603"}); got != "今日雷亚尔（BRL）下发 USDT价格：5.603" {
		t.Fatalf("vip_rate_reply = %q", got)
	}
	if tpl["payout_success_prompt"] != "请群内不低于两位 “确认下发”，我们安排即时出款，感谢理解" {
		t.Fatalf("payout_success_prompt = %q", tpl["payout_success_prompt"])
	}
	if got := core.RenderTemplate(tpl["payout_failure_reason"], core.TemplateVars{"reason": "U地址未备案"}); got != "原因：U地址未备案" {
		t.Fatalf("payout_failure_reason = %q", got)
	}
}
