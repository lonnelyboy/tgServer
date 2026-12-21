package core_test

import (
	"reflect"
	"testing"

	"telegram-cs-go/internal/core"
)

func TestOrderNoLabelFirst(t *testing.T) {
	cfg := loadPixPack(t).Config.OrderNo
	c := core.ExtractOrderNoCandidates("TX12345678 请查一下 订单号：THRP87654321", cfg)
	if len(c) != 2 {
		t.Fatalf("len = %d, %+v", len(c), c)
	}
	if c[0].Value != "THRP87654321" || !c[0].Labelled {
		t.Fatalf("c[0] = %+v", c[0])
	}
	if c[1].Value != "TX12345678" || c[1].Labelled {
		t.Fatalf("c[1] = %+v", c[1])
	}
}

func TestOrderNoFullWidthColon(t *testing.T) {
	cfg := loadPixPack(t).Config.OrderNo
	c := core.ExtractOrderNoCandidates("订单号：TX12345678", cfg)
	if !reflect.DeepEqual(candidateValues(c), []string{"TX12345678"}) {
		t.Fatalf("got %v", candidateValues(c))
	}
}

func TestOrderNoExcludesPhoneCPFCNPJNumeric(t *testing.T) {
	cfg := loadPixPack(t).Config.OrderNo
	for _, text := range []string{
		"电话 5511987654321 请回电",
		"CPF 12345678901",
		"CNPJ 12345678000199",
		"金额 123456789",
	} {
		if c := core.ExtractOrderNoCandidates(text, cfg); len(c) != 0 {
			t.Fatalf("%q should yield no candidates, got %+v", text, c)
		}
	}
}

func TestOrderNoExcludesWalletPixPlatform(t *testing.T) {
	cfg := loadPixPack(t).Config.OrderNo
	for _, text := range []string{
		"UQAbCdEfGhIjKlMnOpQrStUvWxYz0123456789AbCdEfGhIjKl",
		"0x1234567890abcdef1234567890abcdef12345678",
		"E18236120202612150438s145daaa6f8",
		"PO_12345678 P_12345678",
	} {
		if c := core.ExtractOrderNoCandidates(text, cfg); len(c) != 0 {
			t.Fatalf("%q should yield no candidates, got %+v", text, c)
		}
	}
}

func TestOrderNoPrefixHitAndNoDigit(t *testing.T) {
	cfg := loadPixPack(t).Config.OrderNo
	if got := candidateValues(core.ExtractOrderNoCandidates("pay_abc12345", cfg)); !reflect.DeepEqual(got, []string{"pay_abc12345"}) {
		t.Fatalf("pay_ = %v", got)
	}
	if got := core.ExtractOrderNoCandidates("TXabcdefgh", cfg); len(got) != 0 {
		t.Fatalf("no-digit token should not match: %+v", got)
	}
}

func TestOrderNoXmindSamples(t *testing.T) {
	cfg := loadPixPack(t).Config.OrderNo
	cases := []struct{ text, want string }{
		{"这个图片对应的单号 210880125020484498137", "210880125020484498137"},
		{"210503325050058423826", "210503325050058423826"},
		{"THRP1789262387856606001783317", "THRP1789262387856606001783317"},
	}
	for _, tc := range cases {
		got := candidateValues(core.ExtractOrderNoCandidates(tc.text, cfg))
		if !reflect.DeepEqual(got, []string{tc.want}) {
			t.Fatalf("%q → %v, want [%s]", tc.text, got, tc.want)
		}
	}
}

func TestOrderNoDedupeCaseInsensitiveKeepsFirst(t *testing.T) {
	cfg := loadPixPack(t).Config.OrderNo
	c := core.ExtractOrderNoCandidates("TX1234abcd tx1234ABCD TX1234abcd", cfg)
	if len(c) != 1 || c[0].Value != "TX1234abcd" {
		t.Fatalf("got %+v", c)
	}
}

func TestOrderNoMultipleCandidates(t *testing.T) {
	cfg := loadPixPack(t).Config.OrderNo
	if c := core.ExtractOrderNoCandidates("TX12345678 THRP87654321", cfg); len(c) != 2 {
		t.Fatalf("len = %d, %+v", len(c), c)
	}
}

func TestIsValidOrderNoTokenBoundary(t *testing.T) {
	cfg := loadPixPack(t).Config.OrderNo
	cases := map[string]bool{
		"TX12345":     false, // 7 < minLen 8
		"TX12345678":  true,
		"TX 12345678": false,
		"/query12345": false,
	}
	for tok, want := range cases {
		if got := core.IsValidOrderNoToken(tok, cfg); got != want {
			t.Fatalf("IsValidOrderNoToken(%q) = %v, want %v", tok, got, want)
		}
	}
}

func TestOrderNoExistsInText(t *testing.T) {
	cfg := loadPixPack(t).Config.OrderNo
	if !core.OrderNoExistsInText("TX12345678", "请查 订单号：tx12345678 谢谢", cfg) {
		t.Fatal("case-insensitive exists should pass")
	}
	if core.OrderNoExistsInText("TX99999999", "请查 订单号：TX12345678", cfg) {
		t.Fatal("absent order no should fail")
	}
	if core.OrderNoExistsInText("5511987654321", "电话 5511987654321", cfg) {
		t.Fatal("phone number must not pass as order no")
	}
}
