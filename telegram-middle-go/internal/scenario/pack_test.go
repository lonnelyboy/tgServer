package scenario

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	scenariopacks "telegram-cs-go/scenario-packs"
)

const packDir = "../../scenario-packs/pix"

func TestLoadDirPixPack(t *testing.T) {
	p, err := LoadDir(packDir)
	if err != nil {
		t.Fatalf("LoadDir: %v", err)
	}
	if p.ID != "pix" || p.Version != "3.0.0" || p.Name == "" {
		t.Fatalf("meta wrong: id=%q version=%q name=%q", p.ID, p.Version, p.Name)
	}
	if p.Prompt == "" {
		t.Fatal("prompt should be loaded")
	}
	if p.TextPrompt == "" {
		t.Fatal("text prompt should be loaded")
	}
	if p.SerialPrompt == "" {
		t.Fatal("serial prompt should be loaded")
	}
	if p.Templates["ask_order_number"] != "请提供正确的订单号" {
		t.Fatalf("template ask_order_number = %q", p.Templates["ask_order_number"])
	}
	f := p.Config.Features
	if !f.Trx || f.Query || f.AskOrder || f.PayoutReceipt || f.Rate || f.Fee || f.Channel || f.ProcessSelf {
		t.Fatalf("features default should be trx-only: %+v", f)
	}

	// quick
	q := p.Config.Quick
	if q.Commands.Trx != "/trx" || q.Commands.Query != "/query" || q.Commands.Cu != "/cu@OnepayBrNotifyBot" {
		t.Fatalf("commands wrong: %+v", q.Commands)
	}
	if !reflect.DeepEqual(q.VipKeywords, []string{"vip"}) {
		t.Fatalf("vip keywords = %v", q.VipKeywords)
	}
	if q.RateKeywords[0] != "下发汇率" || q.FeeKeywords[0] != "费率多少" {
		t.Fatalf("rate/fee keywords order wrong: %v / %v", q.RateKeywords, q.FeeKeywords)
	}
	if !reflect.DeepEqual(q.PayoutSuccessKeywords, []string{"提现/转账申请成功"}) ||
		!reflect.DeepEqual(q.PayoutFailureKeywords, []string{"提现/转账申请失败"}) {
		t.Fatalf("payout keywords wrong: %v / %v", q.PayoutSuccessKeywords, q.PayoutFailureKeywords)
	}
	if len(q.ChannelGroups) != 3 {
		t.Fatalf("channel groups = %d", len(q.ChannelGroups))
	}
	g0 := q.ChannelGroups[0]
	if g0.GroupKey != "channel_status" || g0.Priority != 10 || g0.Name == "" || len(g0.Keywords) == 0 || len(g0.Presets) == 0 {
		t.Fatalf("channel group[0] wrong: %+v", g0)
	}
	if g0.ActiveReply != g0.Presets[0] {
		t.Fatalf("active reply should default to first preset: %q vs %q", g0.ActiveReply, g0.Presets[0])
	}
	if q.ChannelGroups[1].Priority != 30 || q.ChannelGroups[2].Priority != 20 {
		t.Fatalf("priorities wrong: %d %d", q.ChannelGroups[1].Priority, q.ChannelGroups[2].Priority)
	}

	// orderNo / eid / replyParser
	if p.Config.OrderNo.MinLen != 8 || p.Config.OrderNo.MaxLen != 40 || len(p.Config.OrderNo.WhitelistPrefixes) != 4 {
		t.Fatalf("orderNo cfg wrong: %+v", p.Config.OrderNo)
	}
	if p.Config.Eid.Length != 32 || p.Config.Eid.NoJoinIfFirstLineGte != 30 || p.Config.Eid.MaxLines != 3 {
		t.Fatalf("eid cfg wrong: %+v", p.Config.Eid)
	}
	rp := p.Config.ReplyParser
	if len(rp.NotFoundKeywords) == 0 || rp.NotFoundKeywords[0] != "未找到" || rp.FieldLabels.Status != "订单状态" {
		t.Fatalf("replyParser cfg wrong: %+v", rp)
	}
	if !reflect.DeepEqual(rp.FieldLabels.Merchant, []string{"商户单号", "商户订单号"}) {
		t.Fatalf("field labels wrong: %v", rp.FieldLabels.Merchant)
	}
}

func TestLoadEmbeddedPackMatchesDisk(t *testing.T) {
	disk, err := LoadDir(packDir)
	if err != nil {
		t.Fatal(err)
	}
	emb, err := LoadFS(scenariopacks.FS, "pix")
	if err != nil {
		t.Fatalf("LoadFS: %v", err)
	}
	if emb.Dir != "pix" || emb.ID != disk.ID || emb.Version != disk.Version {
		t.Fatalf("embedded meta mismatch: %+v", emb)
	}
	if !reflect.DeepEqual(emb.Config, disk.Config) {
		t.Fatal("embedded config differs from disk pack")
	}
	if !reflect.DeepEqual(emb.Templates, disk.Templates) || emb.Prompt != disk.Prompt || emb.TextPrompt != disk.TextPrompt || emb.SerialPrompt != disk.SerialPrompt {
		t.Fatal("embedded templates/prompt differ from disk pack")
	}
	if !reflect.DeepEqual(emb.DecisionTable, disk.DecisionTable) || emb.DecisionTable == nil {
		t.Fatal("embedded decision table differs from disk pack")
	}
}

func TestLoadDecisionTablePix(t *testing.T) {
	p, err := LoadDir(packDir)
	if err != nil {
		t.Fatal(err)
	}
	tbl := p.DecisionTable
	if tbl == nil {
		t.Fatal("decision table should be loaded")
	}
	if tbl.Version != 3 || tbl.Name != "opsbot-decision-table-pix" {
		t.Fatalf("meta wrong: version=%d name=%q", tbl.Version, tbl.Name)
	}
	if len(tbl.Rules) != 29 {
		t.Fatalf("rules = %d, want 29", len(tbl.Rules))
	}
	if tbl.Default.Action != "HUMAN" || tbl.Default.Reason != "no_rule_matched" {
		t.Fatalf("default wrong: %+v", tbl.Default)
	}
	if tbl.Templates["ask_order_number"] != "请提供正确的订单号" || tbl.Templates["bank_flow"] != "{bank_flow}" {
		t.Fatalf("templates wrong: %+v", tbl.Templates)
	}
	byID := map[string]coreDecisionRuleView{}
	for _, r := range tbl.Rules {
		v := coreDecisionRuleView{Action: r.Action, Reply: r.Reply}
		if r.Branch != nil {
			v.HasBranch = true
			v.If, v.Then, v.Else = r.Branch.If, r.Branch.Then, r.Branch.Else
		}
		byID[r.ID] = v
	}
	r01, ok := byID["R01"]
	if !ok || r01.Action != "ASK_ORDER_NO" || r01.Reply != "ask_order_number" || r01.HasBranch {
		t.Fatalf("R01 wrong: %+v", r01)
	}
	r03, ok := byID["R03"]
	if !ok || !r03.HasBranch || r03.If != "cfg.reply_bot_abnormal_enabled" || r03.Then != "REPLY" || r03.Else != "HUMAN" || r03.Action != "" {
		t.Fatalf("R03 branch wrong: %+v", r03)
	}
	// 裁决表 templates 与 templates.yaml 组合覆盖所有规则 reply key
	for _, r := range tbl.Rules {
		if r.Reply == "" {
			continue
		}
		_, a := tbl.Templates[r.Reply]
		_, b := p.Templates[r.Reply]
		if !a && !b {
			t.Fatalf("规则 %s 引用了不存在的模板 %s", r.ID, r.Reply)
		}
	}
}

// coreDecisionRuleView 测试辅助视图（避免直接引用 core 内部字段布局）。
type coreDecisionRuleView struct {
	Action, If, Then, Else, Reply string
	HasBranch                     bool
}

func TestLoadMissingPack(t *testing.T) {
	if _, err := LoadDir(filepath.Join(t.TempDir(), "nope")); err == nil {
		t.Fatal("missing dir should error")
	}
	if _, err := LoadFS(scenariopacks.FS, "nope"); err == nil {
		t.Fatal("missing embedded pack should error")
	}
	// 缺少 config.json 的目录
	empty := t.TempDir()
	if err := os.WriteFile(filepath.Join(empty, "pack.yaml"), []byte("id: x\nname: x\nversion: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadDir(empty); err == nil {
		t.Fatal("pack without config.json should error")
	}
}

func TestDefaultSettingsFromPack(t *testing.T) {
	p, err := LoadDir(packDir)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC)
	s := DefaultSettings(p, now)
	if s.Version != 1 || s.UpdatedBy != "seed" || !s.UpdatedAt.Equal(now) {
		t.Fatalf("meta wrong: %+v", s)
	}
	n := s.Rates["NORMAL"]
	if n.Rate != 5.605 || n.Mode != "BOT" || n.UpdatedBy != "seed" {
		t.Fatalf("NORMAL rate wrong: %+v", n)
	}
	v := s.Rates["VIP"]
	if v.Rate != 5.603 || v.Mode != "MANUAL" {
		t.Fatalf("VIP rate wrong: %+v", v)
	}
	if s.Fees["NORMAL"].CollectPct != 3.2 || s.Fees["NORMAL"].PayoutPct != 1.0 ||
		s.Fees["VIP"].CollectPct != 3.0 || s.Fees["VIP"].PayoutPct != 1.0 {
		t.Fatalf("fees wrong: %+v", s.Fees)
	}
	if len(s.VipGroups) != 0 {
		t.Fatalf("vip groups should start empty: %v", s.VipGroups)
	}
	if len(s.KeywordGroups) != 3 {
		t.Fatalf("keyword groups = %d", len(s.KeywordGroups))
	}
	g := s.KeywordGroups[0]
	if g.GroupKey != "channel_status" || !g.Enabled || g.Priority != 10 || g.ActiveReplyText != p.Config.Quick.ChannelGroups[0].ActiveReply {
		t.Fatalf("keyword group[0] wrong: %+v", g)
	}
	if len(g.Presets) != len(p.Config.Quick.ChannelGroups[0].Presets) || g.Presets[0].Text != p.Config.Quick.ChannelGroups[0].Presets[0] || g.Presets[0].Sort != 0 {
		t.Fatalf("presets wrong: %+v", g.Presets)
	}
	if len([]rune(g.Presets[0].Label)) > 24 {
		t.Fatalf("preset label should be sliced to 24 chars: %q", g.Presets[0].Label)
	}
	if s.Templates["refunded"] != "退了" {
		t.Fatalf("templates not copied: %q", s.Templates["refunded"])
	}
	// 副本隔离：改返回的 templates 不影响场景包
	s.Templates["refunded"] = "changed"
	if p.Templates["refunded"] != "退了" {
		t.Fatal("DefaultSettings must copy templates map")
	}
}
