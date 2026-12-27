// 管理后台新接口（docs/05 §5.2/§5.3，M5）公共部分：路由注册、分页/查询参数解析、错误映射、JSON 视图。
package api

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"telegram-cs-go/internal/domain"
)

const (
	adminDefaultTenant = "default"
	adminMaxPageSize   = 200
)

// registerAdminV2Routes 注册 docs/05 §5.2/§5.3 的新增管理接口。
func (s *Server) registerAdminV2Routes() {
	// 鉴权（§5.2）
	s.mux.HandleFunc("POST /v1/admin/login", s.handleAdminLogin)
	s.mux.HandleFunc("POST /v1/admin/logout", s.handleAdminLogout)
	s.mux.HandleFunc("GET /v1/admin/me", s.handleAdminMe)

	// 总览
	s.mux.HandleFunc("GET /v1/admin/overview", s.handleAdminOverview)
	s.mux.HandleFunc("GET /v1/admin/runtime", s.handleAdminRuntime)

	// 账号
	s.mux.HandleFunc("GET /v1/admin/accounts", s.handleAdminListAccounts)
	s.mux.HandleFunc("POST /v1/admin/accounts", s.handleAdminCreateAccount)
	s.mux.HandleFunc("PATCH /v1/admin/accounts/{accountId}", s.handleAdminPatchAccount)

	// 群策略
	s.mux.HandleFunc("GET /v1/admin/groups", s.handleAdminListGroups)
	s.mux.HandleFunc("POST /v1/admin/groups/bulk-flags", s.handleAdminBulkGroupFlags)
	s.mux.HandleFunc("GET /v1/admin/groups/{chatId}", s.handleAdminGetGroup)
	s.mux.HandleFunc("POST /v1/admin/groups", s.handleAdminCreateGroup)
	s.mux.HandleFunc("PUT /v1/admin/groups/{chatId}", s.handleAdminPutGroup)

	// 工单
	s.mux.HandleFunc("GET /v1/admin/tickets", s.handleAdminListTickets)
	s.mux.HandleFunc("POST /v1/admin/tickets/{ticketId}/resolve", s.handleAdminResolveTicket)

	// 消息日志
	s.mux.HandleFunc("GET /v1/admin/logs", s.handleAdminListLogs)
	// 会话页展示入站图片（cookie / ADMIN_TOKEN）
	s.mux.HandleFunc("GET /v1/admin/media/{key}", s.handleAdminGetMedia)

	// 下行队列
	s.mux.HandleFunc("GET /v1/admin/outbound", s.handleAdminListOutbound)
	s.mux.HandleFunc("POST /v1/admin/outbound/{key}/retry", s.handleAdminRetryOutbound)

	// 管理端实时推送（WebSocket）
	s.mux.HandleFunc("GET "+adminLivePath, s.handleAdminLiveWS)
	s.mux.HandleFunc("GET /v1/admin/live-messages", s.handleAdminLiveMessages)
	s.mux.HandleFunc("POST /v1/admin/live-messages/click", s.handleAdminLiveClick)

	// 话术模板列表 / 审计
	s.mux.HandleFunc("GET /v1/admin/reply-templates", s.handleAdminListTemplates)
	s.mux.HandleFunc("GET /v1/admin/audit", s.handleAdminListAudit)
}

// adminReady 新接口依赖仓储；未配置时 500。
func (s *Server) adminReady(w http.ResponseWriter) bool {
	if s.deps.Repo == nil {
		writeError(w, http.StatusInternalServerError, "internal", "repo not configured")
		return false
	}
	return true
}

// adminTenant 当前租户 id（settings 服务优先，否则 "default"）。
func (s *Server) adminTenant() string {
	if s.deps.Settings != nil {
		if t := s.deps.Settings.TenantID(); t != "" {
			return t
		}
	}
	return adminDefaultTenant
}

// adminActor 写操作审计 actor（docs/05 §7 第 5 条）：
//   - cookie 鉴权固定为 "admin"
//   - token 鉴权取请求体 actor，缺省 "token"
//   - 未配置 token 的本机放行（open）取请求体 actor，缺省 "admin"
func (s *Server) adminActor(r *http.Request, body map[string]any) string {
	raw := ""
	if v, ok := body["actor"].(string); ok {
		raw = v
	}
	return s.adminActorFrom(r, raw)
}

// adminActorFrom 同 adminActor，但 actor 已从请求体/查询串取出。
func (s *Server) adminActorFrom(r *http.Request, raw string) string {
	switch authKindFrom(r.Context()) {
	case authKindCookie:
		return "admin"
	case authKindToken:
		if raw != "" {
			return raw
		}
		return "token"
	default:
		if raw != "" {
			return raw
		}
		return "admin"
	}
}

// appendAdminAudit 写 tg_settings_audit（失败只记日志，不影响已成功的写操作响应）。
func (s *Server) appendAdminAudit(ctx context.Context, action string, detail any, actor string) {
	if s.deps.Repo == nil {
		return
	}
	if err := s.deps.Repo.AppendAudit(ctx, s.adminTenant(), action, detail, actor); err != nil {
		s.logger.Warn("admin audit write failed", "action", action, "error", err)
	}
}

// parsePageParams 解析 page（默认 1）/ page_size（默认 defSize，上限 200）；非法值回落默认。
func parsePageParams(q url.Values, defSize int) (page, size, offset int) {
	page = 1
	if raw := strings.TrimSpace(q.Get("page")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 1 {
			if n > 1_000_000 { // 防止 (page-1)*size 溢出
				n = 1_000_000
			}
			page = n
		}
	}
	size = defSize
	if raw := strings.TrimSpace(q.Get("page_size")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 1 {
			size = n
		}
	}
	if size > adminMaxPageSize {
		size = adminMaxPageSize
	}
	offset = (page - 1) * size
	return page, size, offset
}

// parseQueryInt64 解析可选整数查询参数（空串 → nil）；非法返回错误信息。
func parseQueryInt64(q url.Values, key string) (*int64, error) {
	raw := strings.TrimSpace(q.Get(key))
	if raw == "" {
		return nil, nil
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return nil, fmt.Errorf("%s 非法: %s", key, raw)
	}
	return &n, nil
}

// parseQueryBool 解析可选布尔查询参数（true/false/1/0）；空串 → nil；非法返回错误。
func parseQueryBool(q url.Values, key string) (*bool, error) {
	raw := strings.ToLower(strings.TrimSpace(q.Get(key)))
	if raw == "" {
		return nil, nil
	}
	switch raw {
	case "true", "1":
		v := true
		return &v, nil
	case "false", "0":
		v := false
		return &v, nil
	default:
		return nil, fmt.Errorf("%s 必须是 true 或 false: %s", key, raw)
	}
}

// parsePathInt64 解析路径参数为 int64；非法返回错误信息。
func parsePathInt64(r *http.Request, name string) (int64, error) {
	raw := r.PathValue(name)
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%s 非法: %s", name, raw)
	}
	return n, nil
}

// presenceOf 账号在线状态；Presence 未配置时按离线处理。
func (s *Server) presenceOf(accountID string) AccountPresence {
	if s.deps.Presence == nil {
		return AccountPresence{}
	}
	return s.deps.Presence.AccountPresence(accountID)
}

// isoTimeOrNil 零值时间 → nil（JSON null），否则 ISO 字符串。
func isoTimeOrNil(t time.Time) *string {
	if t.IsZero() {
		return nil
	}
	s := domain.FormatISO(t)
	return &s
}

func nonNilStrings(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// ---------------- 视图 ----------------

type adminAccountView struct {
	AccountID       string  `json:"account_id"`
	PhoneMasked     string  `json:"phone_masked"`
	ProxyURL        string  `json:"proxy_url"`
	MaxGroups       int     `json:"max_groups"`
	Status          string  `json:"status"`
	FloodUntil      *string `json:"flood_until"`
	LastHeartbeatAt *string `json:"last_heartbeat_at"`
	LastEventAt     *string `json:"last_event_at"`
	Online          bool    `json:"online"`
	Connected       bool    `json:"connected"`
	Transport       *string `json:"transport"`
	UnackedOutbound int     `json:"unacked_outbound"`
	ClientVersion   string  `json:"client_version"`
	LastError       string  `json:"last_error"`
	HasToken        bool    `json:"has_token"`
	CreatedAt       *string `json:"created_at"`
	UpdatedAt       *string `json:"updated_at"`
}

// accountAdminView 组装账号视图（tg_accounts 行 + 网关在线状态 + 未确认下行数）。
func (s *Server) accountAdminView(ctx context.Context, row domain.AccountAdminRow) (adminAccountView, error) {
	p := s.presenceOf(row.AccountID)
	unacked, err := s.deps.Repo.CountUnackedOutbound(ctx, row.AccountID)
	if err != nil {
		return adminAccountView{}, err
	}
	lastHB := domain.FormatISONil(row.LastHeartbeatAt)
	if p.LastHeartbeatAt != nil {
		lastHB = domain.FormatISONil(p.LastHeartbeatAt)
	}
	var transport *string
	if p.Transport != "" {
		t := p.Transport
		transport = &t
	}
	return adminAccountView{
		AccountID:       row.AccountID,
		PhoneMasked:     row.PhoneMasked,
		ProxyURL:        row.ProxyURL,
		MaxGroups:       row.MaxGroups,
		Status:          string(row.Status),
		FloodUntil:      domain.FormatISONil(row.FloodUntil),
		LastHeartbeatAt: lastHB,
		LastEventAt:     domain.FormatISONil(row.LastEventAt),
		Online:          p.Online,
		Connected:       p.Connected,
		Transport:       transport,
		UnackedOutbound: unacked,
		ClientVersion:   p.ClientVersion,
		LastError:       p.LastError,
		HasToken:        row.HasToken(),
		CreatedAt:       isoTimeOrNil(row.CreatedAt),
		UpdatedAt:       isoTimeOrNil(row.UpdatedAt),
	}, nil
}

type adminGroupView struct {
	ChatID                  int64    `json:"chat_id"`
	AccountID               string   `json:"account_id"`
	Title                   string   `json:"title"`
	Enabled                 bool     `json:"enabled"`
	TestRecognize           bool     `json:"test_recognize"`
	HumanTakeover           bool     `json:"human_takeover"`
	TriggerMode             string   `json:"trigger_mode"`
	Keywords                []string `json:"keywords"`
	CooldownSec             int      `json:"cooldown_sec"`
	MaxMessageAgeSec        int      `json:"max_message_age_sec"`
	HandledLookAhead        int      `json:"handled_look_ahead"`
	ReplyWithoutQuote       bool     `json:"reply_without_quote"`
	ReplyDelayMinMs         int      `json:"reply_delay_min_ms"`
	ReplyDelayMaxMs         int      `json:"reply_delay_max_ms"`
	ReplyNoEidEnabled       bool     `json:"reply_no_eid_enabled"`
	ReplyBotAbnormalEnabled bool     `json:"reply_bot_abnormal_enabled"`
	ReplyBlurryEnabled      bool     `json:"reply_blurry_enabled"`
	SupportAccounts         []string `json:"support_accounts"`
	QueryBots               []string `json:"query_bots"`
	TestReplyFrom           []string `json:"test_reply_from"`
	SourceAskBot            string   `json:"source_ask_bot"`
	PolicyVersion           int      `json:"policy_version"`
}

func adminGroupViewOf(row domain.GroupPolicyRow) adminGroupView {
	p := row.GroupPolicy
	return adminGroupView{
		ChatID:                  p.ChatID,
		AccountID:               p.AccountID,
		Title:                   row.Title,
		Enabled:                 p.Enabled,
		TestRecognize:           p.TestRecognize,
		HumanTakeover:           p.HumanTakeover,
		TriggerMode:             p.TriggerMode,
		Keywords:                nonNilStrings(p.Keywords),
		CooldownSec:             p.CooldownSec,
		MaxMessageAgeSec:        p.MaxMessageAgeSec,
		HandledLookAhead:        p.HandledLookAhead,
		ReplyWithoutQuote:       p.ReplyWithoutQuote,
		ReplyDelayMinMs:         p.ReplyDelayMinMs,
		ReplyDelayMaxMs:         p.ReplyDelayMaxMs,
		ReplyNoEidEnabled:       p.ReplyNoEidEnabled,
		ReplyBotAbnormalEnabled: p.ReplyBotAbnormalEnabled,
		ReplyBlurryEnabled:      p.ReplyBlurryEnabled,
		SupportAccounts:         nonNilStrings(p.SupportAccounts),
		QueryBots:               nonNilStrings(p.QueryBots),
		TestReplyFrom:           nonNilStrings(p.TestReplyFrom),
		SourceAskBot:            p.SourceAskBot,
		PolicyVersion:           p.PolicyVersion,
	}
}

type adminTicketView struct {
	TicketID    int64   `json:"ticket_id"`
	ChatID      int64   `json:"chat_id"`
	ChatTitle   string  `json:"chat_title"`
	AnchorMsgID int64   `json:"anchor_msg_id"`
	TaskID      string  `json:"task_id"`
	SenderName  string  `json:"sender_name"`
	Number      string  `json:"number"`
	Reason      string  `json:"reason"`
	Detail      string  `json:"detail"`
	Resolved    bool    `json:"resolved"`
	ResolvedBy  string  `json:"resolved_by"`
	CreatedAt   string  `json:"created_at"`
	ResolvedAt  *string `json:"resolved_at"`
}

func adminTicketViewOf(t domain.TicketRow) adminTicketView {
	return adminTicketView{
		TicketID:    t.TicketID,
		ChatID:      t.ChatID,
		ChatTitle:   t.ChatTitle,
		AnchorMsgID: t.AnchorMsgID,
		TaskID:      t.TaskID,
		SenderName:  t.SenderName,
		Number:      t.Number,
		Reason:      t.Reason,
		Detail:      t.Detail,
		Resolved:    t.Resolved,
		ResolvedBy:  t.ResolvedBy,
		CreatedAt:   isoTime(t.CreatedAt),
		ResolvedAt:  domain.FormatISONil(t.ResolvedAt),
	}
}

type adminLogView struct {
	ID            int64    `json:"id"`
	TaskID        string   `json:"task_id"`
	ChatID        int64    `json:"chat_id"`
	AccountID     string   `json:"account_id"`
	UserID        int64    `json:"user_id"`
	BatchID       string   `json:"batch_id"`
	AnchorMsgID   int64    `json:"anchor_msg_id"`
	FromBot       bool     `json:"from_bot"`
	TierUsed      string   `json:"tier_used"`
	UserText      string   `json:"user_text"`
	ImageMeta     any      `json:"image_meta"`
	MediaKeys     []string `json:"media_keys"`
	ReplyToMsgID  int64    `json:"reply_to_msg_id"`
	ReplyToText   string   `json:"reply_to_text"`
	CommandSent   string   `json:"command_sent"`
	BotReplyText  string   `json:"bot_reply_text"`
	FinalReply    string   `json:"final_reply"`
	ModelUsed     string   `json:"model_used"`
	PromptVersion string   `json:"prompt_version"`
	AiRawJSON     string   `json:"ai_raw_json"`
	LatencyMs     int      `json:"latency_ms"`
	Status        string   `json:"status"`
	Reason        string   `json:"reason"`
	MsgTsMs       int64    `json:"msg_ts_ms"`
	CreatedAt     string   `json:"created_at"`
}

func adminLogViewOf(l domain.LogRow) adminLogView {
	imageMeta := l.ImageMeta
	if imageMeta == nil {
		imageMeta = []any{}
	}
	mediaKeys, replyToMsgID, replyToText := domain.UnpackLogImageMeta(imageMeta)
	return adminLogView{
		ID:            l.ID,
		TaskID:        l.TaskID,
		ChatID:        l.ChatID,
		AccountID:     l.AccountID,
		UserID:        l.UserID,
		BatchID:       l.BatchID,
		AnchorMsgID:   l.AnchorMsgID,
		FromBot:       l.FromBot,
		TierUsed:      l.TierUsed,
		UserText:      l.UserText,
		ImageMeta:     imageMeta,
		MediaKeys:     mediaKeys,
		ReplyToMsgID:  replyToMsgID,
		ReplyToText:   replyToText,
		CommandSent:   l.CommandSent,
		BotReplyText:  l.BotReplyText,
		FinalReply:    l.FinalReply,
		ModelUsed:     l.ModelUsed,
		PromptVersion: l.PromptVersion,
		AiRawJSON:     l.AiRawJSON,
		LatencyMs:     l.LatencyMs,
		Status:        string(l.Status),
		Reason:        l.Reason,
		MsgTsMs:       l.MsgTsMs,
		CreatedAt:     isoTime(l.CreatedAt),
	}
}

type adminOutboundView struct {
	ID             int64          `json:"id"`
	TaskID         string         `json:"task_id"`
	IdempotencyKey string         `json:"idempotency_key"`
	AccountID      string         `json:"account_id"`
	ChatID         int64          `json:"chat_id"`
	TopicRootID    int64          `json:"topic_root_id"`
	ReplyToMsgID   int64          `json:"reply_to_msg_id"`
	ActionType     string         `json:"action_type"`
	Payload        map[string]any `json:"payload"`
	State          string         `json:"state"`
	Attempts       int            `json:"attempts"`
	MaxAttempts    int            `json:"max_attempts"`
	LeaseUntil     *string        `json:"lease_until"`
	SentMsgID      *int64         `json:"sent_msg_id"`
	LastError      string         `json:"last_error"`
	NextRunAt      *string        `json:"next_run_at"`
	CreatedAt      *string        `json:"created_at"`
	UpdatedAt      *string        `json:"updated_at"`
}

func adminOutboundViewOf(o domain.OutboundAdminRow) adminOutboundView {
	payload := o.Payload
	if payload == nil {
		payload = map[string]any{}
	}
	return adminOutboundView{
		ID:             o.ID,
		TaskID:         o.TaskID,
		IdempotencyKey: o.IdempotencyKey,
		AccountID:      o.AccountID,
		ChatID:         o.ChatID,
		TopicRootID:    o.TopicRootID,
		ReplyToMsgID:   o.ReplyToMsgID,
		ActionType:     string(o.ActionType),
		Payload:        payload,
		State:          string(o.State),
		Attempts:       o.Attempts,
		MaxAttempts:    o.MaxAttempts,
		LeaseUntil:     domain.FormatISONil(o.LeaseUntil),
		SentMsgID:      o.SentMsgID,
		LastError:      o.LastError,
		NextRunAt:      isoTimeOrNil(o.NextRunAt),
		CreatedAt:      isoTimeOrNil(o.CreatedAt),
		UpdatedAt:      isoTimeOrNil(o.UpdatedAt),
	}
}

type adminAuditView struct {
	ID        int64  `json:"id"`
	Action    string `json:"action"`
	Detail    any    `json:"detail"`
	Actor     string `json:"actor"`
	CreatedAt string `json:"created_at"`
}

type adminTemplateView struct {
	Key       string  `json:"key"`
	Text      string  `json:"text"`
	Source    string  `json:"source"` // 'db' | 'pack'
	UpdatedAt *string `json:"updated_at"`
	UpdatedBy string  `json:"updated_by"`
}
