package core_test

import (
	"testing"

	"telegram-cs-go/internal/core"
)

func evalExpr(t *testing.T, src string, env core.Env) bool {
	t.Helper()
	c, err := core.CompileCondition(src)
	if err != nil {
		t.Fatalf("CompileCondition(%q): %v", src, err)
	}
	return c(env)
}

func TestExpressionComparisons(t *testing.T) {
	env := core.Env{
		"source":      "OrderNumber",
		"order_type":  "COLLECT",
		"image_state": "NONE",
		"reply": map[string]any{
			"kind":        "FOUND",
			"callback_ok": true,
			"bank_flow":   "",
		},
		"cfg": map[string]any{
			"reply_bot_abnormal_enabled": false,
		},
		"n": 3,
	}
	cases := []struct {
		src  string
		want bool
	}{
		{"source == 'OrderNumber'", true},
		{"source == \"OrderNumber\"", true},
		{"source != 'BothFlows'", true},
		{"source == 'orderNumber'", false},
		{"reply.kind == 'FOUND'", true},
		{"reply.callback_ok == true", true},
		{"reply.callback_ok != false", true},
		{"cfg.reply_bot_abnormal_enabled", false},
		{"not cfg.reply_bot_abnormal_enabled", true},
		{"source in ('OrderNumber', 'BothFlows')", true},
		{"source in ('BankFlow', 'RefundQuestion')", false},
		{"source in ('OrderNumber')", true},
		{"order_type == 'COLLECT' and image_state == 'NONE'", true},
		{"order_type == 'PAYOUT' or image_state == 'NONE'", true},
		{"order_type == 'PAYOUT' and image_state == 'NONE'", false},
		{"not (order_type == 'PAYOUT' or image_state == 'HAS_E')", true},
		{"(source == 'OrderNumber' or source == 'BothFlows') and order_type == 'COLLECT'", true},
		{"missing.path == 'x'", false},
		{"missing.path != 'x'", true},
		{"reply.bank_flow == ''", true},
		{"n == 3", true},
		{"n != 3.0", false}, // 数字比较按数值
		{"n == '3'", false}, // 严格相等：数字与字符串不相等
		{"true", true},
		{"false", false},
	}
	for _, tc := range cases {
		if got := evalExpr(t, tc.src, env); got != tc.want {
			t.Fatalf("%q = %v, want %v", tc.src, got, tc.want)
		}
	}
}

func TestExpressionCompileErrors(t *testing.T) {
	bad := []string{
		"",
		"   ",
		"source == 'x",
		"source = 'x'",
		"source == 'x' extra",
		"(source == 'x'",
		"source in 'x'",
		"source in ('a', 'b'",
		"source == 'x' and",
		"and source",
		"source ~ 'x'",
		"source in (1, )",
	}
	for _, src := range bad {
		if _, err := core.CompileCondition(src); err == nil {
			t.Fatalf("CompileCondition(%q) should error", src)
		}
	}
}
