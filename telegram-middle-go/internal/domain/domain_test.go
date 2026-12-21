package domain

import (
	"testing"
	"time"
)

func TestNewGroupPolicyDefaults(t *testing.T) {
	p := NewGroupPolicy(1001, "acc1")
	if p.TenantID != "default" || p.ChatID != 1001 || p.AccountID != "acc1" {
		t.Fatalf("identity fields wrong: %+v", p)
	}
	if !p.Enabled || p.TestRecognize || p.HumanTakeover {
		t.Fatalf("toggles wrong: %+v", p)
	}
	if p.TriggerMode != "all" || p.CooldownSec != 3 || p.MaxMessageAgeSec != 300 || p.HandledLookAhead != 5 {
		t.Fatalf("trigger/timing wrong: %+v", p)
	}
	if p.ReplyWithoutQuote || p.ReplyDelayMinMs != 0 || p.ReplyDelayMaxMs != 0 {
		t.Fatalf("reply timing wrong: %+v", p)
	}
	if p.ReplyNoEidEnabled || !p.ReplyBotAbnormalEnabled || p.ReplyBlurryEnabled {
		t.Fatalf("reply switches wrong: %+v", p)
	}
	if p.SourceAskBot != "AtmPayAdminBot" || p.PolicyVersion != 1 {
		t.Fatalf("source/version wrong: %+v", p)
	}
	if p.Keywords == nil || p.SupportAccounts == nil || p.QueryBots == nil || p.TestReplyFrom == nil {
		t.Fatalf("slice defaults must be non-nil (JSON [] not null): %+v", p)
	}
}

func TestTerminalStates(t *testing.T) {
	for _, s := range []TaskState{StateReplied, StateSkipped, StateFailed} {
		if !s.IsTerminal() {
			t.Fatalf("%s should be terminal", s)
		}
	}
	for _, s := range []TaskState{StateNew, StateCmdPending, StateWaitingBotReply, StateHuman, StateAwaitingOrderNo} {
		if s.IsTerminal() {
			t.Fatalf("%s should not be terminal", s)
		}
	}
}

func TestFormatISO(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	ts := time.Date(2026, 1, 5, 18, 0, 0, 123*int(time.Millisecond), loc)
	if got := FormatISO(ts); got != "2026-01-05T10:00:00.123Z" {
		t.Fatalf("FormatISO = %q", got)
	}
	if got := FormatISO(time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC)); got != "2026-01-05T10:00:00.000Z" {
		t.Fatalf("FormatISO ms padding = %q", got)
	}
	if FormatISONil(nil) != nil {
		t.Fatal("FormatISONil(nil) should be nil")
	}
	v := FormatISONil(&ts)
	if v == nil || *v != "2026-01-05T10:00:00.123Z" {
		t.Fatalf("FormatISONil = %v", v)
	}
}

func TestNewOutboundDefaults(t *testing.T) {
	rec := NewOutbound(OutboundDraft{
		TaskID: "t1", IdempotencyKey: "reply:t1:R01", TenantID: "default", AccountID: "acc1",
		ChatID: 1001, ReplyToMsgID: 55, ActionType: OutboundSendReply,
	})
	if rec.State != OutboundPending || rec.Attempts != 0 || rec.MaxAttempts != 5 {
		t.Fatalf("outbound defaults wrong: %+v", rec)
	}
	if rec.SentMsgID != nil || rec.LastError != "" || rec.Payload == nil {
		t.Fatalf("outbound nullable fields wrong: %+v", rec)
	}
	rec2 := NewOutbound(OutboundDraft{TaskID: "t2", MaxAttempts: 3, ActionType: OutboundSendCmd})
	if rec2.MaxAttempts != 3 {
		t.Fatalf("explicit maxAttempts lost: %d", rec2.MaxAttempts)
	}
}

func TestCloneAnyIsolation(t *testing.T) {
	orig := map[string]any{
		"a": 1,
		"b": map[string]any{"c": []any{"x", map[string]any{"d": true}}},
		"s": []string{"k1", "k2"},
	}
	cp := CloneMap(orig)
	cp["a"] = 99
	cp["b"].(map[string]any)["c"].([]any)[1].(map[string]any)["d"] = false
	cp["s"].([]string)[0] = "changed"
	if orig["a"].(int) != 1 {
		t.Fatal("shallow: top-level int mutated")
	}
	if orig["b"].(map[string]any)["c"].([]any)[1].(map[string]any)["d"] != true {
		t.Fatal("nested map/slice not deep cloned")
	}
	if orig["s"].([]string)[0] != "k1" {
		t.Fatal("[]string not cloned")
	}
	if CloneMap(nil) != nil {
		t.Fatal("CloneMap(nil) should be nil")
	}
}
