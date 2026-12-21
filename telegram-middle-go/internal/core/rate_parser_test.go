package core_test

import (
	"testing"

	"telegram-cs-go/internal/core"
)

func TestParseCuReplyExtractRate(t *testing.T) {
	text := "USDT价格\n今日雷亚尔（BRL）下发 USDT价格：5.605\n以上报价仅供参考"
	r := core.ParseCuReply(text)
	if r == nil || r.Rate != "5.605" {
		t.Fatalf("got %+v", r)
	}
}

func TestParseCuReplyVariants(t *testing.T) {
	cases := map[string]string{
		"下发USDT价格: 5.603": "5.603",
		"下发 USDT 价格：5.6":  "5.6",
		"USDT价格：5.61":     "5.61",
	}
	for text, want := range cases {
		r := core.ParseCuReply(text)
		if r == nil || r.Rate != want {
			t.Fatalf("%q → %+v, want %s", text, r, want)
		}
	}
}

func TestParseCuReplyNull(t *testing.T) {
	for _, text := range []string{"查询失败，请稍后再试", "", "USDT价格：--"} {
		if r := core.ParseCuReply(text); r != nil {
			t.Fatalf("%q → %+v, want nil", text, r)
		}
	}
}
