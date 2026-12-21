// 管理 API：下行队列（docs/05 §5.3）：列表 / 重试（FAILED → PENDING；DISPATCHED → 释放租约）。
package api

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"telegram-cs-go/internal/domain"
	"telegram-cs-go/internal/repo"
)

// GET /v1/admin/outbound?state=&account_id=&chat_id=&page=1&page_size=50 → {total, items:[...]}。
func (s *Server) handleAdminListOutbound(w http.ResponseWriter, r *http.Request) {
	if !s.adminReady(w) {
		return
	}
	q := r.URL.Query()
	_, size, offset := parsePageParams(q, 50)
	chatID, err := parseQueryInt64(q, "chat_id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "validation", err.Error())
		return
	}
	state := strings.TrimSpace(q.Get("state"))
	if state != "" && !validOutboundState(state) {
		writeError(w, http.StatusBadRequest, "validation", fmt.Sprintf("state 非法: %s", state))
		return
	}
	filter := domain.OutboundFilter{
		State:     state,
		AccountID: strings.TrimSpace(q.Get("account_id")),
		ChatID:    chatID,
		Limit:     size,
		Offset:    offset,
	}
	rows, total, err := s.deps.Repo.ListOutbound(r.Context(), filter)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	items := make([]adminOutboundView, 0, len(rows))
	for _, row := range rows {
		items = append(items, adminOutboundViewOf(row))
	}
	writeJSON(w, http.StatusOK, map[string]any{"total": total, "items": items})
}

func validOutboundState(s string) bool {
	switch domain.OutboundState(s) {
	case domain.OutboundPending, domain.OutboundDispatched, domain.OutboundSent,
		domain.OutboundRetry, domain.OutboundFailed, domain.OutboundAborted:
		return true
	}
	return false
}

// POST /v1/admin/outbound/{key}/retry → 200 {ok:true, state}；
// 不存在 404；仅 FAILED / DISPATCHED 允许，其它状态 409 {error:'invalid_state'}。
func (s *Server) handleAdminRetryOutbound(w http.ResponseWriter, r *http.Request) {
	if !s.adminReady(w) {
		return
	}
	key := r.PathValue("key")
	body, err := decodeJSONObject(r)
	if err != nil {
		s.writeDecodeError(w, err)
		return
	}
	now := s.now()
	state, err := s.deps.Repo.RetryOutbound(r.Context(), key, now)
	if err != nil {
		switch {
		case errors.Is(err, repo.ErrNotFound):
			writeError(w, http.StatusNotFound, "not_found", "下行记录不存在: "+key)
		case errors.Is(err, repo.ErrInvalidState):
			writeError(w, http.StatusConflict, "invalid_state", "仅 FAILED / DISPATCHED 状态允许重试")
		default:
			writeError(w, http.StatusInternalServerError, "internal", err.Error())
		}
		return
	}
	s.appendAdminAudit(r.Context(), "outbound.retry", map[string]any{"key": key, "state": state}, s.adminActor(r, body))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "state": state})
}
