// 管理 API：工单（docs/05 §5.3）：列表 / 标记已解决。
package api

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"telegram-cs-go/internal/domain"
	"telegram-cs-go/internal/repo"
)

// GET /v1/admin/tickets?resolved=false&chat_id=&reason=&page=1&page_size=20 → {total, items:[...]}。
// resolved 省略 = 全部。
func (s *Server) handleAdminListTickets(w http.ResponseWriter, r *http.Request) {
	if !s.adminReady(w) {
		return
	}
	q := r.URL.Query()
	_, size, offset := parsePageParams(q, 20)
	resolved, err := parseQueryBool(q, "resolved")
	if err != nil {
		writeError(w, http.StatusBadRequest, "validation", err.Error())
		return
	}
	chatID, err := parseQueryInt64(q, "chat_id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "validation", err.Error())
		return
	}
	filter := domain.TicketFilter{
		Resolved: resolved,
		ChatID:   chatID,
		Reason:   strings.TrimSpace(q.Get("reason")),
		Limit:    size,
		Offset:   offset,
	}
	rows, total, err := s.deps.Repo.ListTickets(r.Context(), filter)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	items := make([]adminTicketView, 0, len(rows))
	for _, row := range rows {
		items = append(items, adminTicketViewOf(row))
	}
	writeJSON(w, http.StatusOK, map[string]any{"total": total, "items": items})
}

// POST /v1/admin/tickets/{ticketId}/resolve {actor?} → 200 {ok:true}；已解决幂等返回 200；不存在 404。
func (s *Server) handleAdminResolveTicket(w http.ResponseWriter, r *http.Request) {
	if !s.adminReady(w) {
		return
	}
	ticketID, err := parsePathInt64(r, "ticketId")
	if err != nil {
		writeError(w, http.StatusBadRequest, "validation", err.Error())
		return
	}
	body, err := decodeJSONObject(r)
	if err != nil {
		s.writeDecodeError(w, err)
		return
	}
	actor := s.adminActor(r, body)
	now := s.now()
	changed, err := s.deps.Repo.ResolveTicket(r.Context(), ticketID, actor, now)
	if err != nil {
		if errors.Is(err, repo.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", fmt.Sprintf("工单不存在: %d", ticketID))
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	// 仅在真正变更时写审计（已解决幂等返回 200，不重复记审计）。
	if changed {
		s.appendAdminAudit(r.Context(), "ticket.resolve", map[string]any{"ticketId": ticketID}, actor)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
