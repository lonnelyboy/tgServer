// 管理 API：设置元信息 / 汇率 / 费率 / VIP 群 / 关键词组 / 话术模板 / 紧急开关 / 调度巡检
// （对应 TS src/api/app.ts 的管理接口段；docs/05 的新管理 API 在 M5 接入）。
package api

import (
	"fmt"
	"math"
	"net/http"

	"telegram-cs-go/internal/core"
	"telegram-cs-go/internal/domain"
	"telegram-cs-go/internal/service"
)

func (s *Server) registerAdminRoutes() {
	s.mux.HandleFunc("POST /v1/admin/kill-switch", s.handleKillSwitch)
	if s.deps.Scheduler != nil {
		s.mux.HandleFunc("POST /v1/admin/scheduler/tick", s.handleSchedulerTick)
	}
	s.mux.HandleFunc("GET /v1/admin/settings/meta", s.handleSettingsMeta)
	s.mux.HandleFunc("GET /v1/admin/rates", s.handleGetRates)
	s.mux.HandleFunc("PUT /v1/admin/rates", s.handlePutRate)
	s.mux.HandleFunc("GET /v1/admin/fees", s.handleGetFees)
	s.mux.HandleFunc("PUT /v1/admin/fees", s.handlePutFee)
	s.mux.HandleFunc("GET /v1/admin/vip-groups", s.handleGetVipGroups)
	s.mux.HandleFunc("POST /v1/admin/vip-groups", s.handleAddVipGroups)
	s.mux.HandleFunc("DELETE /v1/admin/vip-groups/{chatId}", s.handleRemoveVipGroup)
	s.mux.HandleFunc("GET /v1/admin/keyword-groups", s.handleListKeywordGroups)
	s.mux.HandleFunc("GET /v1/admin/keyword-groups/{key}", s.handleGetKeywordGroup)
	s.mux.HandleFunc("PUT /v1/admin/keyword-groups/{key}", s.handlePutKeywordGroup)
	s.mux.HandleFunc("POST /v1/admin/keyword-groups/{key}/activate", s.handleActivateKeywordGroup)
	s.mux.HandleFunc("GET /v1/admin/reply-templates/{key}", s.handleGetTemplate)
	s.mux.HandleFunc("PUT /v1/admin/reply-templates/{key}", s.handlePutTemplate)
	s.registerFeatureRoutes()
}

func (s *Server) settingsReady(w http.ResponseWriter) bool {
	if s.deps.Settings == nil || s.deps.Repo == nil {
		writeError(w, http.StatusInternalServerError, "internal", "settings service not configured")
		return false
	}
	return true
}

// isSafeInteger 对应 Number.isSafeInteger。
func isSafeInteger(f float64) bool {
	return !math.IsNaN(f) && !math.IsInf(f, 0) && f == math.Trunc(f) && math.Abs(f) <= 9007199254740991
}

func validScope(raw any) (domain.RateScope, bool) {
	s, ok := raw.(string)
	if !ok || (s != string(domain.ScopeNormal) && s != string(domain.ScopeVIP)) {
		return "", false
	}
	return domain.RateScope(s), true
}

// ---------------- kill-switch / scheduler ----------------

func (s *Server) handleKillSwitch(w http.ResponseWriter, r *http.Request) {
	body, err := decodeJSONObject(r)
	if err != nil {
		s.writeDecodeError(w, err)
		return
	}
	enabled := body["enabled"] == true
	s.deps.KillSwitch.Set(enabled)
	// 写审计 kill_switch（docs/05 §5.4）；仓储未配置时跳过。
	if s.deps.Repo != nil {
		s.appendAdminAudit(r.Context(), "kill_switch", map[string]any{"enabled": enabled}, s.adminActor(r, body))
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "enabled": enabled})
}

func (s *Server) handleSchedulerTick(w http.ResponseWriter, r *http.Request) {
	res, err := s.deps.Scheduler.Tick(r.Context())
	if err != nil {
		s.handleServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// ---------------- settings meta ----------------

func (s *Server) handleSettingsMeta(w http.ResponseWriter, r *http.Request) {
	if !s.settingsReady(w) {
		return
	}
	tenant := s.deps.Settings.TenantID()
	meta, err := s.deps.Repo.GetSettingsMeta(r.Context(), tenant)
	if err != nil {
		s.handleServiceError(w, err)
		return
	}
	audit, err := s.deps.Repo.ListAudit(r.Context(), tenant, 50)
	if err != nil {
		s.handleServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"version":    meta.Version,
		"updated_by": meta.UpdatedBy,
		"updated_at": isoTime(meta.UpdatedAt),
		"audit":      auditViewOf(audit),
	})
}

// ---------------- rates ----------------

func (s *Server) handleGetRates(w http.ResponseWriter, r *http.Request) {
	if !s.settingsReady(w) {
		return
	}
	snap, err := s.deps.Settings.GetForce(r.Context())
	if err != nil {
		s.handleServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"NORMAL":  rateViewOf(snap.Rates[domain.ScopeNormal]),
		"VIP":     rateViewOf(snap.Rates[domain.ScopeVIP]),
		"version": snap.Version,
	})
}

func (s *Server) handlePutRate(w http.ResponseWriter, r *http.Request) {
	if !s.settingsReady(w) {
		return
	}
	body, err := decodeJSONObject(r)
	if err != nil {
		s.writeDecodeError(w, err)
		return
	}
	scope, ok := validScope(body["scope"])
	if !ok {
		writeError(w, http.StatusBadRequest, "validation", fmt.Sprintf("scope 必须是 NORMAL 或 VIP: %s", jsValueString(body, "scope")))
		return
	}
	modeRaw, hasMode := body["mode"]
	var mode domain.RateMode
	if hasMode {
		ms, ok := modeRaw.(string)
		if !ok || (ms != string(domain.ModeManual) && ms != string(domain.ModeBot)) {
			writeError(w, http.StatusBadRequest, "validation", fmt.Sprintf("mode 必须是 MANUAL 或 BOT: %s", jsValueString(body, "mode")))
			return
		}
		mode = domain.RateMode(ms)
	}
	rate, ok := body["rate"].(float64)
	if !ok {
		writeError(w, http.StatusBadRequest, "validation", fmt.Sprintf("汇率必须是 (0, 10000] 之间的数字: %s", jsValueString(body, "rate")))
		return
	}
	if !hasMode {
		current, err := s.deps.Settings.GetForce(r.Context())
		if err != nil {
			s.handleServiceError(w, err)
			return
		}
		mode = current.Rates[scope].Mode
	}
	meta, err := s.deps.Settings.SetRate(r.Context(), scope, rate, mode, s.adminActor(r, body))
	if err != nil {
		s.handleServiceError(w, err)
		return
	}
	after, err := s.deps.Settings.GetForce(r.Context())
	if err != nil {
		s.handleServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "meta": metaViewOf(meta), "rates": ratesMap(after.Rates)})
}

// ---------------- fees ----------------

func (s *Server) handleGetFees(w http.ResponseWriter, r *http.Request) {
	if !s.settingsReady(w) {
		return
	}
	snap, err := s.deps.Settings.GetForce(r.Context())
	if err != nil {
		s.handleServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"NORMAL":  feeViewOf(snap.Fees[domain.ScopeNormal]),
		"VIP":     feeViewOf(snap.Fees[domain.ScopeVIP]),
		"version": snap.Version,
	})
}

// coalesceNumber 对应 TS 的 `b.a ?? b.b`（缺失或 null 时继续找下一个键）。
func coalesceNumber(body map[string]any, keys ...string) (value float64, ok bool, jsText string) {
	for _, k := range keys {
		v, exists := body[k]
		if !exists || v == nil {
			continue
		}
		if f, isNum := v.(float64); isNum {
			return f, true, ""
		}
		return 0, false, jsValueString(body, k)
	}
	return 0, false, "undefined"
}

func (s *Server) handlePutFee(w http.ResponseWriter, r *http.Request) {
	if !s.settingsReady(w) {
		return
	}
	body, err := decodeJSONObject(r)
	if err != nil {
		s.writeDecodeError(w, err)
		return
	}
	scope, ok := validScope(body["scope"])
	if !ok {
		writeError(w, http.StatusBadRequest, "validation", fmt.Sprintf("scope 必须是 NORMAL 或 VIP: %s", jsValueString(body, "scope")))
		return
	}
	collect, okC, textC := coalesceNumber(body, "collect_pct", "collectPct")
	if !okC {
		writeError(w, http.StatusBadRequest, "validation", fmt.Sprintf("collectPct 必须在 [0, 100) 之间: %s", textC))
		return
	}
	payout, okP, textP := coalesceNumber(body, "payout_pct", "payoutPct")
	if !okP {
		writeError(w, http.StatusBadRequest, "validation", fmt.Sprintf("payoutPct 必须在 [0, 100) 之间: %s", textP))
		return
	}
	meta, err := s.deps.Settings.SetFee(r.Context(), scope, collect, payout, s.adminActor(r, body))
	if err != nil {
		s.handleServiceError(w, err)
		return
	}
	after, err := s.deps.Settings.GetForce(r.Context())
	if err != nil {
		s.handleServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "meta": metaViewOf(meta), "fees": feesMap(after.Fees)})
}

// ---------------- vip groups ----------------

func (s *Server) handleGetVipGroups(w http.ResponseWriter, r *http.Request) {
	if !s.settingsReady(w) {
		return
	}
	snap, err := s.deps.Settings.GetForce(r.Context())
	if err != nil {
		s.handleServiceError(w, err)
		return
	}
	ids := snap.VipGroups
	if ids == nil {
		ids = []int64{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"chat_ids": ids, "version": snap.Version})
}

func (s *Server) handleAddVipGroups(w http.ResponseWriter, r *http.Request) {
	if !s.settingsReady(w) {
		return
	}
	body, err := decodeJSONObject(r)
	if err != nil {
		s.writeDecodeError(w, err)
		return
	}
	ids := []int64{}
	if arr, ok := body["chat_ids"].([]any); ok {
		for _, item := range arr {
			f, isNum := item.(float64)
			if !isNum || !isSafeInteger(f) {
				writeError(w, http.StatusBadRequest, "validation", fmt.Sprintf("chat_id 非法: %s", jsAnyString(item)))
				return
			}
			ids = append(ids, int64(f))
		}
	} else if f, ok := body["chat_id"].(float64); ok {
		if !isSafeInteger(f) {
			writeError(w, http.StatusBadRequest, "validation", fmt.Sprintf("chat_id 非法: %s", core.FormatRate(f)))
			return
		}
		ids = append(ids, int64(f))
	}
	meta, err := s.deps.Settings.AddVipGroups(r.Context(), ids, s.adminActor(r, body))
	if err != nil {
		s.handleServiceError(w, err)
		return
	}
	after, err := s.deps.Settings.GetForce(r.Context())
	if err != nil {
		s.handleServiceError(w, err)
		return
	}
	outIDs := after.VipGroups
	if outIDs == nil {
		outIDs = []int64{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "meta": metaViewOf(meta), "chat_ids": outIDs})
}

func (s *Server) handleRemoveVipGroup(w http.ResponseWriter, r *http.Request) {
	if !s.settingsReady(w) {
		return
	}
	raw := r.PathValue("chatId")
	f, jsText := jsNumberFromString(raw)
	if !isSafeInteger(f) {
		writeError(w, http.StatusBadRequest, "validation", fmt.Sprintf("chat_id 非法: %s", jsText))
		return
	}
	meta, err := s.deps.Settings.RemoveVipGroup(r.Context(), int64(f), s.adminActorFrom(r, r.URL.Query().Get("actor")))
	if err != nil {
		s.handleServiceError(w, err)
		return
	}
	after, err := s.deps.Settings.GetForce(r.Context())
	if err != nil {
		s.handleServiceError(w, err)
		return
	}
	ids := after.VipGroups
	if ids == nil {
		ids = []int64{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "meta": metaViewOf(meta), "chat_ids": ids})
}

// ---------------- keyword groups ----------------

func (s *Server) handleListKeywordGroups(w http.ResponseWriter, r *http.Request) {
	if !s.settingsReady(w) {
		return
	}
	snap, err := s.deps.Settings.GetForce(r.Context())
	if err != nil {
		s.handleServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"groups": keywordGroupsViewOf(snap.KeywordGroups), "version": snap.Version})
}

func (s *Server) handleGetKeywordGroup(w http.ResponseWriter, r *http.Request) {
	if !s.settingsReady(w) {
		return
	}
	key := r.PathValue("key")
	snap, err := s.deps.Settings.GetForce(r.Context())
	if err != nil {
		s.handleServiceError(w, err)
		return
	}
	g := findKeywordGroup(snap, key)
	if g == nil {
		writeError(w, http.StatusNotFound, "not_found", "未知关键词组: "+key)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"group": keywordGroupViewOf(*g), "version": snap.Version})
}

func (s *Server) handlePutKeywordGroup(w http.ResponseWriter, r *http.Request) {
	if !s.settingsReady(w) {
		return
	}
	key := r.PathValue("key")
	body, err := decodeJSONObject(r)
	if err != nil {
		s.writeDecodeError(w, err)
		return
	}
	input := service.KeywordGroupInput{GroupKey: key}
	if v, ok := body["name"].(string); ok {
		input.Name = &v
	}
	if v, ok := body["enabled"].(bool); ok {
		input.Enabled = &v
	}
	if v, ok := body["active_reply_text"].(string); ok {
		input.ActiveReplyText = &v
	}
	if raw, exists := body["priority"]; exists && raw != nil {
		f, isNum := raw.(float64)
		if !isNum || !isSafeInteger(f) || f < 0 || f > 1000 {
			writeError(w, http.StatusBadRequest, "validation", fmt.Sprintf("priority 非法: %s", jsAnyString(raw)))
			return
		}
		p := int(f)
		input.Priority = &p
	}
	if arr, ok := body["keywords"].([]any); ok {
		input.Keywords = make([]string, 0, len(arr))
		for _, item := range arr {
			if item == nil {
				continue
			}
			input.Keywords = append(input.Keywords, jsAnyString(item))
		}
	}
	if raw, exists := body["presets"]; exists && raw != nil {
		if arr, ok := raw.([]any); ok {
			input.Presets = make([]service.KeywordPresetInput, 0, len(arr))
			for _, item := range arr {
				m, ok := item.(map[string]any)
				if !ok {
					continue
				}
				p := service.KeywordPresetInput{}
				if v, ok := m["label"].(string); ok {
					p.Label = &v
				}
				if v, ok := m["text"]; ok && v != nil {
					p.Text = jsAnyString(v)
				}
				if f, ok := m["sort"].(float64); ok && isSafeInteger(f) {
					si := int(f)
					p.Sort = &si
				}
				input.Presets = append(input.Presets, p)
			}
		}
	}
	meta, err := s.deps.Settings.SaveKeywordGroup(r.Context(), input, s.adminActor(r, body))
	if err != nil {
		s.handleServiceError(w, err)
		return
	}
	after, err := s.deps.Settings.GetForce(r.Context())
	if err != nil {
		s.handleServiceError(w, err)
		return
	}
	g := findKeywordGroup(after, key)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "meta": metaViewOf(meta), "group": keywordGroupViewOrNil(g)})
}

func keywordGroupViewOrNil(g *domain.KeywordGroupSetting) any {
	if g == nil {
		return nil
	}
	return keywordGroupViewOf(*g)
}

func (s *Server) handleActivateKeywordGroup(w http.ResponseWriter, r *http.Request) {
	if !s.settingsReady(w) {
		return
	}
	key := r.PathValue("key")
	body, err := decodeJSONObject(r)
	if err != nil {
		s.writeDecodeError(w, err)
		return
	}
	text, _ := body["text"].(string)
	meta, err := s.deps.Settings.ActivateReply(r.Context(), key, text, s.adminActor(r, body))
	if err != nil {
		s.handleServiceError(w, err)
		return
	}
	after, err := s.deps.Settings.GetForce(r.Context())
	if err != nil {
		s.handleServiceError(w, err)
		return
	}
	g := findKeywordGroup(after, key)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "meta": metaViewOf(meta), "group": keywordGroupViewOrNil(g)})
}

// ---------------- reply templates ----------------

func (s *Server) handleGetTemplate(w http.ResponseWriter, r *http.Request) {
	if !s.settingsReady(w) {
		return
	}
	key := r.PathValue("key")
	snap, err := s.deps.Settings.GetForce(r.Context())
	if err != nil {
		s.handleServiceError(w, err)
		return
	}
	text := ""
	if v, ok := snap.Templates[key]; ok {
		text = v
	} else if s.deps.Pack != nil {
		if v, ok := s.deps.Pack.Templates[key]; ok {
			text = v
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"key": key, "text": text, "version": snap.Version})
}

func (s *Server) handlePutTemplate(w http.ResponseWriter, r *http.Request) {
	if !s.settingsReady(w) {
		return
	}
	key := r.PathValue("key")
	body, err := decodeJSONObject(r)
	if err != nil {
		s.writeDecodeError(w, err)
		return
	}
	text, _ := body["text"].(string)
	meta, err := s.deps.Settings.SetTemplate(r.Context(), key, text, s.adminActor(r, body))
	if err != nil {
		s.handleServiceError(w, err)
		return
	}
	after, err := s.deps.Settings.GetForce(r.Context())
	if err != nil {
		s.handleServiceError(w, err)
		return
	}
	outText, _ := after.Templates[key]
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "meta": metaViewOf(meta), "key": key, "text": outText})
}
