package api

import (
	"net/http"

	"telegram-cs-go/internal/core"
)

func (s *Server) registerFeatureRoutes() {
	s.mux.HandleFunc("GET /v1/admin/features", s.handleAdminGetFeatures)
	s.mux.HandleFunc("PUT /v1/admin/features", s.handleAdminPutFeatures)
	s.registerDebounceRoutes()
	s.registerBotReplyTimeoutRoutes()
	s.registerOpsRolesRoutes()
}

func (s *Server) handleAdminGetFeatures(w http.ResponseWriter, r *http.Request) {
	if s.deps.Pack == nil {
		writeError(w, http.StatusInternalServerError, "internal", "场景包未加载")
		return
	}
	writeJSON(w, http.StatusOK, featuresView(s.deps.Pack.Features()))
}

func (s *Server) handleAdminPutFeatures(w http.ResponseWriter, r *http.Request) {
	if s.deps.Pack == nil {
		writeError(w, http.StatusInternalServerError, "internal", "场景包未加载")
		return
	}
	body, err := decodeJSONObject(r)
	if err != nil {
		s.writeDecodeError(w, err)
		return
	}
	patch := map[string]bool{}
	for _, id := range core.FeatureIDs {
		raw, ok := body[id]
		if !ok {
			continue
		}
		b, ok := raw.(bool)
		if !ok {
			writeError(w, http.StatusBadRequest, "validation", "功能开关必须是布尔值: "+id)
			return
		}
		patch[id] = b
	}
	if len(patch) == 0 {
		writeError(w, http.StatusBadRequest, "validation", "至少提供一个功能开关（trx/query/ask_order/…）")
		return
	}
	next := s.deps.Pack.Features()
	if ok, unknown := next.ApplyMap(patch); !ok {
		writeError(w, http.StatusBadRequest, "validation", "未知功能: "+unknown)
		return
	}
	persist := body["persist"] != false // 默认写回 config.json（有 PACK_DIR 时）
	if err := s.deps.Pack.SetFeatures(next, persist); err != nil {
		s.handleServiceError(w, err)
		return
	}
	if s.deps.Repo != nil {
		s.appendAdminAudit(r.Context(), "features.update", map[string]any{
			"patch":   patch,
			"persist": persist,
		}, s.adminActor(r, body))
	}
	writeJSON(w, http.StatusOK, featuresView(s.deps.Pack.Features()))
}

func featuresView(f core.FeatureFlags) map[string]any {
	m := f.Map()
	items := make([]map[string]any, 0, len(core.FeatureCatalog))
	for _, meta := range core.FeatureCatalog {
		items = append(items, map[string]any{
			"id":      meta.ID,
			"name":    meta.Name,
			"desc":    meta.Desc,
			"enabled": m[meta.ID],
		})
	}
	return map[string]any{
		"features": m,
		"items":    items,
	}
}
