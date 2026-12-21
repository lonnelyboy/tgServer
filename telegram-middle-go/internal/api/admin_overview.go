// 管理 API：总览 GET /v1/admin/overview（docs/05 §5.3）。
package api

import (
	"net/http"
	"sort"
	"time"

	"telegram-cs-go/internal/domain"
)

type overviewAccountCounts struct {
	Total   int `json:"total"`
	Online  int `json:"online"`
	Offline int `json:"offline"`
}

type overviewOutboundCounts struct {
	Pending    int `json:"pending"`
	Dispatched int `json:"dispatched"`
	Retry      int `json:"retry"`
	Failed     int `json:"failed"`
	Unacked    int `json:"unacked"`
}

type overviewTicketCounts struct {
	Open int `json:"open"`
}

type overviewLogStatusCount struct {
	Status string `json:"status"`
	Count  int    `json:"count"`
}

func (s *Server) handleAdminOverview(w http.ResponseWriter, r *http.Request) {
	if !s.adminReady(w) {
		return
	}
	ctx := r.Context()
	now := s.now()

	accounts, err := s.deps.Repo.ListAccountRows(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	online := 0
	for _, a := range accounts {
		if s.presenceOf(a.AccountID).Online {
			online++
		}
	}
	accCounts := overviewAccountCounts{Total: len(accounts), Online: online, Offline: len(accounts) - online}

	byState, err := s.deps.Repo.CountOutboundByState(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	outCounts := overviewOutboundCounts{
		Pending:    byState[string(domain.OutboundPending)],
		Dispatched: byState[string(domain.OutboundDispatched)],
		Retry:      byState[string(domain.OutboundRetry)],
		Failed:     byState[string(domain.OutboundFailed)],
	}
	// 未确认下行 = PENDING + RETRY + DISPATCHED。
	outCounts.Unacked = outCounts.Pending + outCounts.Retry + outCounts.Dispatched

	openTickets, err := s.deps.Repo.CountOpenTickets(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}

	since := now.Add(-time.Hour)
	logCounts, err := s.deps.Repo.LogStatusCountsSince(ctx, since)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	logs1h := make([]overviewLogStatusCount, 0, len(logCounts))
	total1h := 0
	for status, n := range logCounts {
		logs1h = append(logs1h, overviewLogStatusCount{Status: status, Count: n})
		total1h += n
	}
	// 数量倒序、同数量按状态名升序，保证输出稳定。
	sort.Slice(logs1h, func(i, j int) bool {
		if logs1h[i].Count != logs1h[j].Count {
			return logs1h[i].Count > logs1h[j].Count
		}
		return logs1h[i].Status < logs1h[j].Status
	})

	packID, packVersion := "", ""
	if s.deps.Pack != nil {
		packID, packVersion = s.deps.Pack.ID, s.deps.Pack.Version
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"accounts":      accCounts,
		"outbound":      outCounts,
		"tickets":       overviewTicketCounts{Open: openTickets},
		"logs_1h":       logs1h,
		"logs_1h_total": total1h,
		"kill_switch":   map[string]any{"enabled": s.deps.KillSwitch.Enabled()},
		"pack":          map[string]any{"id": packID, "version": packVersion},
		"server_time":   domain.FormatISO(now),
	})
}
