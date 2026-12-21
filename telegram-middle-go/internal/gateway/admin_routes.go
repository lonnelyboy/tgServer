// 管理 API：网关账号状态（对应 TS src/api/app.ts 第 171~207 行）。
//
//	GET /v1/admin/gateway/accounts
//	PUT /v1/admin/gateway/accounts/{accountId}/token
//
// 鉴权由 api 层中间件（ADMIN_TOKEN）负责，这里不再重复校验。
package gateway

import (
	"context"
	"net/http"
	"time"

	"telegram-cs-go/internal/domain"
)

// adminAccountView GET /v1/admin/gateway/accounts 的单项（字段与 TS 一致）。
type adminAccountView struct {
	AccountID       string  `json:"accountId"`
	Status          string  `json:"status"`
	Online          bool    `json:"online"`
	Connected       bool    `json:"connected"`
	Transport       *string `json:"transport"`
	LastHeartbeatAt *string `json:"lastHeartbeatAt"`
	LastEventAt     *string `json:"lastEventAt"`
	UnackedOutbound int     `json:"unackedOutbound"`
	ClientVersion   string  `json:"clientVersion"`
	LastError       string  `json:"lastError"`
}

type adminAccountsResponse struct {
	Accounts []adminAccountView `json:"accounts"`
}

func (g *Gateway) registerAdminRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/admin/gateway/accounts", g.handleAdminAccounts)
	mux.HandleFunc("PUT /v1/admin/gateway/accounts/{accountId}/token", g.handleAdminSetToken)
}

func optionalString(p *string) *string {
	if p == nil {
		return nil
	}
	s := *p
	return &s
}

func isoPtr(t *time.Time) *string { return domain.FormatISONil(t) }

// handleAdminAccounts GET /v1/admin/gateway/accounts（对应 TS 同名路由）。
func (g *Gateway) handleAdminAccounts(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	accounts, err := g.repo.ListAccounts(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	byID := make(map[string]domain.AccountRow, len(accounts))
	for _, a := range accounts {
		byID[a.AccountID] = a
	}
	presList := g.presence.List()
	presences := make(map[string]PresenceInfo, len(presList))
	ids := make([]string, 0, len(accounts)+len(presList))
	seen := make(map[string]bool, len(accounts)+len(presList))
	for _, a := range accounts {
		if !seen[a.AccountID] {
			seen[a.AccountID] = true
			ids = append(ids, a.AccountID)
		}
	}
	for _, p := range presList {
		presences[p.AccountID] = p
		if !seen[p.AccountID] {
			seen[p.AccountID] = true
			ids = append(ids, p.AccountID)
		}
	}

	out := make([]adminAccountView, 0, len(ids))
	for _, accountID := range ids {
		a, hasA := byID[accountID]
		p, ok := presences[accountID]
		if !ok {
			p = g.presence.Get(accountID)
		}
		status := "UNKNOWN"
		if hasA {
			status = string(a.Status)
		}
		var lastHeartbeatAt *string
		if p.LastHeartbeatAt != nil {
			lastHeartbeatAt = optionalString(p.LastHeartbeatAt)
		} else if hasA && a.LastHeartbeatAt != nil {
			lastHeartbeatAt = isoPtr(a.LastHeartbeatAt)
		}
		var lastEventAt *string
		if hasA {
			lastEventAt = isoPtr(a.LastEventAt)
		}
		unacked, err := g.repo.CountUnackedOutbound(ctx, accountID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", err.Error())
			return
		}
		var transport *string
		if p.Transport != "" {
			t := p.Transport
			transport = &t
		}
		out = append(out, adminAccountView{
			AccountID:       accountID,
			Status:          status,
			Online:          p.Status == PresenceOnline,
			Connected:       p.Connected,
			Transport:       transport,
			LastHeartbeatAt: lastHeartbeatAt,
			LastEventAt:     lastEventAt,
			UnackedOutbound: unacked,
			ClientVersion:   p.ClientVersion,
			LastError:       p.LastError,
		})
	}
	writeJSON(w, http.StatusOK, adminAccountsResponse{Accounts: out})
}

// handleAdminSetToken PUT /v1/admin/gateway/accounts/{accountId}/token：
// 为账号签发/重置独立 token（只存 sha256；明文只在这里出现一次，请自行保存）。
func (g *Gateway) handleAdminSetToken(w http.ResponseWriter, r *http.Request) {
	accountID := r.PathValue("accountId")
	b, err := decodeBodyObj(r)
	if err != nil {
		writeBodyError(w, err)
		return
	}
	token, ok := b["token"].(string)
	if !ok || jsStringLen(token) < 8 {
		writeError(w, http.StatusBadRequest, "validation", "token 至少 8 个字符")
		return
	}
	if err := g.repo.SetAccountToken(context.Background(), accountID, HashAccountToken(token)); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "accountId": accountID})
}
