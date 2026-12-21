// 管理 API：群策略（docs/05 §5.3）：列表 / 详情 / 新建 / 全量更新（不提供 DELETE，用 enabled=false）。
package api

import (
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"

	"telegram-cs-go/internal/domain"
)

// GET /v1/admin/groups?account_id=&q=&page=1&page_size=50 → {total, items:[...]}。
func (s *Server) handleAdminListGroups(w http.ResponseWriter, r *http.Request) {
	if !s.adminReady(w) {
		return
	}
	q := r.URL.Query()
	_, size, offset := parsePageParams(q, 50)
	filter := domain.PolicyFilter{
		AccountID: strings.TrimSpace(q.Get("account_id")),
		Q:         strings.TrimSpace(q.Get("q")),
		Limit:     size,
		Offset:    offset,
	}
	rows, total, err := s.deps.Repo.ListPolicies(r.Context(), filter)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	items := make([]adminGroupView, 0, len(rows))
	for _, row := range rows {
		items = append(items, adminGroupViewOf(row))
	}
	writeJSON(w, http.StatusOK, map[string]any{"total": total, "items": items})
}

// GET /v1/admin/groups/{chatId} → {group:{…}}；404。
func (s *Server) handleAdminGetGroup(w http.ResponseWriter, r *http.Request) {
	if !s.adminReady(w) {
		return
	}
	chatID, err := parsePathInt64(r, "chatId")
	if err != nil {
		writeError(w, http.StatusBadRequest, "validation", err.Error())
		return
	}
	row, err := s.deps.Repo.GetPolicyRow(r.Context(), chatID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if row == nil {
		writeError(w, http.StatusNotFound, "not_found", fmt.Sprintf("群策略不存在: %d", chatID))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"group": adminGroupViewOf(*row)})
}

// POST /v1/admin/groups {chat_id, account_id, title?} → 201 {group}（其余取 domain.NewGroupPolicy 默认值）。
// account_id 不存在 400；chat_id 已存在 409。
func (s *Server) handleAdminCreateGroup(w http.ResponseWriter, r *http.Request) {
	if !s.adminReady(w) {
		return
	}
	body, err := decodeJSONObject(r)
	if err != nil {
		s.writeDecodeError(w, err)
		return
	}
	chatID, ok := jsonInt64(body["chat_id"])
	if !ok || chatID == 0 {
		writeError(w, http.StatusBadRequest, "validation", fmt.Sprintf("chat_id 必须是整数: %s", jsValueString(body, "chat_id")))
		return
	}
	accountID, _ := body["account_id"].(string)
	if strings.TrimSpace(accountID) == "" {
		writeError(w, http.StatusBadRequest, "validation", fmt.Sprintf("account_id 不能为空: %s", jsValueString(body, "account_id")))
		return
	}
	title := ""
	if raw, exists := body["title"]; exists && raw != nil {
		v, ok := raw.(string)
		if !ok {
			writeError(w, http.StatusBadRequest, "validation", fmt.Sprintf("title 必须是字符串: %s", jsAnyString(raw)))
			return
		}
		title = v
	}
	ctx := r.Context()
	acc, err := s.deps.Repo.GetAccount(ctx, accountID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if acc == nil {
		writeError(w, http.StatusBadRequest, "validation", "账号不存在: "+accountID)
		return
	}
	exists, err := s.deps.Repo.PolicyExists(ctx, chatID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if exists {
		writeError(w, http.StatusConflict, "conflict", fmt.Sprintf("群策略已存在: %d", chatID))
		return
	}
	policy := domain.NewGroupPolicy(chatID, accountID)
	policy.TenantID = s.adminTenant()
	row := domain.GroupPolicyRow{GroupPolicy: policy, Title: title}
	if err := s.deps.Repo.SavePolicyRow(ctx, row); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	s.appendAdminAudit(ctx, "group.create", map[string]any{"chatId": chatID, "accountId": accountID, "title": title}, s.adminActor(r, body))
	writeJSON(w, http.StatusCreated, map[string]any{"group": adminGroupViewOf(row)})
}

// PUT /v1/admin/groups/{chatId}：全量策略字段（不含 chat_id）→ 200 {group}；不存在 404。
// 校验：trigger_mode ∈ {all, keyword, mention}；reply_delay_min_ms ≤ max；数组字段必须为字符串数组；数值非负。
func (s *Server) handleAdminPutGroup(w http.ResponseWriter, r *http.Request) {
	if !s.adminReady(w) {
		return
	}
	chatID, err := parsePathInt64(r, "chatId")
	if err != nil {
		writeError(w, http.StatusBadRequest, "validation", err.Error())
		return
	}
	body, err := decodeJSONObject(r)
	if err != nil {
		s.writeDecodeError(w, err)
		return
	}
	ctx := r.Context()
	existing, err := s.deps.Repo.GetPolicyRow(ctx, chatID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if existing == nil {
		writeError(w, http.StatusNotFound, "not_found", fmt.Sprintf("群策略不存在: %d", chatID))
		return
	}
	next := domain.NewGroupPolicy(chatID, existing.AccountID)
	next.TenantID = existing.TenantID
	next.PolicyVersion = existing.PolicyVersion
	title := existing.Title

	// account_id（归属账号）
	accountID := existing.AccountID
	if raw, exists := body["account_id"]; exists {
		v, ok := raw.(string)
		if !ok || strings.TrimSpace(v) == "" {
			writeError(w, http.StatusBadRequest, "validation", fmt.Sprintf("account_id 必须是非空字符串: %s", jsAnyString(raw)))
			return
		}
		accountID = v
	}
	if accountID != existing.AccountID {
		acc, err := s.deps.Repo.GetAccount(ctx, accountID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", err.Error())
			return
		}
		if acc == nil {
			writeError(w, http.StatusBadRequest, "validation", "账号不存在: "+accountID)
			return
		}
	}
	next.AccountID = accountID

	if raw, exists := body["title"]; exists {
		v, ok := raw.(string)
		if !ok {
			writeError(w, http.StatusBadRequest, "validation", fmt.Sprintf("title 必须是字符串: %s", jsAnyString(raw)))
			return
		}
		title = v
	}

	// 布尔字段
	for _, f := range []struct {
		key string
		dst *bool
	}{
		{"enabled", &next.Enabled},
		{"test_recognize", &next.TestRecognize},
		{"human_takeover", &next.HumanTakeover},
		{"reply_without_quote", &next.ReplyWithoutQuote},
		{"reply_no_eid_enabled", &next.ReplyNoEidEnabled},
		{"reply_bot_abnormal_enabled", &next.ReplyBotAbnormalEnabled},
		{"reply_blurry_enabled", &next.ReplyBlurryEnabled},
	} {
		if raw, exists := body[f.key]; exists {
			v, ok := raw.(bool)
			if !ok {
				writeError(w, http.StatusBadRequest, "validation", fmt.Sprintf("%s 必须是布尔值: %s", f.key, jsAnyString(raw)))
				return
			}
			*f.dst = v
		}
	}

	// trigger_mode
	if raw, exists := body["trigger_mode"]; exists {
		v, ok := raw.(string)
		if !ok || (v != "all" && v != "keyword" && v != "mention") {
			writeError(w, http.StatusBadRequest, "validation", fmt.Sprintf("trigger_mode 必须是 all / keyword / mention: %s", jsAnyString(raw)))
			return
		}
		next.TriggerMode = v
	}

	// 非负整数字段
	for _, f := range []struct {
		key string
		dst *int
		max float64
	}{
		{"cooldown_sec", &next.CooldownSec, 86400},
		{"max_message_age_sec", &next.MaxMessageAgeSec, 86400},
		{"handled_look_ahead", &next.HandledLookAhead, 1000},
		{"reply_delay_min_ms", &next.ReplyDelayMinMs, 600000},
		{"reply_delay_max_ms", &next.ReplyDelayMaxMs, 600000},
	} {
		if raw, exists := body[f.key]; exists {
			n, ok := jsonInt64(raw)
			if !ok || n < 0 || float64(n) > f.max {
				writeError(w, http.StatusBadRequest, "validation", fmt.Sprintf("%s 必须是 0~%d 的整数: %s", f.key, int(f.max), jsAnyString(raw)))
				return
			}
			*f.dst = int(n)
		}
	}
	if next.ReplyDelayMinMs > next.ReplyDelayMaxMs {
		writeError(w, http.StatusBadRequest, "validation", fmt.Sprintf("reply_delay_min_ms 不能大于 reply_delay_max_ms: %d > %d", next.ReplyDelayMinMs, next.ReplyDelayMaxMs))
		return
	}

	// 字符串数组字段
	for _, f := range []struct {
		key string
		dst *[]string
	}{
		{"keywords", &next.Keywords},
		{"support_accounts", &next.SupportAccounts},
		{"query_bots", &next.QueryBots},
		{"test_reply_from", &next.TestReplyFrom},
	} {
		if raw, exists := body[f.key]; exists {
			arr, ok := jsonStringArray(raw)
			if !ok {
				writeError(w, http.StatusBadRequest, "validation", fmt.Sprintf("%s 必须是字符串数组: %s", f.key, jsAnyString(raw)))
				return
			}
			*f.dst = arr
		}
	}

	// source_ask_bot
	if raw, exists := body["source_ask_bot"]; exists {
		v, ok := raw.(string)
		if !ok {
			writeError(w, http.StatusBadRequest, "validation", fmt.Sprintf("source_ask_bot 必须是字符串: %s", jsAnyString(raw)))
			return
		}
		next.SourceAskBot = v
	}

	// policy_version：忽略请求体，每次保存自增。
	next.PolicyVersion = existing.PolicyVersion + 1
	row := domain.GroupPolicyRow{GroupPolicy: next, Title: title}
	if err := s.deps.Repo.SavePolicyRow(ctx, row); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	// 策略变更后让 settings 缓存失效（快照里虽不含群策略，但保持与其它写操作一致的版本号/失效语义）。
	if s.deps.Settings != nil {
		s.deps.Settings.Invalidate()
	}
	s.appendAdminAudit(ctx, "group.update", map[string]any{
		"chatId": chatID, "accountId": next.AccountID, "enabled": next.Enabled, "triggerMode": next.TriggerMode,
		"policyVersion": next.PolicyVersion,
	}, s.adminActor(r, body))
	writeJSON(w, http.StatusOK, map[string]any{"group": adminGroupViewOf(row)})
}

// POST /v1/admin/groups/bulk-flags
// {test_recognize?, enabled?, human_takeover?, account_id?} → {ok, updated, total}
// 只改传入的布尔字段；可选按 account_id 过滤。
func (s *Server) handleAdminBulkGroupFlags(w http.ResponseWriter, r *http.Request) {
	if !s.adminReady(w) {
		return
	}
	body, err := decodeJSONObject(r)
	if err != nil {
		s.writeDecodeError(w, err)
		return
	}
	var enabled, testRecognize, humanTakeover *bool
	for _, f := range []struct {
		key string
		dst **bool
	}{
		{"enabled", &enabled},
		{"test_recognize", &testRecognize},
		{"human_takeover", &humanTakeover},
	} {
		raw, exists := body[f.key]
		if !exists {
			continue
		}
		v, ok := raw.(bool)
		if !ok {
			writeError(w, http.StatusBadRequest, "validation", fmt.Sprintf("%s 必须是布尔值: %s", f.key, jsAnyString(raw)))
			return
		}
		*f.dst = &v
	}
	if enabled == nil && testRecognize == nil && humanTakeover == nil {
		writeError(w, http.StatusBadRequest, "validation", "至少提供 enabled / test_recognize / human_takeover 之一")
		return
	}
	accountID := ""
	if raw, exists := body["account_id"]; exists && raw != nil {
		v, ok := raw.(string)
		if !ok {
			writeError(w, http.StatusBadRequest, "validation", fmt.Sprintf("account_id 必须是字符串: %s", jsAnyString(raw)))
			return
		}
		accountID = strings.TrimSpace(v)
	}

	ctx := r.Context()
	updated := 0
	total := 0
	offset := 0
	const pageSize = 200
	for {
		rows, pageTotal, err := s.deps.Repo.ListPolicies(ctx, domain.PolicyFilter{
			AccountID: accountID,
			Limit:     pageSize,
			Offset:    offset,
		})
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", err.Error())
			return
		}
		if offset == 0 {
			total = pageTotal
		}
		if len(rows) == 0 {
			break
		}
		for _, row := range rows {
			changed := false
			if enabled != nil && row.Enabled != *enabled {
				row.Enabled = *enabled
				changed = true
			}
			if testRecognize != nil && row.TestRecognize != *testRecognize {
				row.TestRecognize = *testRecognize
				changed = true
			}
			if humanTakeover != nil && row.HumanTakeover != *humanTakeover {
				row.HumanTakeover = *humanTakeover
				changed = true
			}
			if !changed {
				continue
			}
			row.PolicyVersion++
			if err := s.deps.Repo.SavePolicyRow(ctx, row); err != nil {
				writeError(w, http.StatusInternalServerError, "internal", err.Error())
				return
			}
			updated++
		}
		offset += len(rows)
		if offset >= total {
			break
		}
	}
	if s.deps.Settings != nil {
		s.deps.Settings.Invalidate()
	}
	detail := map[string]any{"accountId": accountID, "updated": updated, "total": total}
	if enabled != nil {
		detail["enabled"] = *enabled
	}
	if testRecognize != nil {
		detail["testRecognize"] = *testRecognize
	}
	if humanTakeover != nil {
		detail["humanTakeover"] = *humanTakeover
	}
	s.appendAdminAudit(ctx, "group.bulk_flags", detail, s.adminActor(r, body))
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"updated": updated,
		"total":   total,
	})
}

// jsonInt64 把 JSON 数字（float64，要求整数且在安全范围内）或数字字符串转为 int64。
func jsonInt64(raw any) (int64, bool) {
	switch v := raw.(type) {
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) || v != math.Trunc(v) || math.Abs(v) > 9007199254740991 {
			return 0, false
		}
		return int64(v), true
	case string:
		n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		if err != nil {
			return 0, false
		}
		return n, true
	default:
		return 0, false
	}
}

// jsonStringArray 严格要求 []any 且每项都是 string（null 数组 → 空数组）。
func jsonStringArray(raw any) ([]string, bool) {
	if raw == nil {
		return []string{}, true
	}
	arr, ok := raw.([]any)
	if !ok {
		return nil, false
	}
	out := make([]string, 0, len(arr))
	for _, item := range arr {
		s, ok := item.(string)
		if !ok {
			return nil, false
		}
		out = append(out, s)
	}
	return out, true
}
