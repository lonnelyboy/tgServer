// 配置服务：读取/缓存汇率、费率、VIP 群、关键词组、话术模板、版本号；
// 提供校验后的写方法（写库 → 版本 +1 → 清缓存 → 广播）。
// 「点击生效」链路：写 PG → tg_settings_version.version + 1 → Redis PUBLISH settings:changed:{tenant}
// → 所有实例订阅后调用 Invalidate()；未收到广播时 TTL（默认 60s）兜底。
//
// 对应 TS src/services/settings.ts。
package service

import (
	"context"
	"math"
	"regexp"
	"strconv"
	"sync"
	"time"

	"telegram-cs-go/internal/core"
	"telegram-cs-go/internal/domain"
	"telegram-cs-go/internal/repo"
)

const (
	settingsDefaultTenant = "default"
	settingsDefaultActor  = "admin"
	settingsDefaultTTL    = 60 * time.Second
	// jsMaxSafeInteger JS Number.MAX_SAFE_INTEGER（Number.isSafeInteger 的上界）。
	jsMaxSafeInteger int64 = 9007199254740991
)

// 关键词组 key / 话术模板 key 校验规则（与 TS 正则一致）。
var (
	keywordGroupKeyRe = regexp.MustCompile(`^[a-z][a-z0-9_]{1,31}$`)
	templateKeyRe     = regexp.MustCompile(`^[a-z][a-z0-9_]{1,63}$`)
)

// settingsJSWhitespace 与 JS String.prototype.trim / 正则 \s 等价的空白字符集合。
const settingsJSWhitespace = `[\t\n\v\f\r \x{00A0}\x{1680}\x{2000}-\x{200A}\x{2028}\x{2029}\x{202F}\x{205F}\x{3000}\x{FEFF}]`

var settingsTrimRe = regexp.MustCompile(`^` + settingsJSWhitespace + `+|` + settingsJSWhitespace + `+$`)

// jsTrim 对应 JS 的 String.prototype.trim（包含 BOM/NBSP 等 Unicode 空白）。
func jsTrim(s string) string { return settingsTrimRe.ReplaceAllString(s, "") }

// truncateRunes 取前 n 个字符（对应 TS String.prototype.slice(0, n)；中文/BMP 字符与 UTF-16 码元一致）。
func truncateRunes(s string, n int) string {
	if n <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

// SettingsService 配置服务（对应 TS SettingsService）：内存缓存 + 版本号校验 + TTL 兜底。
type SettingsService struct {
	repo repo.Repository
	opts SettingsOptions

	mu       sync.Mutex
	cache    *domain.SettingsData
	loadedAt time.Time
}

// NewSettingsService 创建配置服务（对应 TS new SettingsService(repo, opts)）。
func NewSettingsService(r repo.Repository, opts *SettingsOptions) *SettingsService {
	var o SettingsOptions
	if opts != nil {
		o = *opts
	}
	return &SettingsService{repo: r, opts: o}
}

// TenantID 租户 id（未配置时为 "default"，对应 TS get tenantId）。
func (s *SettingsService) TenantID() string {
	if s.opts.TenantID == "" {
		return settingsDefaultTenant
	}
	return s.opts.TenantID
}

func (s *SettingsService) ttl() time.Duration {
	if s.opts.TTL == 0 {
		return settingsDefaultTTL
	}
	return s.opts.TTL
}

// now 当前时间（对应 TS now() 取当前毫秒时间戳）。
func (s *SettingsService) now() time.Time {
	if s.opts.Now != nil {
		return s.opts.Now()
	}
	return time.Now()
}

// nowStamp 写库用的时间戳：对应 TS new Date(now()).toISOString()（UTC + 毫秒精度）。
func (s *SettingsService) nowStamp() time.Time {
	return s.now().UTC().Truncate(time.Millisecond)
}

// actorOrDefault actor 为空串时按 "admin" 处理（对应 TS 默认参数 actor = 'admin'）。
func actorOrDefault(actor string) string {
	if actor == "" {
		return settingsDefaultActor
	}
	return actor
}

// Get 取当前配置快照：内存缓存 + 版本号校验 + TTL 兜底（对应 TS get(false)）。
// 返回深拷贝，避免调用方改到缓存。
func (s *SettingsService) Get(ctx context.Context) (domain.SettingsData, error) {
	return s.get(ctx, false)
}

// GetForce 强制从仓储重新加载配置（对应 TS get(true)）。
func (s *SettingsService) GetForce(ctx context.Context) (domain.SettingsData, error) {
	return s.get(ctx, true)
}

func (s *SettingsService) get(ctx context.Context, force bool) (domain.SettingsData, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.now()
	fresh := s.cache != nil && now.Sub(s.loadedAt) < s.ttl()
	if !force && fresh {
		meta, err := s.repo.GetSettingsMeta(ctx, s.TenantID())
		if err != nil {
			return domain.SettingsData{}, err
		}
		if meta.Version == s.cache.Version {
			return domain.CloneSettings(*s.cache), nil
		}
	}
	data, err := s.repo.LoadSettings(ctx, s.TenantID())
	if err != nil {
		return domain.SettingsData{}, err
	}
	s.cache = &data
	s.loadedAt = s.now()
	return domain.CloneSettings(data), nil
}

// Invalidate 收到 settings:changed 广播时调用：清空缓存。
func (s *SettingsService) Invalidate() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cache = nil
	s.loadedAt = time.Time{}
}

// commit 写后收尾：版本 +1 → 写审计 → 清缓存 → 广播 → 取最新元信息（version 以本次 +1 后的值为准）。
func (s *SettingsService) commit(ctx context.Context, actor, action string, detail any) (domain.SettingsMeta, error) {
	tenant := s.TenantID()
	version, err := s.repo.BumpSettingsVersion(ctx, tenant, actor)
	if err != nil {
		return domain.SettingsMeta{}, err
	}
	if err := s.repo.AppendAudit(ctx, tenant, action, detail, actor); err != nil {
		return domain.SettingsMeta{}, err
	}
	s.Invalidate()
	if s.opts.Bus != nil {
		if err := s.opts.Bus.PublishChanged(ctx, tenant); err != nil {
			return domain.SettingsMeta{}, err
		}
	}
	meta, err := s.repo.GetSettingsMeta(ctx, tenant)
	if err != nil {
		return domain.SettingsMeta{}, err
	}
	meta.Version = version
	return meta, nil
}

// ---------------- 校验 ----------------

func assertScope(scope domain.RateScope) error {
	if scope != domain.ScopeNormal && scope != domain.ScopeVIP {
		return settingsValidationErrorf("scope 必须是 NORMAL 或 VIP: %s", string(scope))
	}
	return nil
}

func assertRate(rate float64) error {
	if math.IsNaN(rate) || math.IsInf(rate, 0) || rate <= 0 || rate > 10000 {
		return settingsValidationErrorf("汇率必须是 (0, 10000] 之间的数字: %s", core.FormatRate(rate))
	}
	return nil
}

func assertPct(name string, v float64) error {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v >= 100 {
		return settingsValidationErrorf("%s 必须在 [0, 100) 之间: %s", name, core.FormatRate(v))
	}
	return nil
}

func assertMode(mode domain.RateMode) error {
	if mode != domain.ModeManual && mode != domain.ModeBot {
		return settingsValidationErrorf("mode 必须是 MANUAL 或 BOT: %s", string(mode))
	}
	return nil
}

// isSafeInteger 对应 JS Number.isSafeInteger（int64 已是整数，只需判范围）。
func isSafeInteger(id int64) bool {
	return id >= -jsMaxSafeInteger && id <= jsMaxSafeInteger
}

// ---------------- 写方法 ----------------

// SetRate 更新某类用户的汇率与汇率模式。
func (s *SettingsService) SetRate(ctx context.Context, scope domain.RateScope, rate float64, mode domain.RateMode, actor string) (domain.SettingsMeta, error) {
	actor = actorOrDefault(actor)
	if err := assertScope(scope); err != nil {
		return domain.SettingsMeta{}, err
	}
	if err := assertRate(rate); err != nil {
		return domain.SettingsMeta{}, err
	}
	if err := assertMode(mode); err != nil {
		return domain.SettingsMeta{}, err
	}
	err := s.repo.SaveRate(ctx, s.TenantID(), domain.RateSetting{
		Scope: scope, Rate: rate, Mode: mode, UpdatedBy: actor, UpdatedAt: s.nowStamp(),
	})
	if err != nil {
		return domain.SettingsMeta{}, err
	}
	return s.commit(ctx, actor, "rate.update", map[string]any{"scope": string(scope), "rate": rate, "mode": string(mode)})
}

// SetFee 更新某类用户的代收/代付费率。
func (s *SettingsService) SetFee(ctx context.Context, scope domain.RateScope, collectPct, payoutPct float64, actor string) (domain.SettingsMeta, error) {
	actor = actorOrDefault(actor)
	if err := assertScope(scope); err != nil {
		return domain.SettingsMeta{}, err
	}
	if err := assertPct("collectPct", collectPct); err != nil {
		return domain.SettingsMeta{}, err
	}
	if err := assertPct("payoutPct", payoutPct); err != nil {
		return domain.SettingsMeta{}, err
	}
	err := s.repo.SaveFee(ctx, s.TenantID(), domain.FeeSetting{
		Scope: scope, CollectPct: collectPct, PayoutPct: payoutPct, UpdatedBy: actor, UpdatedAt: s.nowStamp(),
	})
	if err != nil {
		return domain.SettingsMeta{}, err
	}
	return s.commit(ctx, actor, "fee.update", map[string]any{"scope": string(scope), "collectPct": collectPct, "payoutPct": payoutPct})
}

// AddVipGroups 新增 VIP 群（chat_id 列表）。
func (s *SettingsService) AddVipGroups(ctx context.Context, chatIDs []int64, actor string) (domain.SettingsMeta, error) {
	actor = actorOrDefault(actor)
	if len(chatIDs) == 0 {
		return domain.SettingsMeta{}, settingsValidationErrorf("chat_ids 不能为空")
	}
	for _, id := range chatIDs {
		if !isSafeInteger(id) {
			return domain.SettingsMeta{}, settingsValidationErrorf("chat_id 非法: %s", strconv.FormatInt(id, 10))
		}
	}
	ids := append([]int64(nil), chatIDs...)
	if err := s.repo.AddVipGroups(ctx, s.TenantID(), ids, actor); err != nil {
		return domain.SettingsMeta{}, err
	}
	return s.commit(ctx, actor, "vip.add", map[string]any{"chatIds": ids})
}

// RemoveVipGroup 移除 VIP 群。
func (s *SettingsService) RemoveVipGroup(ctx context.Context, chatID int64, actor string) (domain.SettingsMeta, error) {
	actor = actorOrDefault(actor)
	if !isSafeInteger(chatID) {
		return domain.SettingsMeta{}, settingsValidationErrorf("chat_id 非法: %s", strconv.FormatInt(chatID, 10))
	}
	if err := s.repo.RemoveVipGroup(ctx, s.TenantID(), chatID, actor); err != nil {
		return domain.SettingsMeta{}, err
	}
	return s.commit(ctx, actor, "vip.remove", map[string]any{"chatId": chatID})
}

// SaveKeywordGroup 整组保存：关键词列表 + 候选话术 + 生效话术 + 启用开关。
func (s *SettingsService) SaveKeywordGroup(ctx context.Context, input KeywordGroupInput, actor string) (domain.SettingsMeta, error) {
	actor = actorOrDefault(actor)
	groupKey := jsTrim(input.GroupKey)
	if !keywordGroupKeyRe.MatchString(groupKey) {
		return domain.SettingsMeta{}, settingsValidationErrorf("group_key 非法: %s", groupKey)
	}
	current, err := s.GetForce(ctx)
	if err != nil {
		return domain.SettingsMeta{}, err
	}
	var existing *domain.KeywordGroupSetting
	for i := range current.KeywordGroups {
		if current.KeywordGroups[i].GroupKey == groupKey {
			existing = &current.KeywordGroups[i]
			break
		}
	}
	if existing == nil && input.Name == nil {
		return domain.SettingsMeta{}, settingsValidationErrorf("未知关键词组: %s", groupKey)
	}

	// 关键词：trim → 跳过空 → 按归一化结果去重（保留首次出现的展示形态）
	seen := make(map[string]struct{}, len(input.Keywords))
	keywords := make([]string, 0, len(input.Keywords))
	for _, raw := range input.Keywords {
		k := jsTrim(raw)
		if k == "" {
			continue
		}
		n := core.NormalizeKeyword(k)
		if _, ok := seen[n]; ok {
			continue
		}
		seen[n] = struct{}{}
		keywords = append(keywords, k)
	}
	if len(keywords) == 0 {
		return domain.SettingsMeta{}, settingsValidationErrorf("关键词列表不能为空")
	}

	// 候选话术：未提供时沿用现有；label 缺省取 text 前 24 字符，sort 缺省取原数组下标；丢弃 trim 后为空者
	var srcPresets []KeywordPresetInput
	if input.Presets != nil {
		srcPresets = input.Presets
	} else if existing != nil {
		srcPresets = make([]KeywordPresetInput, 0, len(existing.Presets))
		for _, p := range existing.Presets {
			label := p.Label
			sort := p.Sort
			srcPresets = append(srcPresets, KeywordPresetInput{Label: &label, Text: p.Text, Sort: &sort})
		}
	}
	presets := make([]domain.KeywordPreset, 0, len(srcPresets))
	for i, p := range srcPresets {
		label := truncateRunes(p.Text, 24)
		if p.Label != nil {
			label = *p.Label
		}
		t := jsTrim(p.Text)
		if t == "" {
			continue
		}
		sort := i
		if p.Sort != nil {
			sort = *p.Sort
		}
		presets = append(presets, domain.KeywordPreset{Label: label, Text: t, Sort: sort})
	}

	activeReplyText := ""
	switch {
	case input.ActiveReplyText != nil:
		activeReplyText = *input.ActiveReplyText
	case existing != nil:
		activeReplyText = existing.ActiveReplyText
	case len(presets) > 0:
		activeReplyText = presets[0].Text
	}
	activeReplyText = jsTrim(activeReplyText)
	if activeReplyText == "" {
		return domain.SettingsMeta{}, settingsValidationErrorf("生效话术不能为空")
	}

	priority := 100
	if existing != nil {
		priority = existing.Priority
	}
	if input.Priority != nil {
		priority = *input.Priority
	}
	if priority < 0 || priority > 1000 {
		return domain.SettingsMeta{}, settingsValidationErrorf("priority 非法: %s", core.FormatRate(float64(priority)))
	}

	name := groupKey
	if existing != nil {
		name = existing.Name
	}
	if input.Name != nil {
		name = *input.Name
	}

	enabled := true
	if existing != nil {
		enabled = existing.Enabled
	}
	if input.Enabled != nil {
		enabled = *input.Enabled
	}

	group := domain.KeywordGroupSetting{
		GroupKey:        groupKey,
		Name:            name,
		Priority:        priority,
		Enabled:         enabled,
		ActiveReplyText: activeReplyText,
		Keywords:        keywords,
		Presets:         presets,
		UpdatedBy:       actor,
		UpdatedAt:       s.nowStamp(),
	}
	if err := s.repo.SaveKeywordGroup(ctx, s.TenantID(), group); err != nil {
		return domain.SettingsMeta{}, err
	}
	return s.commit(ctx, actor, "keyword_group.save", map[string]any{
		"groupKey": groupKey, "keywordsCount": len(keywords), "activeReplyText": activeReplyText,
	})
}

// ActivateReply 从候选话术/自定义话术中选定当前生效话术。
func (s *SettingsService) ActivateReply(ctx context.Context, groupKey, text, actor string) (domain.SettingsMeta, error) {
	actor = actorOrDefault(actor)
	t := jsTrim(text)
	if t == "" {
		return domain.SettingsMeta{}, settingsValidationErrorf("生效话术不能为空")
	}
	current, err := s.GetForce(ctx)
	if err != nil {
		return domain.SettingsMeta{}, err
	}
	idx := -1
	for i := range current.KeywordGroups {
		if current.KeywordGroups[i].GroupKey == groupKey {
			idx = i
			break
		}
	}
	if idx < 0 {
		return domain.SettingsMeta{}, settingsValidationErrorf("未知关键词组: %s", groupKey)
	}
	next := domain.CloneKeywordGroup(current.KeywordGroups[idx])
	next.ActiveReplyText = t
	next.UpdatedBy = actor
	next.UpdatedAt = s.nowStamp()
	if err := s.repo.SaveKeywordGroup(ctx, s.TenantID(), next); err != nil {
		return domain.SettingsMeta{}, err
	}
	return s.commit(ctx, actor, "keyword_group.activate", map[string]any{"groupKey": groupKey, "text": t})
}

// SetTemplate 更新话术模板（key 必须合法；内容不能为空白）。
func (s *SettingsService) SetTemplate(ctx context.Context, key, text, actor string) (domain.SettingsMeta, error) {
	actor = actorOrDefault(actor)
	k := jsTrim(key)
	if !templateKeyRe.MatchString(k) {
		return domain.SettingsMeta{}, settingsValidationErrorf("模板 key 非法: %s", k)
	}
	if jsTrim(text) == "" {
		return domain.SettingsMeta{}, settingsValidationErrorf("模板内容不能为空")
	}
	if err := s.repo.SaveTemplate(ctx, s.TenantID(), k, text, actor); err != nil {
		return domain.SettingsMeta{}, err
	}
	return s.commit(ctx, actor, "template.update", map[string]any{"key": k})
}
