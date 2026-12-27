// 旧兼容 HTTP 接口（@deprecated 过渡期保留；对应 TS src/api/app.ts 的旧接口段）：
//
//	POST /v1/events/message
//	GET  /v1/outbound/pull
//	POST /v1/outbound/{key}/ack
//	PUT  /v1/media/{key}
//	GET  /v1/media/{key}
//	POST /v1/shards/{accountId}/heartbeat
//	GET  /v1/shards/{accountId}
//
// 网关（WS / HTTP 兜底）在 M3 接入；这些旧接口内部复用同一批 service。
package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"telegram-cs-go/internal/domain"
	"telegram-cs-go/internal/media"
	"telegram-cs-go/internal/service"
)

// maxBodyBytes 对应 TS Fastify bodyLimit 8MB（图片 base64 上传放宽）。
const maxBodyBytes = 8 * 1024 * 1024

var errBodyTooLarge = errors.New("body too large")

var mediaBase64Re = regexp.MustCompile(`^[A-Za-z0-9+/=\r\n]+$`)

func (s *Server) now() time.Time {
	if s.deps.Now != nil {
		return s.deps.Now()
	}
	return time.Now()
}

// decodeJSONObject 读取请求体 JSON 对象；空 body 视为空对象（对应 TS `req.body ?? {}`）。
func decodeJSONObject(r *http.Request) (map[string]any, error) {
	if r.Body == nil {
		return map[string]any{}, nil
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxBodyBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxBodyBytes {
		return nil, errBodyTooLarge
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return map[string]any{}, nil
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	if m == nil {
		m = map[string]any{}
	}
	return m, nil
}

// writeDecodeError 请求体解析失败的统一响应（413 过大；其余 400）。
func (s *Server) writeDecodeError(w http.ResponseWriter, err error) {
	if errors.Is(err, errBodyTooLarge) {
		writeError(w, http.StatusRequestEntityTooLarge, "too_large", "请求体过大")
		return
	}
	writeError(w, http.StatusBadRequest, "bad_request", "请求体不是合法 JSON: "+err.Error())
}

// handleServiceError 把 service 层错误映射为 HTTP 响应：SettingsValidationError → 400 validation。
func (s *Server) handleServiceError(w http.ResponseWriter, err error) {
	var ve *service.SettingsValidationError
	if errors.As(err, &ve) {
		writeError(w, http.StatusBadRequest, "validation", ve.Message)
		return
	}
	writeError(w, http.StatusInternalServerError, "internal", err.Error())
}

func (s *Server) registerLegacyRoutes() {
	s.mux.HandleFunc("POST /v1/events/message", s.handleLegacyEvent)
	s.mux.HandleFunc("GET /v1/outbound/pull", s.handleOutboundPull)
	s.mux.HandleFunc("POST /v1/outbound/{key}/ack", s.handleOutboundAck)
	s.mux.HandleFunc("PUT /v1/media/{key}", s.handleMediaPut)
	s.mux.HandleFunc("GET /v1/media/{key}", s.handleMediaGet)
	s.mux.HandleFunc("POST /v1/shards/{accountId}/heartbeat", s.handleShardHeartbeat)
	s.mux.HandleFunc("GET /v1/shards/{accountId}", s.handleShardGet)
}

// handleLegacyEvent POST /v1/events/message：旧版事件接入（内部走 IntakeService.Handle）。
func (s *Server) handleLegacyEvent(w http.ResponseWriter, r *http.Request) {
	if s.deps.Intake == nil {
		writeError(w, http.StatusInternalServerError, "internal", "intake service not configured")
		return
	}
	body, err := decodeJSONObject(r)
	if err != nil {
		s.writeDecodeError(w, err)
		return
	}
	chatID, okChat := body["chatId"].(float64)
	msgID, okMsg := body["msgId"].(float64)
	accountID, okAcc := body["accountId"].(string)
	if !okChat || !okMsg || !okAcc {
		writeError(w, http.StatusBadRequest, "bad_request", "缺少 chatId / msgId / accountId")
		return
	}
	if s.deps.KillSwitch.Enabled() {
		if s.deps.Stats != nil {
			s.deps.Stats.IncReceived()
		}
		writeJSON(w, http.StatusOK, map[string]any{"action": "IGNORED", "reason": "kill_switch"})
		return
	}

	nowMs := s.now().UnixMilli()
	ev := domain.InboundEvent{
		TenantID:        "default",
		EventID:         fmt.Sprintf("%s:%d:%d", accountID, int64(chatID), int64(msgID)),
		AccountID:       accountID,
		ChatID:          int64(chatID),
		MsgID:           int64(msgID),
		TopicRootID:     0,
		UserID:          0,
		SenderKind:      domain.SenderUser,
		FromBot:         false,
		IsOut:           false,
		MsgType:         domain.MsgText,
		Text:            "",
		ReplyToMsgID:    0,
		GroupID:         strconv.FormatInt(int64(chatID), 10),
		Media:           []domain.MediaRef{},
		Keyboard:        []string{},
		KeyboardButtons: []domain.KeyboardButton{},
		MsgTsMs:         nowMs,
	}
	if v, ok := body["tenantId"].(string); ok {
		ev.TenantID = v
	}
	if v, ok := body["eventId"].(string); ok {
		ev.EventID = v
	}
	if v, ok := body["topicRootId"].(float64); ok {
		ev.TopicRootID = int64(v)
	}
	if v, ok := body["userId"].(float64); ok {
		ev.UserID = int64(v)
	}
	if v, ok := body["senderKind"].(string); ok {
		ev.SenderKind = domain.SenderKind(v)
	}
	if v, ok := body["senderUsername"].(string); ok {
		ev.SenderUsername = v
	}
	if v, ok := body["senderName"].(string); ok {
		ev.SenderName = v
	}
	if v, ok := body["chatTitle"].(string); ok {
		ev.ChatTitle = strings.TrimSpace(v)
	}
	if v, ok := body["fromBot"].(bool); ok && v {
		ev.FromBot = true
	}
	if v, ok := body["isOut"].(bool); ok && v {
		ev.IsOut = true
	}
	if v, ok := body["msgType"].(string); ok {
		ev.MsgType = domain.MsgType(v)
	}
	if v, ok := body["text"].(string); ok {
		ev.Text = v
	}
	if v, ok := body["replyToMsgId"].(float64); ok {
		ev.ReplyToMsgID = int64(v)
	}
	if v, ok := body["groupId"].(string); ok {
		ev.GroupID = v
	}
	if v, ok := body["msgTsMs"].(float64); ok {
		ev.MsgTsMs = int64(v)
	}
	if arr, ok := body["media"].([]any); ok {
		for _, item := range arr {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			ref := domain.MediaRef{}
			if v, ok := m["mediaKey"].(string); ok {
				ref.MediaKey = v
			}
			if v, ok := m["width"].(float64); ok {
				ref.Width = int(v)
			}
			if v, ok := m["height"].(float64); ok {
				ref.Height = int(v)
			}
			if v, ok := m["hasSpoiler"].(bool); ok {
				ref.HasSpoiler = v
			}
			ev.Media = append(ev.Media, ref)
		}
	}
	if arr, ok := body["keyboard"].([]any); ok {
		for _, item := range arr {
			if v, ok := item.(string); ok {
				if v == "" {
					continue
				}
				ev.Keyboard = append(ev.Keyboard, v)
				ev.KeyboardButtons = append(ev.KeyboardButtons, domain.KeyboardButton{Text: v})
				continue
			}
			obj, ok := item.(map[string]any)
			if !ok {
				continue
			}
			text, _ := obj["text"].(string)
			text = strings.TrimSpace(text)
			if text == "" {
				continue
			}
			typ, _ := obj["type"].(string)
			ev.Keyboard = append(ev.Keyboard, text)
			ev.KeyboardButtons = append(ev.KeyboardButtons, domain.KeyboardButton{Text: text, Type: strings.TrimSpace(typ)})
		}
	}

	res, err := s.deps.Intake.Handle(r.Context(), ev)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// handleOutboundPull GET /v1/outbound/pull?account_id=..&limit=..
func (s *Server) handleOutboundPull(w http.ResponseWriter, r *http.Request) {
	if s.deps.Outbound == nil {
		writeError(w, http.StatusInternalServerError, "internal", "outbound service not configured")
		return
	}
	q := r.URL.Query()
	accountID := q.Get("account_id")
	if accountID == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "缺少 account_id")
		return
	}
	limit := 20
	if raw := q.Get("limit"); raw != "" {
		if f, err := strconv.ParseFloat(strings.TrimSpace(raw), 64); err == nil && !math.IsNaN(f) && f != 0 {
			if f > 100 {
				limit = 100
			} else if f < 1 {
				limit = 1
			} else {
				limit = int(f)
			}
		}
	}
	items, err := s.deps.Outbound.Pull(r.Context(), accountID, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if items == nil {
		items = []domain.OutboundRecord{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

// handleOutboundAck POST /v1/outbound/{key}/ack
func (s *Server) handleOutboundAck(w http.ResponseWriter, r *http.Request) {
	if s.deps.Outbound == nil {
		writeError(w, http.StatusInternalServerError, "internal", "outbound service not configured")
		return
	}
	body, err := decodeJSONObject(r)
	if err != nil {
		s.writeDecodeError(w, err)
		return
	}
	input := service.OutboundAckInput{OK: body["ok"] == true}
	if v, ok := body["sentMsgId"].(float64); ok {
		id := int64(v)
		input.SentMsgID = &id
	}
	if v, ok := body["error"].(string); ok {
		input.Error = v
	}
	res, err := s.deps.Outbound.Ack(r.Context(), r.PathValue("key"), input)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// handleMediaPut PUT /v1/media/{key}
func (s *Server) handleMediaPut(w http.ResponseWriter, r *http.Request) {
	if s.deps.Media == nil {
		writeError(w, http.StatusNotImplemented, "not_configured", "未配置 media store")
		return
	}
	body, err := decodeJSONObject(r)
	if err != nil {
		s.writeDecodeError(w, err)
		return
	}
	b64, _ := body["base64"].(string)
	if b64 == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "缺少 base64")
		return
	}
	if len(b64) > 6_000_000 {
		writeError(w, http.StatusRequestEntityTooLarge, "too_large", "图片超过 6MB（base64）")
		return
	}
	if !mediaBase64Re.MatchString(b64) {
		writeError(w, http.StatusBadRequest, "bad_request", "base64 非法")
		return
	}
	mime, _ := body["mime"].(string)
	if mime == "" {
		mime = "image/jpeg"
	}
	if err := s.deps.Media.Put(r.Context(), r.PathValue("key"), media.Item{Base64: b64, Mime: mime}); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleMediaGet GET /v1/media/{key}
func (s *Server) handleMediaGet(w http.ResponseWriter, r *http.Request) {
	if s.deps.Media == nil {
		writeError(w, http.StatusNotImplemented, "not_configured", "未配置 media store")
		return
	}
	item, err := s.deps.Media.Get(r.Context(), r.PathValue("key"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if item == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found"})
		return
	}
	writeJSON(w, http.StatusOK, item)
}

// handleShardHeartbeat POST /v1/shards/{accountId}/heartbeat
func (s *Server) handleShardHeartbeat(w http.ResponseWriter, r *http.Request) {
	if s.deps.Repo == nil {
		writeError(w, http.StatusInternalServerError, "internal", "repo not configured")
		return
	}
	accountID := r.PathValue("accountId")
	now := s.now()
	if err := s.deps.Repo.HeartbeatAccount(r.Context(), accountID, now); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	account, err := s.deps.Repo.GetAccount(r.Context(), accountID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"account": accountViewOf(account),
		"at":      domain.FormatISO(now),
	})
}

// handleShardGet GET /v1/shards/{accountId}
func (s *Server) handleShardGet(w http.ResponseWriter, r *http.Request) {
	if s.deps.Repo == nil {
		writeError(w, http.StatusInternalServerError, "internal", "repo not configured")
		return
	}
	accountID := r.PathValue("accountId")
	account, err := s.deps.Repo.GetAccount(r.Context(), accountID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if account == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found"})
		return
	}
	groups, err := s.deps.Repo.ListGroupsByAccount(r.Context(), accountID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if groups == nil {
		groups = []int64{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"account": accountViewOf(account), "groups": groups})
}
