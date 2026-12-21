// 管理 API：话术模板列表 GET /v1/admin/reply-templates（docs/05 §5.3）。
// 单条读取/修改沿用 admin.go 里的 GET/PUT /v1/admin/reply-templates/{key}。
package api

import (
	"net/http"
	"sort"

	"telegram-cs-go/internal/domain"
)

// GET /v1/admin/reply-templates → {templates:[{key, text, source:'db'|'pack', updated_at, updated_by}], version}。
//
// key 集合 = 场景包默认模板 ∪ 数据库覆盖；已被覆盖的 source='db'（text/updated_at/updated_by 取覆盖行），
// 其余 source='pack'（text 取场景包默认值）。
func (s *Server) handleAdminListTemplates(w http.ResponseWriter, r *http.Request) {
	if !s.adminReady(w) {
		return
	}
	ctx := r.Context()
	overrides, err := s.deps.Repo.ListTemplateOverrides(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	byKey := make(map[string]domain.TemplateOverride, len(overrides))
	for _, o := range overrides {
		byKey[o.Key] = o
	}
	packTemplates := map[string]string{}
	if s.deps.Pack != nil {
		packTemplates = s.deps.Pack.Templates
	}
	keys := make([]string, 0, len(packTemplates)+len(byKey))
	seen := make(map[string]struct{}, len(packTemplates)+len(byKey))
	for k := range packTemplates {
		keys = append(keys, k)
		seen[k] = struct{}{}
	}
	for k := range byKey {
		if _, ok := seen[k]; !ok {
			keys = append(keys, k)
			seen[k] = struct{}{}
		}
	}
	sort.Strings(keys)

	templates := make([]adminTemplateView, 0, len(keys))
	for _, k := range keys {
		if o, ok := byKey[k]; ok {
			templates = append(templates, adminTemplateView{
				Key:       k,
				Text:      o.Text,
				Source:    "db",
				UpdatedAt: isoTimeOrNil(o.UpdatedAt),
				UpdatedBy: o.UpdatedBy,
			})
			continue
		}
		templates = append(templates, adminTemplateView{Key: k, Text: packTemplates[k], Source: "pack"})
	}

	version := 0
	if s.deps.Settings != nil {
		if snap, err := s.deps.Settings.Get(ctx); err == nil {
			version = snap.Version
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"templates": templates, "version": version})
}
