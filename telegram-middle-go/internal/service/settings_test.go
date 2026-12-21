package service

import (
	"context"
	"errors"
	"math"
	"reflect"
	"sync"
	"testing"
	"time"

	"telegram-cs-go/internal/domain"
	"telegram-cs-go/internal/repo"
	"telegram-cs-go/internal/scenario"
)

// 对应 TS tests/settings.test.ts（makeHarness + SettingsService 场景）。
// 顶层标识符统一带 settingsTest 前缀，避免与同包其它测试文件冲突。

var settingsTestPack = mustLoadSettingsTestPack()

func mustLoadSettingsTestPack() *scenario.ScenarioPack {
	p, err := scenario.LoadDir("../../scenario-packs/pix")
	if err != nil {
		panic(err)
	}
	return p
}

type settingsTestClock struct{ t time.Time }

func (c *settingsTestClock) now() time.Time          { return c.t }
func (c *settingsTestClock) advance(d time.Duration) { c.t = c.t.Add(d) }

type settingsTestHarness struct {
	pack     *scenario.ScenarioPack
	repo     *repo.MemoryRepository
	settings *SettingsService
	clock    *settingsTestClock
}

func newSettingsTestHarness() *settingsTestHarness {
	clk := &settingsTestClock{t: time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC)}
	r := repo.NewMemory(settingsTestPack, &repo.MemoryOptions{Now: clk.now})
	s := NewSettingsService(r, &SettingsOptions{Now: clk.now})
	return &settingsTestHarness{pack: settingsTestPack, repo: r, settings: s, clock: clk}
}

// settingsTestBus 记录广播的 tenantId（对应 TS 测试里的 SettingsBus）。
type settingsTestBus struct{ published []string }

func (b *settingsTestBus) PublishChanged(_ context.Context, tenantID string) error {
	b.published = append(b.published, tenantID)
	return nil
}

// settingsTestCountingRepo 统计仓储调用次数（验证缓存/强制刷新行为）。
type settingsTestCountingRepo struct {
	repo.Repository
	loads int
	metas int
}

func (r *settingsTestCountingRepo) LoadSettings(ctx context.Context, tenantID string) (domain.SettingsData, error) {
	r.loads++
	return r.Repository.LoadSettings(ctx, tenantID)
}

func (r *settingsTestCountingRepo) GetSettingsMeta(ctx context.Context, tenantID string) (domain.SettingsMeta, error) {
	r.metas++
	return r.Repository.GetSettingsMeta(ctx, tenantID)
}

func settingsTestCtx() context.Context { return context.Background() }

func settingsTestMustGet(t *testing.T, s *SettingsService) domain.SettingsData {
	t.Helper()
	data, err := s.Get(settingsTestCtx())
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	return data
}

func settingsTestMustMeta(t *testing.T, meta domain.SettingsMeta, err error) domain.SettingsMeta {
	t.Helper()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	return meta
}

func settingsTestWantValidationError(t *testing.T, err error, wantMsg string) {
	t.Helper()
	if err == nil {
		t.Fatalf("want validation error %q, got nil", wantMsg)
	}
	var ve *SettingsValidationError
	if !errors.As(err, &ve) {
		t.Fatalf("want *SettingsValidationError, got %T: %v", err, err)
	}
	if ve.Error() != wantMsg {
		t.Fatalf("error message = %q, want %q", ve.Error(), wantMsg)
	}
}

func settingsTestFindGroup(data domain.SettingsData, groupKey string) *domain.KeywordGroupSetting {
	for i := range data.KeywordGroups {
		if data.KeywordGroups[i].GroupKey == groupKey {
			return &data.KeywordGroups[i]
		}
	}
	return nil
}

// ---------------- 测试 ----------------

// 默认配置来自场景包
func TestSettingsDefaultsFromPack(t *testing.T) {
	h := newSettingsTestHarness()
	s, err := h.settings.Get(settingsTestCtx())
	if err != nil {
		t.Fatal(err)
	}
	if s.Version != 1 {
		t.Fatalf("version = %d, want 1", s.Version)
	}
	if s.Rates[domain.ScopeNormal].Rate != 5.605 || s.Rates[domain.ScopeNormal].Mode != domain.ModeBot {
		t.Fatalf("NORMAL rate wrong: %+v", s.Rates[domain.ScopeNormal])
	}
	if s.Rates[domain.ScopeVIP].Mode != domain.ModeManual {
		t.Fatalf("VIP mode = %q, want MANUAL", s.Rates[domain.ScopeVIP].Mode)
	}
	if s.Fees[domain.ScopeNormal].CollectPct != 3.2 || s.Fees[domain.ScopeNormal].PayoutPct != 1 {
		t.Fatalf("NORMAL fee wrong: %+v", s.Fees[domain.ScopeNormal])
	}
	if s.Fees[domain.ScopeVIP].CollectPct != 3 {
		t.Fatalf("VIP collectPct = %v, want 3", s.Fees[domain.ScopeVIP].CollectPct)
	}
	if len(s.KeywordGroups) != 3 {
		t.Fatalf("keywordGroups len = %d, want 3", len(s.KeywordGroups))
	}
	if s.VipGroups == nil || len(s.VipGroups) != 0 {
		t.Fatalf("vipGroups = %#v, want empty", s.VipGroups)
	}
	if v, ok := s.Templates["payout_success_prompt"]; !ok || v == "" {
		t.Fatalf("templates[payout_success_prompt] missing: %q", v)
	}
}

// setRate：版本 +1、清缓存、广播、写审计
func TestSettingsSetRateVersionCacheBusAudit(t *testing.T) {
	h := newSettingsTestHarness()
	bus := &settingsTestBus{}
	settings := NewSettingsService(h.repo, &SettingsOptions{Bus: bus, Now: h.clock.now})
	ctx := settingsTestCtx()
	if _, err := settings.Get(ctx); err != nil {
		t.Fatal(err)
	}
	meta, err := settings.SetRate(ctx, domain.ScopeNormal, 5.61, domain.ModeManual, "ops")
	if err != nil {
		t.Fatal(err)
	}
	if meta.Version != 2 {
		t.Fatalf("meta.version = %d, want 2", meta.Version)
	}
	if meta.UpdatedBy != "ops" {
		t.Fatalf("meta.updatedBy = %q, want ops", meta.UpdatedBy)
	}
	if !meta.UpdatedAt.Equal(h.clock.t) {
		t.Fatalf("meta.updatedAt = %v, want %v", meta.UpdatedAt, h.clock.t)
	}
	if !reflect.DeepEqual(bus.published, []string{"default"}) {
		t.Fatalf("published = %v, want [default]", bus.published)
	}
	after, err := settings.Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if after.Rates[domain.ScopeNormal].Rate != 5.61 || after.Rates[domain.ScopeNormal].Mode != domain.ModeManual {
		t.Fatalf("rate after set wrong: %+v", after.Rates[domain.ScopeNormal])
	}
	if after.Version != 2 {
		t.Fatalf("snapshot version = %d, want 2", after.Version)
	}
	// 写库行上的 updatedBy / updatedAt（TS new Date(now()).toISOString()）
	if after.Rates[domain.ScopeNormal].UpdatedBy != "ops" || !after.Rates[domain.ScopeNormal].UpdatedAt.Equal(h.clock.t) {
		t.Fatalf("saved rate meta wrong: %+v", after.Rates[domain.ScopeNormal])
	}
	audit, err := h.repo.ListAudit(ctx, "default", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(audit) != 1 || audit[0].Action != "rate.update" || audit[0].Actor != "ops" {
		t.Fatalf("audit wrong: %+v", audit)
	}
	detail, ok := audit[0].Detail.(map[string]any)
	if !ok {
		t.Fatalf("audit detail type = %T", audit[0].Detail)
	}
	if detail["scope"] != "NORMAL" || detail["rate"] != 5.61 || detail["mode"] != "MANUAL" {
		t.Fatalf("audit detail wrong: %#v", detail)
	}
}

// setRate / setFee 校验
func TestSettingsSetRateAndFeeValidation(t *testing.T) {
	h := newSettingsTestHarness()
	ctx := settingsTestCtx()

	_, err := h.settings.SetRate(ctx, domain.RateScope("BAD"), 5.6, domain.ModeManual, "")
	settingsTestWantValidationError(t, err, "scope 必须是 NORMAL 或 VIP: BAD")

	_, err = h.settings.SetRate(ctx, domain.ScopeNormal, math.NaN(), domain.ModeManual, "")
	settingsTestWantValidationError(t, err, "汇率必须是 (0, 10000] 之间的数字: NaN")

	_, err = h.settings.SetRate(ctx, domain.ScopeNormal, 0, domain.ModeManual, "")
	settingsTestWantValidationError(t, err, "汇率必须是 (0, 10000] 之间的数字: 0")

	_, err = h.settings.SetRate(ctx, domain.ScopeNormal, math.Inf(1), domain.ModeManual, "")
	settingsTestWantValidationError(t, err, "汇率必须是 (0, 10000] 之间的数字: Infinity")

	_, err = h.settings.SetRate(ctx, domain.ScopeNormal, 10000.5, domain.ModeManual, "")
	settingsTestWantValidationError(t, err, "汇率必须是 (0, 10000] 之间的数字: 10000.5")

	_, err = h.settings.SetRate(ctx, domain.ScopeNormal, 5.6, domain.RateMode("AUTO"), "")
	settingsTestWantValidationError(t, err, "mode 必须是 MANUAL 或 BOT: AUTO")

	_, err = h.settings.SetFee(ctx, domain.ScopeVIP, -1, 1, "")
	settingsTestWantValidationError(t, err, "collectPct 必须在 [0, 100) 之间: -1")

	_, err = h.settings.SetFee(ctx, domain.ScopeVIP, 3, 100, "")
	settingsTestWantValidationError(t, err, "payoutPct 必须在 [0, 100) 之间: 100")

	_, err = h.settings.SetFee(ctx, domain.ScopeVIP, math.NaN(), 1, "")
	settingsTestWantValidationError(t, err, "collectPct 必须在 [0, 100) 之间: NaN")

	_, err = h.settings.SetFee(ctx, domain.RateScope("BAD"), 1, 1, "")
	settingsTestWantValidationError(t, err, "scope 必须是 NORMAL 或 VIP: BAD")

	// 以上校验失败都不应改版本号 / 写库
	if s := settingsTestMustGet(t, h.settings); s.Version != 1 {
		t.Fatalf("version after failed validations = %d, want 1", s.Version)
	}

	m, metaErr := h.settings.SetFee(ctx, domain.ScopeVIP, 2.5, 0.8, "ops")
	meta := settingsTestMustMeta(t, m, metaErr)
	if meta.Version != 2 {
		t.Fatalf("meta.version = %d, want 2", meta.Version)
	}
	if meta.UpdatedBy != "ops" {
		t.Fatalf("meta.updatedBy = %q, want ops", meta.UpdatedBy)
	}
	s := settingsTestMustGet(t, h.settings)
	if s.Fees[domain.ScopeVIP].CollectPct != 2.5 || s.Fees[domain.ScopeVIP].PayoutPct != 0.8 {
		t.Fatalf("VIP fee wrong: %+v", s.Fees[domain.ScopeVIP])
	}
	audit, _ := h.repo.ListAudit(ctx, "default", 1)
	detail := audit[0].Detail.(map[string]any)
	if audit[0].Action != "fee.update" || detail["scope"] != "VIP" || detail["collectPct"] != 2.5 || detail["payoutPct"] != 0.8 {
		t.Fatalf("fee audit wrong: %+v %#v", audit[0], detail)
	}

	// 边界值：rate = 10000 合法；pct = 0 合法
	if _, err := h.settings.SetRate(ctx, domain.ScopeVIP, 10000, domain.ModeBot, ""); err != nil {
		t.Fatalf("rate 10000 should be valid: %v", err)
	}
	if _, err := h.settings.SetFee(ctx, domain.ScopeNormal, 0, 0, ""); err != nil {
		t.Fatalf("pct 0 should be valid: %v", err)
	}
}

// VIP 群增删
func TestSettingsVipGroupsAddRemove(t *testing.T) {
	h := newSettingsTestHarness()
	ctx := settingsTestCtx()

	if _, err := h.settings.AddVipGroups(ctx, []int64{11973, 20001, 11973}, ""); err != nil {
		t.Fatal(err)
	}
	s := settingsTestMustGet(t, h.settings)
	if !reflect.DeepEqual(s.VipGroups, []int64{11973, 20001}) {
		t.Fatalf("vipGroups = %v, want [11973 20001]", s.VipGroups)
	}
	audit, _ := h.repo.ListAudit(ctx, "default", 1)
	detail := audit[0].Detail.(map[string]any)
	if audit[0].Action != "vip.add" || audit[0].Actor != "admin" {
		t.Fatalf("vip.add audit wrong: %+v", audit[0])
	}
	if !reflect.DeepEqual(detail["chatIds"], []int64{11973, 20001, 11973}) {
		t.Fatalf("vip.add detail = %#v", detail)
	}

	if _, err := h.settings.RemoveVipGroup(ctx, 11973, ""); err != nil {
		t.Fatal(err)
	}
	s = settingsTestMustGet(t, h.settings)
	if !reflect.DeepEqual(s.VipGroups, []int64{20001}) {
		t.Fatalf("vipGroups after remove = %v, want [20001]", s.VipGroups)
	}
	audit, _ = h.repo.ListAudit(ctx, "default", 1)
	detail = audit[0].Detail.(map[string]any)
	if audit[0].Action != "vip.remove" || detail["chatId"] != int64(11973) {
		t.Fatalf("vip.remove audit wrong: %+v %#v", audit[0], detail)
	}

	_, err := h.settings.AddVipGroups(ctx, []int64{}, "")
	settingsTestWantValidationError(t, err, "chat_ids 不能为空")
	_, err = h.settings.AddVipGroups(ctx, nil, "")
	settingsTestWantValidationError(t, err, "chat_ids 不能为空")

	// TS 里的 1.5（非整数）在 Go 侧对应超出 JS 安全整数范围的 id
	_, err = h.settings.AddVipGroups(ctx, []int64{9007199254740992}, "")
	settingsTestWantValidationError(t, err, "chat_id 非法: 9007199254740992")
	_, err = h.settings.AddVipGroups(ctx, []int64{11973, -9007199254740992}, "")
	settingsTestWantValidationError(t, err, "chat_id 非法: -9007199254740992")
	_, err = h.settings.RemoveVipGroup(ctx, 9007199254740992, "")
	settingsTestWantValidationError(t, err, "chat_id 非法: 9007199254740992")

	// 校验失败不应改库 / 改版本
	s = settingsTestMustGet(t, h.settings)
	if !reflect.DeepEqual(s.VipGroups, []int64{20001}) || s.Version != 3 {
		t.Fatalf("state after failed validations wrong: vip=%v version=%d", s.VipGroups, s.Version)
	}
}

// 关键词组：整组保存（去重归一化）、激活话术、校验
func TestSettingsKeywordGroupSaveActivateValidate(t *testing.T) {
	h := newSettingsTestHarness()
	ctx := settingsTestCtx()

	m, metaErr := h.settings.SaveKeywordGroup(ctx, KeywordGroupInput{
		GroupKey:        "channel_stuck",
		Keywords:        []string{"卡单了", " 卡单了 ", "KAREN", "karen", "加急下"},
		Presets:         []KeywordPresetInput{{Text: "催促银行了"}, {Text: "好的马上处理"}},
		ActiveReplyText: domain.Ptr("好的马上处理"),
	}, "ops")
	meta := settingsTestMustMeta(t, m, metaErr)
	if meta.Version != 2 {
		t.Fatalf("meta.version = %d, want 2", meta.Version)
	}
	if meta.UpdatedBy != "ops" {
		t.Fatalf("meta.updatedBy = %q, want ops", meta.UpdatedBy)
	}
	g := settingsTestFindGroup(settingsTestMustGet(t, h.settings), "channel_stuck")
	if g == nil {
		t.Fatal("channel_stuck not found")
	}
	if !reflect.DeepEqual(g.Keywords, []string{"卡单了", "KAREN", "加急下"}) {
		t.Fatalf("keywords = %#v, want [卡单了 KAREN 加急下]", g.Keywords)
	}
	if g.ActiveReplyText != "好的马上处理" {
		t.Fatalf("activeReplyText = %q", g.ActiveReplyText)
	}
	if len(g.Presets) != 2 {
		t.Fatalf("presets len = %d, want 2", len(g.Presets))
	}
	wantPresets := []domain.KeywordPreset{
		{Label: "催促银行了", Text: "催促银行了", Sort: 0},
		{Label: "好的马上处理", Text: "好的马上处理", Sort: 1},
	}
	if !reflect.DeepEqual(g.Presets, wantPresets) {
		t.Fatalf("presets = %#v, want %#v", g.Presets, wantPresets)
	}
	// 未提供的字段沿用场景包默认值
	if g.Name != "卡单" || g.Priority != 30 || !g.Enabled {
		t.Fatalf("inherited fields wrong: name=%q priority=%d enabled=%v", g.Name, g.Priority, g.Enabled)
	}
	if g.UpdatedBy != "ops" || !g.UpdatedAt.Equal(h.clock.t) {
		t.Fatalf("group updated meta wrong: %q %v", g.UpdatedBy, g.UpdatedAt)
	}
	audit, _ := h.repo.ListAudit(ctx, "default", 1)
	detail := audit[0].Detail.(map[string]any)
	if audit[0].Action != "keyword_group.save" || detail["groupKey"] != "channel_stuck" || detail["keywordsCount"] != 3 || detail["activeReplyText"] != "好的马上处理" {
		t.Fatalf("keyword_group.save audit wrong: %+v %#v", audit[0], detail)
	}

	m2, metaErr := h.settings.ActivateReply(ctx, "channel_stuck", "催促银行了", "ops")
	meta2 := settingsTestMustMeta(t, m2, metaErr)
	if meta2.Version != 3 {
		t.Fatalf("meta2.version = %d, want 3", meta2.Version)
	}
	g = settingsTestFindGroup(settingsTestMustGet(t, h.settings), "channel_stuck")
	if g == nil || g.ActiveReplyText != "催促银行了" {
		t.Fatalf("activeReplyText after activate = %+v", g)
	}
	if g.Priority != 30 || !reflect.DeepEqual(g.Keywords, []string{"卡单了", "KAREN", "加急下"}) || len(g.Presets) != 2 {
		t.Fatalf("activate must preserve group fields: %+v", g)
	}
	audit, _ = h.repo.ListAudit(ctx, "default", 1)
	detail = audit[0].Detail.(map[string]any)
	if audit[0].Action != "keyword_group.activate" || detail["groupKey"] != "channel_stuck" || detail["text"] != "催促银行了" {
		t.Fatalf("keyword_group.activate audit wrong: %+v %#v", audit[0], detail)
	}

	_, err := h.settings.SaveKeywordGroup(ctx, KeywordGroupInput{GroupKey: "channel_stuck", Keywords: []string{}}, "")
	settingsTestWantValidationError(t, err, "关键词列表不能为空")

	_, err = h.settings.SaveKeywordGroup(ctx, KeywordGroupInput{GroupKey: "BAD KEY", Keywords: []string{"x"}}, "")
	settingsTestWantValidationError(t, err, "group_key 非法: BAD KEY")

	_, err = h.settings.SaveKeywordGroup(ctx, KeywordGroupInput{GroupKey: "no_such_group", Keywords: []string{"x"}}, "")
	settingsTestWantValidationError(t, err, "未知关键词组: no_such_group")

	_, err = h.settings.ActivateReply(ctx, "no_such_group", "x", "")
	settingsTestWantValidationError(t, err, "未知关键词组: no_such_group")

	_, err = h.settings.ActivateReply(ctx, "channel_stuck", "  ", "")
	settingsTestWantValidationError(t, err, "生效话术不能为空")

	// 校验失败不改版本
	if s := settingsTestMustGet(t, h.settings); s.Version != 3 {
		t.Fatalf("version after failed validations = %d, want 3", s.Version)
	}
}

// 关键词组：新建组的默认值、候选话术过滤/默认 label/sort、复用现有 presets、显式空 presets、priority 校验
func TestSettingsKeywordGroupDefaultsAndPresets(t *testing.T) {
	h := newSettingsTestHarness()
	ctx := settingsTestCtx()

	// 新组必须提供 name；未提供 presets/activeReplyText → 生效话术为空
	_, err := h.settings.SaveKeywordGroup(ctx, KeywordGroupInput{
		GroupKey: "new_group",
		Keywords: []string{"x"},
	}, "")
	settingsTestWantValidationError(t, err, "未知关键词组: new_group")

	_, err = h.settings.SaveKeywordGroup(ctx, KeywordGroupInput{
		GroupKey: "new_group",
		Name:     domain.Ptr("新组"),
		Keywords: []string{"x"},
	}, "")
	settingsTestWantValidationError(t, err, "生效话术不能为空")

	// group_key 首尾空白会被 trim
	m, metaErr := h.settings.SaveKeywordGroup(ctx, KeywordGroupInput{
		GroupKey: "  new_group  ",
		Name:     domain.Ptr("新组"),
		Keywords: []string{"  ", "关键词", "  关键词  ", "ＡＢＣ", "abc"},
		Presets: []KeywordPresetInput{
			{Text: "  第一话术  "},
			{Text: "   "},
			{Label: domain.Ptr("自定义标签"), Text: "第二话术", Sort: domain.Ptr(5)},
		},
	}, "")
	meta := settingsTestMustMeta(t, m, metaErr)
	if meta.Version != 2 || meta.UpdatedBy != "admin" {
		t.Fatalf("meta = %+v", meta)
	}
	g := settingsTestFindGroup(settingsTestMustGet(t, h.settings), "new_group")
	if g == nil {
		t.Fatal("new_group not saved")
	}
	// 全角 ＡＢＣ NFKC 归一化后与 abc 重复，保留首次出现的形态
	if !reflect.DeepEqual(g.Keywords, []string{"关键词", "ＡＢＣ"}) {
		t.Fatalf("keywords = %#v", g.Keywords)
	}
	if g.Name != "新组" || g.Priority != 100 || !g.Enabled {
		t.Fatalf("defaults wrong: name=%q priority=%d enabled=%v", g.Name, g.Priority, g.Enabled)
	}
	// label 缺省取原始 text 前 24 字符（未 trim）；空 text 被丢弃；sort 缺省取原数组下标（1 → 被过滤，剩余 0、2）
	wantPresets := []domain.KeywordPreset{
		{Label: "  第一话术  ", Text: "第一话术", Sort: 0},
		{Label: "自定义标签", Text: "第二话术", Sort: 5},
	}
	if !reflect.DeepEqual(g.Presets, wantPresets) {
		t.Fatalf("presets = %#v, want %#v", g.Presets, wantPresets)
	}
	if g.ActiveReplyText != "第一话术" {
		t.Fatalf("activeReplyText default = %q, want 第一话术", g.ActiveReplyText)
	}

	// 后续保存：Presets == nil 沿用现有 presets；keywords 重新提供；activeReplyText 沿用现有
	_, metaErr = h.settings.SaveKeywordGroup(ctx, KeywordGroupInput{
		GroupKey: "new_group",
		Keywords: []string{"新关键词"},
	}, "ops")
	settingsTestMustMeta(t, domain.SettingsMeta{}, metaErr)
	g = settingsTestFindGroup(settingsTestMustGet(t, h.settings), "new_group")
	if !reflect.DeepEqual(g.Presets, wantPresets) {
		t.Fatalf("presets should be reused when nil: %#v", g.Presets)
	}
	if g.ActiveReplyText != "第一话术" || g.Name != "新组" || g.Priority != 100 || !g.Enabled {
		t.Fatalf("existing fields should be kept: %+v", g)
	}
	if !reflect.DeepEqual(g.Keywords, []string{"新关键词"}) || g.UpdatedBy != "ops" {
		t.Fatalf("keywords/updatedBy wrong: %+v", g)
	}

	// 显式空切片 presets = 清空候选话术（activeReplyText 仍沿用现有）
	_, metaErr = h.settings.SaveKeywordGroup(ctx, KeywordGroupInput{
		GroupKey: "new_group",
		Keywords: []string{"新关键词"},
		Presets:  []KeywordPresetInput{},
	}, "")
	settingsTestMustMeta(t, domain.SettingsMeta{}, metaErr)
	g = settingsTestFindGroup(settingsTestMustGet(t, h.settings), "new_group")
	if g.Presets == nil || len(g.Presets) != 0 {
		t.Fatalf("explicit empty presets should clear: %#v", g.Presets)
	}
	if g.ActiveReplyText != "第一话术" {
		t.Fatalf("activeReplyText should stay: %q", g.ActiveReplyText)
	}

	// enabled=false / priority / name 显式覆盖；显式 activeReplyText 指针指向空串不回退
	m, metaErr = h.settings.SaveKeywordGroup(ctx, KeywordGroupInput{
		GroupKey:        "new_group",
		Name:            domain.Ptr(""),
		Priority:        domain.Ptr(1000),
		Enabled:         domain.Ptr(false),
		ActiveReplyText: domain.Ptr("  自选话术  "),
		Keywords:        []string{"k"},
	}, "")
	meta = settingsTestMustMeta(t, m, metaErr)
	if meta.Version != 5 {
		t.Fatalf("version = %d, want 5", meta.Version)
	}
	g = settingsTestFindGroup(settingsTestMustGet(t, h.settings), "new_group")
	if g.Name != "" || g.Priority != 1000 || g.Enabled || g.ActiveReplyText != "自选话术" {
		t.Fatalf("explicit overrides wrong: %+v", g)
	}

	_, err = h.settings.SaveKeywordGroup(ctx, KeywordGroupInput{
		GroupKey: "new_group", Priority: domain.Ptr(-1), Keywords: []string{"k"},
	}, "")
	settingsTestWantValidationError(t, err, "priority 非法: -1")
	_, err = h.settings.SaveKeywordGroup(ctx, KeywordGroupInput{
		GroupKey: "new_group", Priority: domain.Ptr(1001), Keywords: []string{"k"},
	}, "")
	settingsTestWantValidationError(t, err, "priority 非法: 1001")
	_, err = h.settings.SaveKeywordGroup(ctx, KeywordGroupInput{
		GroupKey: "new_group", ActiveReplyText: domain.Ptr("   "), Keywords: []string{"k"},
	}, "")
	settingsTestWantValidationError(t, err, "生效话术不能为空")
	// keywords 只有空白 → 归一化后为空列表
	_, err = h.settings.SaveKeywordGroup(ctx, KeywordGroupInput{
		GroupKey: "new_group", Keywords: []string{" ", "\t", ""},
	}, "")
	settingsTestWantValidationError(t, err, "关键词列表不能为空")

	// group_key 长度边界：2..32
	_, err = h.settings.SaveKeywordGroup(ctx, KeywordGroupInput{
		GroupKey: "a", Name: domain.Ptr("x"), Keywords: []string{"k"}, ActiveReplyText: domain.Ptr("t"),
	}, "")
	settingsTestWantValidationError(t, err, "group_key 非法: a")
	longKey := "a" + string(make([]byte, 0)) + "1234567890123456789012345678901" // 32 字符
	if len(longKey) != 32 {
		t.Fatalf("test key len = %d", len(longKey))
	}
	if _, err := h.settings.SaveKeywordGroup(ctx, KeywordGroupInput{
		GroupKey: longKey, Name: domain.Ptr("x"), Keywords: []string{"k"}, ActiveReplyText: domain.Ptr("t"),
	}, ""); err != nil {
		t.Fatalf("32-char group_key should be valid: %v", err)
	}
	tooLong := longKey + "2" // 33 字符
	_, err = h.settings.SaveKeywordGroup(ctx, KeywordGroupInput{
		GroupKey: tooLong, Name: domain.Ptr("x"), Keywords: []string{"k"}, ActiveReplyText: domain.Ptr("t"),
	}, "")
	settingsTestWantValidationError(t, err, "group_key 非法: "+tooLong)
}

// 话术模板读写与校验
func TestSettingsTemplateReadWriteValidate(t *testing.T) {
	h := newSettingsTestHarness()
	ctx := settingsTestCtx()

	m, metaErr := h.settings.SetTemplate(ctx, "payout_success_prompt", "请确认下发", "ops")
	meta := settingsTestMustMeta(t, m, metaErr)
	if meta.Version != 2 {
		t.Fatalf("meta.version = %d, want 2", meta.Version)
	}
	if meta.UpdatedBy != "ops" {
		t.Fatalf("meta.updatedBy = %q, want ops", meta.UpdatedBy)
	}
	s := settingsTestMustGet(t, h.settings)
	if s.Templates["payout_success_prompt"] != "请确认下发" {
		t.Fatalf("template = %q", s.Templates["payout_success_prompt"])
	}
	audit, _ := h.repo.ListAudit(ctx, "default", 1)
	detail := audit[0].Detail.(map[string]any)
	if audit[0].Action != "template.update" || detail["key"] != "payout_success_prompt" {
		t.Fatalf("template.update audit wrong: %+v %#v", audit[0], detail)
	}

	_, err := h.settings.SetTemplate(ctx, "Bad-Key", "x", "")
	settingsTestWantValidationError(t, err, "模板 key 非法: Bad-Key")
	_, err = h.settings.SetTemplate(ctx, "rate_reply", " ", "")
	settingsTestWantValidationError(t, err, "模板内容不能为空")
	_, err = h.settings.SetTemplate(ctx, "a", "x", "")
	settingsTestWantValidationError(t, err, "模板 key 非法: a")

	// key 会 trim；模板内容原样保存（不 trim）；actor 缺省为 admin
	_, metaErr = h.settings.SetTemplate(ctx, "  rate_reply  ", "  内容  ", "")
	settingsTestMustMeta(t, domain.SettingsMeta{}, metaErr)
	s = settingsTestMustGet(t, h.settings)
	if s.Templates["rate_reply"] != "  内容  " {
		t.Fatalf("template content should be kept as-is: %q", s.Templates["rate_reply"])
	}
	if s.UpdatedBy != "admin" {
		t.Fatalf("default actor updatedBy = %q, want admin", s.UpdatedBy)
	}

	// 模板 key 长度边界：2..64
	longKey := "k" + "12345678901234567890123456789012345678901234567890123456789012" // 63 字符
	if len(longKey) != 63 {
		t.Fatalf("test key len = %d", len(longKey))
	}
	maxKey := longKey + "9" // 64 字符：合法上界
	if len(maxKey) != 64 {
		t.Fatalf("test key len = %d", len(maxKey))
	}
	if _, err := h.settings.SetTemplate(ctx, maxKey, "x", ""); err != nil {
		t.Fatalf("64-char template key should be valid: %v", err)
	}
	tooLong := maxKey + "9" // 65 字符
	_, err = h.settings.SetTemplate(ctx, tooLong, "x", "")
	settingsTestWantValidationError(t, err, "模板 key 非法: "+tooLong)
}

// 版本号校验：其它实例改了配置，本实例在 TTL 内也能立刻看到
func TestSettingsVersionCheckAcrossInstances(t *testing.T) {
	h := newSettingsTestHarness()
	ctx := settingsTestCtx()

	before := settingsTestMustGet(t, h.settings)
	if before.Rates[domain.ScopeNormal].Rate != 5.605 {
		t.Fatalf("before rate = %v, want 5.605", before.Rates[domain.ScopeNormal].Rate)
	}
	// 模拟另一台实例直接写库 + 版本 +1（不通知本实例）
	if err := h.repo.SaveRate(ctx, "default", domain.RateSetting{
		Scope: domain.ScopeNormal, Rate: 5.7, Mode: domain.ModeManual, UpdatedBy: "other", UpdatedAt: h.clock.t,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.repo.BumpSettingsVersion(ctx, "default", "other"); err != nil {
		t.Fatal(err)
	}
	after := settingsTestMustGet(t, h.settings)
	if after.Rates[domain.ScopeNormal].Rate != 5.7 {
		t.Fatalf("after rate = %v, want 5.7", after.Rates[domain.ScopeNormal].Rate)
	}
	if after.Version != 2 {
		t.Fatalf("after version = %d, want 2", after.Version)
	}
}

// 缓存语义：TTL 内命中（只校验版本号）、过期重载、Invalidate 清缓存、GetForce 强制重载、返回深拷贝
func TestSettingsCacheTTLForceAndIsolation(t *testing.T) {
	clk := &settingsTestClock{t: time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC)}
	base := repo.NewMemory(settingsTestPack, &repo.MemoryOptions{Now: clk.now})
	cr := &settingsTestCountingRepo{Repository: base}
	s := NewSettingsService(cr, &SettingsOptions{Now: clk.now})
	ctx := settingsTestCtx()

	if s.TenantID() != "default" {
		t.Fatalf("TenantID = %q, want default", s.TenantID())
	}

	first := settingsTestMustGet(t, s)
	if cr.loads != 1 || cr.metas != 0 {
		t.Fatalf("first get: loads=%d metas=%d", cr.loads, cr.metas)
	}
	// 缓存命中：只查版本号，不重载
	second := settingsTestMustGet(t, s)
	if cr.loads != 1 || cr.metas != 1 {
		t.Fatalf("cached get: loads=%d metas=%d", cr.loads, cr.metas)
	}
	// 返回深拷贝：改调用方拿到的快照不影响缓存
	second.Rates[domain.ScopeNormal] = domain.RateSetting{}
	second.KeywordGroups[0].Keywords[0] = "mutated"
	second.Templates["payout_success_prompt"] = "mutated"
	third := settingsTestMustGet(t, s)
	if cr.loads != 1 {
		t.Fatalf("mutating returned data must not invalidate cache: loads=%d", cr.loads)
	}
	if third.Rates[domain.ScopeNormal].Rate != 5.605 || third.KeywordGroups[0].Keywords[0] == "mutated" || third.Templates["payout_success_prompt"] == "mutated" {
		t.Fatalf("cache was mutated through returned snapshot: %+v", third)
	}
	_ = first

	// TTL 到期（默认 60s）：即使版本号一致也重新加载
	clk.advance(59 * time.Second)
	settingsTestMustGet(t, s)
	if cr.loads != 1 {
		t.Fatalf("within TTL should stay cached: loads=%d", cr.loads)
	}
	clk.advance(time.Second)
	settingsTestMustGet(t, s)
	if cr.loads != 2 {
		t.Fatalf("after TTL should reload: loads=%d", cr.loads)
	}

	// Invalidate：立即清缓存
	s.Invalidate()
	settingsTestMustGet(t, s)
	if cr.loads != 3 {
		t.Fatalf("after Invalidate should reload: loads=%d", cr.loads)
	}

	// GetForce：不管缓存直接重载
	if _, err := s.GetForce(ctx); err != nil {
		t.Fatal(err)
	}
	if cr.loads != 4 {
		t.Fatalf("GetForce should reload: loads=%d", cr.loads)
	}

	// 自定义 TTL + 自定义 tenantId
	clk2 := &settingsTestClock{t: time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC)}
	base2 := repo.NewMemory(settingsTestPack, &repo.MemoryOptions{Now: clk2.now})
	cr2 := &settingsTestCountingRepo{Repository: base2}
	s2 := NewSettingsService(cr2, &SettingsOptions{Now: clk2.now, TTL: 10 * time.Second, TenantID: "tenant-a"})
	if s2.TenantID() != "tenant-a" {
		t.Fatalf("TenantID = %q, want tenant-a", s2.TenantID())
	}
	settingsTestMustGet(t, s2)
	clk2.advance(9 * time.Second)
	settingsTestMustGet(t, s2)
	if cr2.loads != 1 {
		t.Fatalf("within custom TTL should stay cached: loads=%d", cr2.loads)
	}
	clk2.advance(time.Second)
	settingsTestMustGet(t, s2)
	if cr2.loads != 2 {
		t.Fatalf("after custom TTL should reload: loads=%d", cr2.loads)
	}
}

// 并发访问安全（-race 下验证）；nil options 也能用默认值
func TestSettingsConcurrentAccessAndNilOptions(t *testing.T) {
	h := newSettingsTestHarness()
	if s := NewSettingsService(h.repo, nil); s.TenantID() != "default" {
		t.Fatalf("nil options TenantID = %q", s.TenantID())
	}

	var wg sync.WaitGroup
	errs := make(chan error, 64)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			ctx := settingsTestCtx()
			for j := 0; j < 8; j++ {
				if _, err := h.settings.Get(ctx); err != nil {
					errs <- err
					return
				}
				if _, err := h.settings.SetTemplate(ctx, "concurrent_tpl", "x", ""); err != nil {
					errs <- err
					return
				}
				if j%4 == 0 {
					h.settings.Invalidate()
				}
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent access error: %v", err)
	}
	if s := settingsTestMustGet(t, h.settings); s.Version != 1+8*8 {
		t.Fatalf("version = %d, want %d", s.Version, 1+8*8)
	}
}

// 仓储错误向上传播
func TestSettingsPropagatesRepoErrors(t *testing.T) {
	h := newSettingsTestHarness()
	ctx := settingsTestCtx()
	wantErr := errors.New("boom")
	failing := &settingsTestFailingRepo{Repository: h.repo, err: wantErr}
	s := NewSettingsService(failing, &SettingsOptions{Now: h.clock.now})

	if _, err := s.Get(ctx); !errors.Is(err, wantErr) {
		t.Fatalf("Get error = %v, want boom", err)
	}
	if _, err := s.SetTemplate(ctx, "rate_reply", "x", ""); !errors.Is(err, wantErr) {
		t.Fatalf("SetTemplate error = %v, want boom", err)
	}
}

type settingsTestFailingRepo struct {
	repo.Repository
	err error
}

func (r *settingsTestFailingRepo) LoadSettings(context.Context, string) (domain.SettingsData, error) {
	return domain.SettingsData{}, r.err
}

func (r *settingsTestFailingRepo) SaveTemplate(context.Context, string, string, string, string) error {
	return r.err
}
