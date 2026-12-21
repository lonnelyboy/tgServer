package core_test

import (
	"reflect"
	"strings"
	"testing"

	"telegram-cs-go/internal/core"
	"telegram-cs-go/internal/domain"
)

const (
	eidE = "E18236120202612150438s145daaa6f8"
	eidD = "D18236120202612150438s145daaa6f8"
)

func TestValidateEidValid(t *testing.T) {
	if len(eidE) != 32 || len(eidD) != 32 {
		t.Fatal("fixture length")
	}
	if v := core.ValidateEid(eidE); !v.OK || v.Kind != "E" || v.Reason != "" {
		t.Fatalf("E: %+v", v)
	}
	if v := core.ValidateEid(eidD); !v.OK || v.Kind != "D" || v.Reason != "" {
		t.Fatalf("D: %+v", v)
	}
}

func TestValidateEidInvalid(t *testing.T) {
	cases := []struct {
		value  string
		reason string
	}{
		{eidE[:31], "length"},
		{"X" + eidE[1:], "pattern"},
		{"E18236120202613150438s145daaa6f8", "time_month"},
		{"E18236120202612152438s145daaa6f8", "time_hour"},
		{"E18236120201912150438s145daaa6f8", "time_year"},
		{"E18236120202612150460s145daaa6f8", "time_minute"},
	}
	for _, tc := range cases {
		v := core.ValidateEid(tc.value)
		if v.OK || v.Kind != "" || v.Reason != tc.reason {
			t.Fatalf("ValidateEid(%q) = %+v, want reason %q", tc.value, v, tc.reason)
		}
	}
}

func TestLineJoinPolicyAndViolation(t *testing.T) {
	cfg := core.DefaultEidConfig
	if got := core.LineJoinPolicy(30, cfg); got != core.LineJoinSingleLineOnly {
		t.Fatalf("30 → %s", got)
	}
	if got := core.LineJoinPolicy(29, cfg); got != core.LineJoinMayJoin {
		t.Fatalf("29 → %s", got)
	}
	ip := func(v int) *int { return &v }
	cases := []struct {
		firstLineLen *int
		eidLength    int
		want         bool
	}{
		{ip(30), 32, true},
		{ip(31), 32, true},
		{ip(29), 32, false},
		{ip(32), 32, false},
		{nil, 32, false},
	}
	for _, tc := range cases {
		if got := core.ViolatesLineJoinRule(tc.firstLineLen, tc.eidLength, cfg); got != tc.want {
			t.Fatalf("ViolatesLineJoinRule(%v, %d) = %v, want %v", tc.firstLineLen, tc.eidLength, got, tc.want)
		}
	}
}

func TestFoldAndEditDistance(t *testing.T) {
	if got := core.FoldForCompare("O0Il1"); got != "00111" {
		t.Fatalf("FoldForCompare = %q", got)
	}
	if core.EditDistance("abc", "abc") != 0 || core.EditDistance("abc", "abd") != 1 || core.EditDistance("", "abc") != 3 {
		t.Fatal("EditDistance basics wrong")
	}
	if d := core.EidFoldedDistance(eidE, strings.Replace(eidE, "s145daaa", "5145daaa", 1)); d != 0 {
		t.Fatalf("folded equal distance = %d", d)
	}
	if d := core.EidFoldedDistance(eidE, strings.Replace(eidE, "s145daaa", "7145daaa", 1)); d != 1 {
		t.Fatalf("single diff distance = %d", d)
	}
	// 保留 E/D 前缀不折叠：E 与 D 开头计 1 处差异
	if d := core.EidFoldedDistance(eidE, eidD); d != 1 {
		t.Fatalf("E vs D distance = %d", d)
	}
}

func TestEidMatchVerdict(t *testing.T) {
	cfg := core.DefaultEidConfig
	if got := core.EidMatchVerdict(eidE, eidE, true, cfg); got != domain.EidMatchMatch {
		t.Fatalf("same → %s", got)
	}
	diff3 := eidE[:28] + "abc"
	if core.EidFoldedDistance(eidE, diff3) <= 2 {
		t.Fatal("fixture diff3 should be > 2")
	}
	if got := core.EidMatchVerdict(eidE, diff3, true, cfg); got != domain.EidMatchMismatchConf {
		t.Fatalf("confident → %s", got)
	}
	if got := core.EidMatchVerdict(eidE, diff3, false, cfg); got != domain.EidMatchMismatchUnsure {
		t.Fatalf("unsure → %s", got)
	}
	if got := core.EidMatchVerdict("", eidE, true, cfg); got != domain.EidMatchNotApplicable {
		t.Fatalf("empty → %s", got)
	}
}

func TestFindEidsInTextBoundary(t *testing.T) {
	text := "银行流水 " + eidE + " 退款 " + eidD
	if got := core.FindEidsInText(text); !reflect.DeepEqual(got, []string{eidE, eidD}) {
		t.Fatalf("got %v", got)
	}
	if got := core.FindEidsInText("X" + eidE + "Y"); len(got) != 0 {
		t.Fatalf("adjacent to alnum must be rejected: %v", got)
	}
	if got := core.FindEidsInText("E123"); len(got) != 0 {
		t.Fatalf("short → %v", got)
	}
	// 汉字/标点相邻（非 ASCII 字母数字）不算边界粘连
	if got := core.FindEidsInText("流水：" + eidE + "，请查"); !reflect.DeepEqual(got, []string{eidE}) {
		t.Fatalf("chinese adjacency should pass: %v", got)
	}
	// 无效时间字段的 32 位串不应返回
	if got := core.FindEidsInText("E18236120202613150438s145daaa6f8"); len(got) != 0 {
		t.Fatalf("invalid time eid should be filtered: %v", got)
	}
}

func TestDetectEidConflict(t *testing.T) {
	cfg := core.DefaultEidConfig
	near := eidE[:31] + "9"
	if core.DetectEidConflict([]string{eidE, near}, cfg) {
		t.Fatal("distance 1 should not conflict")
	}
	far := "E99999920202612150438s145daaa6f8"
	if !core.DetectEidConflict([]string{eidE, far}, cfg) {
		t.Fatal("far same-kind should conflict")
	}
	if core.DetectEidConflict([]string{eidE, eidD}, cfg) {
		t.Fatal("different kinds should not conflict")
	}
}
