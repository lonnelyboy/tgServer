// 对外 JSON 视图：把 domain 结构（time.Time 等）转换为与 TS 版 API 输出一致的形状（ISO 字符串时间）。
package api

import (
	"math"
	"strconv"
	"strings"
	"time"

	"telegram-cs-go/internal/core"
	"telegram-cs-go/internal/domain"
)

func isoTime(t time.Time) string { return domain.FormatISO(t) }

type metaView struct {
	Version   int    `json:"version"`
	UpdatedBy string `json:"updatedBy"`
	UpdatedAt string `json:"updatedAt"`
}

func metaViewOf(m domain.SettingsMeta) metaView {
	return metaView{Version: m.Version, UpdatedBy: m.UpdatedBy, UpdatedAt: isoTime(m.UpdatedAt)}
}

type rateView struct {
	Scope     string  `json:"scope"`
	Rate      float64 `json:"rate"`
	Mode      string  `json:"mode"`
	UpdatedBy string  `json:"updatedBy"`
	UpdatedAt string  `json:"updatedAt"`
}

func rateViewOf(r domain.RateSetting) rateView {
	return rateView{Scope: string(r.Scope), Rate: r.Rate, Mode: string(r.Mode), UpdatedBy: r.UpdatedBy, UpdatedAt: isoTime(r.UpdatedAt)}
}

func ratesMap(m map[domain.RateScope]domain.RateSetting) map[string]rateView {
	return map[string]rateView{
		string(domain.ScopeNormal): rateViewOf(m[domain.ScopeNormal]),
		string(domain.ScopeVIP):    rateViewOf(m[domain.ScopeVIP]),
	}
}

type feeView struct {
	Scope      string  `json:"scope"`
	CollectPct float64 `json:"collectPct"`
	PayoutPct  float64 `json:"payoutPct"`
	UpdatedBy  string  `json:"updatedBy"`
	UpdatedAt  string  `json:"updatedAt"`
}

func feeViewOf(f domain.FeeSetting) feeView {
	return feeView{Scope: string(f.Scope), CollectPct: f.CollectPct, PayoutPct: f.PayoutPct, UpdatedBy: f.UpdatedBy, UpdatedAt: isoTime(f.UpdatedAt)}
}

func feesMap(m map[domain.RateScope]domain.FeeSetting) map[string]feeView {
	return map[string]feeView{
		string(domain.ScopeNormal): feeViewOf(m[domain.ScopeNormal]),
		string(domain.ScopeVIP):    feeViewOf(m[domain.ScopeVIP]),
	}
}

type keywordPresetView struct {
	Label string `json:"label"`
	Text  string `json:"text"`
	Sort  int    `json:"sort"`
}

type keywordGroupView struct {
	GroupKey        string              `json:"groupKey"`
	Name            string              `json:"name"`
	Priority        int                 `json:"priority"`
	Enabled         bool                `json:"enabled"`
	ActiveReplyText string              `json:"activeReplyText"`
	Keywords        []string            `json:"keywords"`
	Presets         []keywordPresetView `json:"presets"`
	UpdatedBy       string              `json:"updatedBy"`
	UpdatedAt       string              `json:"updatedAt"`
}

func keywordGroupViewOf(g domain.KeywordGroupSetting) keywordGroupView {
	presets := make([]keywordPresetView, 0, len(g.Presets))
	for _, p := range g.Presets {
		presets = append(presets, keywordPresetView{Label: p.Label, Text: p.Text, Sort: p.Sort})
	}
	keywords := g.Keywords
	if keywords == nil {
		keywords = []string{}
	}
	return keywordGroupView{
		GroupKey:        g.GroupKey,
		Name:            g.Name,
		Priority:        g.Priority,
		Enabled:         g.Enabled,
		ActiveReplyText: g.ActiveReplyText,
		Keywords:        keywords,
		Presets:         presets,
		UpdatedBy:       g.UpdatedBy,
		UpdatedAt:       isoTime(g.UpdatedAt),
	}
}

func keywordGroupsViewOf(groups []domain.KeywordGroupSetting) []keywordGroupView {
	out := make([]keywordGroupView, 0, len(groups))
	for _, g := range groups {
		out = append(out, keywordGroupViewOf(g))
	}
	return out
}

func findKeywordGroup(s domain.SettingsData, key string) *domain.KeywordGroupSetting {
	for i := range s.KeywordGroups {
		if s.KeywordGroups[i].GroupKey == key {
			return &s.KeywordGroups[i]
		}
	}
	return nil
}

type auditView struct {
	ID        int64  `json:"id"`
	TenantID  string `json:"tenantId"`
	Action    string `json:"action"`
	Detail    any    `json:"detail"`
	Actor     string `json:"actor"`
	CreatedAt string `json:"createdAt"`
}

func auditViewOf(list []domain.SettingsAuditEntry) []auditView {
	out := make([]auditView, 0, len(list))
	for _, a := range list {
		out = append(out, auditView{ID: a.ID, TenantID: a.TenantID, Action: a.Action, Detail: a.Detail, Actor: a.Actor, CreatedAt: isoTime(a.CreatedAt)})
	}
	return out
}

type accountView struct {
	AccountID       string  `json:"accountId"`
	PhoneMasked     string  `json:"phoneMasked"`
	ProxyURL        string  `json:"proxyUrl"`
	MaxGroups       int     `json:"maxGroups"`
	Status          string  `json:"status"`
	FloodUntil      *string `json:"floodUntil"`
	LastHeartbeatAt *string `json:"lastHeartbeatAt"`
	TokenHash       string  `json:"tokenHash,omitempty"`
	LastEventAt     *string `json:"lastEventAt"`
}

func accountViewOf(a *domain.AccountRow) *accountView {
	if a == nil {
		return nil
	}
	return &accountView{
		AccountID:       a.AccountID,
		PhoneMasked:     a.PhoneMasked,
		ProxyURL:        a.ProxyURL,
		MaxGroups:       a.MaxGroups,
		Status:          string(a.Status),
		FloodUntil:      domain.FormatISONil(a.FloodUntil),
		LastHeartbeatAt: domain.FormatISONil(a.LastHeartbeatAt),
		TokenHash:       a.TokenHash,
		LastEventAt:     domain.FormatISONil(a.LastEventAt),
	}
}

// jsValueString 近似 TS 模板串里的 String(b[key])：缺失 → "undefined"，null → "null"，
// 字符串原样，数字按 JS Number→String，布尔 "true"/"false"。
func jsValueString(m map[string]any, key string) string {
	v, ok := m[key]
	if !ok {
		return "undefined"
	}
	return jsAnyString(v)
}

func jsAnyString(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case string:
		return x
	case bool:
		if x {
			return "true"
		}
		return "false"
	case float64:
		return core.FormatRate(x)
	case int:
		return strconv.Itoa(x)
	case int64:
		return strconv.FormatInt(x, 10)
	default:
		return ""
	}
}

// jsNumberFromString 近似 TS 的 Number(raw) → String(...)：非法 → "NaN"，Infinity → "Infinity"。
func jsNumberFromString(raw string) (float64, string) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, "0"
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return math.NaN(), "NaN"
	}
	return f, core.FormatRate(f)
}
