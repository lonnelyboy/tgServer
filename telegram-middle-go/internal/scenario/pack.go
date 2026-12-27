// Package scenario 场景包加载器：把 scenario-packs/<id>/ 下的配置、模板、Prompt 读成强类型对象。
// 框架 core 不认识 PIX；只有 main 按 PACK / PACK_DIR 加载具体场景包。
//
// 加载来源可以是磁盘目录（PACK_DIR）或内嵌 FS（scenario-packs/embed.go）。
// 读取 pack.yaml / config.json / decision_table.yaml / templates.yaml / prompt。
package scenario

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"

	"telegram-cs-go/internal/core"
	"telegram-cs-go/internal/domain"
)

// ScenarioPackConfig 场景包解析后的配置（与 TS ScenarioPackConfig 对齐）。
type ScenarioPackConfig struct {
	Features            core.FeatureFlags
	DebounceSec         int
	BotReplyTimeoutSec  int
	QueryBots           []string
	SupportAccounts     []string
	SupportNickPrefixes []string
	OrderNo             core.OrderNoConfig
	Eid                 core.EidConfig
	ReplyParser         core.ReplyParserConfig
	Quick               core.QuickConfig
}

const (
	defaultDebounceSec        = 4
	maxDebounceSec            = 60
	defaultBotReplyTimeoutSec = 90
	minBotReplyTimeoutSec     = 1
	maxBotReplyTimeoutSec     = 600
)

// FeatureEnabled 查询场景功能开关（未知 id = false）。
func (p *ScenarioPack) FeatureEnabled(id string) bool {
	if p == nil {
		return false
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.Config.Features.Enabled(id)
}

// Features 返回当前功能开关快照。
func (p *ScenarioPack) Features() core.FeatureFlags {
	if p == nil {
		return core.FeatureFlags{}
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.Config.Features
}

func clampDebounceSec(sec int) int {
	if sec < 0 {
		return 0
	}
	if sec > maxDebounceSec {
		return maxDebounceSec
	}
	return sec
}

// DebounceSec 返回消息抖动秒数；未配置时默认 4。
func (p *ScenarioPack) DebounceSec() int {
	if p == nil {
		return defaultDebounceSec
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.Config.DebounceSec
}

// SetDebounceSec 运行时更新消息抖动秒数；persist=true 且 Dir 为磁盘目录时写回 config.json。
func (p *ScenarioPack) SetDebounceSec(sec int, persist bool) error {
	if p == nil {
		return fmt.Errorf("场景包为空")
	}
	p.mu.Lock()
	p.Config.DebounceSec = clampDebounceSec(sec)
	dir := p.Dir
	p.mu.Unlock()
	if !persist {
		return nil
	}
	return persistDebounceJSON(dir, p.DebounceSec())
}

func clampBotReplyTimeoutSec(sec int) int {
	if sec < minBotReplyTimeoutSec {
		return minBotReplyTimeoutSec
	}
	if sec > maxBotReplyTimeoutSec {
		return maxBotReplyTimeoutSec
	}
	return sec
}

// BotReplyTimeoutSec 返回等待查询机器人回包的秒数；未配置时默认 90。
func (p *ScenarioPack) BotReplyTimeoutSec() int {
	if p == nil {
		return defaultBotReplyTimeoutSec
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	if p.Config.BotReplyTimeoutSec <= 0 {
		return defaultBotReplyTimeoutSec
	}
	return p.Config.BotReplyTimeoutSec
}

// SetBotReplyTimeoutSec 运行时更新等待秒数；persist=true 且 Dir 为磁盘目录时写回 config.json。
func (p *ScenarioPack) SetBotReplyTimeoutSec(sec int, persist bool) error {
	if p == nil {
		return fmt.Errorf("场景包为空")
	}
	p.mu.Lock()
	p.Config.BotReplyTimeoutSec = clampBotReplyTimeoutSec(sec)
	dir := p.Dir
	p.mu.Unlock()
	if !persist {
		return nil
	}
	return persistBotReplyTimeoutJSON(dir, p.BotReplyTimeoutSec())
}

func defaultSupportNickPrefixes() []string {
	return []string{"支付运营TR-"}
}

func cleanNameList(in []string, stripAt bool) []string {
	out := make([]string, 0, len(in))
	seen := map[string]struct{}{}
	for _, raw := range in {
		item := strings.TrimSpace(raw)
		if stripAt {
			item = strings.TrimPrefix(item, "@")
		}
		if item == "" {
			continue
		}
		key := strings.ToLower(item)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, item)
	}
	return out
}

func cloneStrings(in []string) []string {
	out := make([]string, len(in))
	copy(out, in)
	return out
}

func parseSupportNickPrefixes(raw *[]string) []string {
	if raw == nil {
		return defaultSupportNickPrefixes()
	}
	return cleanNameList(*raw, false)
}

// QueryBots 返回全局查询机器人用户名。
func (p *ScenarioPack) QueryBots() []string {
	if p == nil {
		return []string{}
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	return cloneStrings(p.Config.QueryBots)
}

// SupportAccounts 返回全局运营客服用户名。
func (p *ScenarioPack) SupportAccounts() []string {
	if p == nil {
		return []string{}
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	return cloneStrings(p.Config.SupportAccounts)
}

// SupportNickPrefixes 返回全局运营客服昵称前缀。
func (p *ScenarioPack) SupportNickPrefixes() []string {
	if p == nil {
		return defaultSupportNickPrefixes()
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	return cloneStrings(p.Config.SupportNickPrefixes)
}

// SetOpsRoles 运行时更新查询机器人与运营客服名单。
func (p *ScenarioPack) SetOpsRoles(queryBots, supportAccounts, prefixes []string, persist bool) error {
	if p == nil {
		return fmt.Errorf("场景包为空")
	}
	p.mu.Lock()
	p.Config.QueryBots = cleanNameList(queryBots, true)
	p.Config.SupportAccounts = cleanNameList(supportAccounts, true)
	p.Config.SupportNickPrefixes = cleanNameList(prefixes, false)
	dir := p.Dir
	query := cloneStrings(p.Config.QueryBots)
	support := cloneStrings(p.Config.SupportAccounts)
	nicks := cloneStrings(p.Config.SupportNickPrefixes)
	p.mu.Unlock()
	if !persist {
		return nil
	}
	return persistOpsRolesJSON(dir, query, support, nicks)
}

func persistDebounceJSON(dir string, sec int) error {
	cfgPath := filepath.Join(dir, "config.json")
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("读取 %s: %w", cfgPath, err)
	}
	var root map[string]any
	if err := json.Unmarshal(raw, &root); err != nil {
		return fmt.Errorf("解析 %s: %w", cfgPath, err)
	}
	root["debounce_sec"] = sec
	out, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return err
	}
	out = append(out, '\n')
	if err := os.WriteFile(cfgPath, out, 0o644); err != nil {
		return fmt.Errorf("写入 %s: %w", cfgPath, err)
	}
	return nil
}

func persistBotReplyTimeoutJSON(dir string, sec int) error {
	cfgPath := filepath.Join(dir, "config.json")
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("读取 %s: %w", cfgPath, err)
	}
	var root map[string]any
	if err := json.Unmarshal(raw, &root); err != nil {
		return fmt.Errorf("解析 %s: %w", cfgPath, err)
	}
	root["bot_reply_timeout_sec"] = sec
	out, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return err
	}
	out = append(out, '\n')
	if err := os.WriteFile(cfgPath, out, 0o644); err != nil {
		return fmt.Errorf("写入 %s: %w", cfgPath, err)
	}
	return nil
}

func persistOpsRolesJSON(dir string, queryBots, supportAccounts, prefixes []string) error {
	cfgPath := filepath.Join(dir, "config.json")
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("读取 %s: %w", cfgPath, err)
	}
	var root map[string]any
	if err := json.Unmarshal(raw, &root); err != nil {
		return fmt.Errorf("解析 %s: %w", cfgPath, err)
	}
	root["query_bots"] = queryBots
	root["support_accounts"] = supportAccounts
	root["support_nick_prefixes"] = prefixes
	out, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return err
	}
	out = append(out, '\n')
	if err := os.WriteFile(cfgPath, out, 0o644); err != nil {
		return fmt.Errorf("写入 %s: %w", cfgPath, err)
	}
	return nil
}

// SetFeatures 运行时更新功能开关；persist=true 且 Dir 为磁盘目录时写回 config.json。
func (p *ScenarioPack) SetFeatures(next core.FeatureFlags, persist bool) error {
	if p == nil {
		return fmt.Errorf("场景包为空")
	}
	p.mu.Lock()
	p.Config.Features = next
	dir := p.Dir
	p.mu.Unlock()
	if !persist {
		return nil
	}
	return persistFeaturesJSON(dir, next)
}

// ScenarioPack 一个场景包（对应 TS ScenarioPack）。
type ScenarioPack struct {
	mu sync.RWMutex

	ID      string
	Name    string
	Version string
	Dir     string // 来源目录（磁盘路径或内嵌逻辑路径），仅作标识
	Config  ScenarioPackConfig
	// DecisionTable 裁决真值表（M1 接入后非 nil）。
	DecisionTable *core.DecisionTable
	Prompt        string
	TextPrompt    string
	SerialPrompt  string
	Templates     map[string]string
}

func persistFeaturesJSON(dir string, flags core.FeatureFlags) error {
	cfgPath := filepath.Join(dir, "config.json")
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		// 内嵌包 / 无磁盘配置：跳过持久化
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("读取 %s: %w", cfgPath, err)
	}
	var root map[string]any
	if err := json.Unmarshal(raw, &root); err != nil {
		return fmt.Errorf("解析 %s: %w", cfgPath, err)
	}
	root["features"] = flags.Map()
	out, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return err
	}
	out = append(out, '\n')
	if err := os.WriteFile(cfgPath, out, 0o644); err != nil {
		return fmt.Errorf("写入 %s: %w", cfgPath, err)
	}
	return nil
}

// LoadDir 从磁盘目录加载场景包。
func LoadDir(dir string) (*ScenarioPack, error) {
	p, err := load(os.DirFS(dir))
	if err != nil {
		return nil, err
	}
	p.Dir = dir
	return p, nil
}

// LoadFS 从 fs.FS 的 dir 子目录加载场景包（内嵌场景包用法：LoadFS(scenariopacks.FS, "pix")）。
func LoadFS(fsys fs.FS, dir string) (*ScenarioPack, error) {
	sub, err := fs.Sub(fsys, dir)
	if err != nil {
		return nil, fmt.Errorf("场景包目录 %q: %w", dir, err)
	}
	p, err := load(sub)
	if err != nil {
		return nil, err
	}
	p.Dir = dir
	return p, nil
}

type rawPackYAML struct {
	Name    string `yaml:"name"`
	ID      string `yaml:"id"`
	Version string `yaml:"version"`
	Entry   struct {
		Config        string `yaml:"config"`
		DecisionTable string `yaml:"decision_table"`
		Prompt        string `yaml:"prompt"`
		TextPrompt    string `yaml:"text_prompt"`
		SerialPrompt  string `yaml:"serial_prompt"`
		Templates     string `yaml:"templates"`
	} `yaml:"entry"`
}

type rawTextCfg struct {
	NotFoundKeywords     []string `json:"not_found_keywords"`
	IntermediateKeywords []string `json:"intermediate_keywords"`
	PayoutKeywords       []string `json:"payout_keywords"`
	CollectKeywords      []string `json:"collect_keywords"`
}

type rawChannelGroup struct {
	GroupKey    string   `json:"group_key"`
	Name        string   `json:"name"`
	Priority    *int     `json:"priority"`
	Keywords    []string `json:"keywords"`
	Presets     []string `json:"presets"`
	ActiveReply string   `json:"active_reply"`
}

type rawQuickCfg struct {
	Commands *struct {
		Trx   string `json:"trx"`
		Query string `json:"query"`
		Cu    string `json:"cu"`
	} `json:"commands"`
	VipKeywords           []string          `json:"vip_keywords"`
	RateKeywords          []string          `json:"rate_keywords"`
	FeeKeywords           []string          `json:"fee_keywords"`
	PayoutSuccessKeywords []string          `json:"payout_success_keywords"`
	PayoutFailureKeywords []string          `json:"payout_failure_keywords"`
	ChannelGroups         []rawChannelGroup `json:"channel_groups"`
}

type rawFeaturesCfg struct {
	Trx           *bool `json:"trx"`
	Query         *bool `json:"query"`
	AskOrder      *bool `json:"ask_order"`
	PayoutReceipt *bool `json:"payout_receipt"`
	Rate          *bool `json:"rate"`
	Fee           *bool `json:"fee"`
	Channel       *bool `json:"channel"`
	ProcessSelf   *bool `json:"process_self"`
}

type rawConfig struct {
	Features            *rawFeaturesCfg `json:"features"`
	DebounceSec         *int            `json:"debounce_sec"`
	BotReplyTimeoutSec  *int            `json:"bot_reply_timeout_sec"`
	QueryBots           []string        `json:"query_bots"`
	SupportAccounts     []string        `json:"support_accounts"`
	SupportNickPrefixes *[]string       `json:"support_nick_prefixes"`
	OrderNo             struct {
		WhitelistPrefixes []string `json:"whitelist_prefixes"`
		NumericRegex      string   `json:"numeric_regex"`
		MinLen            int      `json:"min_len"`
		MaxLen            int      `json:"max_len"`
		ExcludeRegex      []string `json:"exclude_regex"`
	} `json:"order_no"`
	Eid struct {
		Length               int `json:"length"`
		NoJoinIfFirstLineGte int `json:"no_join_if_first_line_gte"`
		MaxLines             int `json:"max_lines"`
		ConflictEditDistance int `json:"conflict_edit_distance"`
		MatchTolerance       int `json:"match_tolerance"`
	} `json:"eid"`
	Text  *rawTextCfg  `json:"text"`
	Quick *rawQuickCfg `json:"quick"`
}

func parseFeatures(raw *rawFeaturesCfg) core.FeatureFlags {
	// 未配置 → 只开 trx（与当前落地范围一致）
	if raw == nil {
		return core.FeaturesTrxOnly()
	}
	flag := func(p *bool) bool { return p != nil && *p }
	return core.FeatureFlags{
		Trx:           flag(raw.Trx),
		Query:         flag(raw.Query),
		AskOrder:      flag(raw.AskOrder),
		PayoutReceipt: flag(raw.PayoutReceipt),
		Rate:          flag(raw.Rate),
		Fee:           flag(raw.Fee),
		Channel:       flag(raw.Channel),
		ProcessSelf:   flag(raw.ProcessSelf),
	}
}

func parseDebounceSec(raw *int) int {
	if raw == nil {
		return defaultDebounceSec
	}
	return clampDebounceSec(*raw)
}

func parseBotReplyTimeoutSec(raw *int) int {
	if raw == nil || *raw <= 0 {
		return defaultBotReplyTimeoutSec
	}
	return clampBotReplyTimeoutSec(*raw)
}

func readFile(fsys fs.FS, name string) ([]byte, error) {
	b, err := fs.ReadFile(fsys, name)
	if err != nil {
		return nil, fmt.Errorf("读取场景包文件 %s: %w", name, err)
	}
	return b, nil
}

func firstNonEmpty(v, def string) string {
	if v != "" {
		return v
	}
	return def
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func defaultStrings(v, def []string) []string {
	if v == nil {
		return append([]string(nil), def...)
	}
	return v
}

func load(fsys fs.FS) (*ScenarioPack, error) {
	var meta rawPackYAML
	raw, err := readFile(fsys, "pack.yaml")
	if err != nil {
		return nil, err
	}
	if err := yaml.Unmarshal(raw, &meta); err != nil {
		return nil, fmt.Errorf("解析 pack.yaml: %w", err)
	}
	cfgFile := firstNonEmpty(meta.Entry.Config, "config.json")
	decisionFile := firstNonEmpty(meta.Entry.DecisionTable, "decision_table.yaml")
	promptFile := firstNonEmpty(meta.Entry.Prompt, "prompt/router_v2.txt")
	textPromptFile := firstNonEmpty(meta.Entry.TextPrompt, "prompt/text_intent.txt")
	serialPromptFile := firstNonEmpty(meta.Entry.SerialPrompt, "prompt/serial_read.txt")
	tplFile := firstNonEmpty(meta.Entry.Templates, "templates.yaml")

	var cfg rawConfig
	raw, err = readFile(fsys, cfgFile)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil, fmt.Errorf("解析 %s: %w", cfgFile, err)
	}

	var templates map[string]string
	raw, err = readFile(fsys, tplFile)
	if err != nil {
		return nil, err
	}
	if err := yaml.Unmarshal(raw, &templates); err != nil {
		return nil, fmt.Errorf("解析 %s: %w", tplFile, err)
	}
	if templates == nil {
		templates = map[string]string{}
	}

	raw, err = readFile(fsys, promptFile)
	if err != nil {
		return nil, err
	}
	prompt := string(raw)

	raw, err = readFile(fsys, textPromptFile)
	if err != nil {
		return nil, err
	}
	textPrompt := string(raw)

	raw, err = readFile(fsys, serialPromptFile)
	if err != nil {
		return nil, err
	}
	serialPrompt := string(raw)

	var decisionRaw any
	raw, err = readFile(fsys, decisionFile)
	if err != nil {
		return nil, err
	}
	if err := yaml.Unmarshal(raw, &decisionRaw); err != nil {
		return nil, fmt.Errorf("解析 %s: %w", decisionFile, err)
	}
	decisionTable, err := core.ParseDecisionTable(decisionRaw)
	if err != nil {
		return nil, fmt.Errorf("解析 %s: %w", decisionFile, err)
	}

	// ---- 归一化为强类型配置（默认值与 TS loadScenarioPack 一致） ----
	text := cfg.Text
	if text == nil {
		text = &rawTextCfg{}
	}
	quickRaw := cfg.Quick
	if quickRaw == nil {
		quickRaw = &rawQuickCfg{}
	}

	trx, query, cu := "/trx", "/query", "/cu"
	if quickRaw.Commands != nil {
		trx = firstNonEmpty(quickRaw.Commands.Trx, trx)
		query = firstNonEmpty(quickRaw.Commands.Query, query)
		cu = firstNonEmpty(quickRaw.Commands.Cu, cu)
	}
	quick := core.QuickConfig{
		Commands:              core.QuickCommands{Trx: trx, Query: query, Cu: cu},
		VipKeywords:           defaultStrings(quickRaw.VipKeywords, []string{"vip"}),
		RateKeywords:          defaultStrings(quickRaw.RateKeywords, []string{"汇率"}),
		FeeKeywords:           defaultStrings(quickRaw.FeeKeywords, []string{"费率"}),
		PayoutSuccessKeywords: defaultStrings(quickRaw.PayoutSuccessKeywords, []string{"提现/转账申请成功"}),
		PayoutFailureKeywords: defaultStrings(quickRaw.PayoutFailureKeywords, []string{"提现/转账申请失败"}),
		ChannelGroups:         make([]core.ChannelGroupConfig, 0, len(quickRaw.ChannelGroups)),
	}
	for _, g := range quickRaw.ChannelGroups {
		priority := 100
		if g.Priority != nil {
			priority = *g.Priority
		}
		presets := nonNil(g.Presets)
		active := g.ActiveReply
		if active == "" && len(presets) > 0 {
			active = presets[0]
		}
		quick.ChannelGroups = append(quick.ChannelGroups, core.ChannelGroupConfig{
			GroupKey:    g.GroupKey,
			Name:        firstNonEmpty(g.Name, g.GroupKey),
			Priority:    priority,
			Keywords:    nonNil(g.Keywords),
			Presets:     presets,
			ActiveReply: active,
		})
	}

	return &ScenarioPack{
		ID:      meta.ID,
		Name:    meta.Name,
		Version: meta.Version,
		Config: ScenarioPackConfig{
			Features:            parseFeatures(cfg.Features),
			DebounceSec:         parseDebounceSec(cfg.DebounceSec),
			BotReplyTimeoutSec:  parseBotReplyTimeoutSec(cfg.BotReplyTimeoutSec),
			QueryBots:           cleanNameList(cfg.QueryBots, true),
			SupportAccounts:     cleanNameList(cfg.SupportAccounts, true),
			SupportNickPrefixes: parseSupportNickPrefixes(cfg.SupportNickPrefixes),
			OrderNo: core.OrderNoConfig{
				WhitelistPrefixes: nonNil(cfg.OrderNo.WhitelistPrefixes),
				NumericRegex:      cfg.OrderNo.NumericRegex,
				MinLen:            cfg.OrderNo.MinLen,
				MaxLen:            cfg.OrderNo.MaxLen,
				ExcludeRegex:      nonNil(cfg.OrderNo.ExcludeRegex),
			},
			Eid: core.EidConfig{
				Length:               cfg.Eid.Length,
				NoJoinIfFirstLineGte: cfg.Eid.NoJoinIfFirstLineGte,
				MaxLines:             cfg.Eid.MaxLines,
				ConflictEditDistance: cfg.Eid.ConflictEditDistance,
				MatchTolerance:       cfg.Eid.MatchTolerance,
			},
			ReplyParser: core.ReplyParserConfig{
				NotFoundKeywords:     defaultStrings(text.NotFoundKeywords, []string{"未找到", "不存在", "找不到", "无记录", "未查询到", "查询不到", "查无此单"}),
				IntermediateKeywords: defaultStrings(text.IntermediateKeywords, []string{"请稍候", "获取失败"}),
				PayoutKeywords:       defaultStrings(text.PayoutKeywords, []string{"代付"}),
				CollectKeywords:      defaultStrings(text.CollectKeywords, []string{"代收"}),
				FieldLabels: core.ReplyFieldLabels{
					Merchant:      []string{"商户单号", "商户订单号"},
					BankFlow:      []string{"银行流水", "银行流水号"},
					Status:        "订单状态",
					OrderType:     "订单类型",
					FailureReason: "失败原因",
				},
			},
			Quick: quick,
		},
		Prompt:        prompt,
		TextPrompt:    textPrompt,
		SerialPrompt:  serialPrompt,
		Templates:     templates,
		DecisionTable: decisionTable,
	}, nil
}

// ---------------- 默认配置（内存仓储初始态 / PG 种子缺省对照） ----------------

// DefaultRates / DefaultFees 与 TS src/services/settings.ts 的 DEFAULT_RATES / DEFAULT_FEES 一致。
var DefaultRates = map[domain.RateScope]struct {
	Rate float64
	Mode domain.RateMode
}{
	domain.ScopeNormal: {Rate: 5.605, Mode: domain.ModeBot},
	domain.ScopeVIP:    {Rate: 5.603, Mode: domain.ModeManual},
}

var DefaultFees = map[domain.RateScope]struct {
	CollectPct float64
	PayoutPct  float64
}{
	domain.ScopeNormal: {CollectPct: 3.2, PayoutPct: 1.0},
	domain.ScopeVIP:    {CollectPct: 3.0, PayoutPct: 1.0},
}

// DefaultSettings 由场景包生成默认配置快照（对应 TS defaultSettingsFromPack）。
func DefaultSettings(pack *ScenarioPack, now time.Time) domain.SettingsData {
	rates := make(map[domain.RateScope]domain.RateSetting, len(domain.AllScopes))
	fees := make(map[domain.RateScope]domain.FeeSetting, len(domain.AllScopes))
	for _, scope := range domain.AllScopes {
		r := DefaultRates[scope]
		rates[scope] = domain.RateSetting{Scope: scope, Rate: r.Rate, Mode: r.Mode, UpdatedBy: "seed", UpdatedAt: now}
		f := DefaultFees[scope]
		fees[scope] = domain.FeeSetting{Scope: scope, CollectPct: f.CollectPct, PayoutPct: f.PayoutPct, UpdatedBy: "seed", UpdatedAt: now}
	}
	groups := make([]domain.KeywordGroupSetting, 0, len(pack.Config.Quick.ChannelGroups))
	for _, g := range pack.Config.Quick.ChannelGroups {
		presets := make([]domain.KeywordPreset, 0, len(g.Presets))
		for i, text := range g.Presets {
			presets = append(presets, domain.KeywordPreset{Label: sliceRunes(text, 24), Text: text, Sort: i})
		}
		groups = append(groups, domain.KeywordGroupSetting{
			GroupKey:        g.GroupKey,
			Name:            g.Name,
			Priority:        g.Priority,
			Enabled:         true,
			ActiveReplyText: g.ActiveReply,
			Keywords:        append([]string(nil), g.Keywords...),
			Presets:         presets,
			UpdatedBy:       "seed",
			UpdatedAt:       now,
		})
	}
	templates := make(map[string]string, len(pack.Templates))
	for k, v := range pack.Templates {
		templates[k] = v
	}
	return domain.SettingsData{
		Version:       1,
		Rates:         rates,
		Fees:          fees,
		VipGroups:     []int64{},
		KeywordGroups: groups,
		Templates:     templates,
		UpdatedBy:     "seed",
		UpdatedAt:     now,
	}
}

// sliceRunes 取前 n 个字符（对应 TS String.prototype.slice(0, n)；中文/BMP 字符与 UTF-16 码元一致）。
func sliceRunes(s string, n int) string {
	if n <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}
