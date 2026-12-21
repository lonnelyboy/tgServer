package domain

import "time"

// 配置侧数据结构（对应 TS src/repository/types.ts 的 SettingsStore 部分）。

type RateScope string

const (
	ScopeNormal RateScope = "NORMAL"
	ScopeVIP    RateScope = "VIP"
)

// AllScopes 固定顺序（NORMAL, VIP），用于遍历与校验。
var AllScopes = []RateScope{ScopeNormal, ScopeVIP}

type RateMode string

const (
	ModeManual RateMode = "MANUAL"
	ModeBot    RateMode = "BOT"
)

type RateSetting struct {
	Scope     RateScope `json:"scope"`
	Rate      float64   `json:"rate"`
	Mode      RateMode  `json:"mode"`
	UpdatedBy string    `json:"updatedBy"`
	UpdatedAt time.Time `json:"updatedAt"`
}

type FeeSetting struct {
	Scope      RateScope `json:"scope"`
	CollectPct float64   `json:"collectPct"`
	PayoutPct  float64   `json:"payoutPct"`
	UpdatedBy  string    `json:"updatedBy"`
	UpdatedAt  time.Time `json:"updatedAt"`
}

type KeywordPreset struct {
	Label string `json:"label"`
	Text  string `json:"text"`
	Sort  int    `json:"sort"`
}

type KeywordGroupSetting struct {
	GroupKey        string          `json:"groupKey"`
	Name            string          `json:"name"`
	Priority        int             `json:"priority"`
	Enabled         bool            `json:"enabled"`
	ActiveReplyText string          `json:"activeReplyText"`
	Keywords        []string        `json:"keywords"`
	Presets         []KeywordPreset `json:"presets"`
	UpdatedBy       string          `json:"updatedBy"`
	UpdatedAt       time.Time       `json:"updatedAt"`
}

// SettingsData 完整配置快照（内存缓存的最小单元）。
type SettingsData struct {
	Version       int                       `json:"version"`
	Rates         map[RateScope]RateSetting `json:"rates"`
	Fees          map[RateScope]FeeSetting  `json:"fees"`
	VipGroups     []int64                   `json:"vipGroups"`
	KeywordGroups []KeywordGroupSetting     `json:"keywordGroups"`
	Templates     map[string]string         `json:"templates"`
	UpdatedBy     string                    `json:"updatedBy"`
	UpdatedAt     time.Time                 `json:"updatedAt"`
}

type SettingsMeta struct {
	Version   int       `json:"version"`
	UpdatedBy string    `json:"updatedBy"`
	UpdatedAt time.Time `json:"updatedAt"`
}

type SettingsAuditEntry struct {
	ID        int64     `json:"id"`
	TenantID  string    `json:"tenantId"`
	Action    string    `json:"action"`
	Detail    any       `json:"detail"`
	Actor     string    `json:"actor"`
	CreatedAt time.Time `json:"createdAt"`
}

// CloneSettings 深拷贝配置快照（内存仓储返回副本，避免调用方改到存储）。
func CloneSettings(s SettingsData) SettingsData {
	out := s
	out.Rates = make(map[RateScope]RateSetting, len(s.Rates))
	for k, v := range s.Rates {
		out.Rates[k] = v
	}
	out.Fees = make(map[RateScope]FeeSetting, len(s.Fees))
	for k, v := range s.Fees {
		out.Fees[k] = v
	}
	out.VipGroups = append([]int64(nil), s.VipGroups...)
	if out.VipGroups == nil {
		out.VipGroups = []int64{}
	}
	out.KeywordGroups = make([]KeywordGroupSetting, len(s.KeywordGroups))
	for i, g := range s.KeywordGroups {
		out.KeywordGroups[i] = CloneKeywordGroup(g)
	}
	out.Templates = make(map[string]string, len(s.Templates))
	for k, v := range s.Templates {
		out.Templates[k] = v
	}
	return out
}

func CloneKeywordGroup(g KeywordGroupSetting) KeywordGroupSetting {
	out := g
	out.Keywords = append([]string(nil), g.Keywords...)
	if out.Keywords == nil {
		out.Keywords = []string{}
	}
	out.Presets = append([]KeywordPreset(nil), g.Presets...)
	if out.Presets == nil {
		out.Presets = []KeywordPreset{}
	}
	return out
}
