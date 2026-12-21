// 管理 API：消息日志 GET /v1/admin/logs（docs/05 §5.3）。
package api

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"strings"
	"time"

	"telegram-cs-go/internal/domain"
)

// GET /v1/admin/logs?chat_id=&account_id=&status=&reason=&anchor_msg_id=&from=&to=&page=1&page_size=50
//
//	→ {total, items:[...]}；from/to 为 RFC3339（闭区间），默认近 24h；单页上限 200。
func (s *Server) handleAdminListLogs(w http.ResponseWriter, r *http.Request) {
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
	anchorMsgID, err := parseQueryInt64(q, "anchor_msg_id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "validation", err.Error())
		return
	}
	now := s.now()
	var from, to *time.Time
	if raw := strings.TrimSpace(q.Get("from")); raw != "" {
		t, err := time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			writeError(w, http.StatusBadRequest, "validation", fmt.Sprintf("from 必须是 RFC3339 时间: %s", raw))
			return
		}
		from = &t
	}
	if raw := strings.TrimSpace(q.Get("to")); raw != "" {
		t, err := time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			writeError(w, http.StatusBadRequest, "validation", fmt.Sprintf("to 必须是 RFC3339 时间: %s", raw))
			return
		}
		to = &t
	}
	// 未给 from：默认近 24h（给了 to 且 to 早于现在时，以 to 为基准往前 24h）。
	if from == nil {
		base := now
		if to != nil && to.Before(now) {
			base = *to
		}
		f := base.Add(-24 * time.Hour)
		from = &f
	}
	if to != nil && from.After(*to) {
		writeError(w, http.StatusBadRequest, "validation", "from 不能晚于 to")
		return
	}
	status := strings.TrimSpace(q.Get("status"))
	if status != "" && !validLogStatus(status) {
		writeError(w, http.StatusBadRequest, "validation", fmt.Sprintf("status 非法: %s", status))
		return
	}
	filter := domain.LogFilter{
		ChatID:      chatID,
		AccountID:   strings.TrimSpace(q.Get("account_id")),
		Status:      status,
		Reason:      strings.TrimSpace(q.Get("reason")),
		AnchorMsgID: anchorMsgID,
		From:        from,
		To:          to,
		Limit:       size,
		Offset:      offset,
	}
	rows, total, err := s.deps.Repo.ListLogs(r.Context(), filter)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	items := make([]adminLogView, 0, len(rows))
	for _, row := range rows {
		items = append(items, adminLogViewOf(row))
	}
	writeJSON(w, http.StatusOK, map[string]any{"total": total, "items": items})
}

func validLogStatus(s string) bool {
	switch domain.LogStatus(s) {
	case domain.LogReplied, domain.LogSkipped, domain.LogHuman, domain.LogShadow, domain.LogTimeout, domain.LogFailed:
		return true
	}
	return false
}

// GET /v1/admin/media/{key} → 原图字节（会话页 <img src> 同源带 cookie）。
func (s *Server) handleAdminGetMedia(w http.ResponseWriter, r *http.Request) {
	if s.deps.Media == nil {
		writeError(w, http.StatusNotImplemented, "not_configured", "未配置 media store")
		return
	}
	key := strings.TrimSpace(r.PathValue("key"))
	if key == "" {
		writeError(w, http.StatusBadRequest, "validation", "缺少 media key")
		return
	}
	item, err := s.deps.Media.Get(r.Context(), key)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if item == nil || item.Base64 == "" {
		writeError(w, http.StatusNotFound, "not_found", "图片不存在或已过期")
		return
	}
	raw, err := base64.StdEncoding.DecodeString(item.Base64)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "图片解码失败")
		return
	}
	mime := item.Mime
	if mime == "" {
		mime = "image/jpeg"
	}
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Cache-Control", "private, max-age=300")
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write(raw); err != nil {
		return
	}
}
