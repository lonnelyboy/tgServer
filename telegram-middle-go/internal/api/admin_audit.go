// 管理 API：审计分页 GET /v1/admin/audit（docs/05 §5.3）。
package api

import (
	"net/http"
	"strings"
)

// GET /v1/admin/audit?page=1&page_size=50&action= → {total, items:[{id, action, detail, actor, created_at}]}。
func (s *Server) handleAdminListAudit(w http.ResponseWriter, r *http.Request) {
	if !s.adminReady(w) {
		return
	}
	q := r.URL.Query()
	_, size, offset := parsePageParams(q, 50)
	action := strings.TrimSpace(q.Get("action"))
	rows, total, err := s.deps.Repo.ListAuditPage(r.Context(), s.adminTenant(), action, size, offset)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	items := make([]adminAuditView, 0, len(rows))
	for _, row := range rows {
		detail := row.Detail
		if detail == nil {
			detail = map[string]any{}
		}
		items = append(items, adminAuditView{ID: row.ID, Action: row.Action, Detail: detail, Actor: row.Actor, CreatedAt: isoTime(row.CreatedAt)})
	}
	writeJSON(w, http.StatusOK, map[string]any{"total": total, "items": items})
}
