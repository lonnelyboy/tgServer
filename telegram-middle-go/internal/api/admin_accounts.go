// 管理 API：账号（docs/05 §5.3）：列表 / 新建 / 编辑（token 签发由网关路由 PUT /v1/admin/gateway/accounts/:accountId/token 提供）。
package api

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"

	"telegram-cs-go/internal/domain"
	"telegram-cs-go/internal/repo"
)

// GET /v1/admin/accounts → {accounts:[...]}（tg_accounts 行 + 网关在线状态 + 未确认下行数）。
func (s *Server) handleAdminListAccounts(w http.ResponseWriter, r *http.Request) {
	if !s.adminReady(w) {
		return
	}
	ctx := r.Context()
	rows, err := s.deps.Repo.ListAccountRows(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	out := make([]adminAccountView, 0, len(rows))
	for _, row := range rows {
		v, err := s.accountAdminView(ctx, row)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", err.Error())
			return
		}
		out = append(out, v)
	}
	writeJSON(w, http.StatusOK, map[string]any{"accounts": out})
}

// POST /v1/admin/accounts {account_id, phone_masked?, proxy_url?, max_groups?} → 201 {account}。
// 重复 409 {error:'conflict'}；account_id 空/超 64 字符 400。
func (s *Server) handleAdminCreateAccount(w http.ResponseWriter, r *http.Request) {
	if !s.adminReady(w) {
		return
	}
	body, err := decodeJSONObject(r)
	if err != nil {
		s.writeDecodeError(w, err)
		return
	}
	accountID, ok := body["account_id"].(string)
	if !ok || strings.TrimSpace(accountID) == "" || utf8.RuneCountInString(accountID) > 64 {
		writeError(w, http.StatusBadRequest, "validation", fmt.Sprintf("account_id 必须是 1~64 个字符的字符串: %s", jsValueString(body, "account_id")))
		return
	}
	row := domain.AccountRow{AccountID: accountID, MaxGroups: 500, Status: domain.AccountActive}
	if raw, exists := body["phone_masked"]; exists && raw != nil {
		v, ok := raw.(string)
		if !ok {
			writeError(w, http.StatusBadRequest, "validation", fmt.Sprintf("phone_masked 必须是字符串: %s", jsAnyString(raw)))
			return
		}
		row.PhoneMasked = v
	}
	if raw, exists := body["proxy_url"]; exists && raw != nil {
		v, ok := raw.(string)
		if !ok {
			writeError(w, http.StatusBadRequest, "validation", fmt.Sprintf("proxy_url 必须是字符串: %s", jsAnyString(raw)))
			return
		}
		row.ProxyURL = v
	}
	if raw, exists := body["max_groups"]; exists && raw != nil {
		f, isNum := raw.(float64)
		if !isNum || !isSafeInteger(f) || f < 1 || f > 1_000_000 {
			writeError(w, http.StatusBadRequest, "validation", fmt.Sprintf("max_groups 必须是正整数: %s", jsAnyString(raw)))
			return
		}
		row.MaxGroups = int(f)
	}
	if err := s.deps.Repo.CreateAccount(r.Context(), row); err != nil {
		if errors.Is(err, repo.ErrConflict) {
			writeError(w, http.StatusConflict, "conflict", "账号已存在: "+accountID)
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	actor := s.adminActor(r, body)
	s.appendAdminAudit(r.Context(), "account.create", map[string]any{
		"accountId": accountID, "phoneMasked": row.PhoneMasked, "proxyUrl": row.ProxyURL, "maxGroups": row.MaxGroups,
	}, actor)

	created, err := s.deps.Repo.GetAccountRow(r.Context(), accountID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if created == nil {
		writeError(w, http.StatusInternalServerError, "internal", "account not found after create")
		return
	}
	view, err := s.accountAdminView(r.Context(), *created)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"account": view})
}

// PATCH /v1/admin/accounts/{accountId} {phone_masked?, proxy_url?, max_groups?, status?} → 200 {account}；不存在 404。
func (s *Server) handleAdminPatchAccount(w http.ResponseWriter, r *http.Request) {
	if !s.adminReady(w) {
		return
	}
	accountID := r.PathValue("accountId")
	body, err := decodeJSONObject(r)
	if err != nil {
		s.writeDecodeError(w, err)
		return
	}
	var patch domain.AccountPatch
	if raw, exists := body["phone_masked"]; exists {
		if raw == nil {
			writeError(w, http.StatusBadRequest, "validation", "phone_masked 必须是字符串")
			return
		}
		v, ok := raw.(string)
		if !ok {
			writeError(w, http.StatusBadRequest, "validation", fmt.Sprintf("phone_masked 必须是字符串: %s", jsAnyString(raw)))
			return
		}
		patch.PhoneMasked = &v
	}
	if raw, exists := body["proxy_url"]; exists {
		if raw == nil {
			writeError(w, http.StatusBadRequest, "validation", "proxy_url 必须是字符串")
			return
		}
		v, ok := raw.(string)
		if !ok {
			writeError(w, http.StatusBadRequest, "validation", fmt.Sprintf("proxy_url 必须是字符串: %s", jsAnyString(raw)))
			return
		}
		patch.ProxyURL = &v
	}
	if raw, exists := body["max_groups"]; exists {
		f, isNum := raw.(float64)
		if !isNum || !isSafeInteger(f) || f < 1 || f > 1_000_000 {
			writeError(w, http.StatusBadRequest, "validation", fmt.Sprintf("max_groups 必须是正整数: %s", jsAnyString(raw)))
			return
		}
		n := int(f)
		patch.MaxGroups = &n
	}
	if raw, exists := body["status"]; exists {
		sv, ok := raw.(string)
		if !ok || !validAccountStatus(sv) {
			writeError(w, http.StatusBadRequest, "validation", fmt.Sprintf("status 必须是 ACTIVE / PAUSED / FLOOD_PAUSED / BANNED: %s", jsAnyString(raw)))
			return
		}
		st := domain.AccountStatus(sv)
		patch.Status = &st
	}
	if patch.PhoneMasked == nil && patch.ProxyURL == nil && patch.MaxGroups == nil && patch.Status == nil {
		writeError(w, http.StatusBadRequest, "validation", "没有可更新的字段（phone_masked / proxy_url / max_groups / status）")
		return
	}
	updated, err := s.deps.Repo.UpdateAccount(r.Context(), accountID, patch)
	if err != nil {
		if errors.Is(err, repo.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "账号不存在: "+accountID)
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	detail := map[string]any{"accountId": accountID}
	if patch.PhoneMasked != nil {
		detail["phoneMasked"] = *patch.PhoneMasked
	}
	if patch.ProxyURL != nil {
		detail["proxyUrl"] = *patch.ProxyURL
	}
	if patch.MaxGroups != nil {
		detail["maxGroups"] = *patch.MaxGroups
	}
	if patch.Status != nil {
		detail["status"] = string(*patch.Status)
	}
	s.appendAdminAudit(r.Context(), "account.update", detail, s.adminActor(r, body))

	// UpdateAccount 只返回 AccountRow；created_at/updated_at 再取一次完整行。
	row, err := s.deps.Repo.GetAccountRow(r.Context(), accountID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if row == nil {
		row = &domain.AccountAdminRow{AccountRow: updated}
	}
	view, err := s.accountAdminView(r.Context(), *row)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"account": view})
}

func validAccountStatus(s string) bool {
	switch domain.AccountStatus(s) {
	case domain.AccountActive, domain.AccountPaused, domain.AccountFloodPaused, domain.AccountBanned:
		return true
	}
	return false
}
