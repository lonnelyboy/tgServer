// HTTP 兜底接口（与 WS 同一套 DTO / 同一套服务；用于代理不支持 WS、curl 联调、或转发端暂时只支持 HTTP）。
//
//	POST /v1/gateway/{accountId}/hello
//	POST /v1/gateway/{accountId}/events
//	GET  /v1/gateway/{accountId}/outbound?wait=25&limit=20      （wait=0 短轮询；wait>0 长轮询，上限 25s）
//	POST /v1/gateway/{accountId}/outbound/{key}/ack
//	POST /v1/gateway/{accountId}/heartbeat
//	PUT  /v1/gateway/{accountId}/media/{key}   GET /v1/gateway/{accountId}/media/{key}
//	GET  /v1/gateway/{accountId}/config
//
// 鉴权：每账号 token（Authorization: Bearer / x-account-token / x-api-token / ?token=），路径 accountId 必须与 token 绑定账号一致；
//
//	全局 API_TOKEN 兜底时以路径 accountId 为准。
//
// 对应 TS src/gateway/httpRoutes.ts。
package gateway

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

// maxBodyBytes 对应 TS Fastify bodyLimit 8MB（图片 base64 上传）。
const maxBodyBytes = 8 * 1024 * 1024

var errBodyTooLarge = errors.New("body too large")

// mediaBase64Re 对应 TS /^[A-Za-z0-9+/=\r\n]+$/。
var mediaBase64Re = regexp.MustCompile(`^[A-Za-z0-9+/=\r\n]+$`)

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

type errorBody struct {
	Error   string `json:"error"`
	Message string `json:"message"`
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, errorBody{Error: code, Message: message})
}

// decodeBodyObj 读取请求体 JSON 对象；空 body / 非对象视为空对象（对应 TS `req.body ?? {}` 的属性访问语义）。
func decodeBodyObj(r *http.Request) (map[string]any, error) {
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
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, err
	}
	if m, ok := v.(map[string]any); ok && m != nil {
		return m, nil
	}
	return map[string]any{}, nil
}

func writeBodyError(w http.ResponseWriter, err error) {
	if errors.Is(err, errBodyTooLarge) {
		writeError(w, http.StatusRequestEntityTooLarge, "bad_request", "请求体过大")
		return
	}
	writeError(w, http.StatusBadRequest, "bad_request", "请求体不是合法 JSON: "+err.Error())
}

// authAccount 每账号 token 鉴权 + 路径 accountId 绑定校验（对应 TS authAccount）。
func (g *Gateway) authAccount(w http.ResponseWriter, r *http.Request, accountID string) bool {
	token := ExtractToken(r.Header, r.URL.Query().Get("token"))
	resolved, err := g.auth.ResolveToken(r.Context(), token)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return false
	}
	if resolved == nil {
		writeError(w, http.StatusUnauthorized, "unauthorized", "account token 缺失或错误")
		return false
	}
	if resolved.AccountID != "" && resolved.AccountID != accountID {
		writeError(w, http.StatusForbidden, "forbidden", "token 与 accountId 不匹配")
		return false
	}
	if g.presence.Get(accountID).Transport == "http" || !g.presence.IsWsConnected(accountID) {
		g.presence.TouchHTTP(accountID)
	}
	return true
}

// registerHTTPRoutes 注册 HTTP 兜底路由。
func (g *Gateway) registerHTTPRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /v1/gateway/{accountId}/hello", g.handleHTTPHello)
	mux.HandleFunc("POST /v1/gateway/{accountId}/events", g.handleHTTPEvents)
	mux.HandleFunc("GET /v1/gateway/{accountId}/outbound", g.handleHTTPOutbound)
	mux.HandleFunc("POST /v1/gateway/{accountId}/outbound/{key}/ack", g.handleHTTPAck)
	mux.HandleFunc("POST /v1/gateway/{accountId}/heartbeat", g.handleHTTPHeartbeat)
	mux.HandleFunc("PUT /v1/gateway/{accountId}/media/{key}", g.handleHTTPMediaPut)
	mux.HandleFunc("GET /v1/gateway/{accountId}/media/{key}", g.handleHTTPMediaGet)
	mux.HandleFunc("GET /v1/gateway/{accountId}/config", g.handleHTTPConfig)
}

// handleHTTPHello POST /v1/gateway/{accountId}/hello（对应 TS hello 路由）。
func (g *Gateway) handleHTTPHello(w http.ResponseWriter, r *http.Request) {
	accountID := r.PathValue("accountId")
	if !g.authAccount(w, r, accountID) {
		return
	}
	b, err := decodeBodyObj(r)
	if err != nil {
		writeBodyError(w, err)
		return
	}
	if v, ok := b["accountId"].(string); ok && v != accountID {
		writeError(w, http.StatusForbidden, "forbidden", "body.accountId 与路径不一致")
		return
	}
	ctx := r.Context()
	account, err := g.repo.GetAccount(ctx, accountID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if account != nil && account.Status == domain.AccountBanned {
		writeError(w, http.StatusForbidden, "account_banned", fmt.Sprintf("账号已被禁用: %s", accountID))
		return
	}
	listenGroups, err := g.repo.ListGroupsByAccount(ctx, accountID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if listenGroups == nil {
		listenGroups = []int64{}
	}
	if err := g.repo.HeartbeatAccount(ctx, accountID, g.now()); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	var clientVersion string
	if v, ok := b["clientVersion"].(string); ok {
		clientVersion = v
	}
	groups := []int64{}
	if arr, ok := b["groups"].([]any); ok {
		for _, x := range arr {
			if f, ok := x.(float64); ok {
				groups = append(groups, int64(f))
			}
		}
	}
	titles := parseWatchedGroupTitles(b["watchedGroups"])
	for id := range titles {
		found := false
		for _, existing := range groups {
			if existing == id {
				found = true
				break
			}
		}
		if !found {
			groups = append(groups, id)
		}
	}
	g.presence.HttpHello(accountID, PresenceHelloInfo{ClientVersion: clientVersion, Groups: groups, GroupTitles: titles})
	writeJSON(w, http.StatusOK, NewHelloOkFrame(accountID, listenGroups, g.nowMs()))
}

// handleHTTPEvents POST /v1/gateway/{accountId}/events（对应 TS events 路由）。
func (g *Gateway) handleHTTPEvents(w http.ResponseWriter, r *http.Request) {
	accountID := r.PathValue("accountId")
	if !g.authAccount(w, r, accountID) {
		return
	}
	b, err := decodeBodyObj(r)
	if err != nil {
		writeBodyError(w, err)
		return
	}
	rawEvents, ok := b["events"].([]any)
	if !ok || len(rawEvents) == 0 {
		writeError(w, http.StatusBadRequest, "bad_request", "缺少 events 数组")
		return
	}
	events := make([]GatewayEvent, 0, len(rawEvents))
	for _, raw := range rawEvents {
		ev, errMsg := ValidateGatewayEvent(raw)
		if errMsg != "" {
			writeError(w, http.StatusBadRequest, "bad_request", errMsg)
			return
		}
		if ev.AccountID != "" && ev.AccountID != accountID {
			writeError(w, http.StatusForbidden, "forbidden", "event.accountId 与路径不一致")
			return
		}
		events = append(events, ev)
	}
	results := g.processGatewayEvents(r.Context(), accountID, events)
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}

// parseLimit 对应 TS Math.min(100, Math.max(1, Number(q.limit ?? 20) || 20))。
func parseLimit(raw string) int {
	n := 20.0
	if raw != "" {
		if f, err := strconv.ParseFloat(strings.TrimSpace(raw), 64); err == nil && !math.IsNaN(f) && f != 0 {
			n = f
		}
	}
	if n < 1 {
		n = 1
	}
	if n > 100 {
		n = 100
	}
	return int(n)
}

// parseWaitMs 对应 TS Math.min(25, Math.max(0, Number(q.wait ?? 0) || 0)) * 1000。
func parseWaitMs(raw string) time.Duration {
	n := 0.0
	if raw != "" {
		if f, err := strconv.ParseFloat(strings.TrimSpace(raw), 64); err == nil && !math.IsNaN(f) && f != 0 {
			n = f
		}
	}
	if n < 0 {
		n = 0
	}
	if n > 25 {
		n = 25
	}
	return time.Duration(n * float64(time.Second))
}

// handleHTTPOutbound GET /v1/gateway/{accountId}/outbound（对应 TS outbound 路由）。
func (g *Gateway) handleHTTPOutbound(w http.ResponseWriter, r *http.Request) {
	accountID := r.PathValue("accountId")
	if !g.authAccount(w, r, accountID) {
		return
	}
	// 同一账号同一时刻只走一种传输：WS 在线时不允许 HTTP 拉取，避免一条消息被两边各发一次
	if g.HasConnection(accountID) {
		writeError(w, http.StatusConflict, "ws_connected", "该账号已有 WS 连接；请断开 WS 或改用 WS 接收 outbound")
		return
	}
	q := r.URL.Query()
	limit := parseLimit(q.Get("limit"))
	wait := parseWaitMs(q.Get("wait"))
	ctx := r.Context()
	var recs []domain.OutboundRecord
	var err error
	if wait > 0 {
		recs, err = g.hub.waitForOutbound(ctx, accountID, wait, limit)
	} else {
		recs, err = g.outbound.Pull(ctx, accountID, limit)
	}
	if err != nil {
		if ctx.Err() != nil {
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if len(recs) > 0 {
		g.presence.RecordOutboundPushed(accountID, len(recs))
	}
	items := make([]OutboundItem, 0, len(recs))
	for _, rec := range recs {
		items = append(items, ToOutboundItem(rec))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

// handleHTTPAck POST /v1/gateway/{accountId}/outbound/{key}/ack（对应 TS ack 路由）。
func (g *Gateway) handleHTTPAck(w http.ResponseWriter, r *http.Request) {
	accountID := r.PathValue("accountId")
	key := r.PathValue("key")
	if !g.authAccount(w, r, accountID) {
		return
	}
	ctx := r.Context()
	rec, err := g.repo.GetOutbound(ctx, key)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if rec == nil {
		writeError(w, http.StatusNotFound, "not_found", fmt.Sprintf("未知下行 key: %s", key))
		return
	}
	if rec.AccountID != accountID {
		writeError(w, http.StatusForbidden, "forbidden", "该下行不属于此账号")
		return
	}
	b, err := decodeBodyObj(r)
	if err != nil {
		writeBodyError(w, err)
		return
	}
	g.presence.RecordOutboundAcked(accountID)
	var sentMsgID *int64
	if f, ok := b["sentMsgId"].(float64); ok {
		n := int64(f)
		sentMsgID = &n
	}
	var errStr string
	if v, ok := b["error"].(string); ok {
		errStr = v
	}
	okVal, _ := b["ok"].(bool)
	res, err := g.outbound.Ack(ctx, key, service.OutboundAckInput{
		OK:        okVal,
		SentMsgID: sentMsgID,
		Error:     errStr,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if res.Outcome == "SENT" || res.Outcome == "RETRY" {
		// 同群 FIFO：唤醒可能挂着的长轮询 / 本地连接推送下一条
		g.hub.wakeWaiters(accountID)
		go func() {
			_, _ = g.hub.pushNow(ctx, accountID)
		}()
	}
	writeJSON(w, http.StatusOK, res)
}

// handleHTTPHeartbeat POST /v1/gateway/{accountId}/heartbeat（对应 TS heartbeat 路由）。
func (g *Gateway) handleHTTPHeartbeat(w http.ResponseWriter, r *http.Request) {
	accountID := r.PathValue("accountId")
	if !g.authAccount(w, r, accountID) {
		return
	}
	b, err := decodeBodyObj(r)
	if err != nil {
		writeBodyError(w, err)
		return
	}
	at := g.now()
	if err := g.repo.HeartbeatAccount(r.Context(), accountID, at); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	var queued *int64
	if f, ok := b["queued"].(float64); ok {
		n := int64(f)
		queued = &n
	}
	var cv *string
	if v, ok := b["clientVersion"].(string); ok {
		s := v
		cv = &s
	}
	g.presence.Heartbeat(accountID, PresenceHeartbeat{Queued: queued, ClientVersion: cv})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "at": domain.FormatISO(at)})
}

// handleHTTPMediaPut PUT /v1/gateway/{accountId}/media/{key}（超大图两步上传，对应 TS PUT media 路由）。
func (g *Gateway) handleHTTPMediaPut(w http.ResponseWriter, r *http.Request) {
	accountID := r.PathValue("accountId")
	key := r.PathValue("key")
	if !g.authAccount(w, r, accountID) {
		return
	}
	if g.media == nil {
		writeError(w, http.StatusNotImplemented, "not_configured", "未配置 media store")
		return
	}
	b, err := decodeBodyObj(r)
	if err != nil {
		writeBodyError(w, err)
		return
	}
	b64 := ""
	if v, ok := b["base64"].(string); ok {
		b64 = v
	}
	if b64 == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "缺少 base64")
		return
	}
	if jsStringLen(b64) > MaxMediaBase64Len {
		writeError(w, http.StatusRequestEntityTooLarge, "too_large", "图片超过 4MB（原图）")
		return
	}
	if !mediaBase64Re.MatchString(b64) {
		writeError(w, http.StatusBadRequest, "bad_request", "base64 非法")
		return
	}
	mime := "image/jpeg"
	if v, ok := b["mime"].(string); ok && v != "" {
		mime = v
	}
	if err := g.media.Put(r.Context(), key, media.Item{Base64: b64, Mime: mime}); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleHTTPMediaGet GET /v1/gateway/{accountId}/media/{key}（对应 TS GET media 路由）。
func (g *Gateway) handleHTTPMediaGet(w http.ResponseWriter, r *http.Request) {
	accountID := r.PathValue("accountId")
	key := r.PathValue("key")
	if !g.authAccount(w, r, accountID) {
		return
	}
	if g.media == nil {
		writeError(w, http.StatusNotImplemented, "not_configured", "未配置 media store")
		return
	}
	item, err := g.media.Get(r.Context(), key)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if item == nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "not_found"})
		return
	}
	writeJSON(w, http.StatusOK, item)
}

type configResponse struct {
	AccountID       string  `json:"accountId"`
	ServerTime      int64   `json:"serverTime"`
	ListenGroups    []int64 `json:"listenGroups"`
	MaxMediaBytes   int     `json:"maxMediaBytes"`
	ProtocolVersion int     `json:"protocolVersion"`
}

// handleHTTPConfig GET /v1/gateway/{accountId}/config（对应 TS config 路由）。
func (g *Gateway) handleHTTPConfig(w http.ResponseWriter, r *http.Request) {
	accountID := r.PathValue("accountId")
	if !g.authAccount(w, r, accountID) {
		return
	}
	listenGroups, err := g.repo.ListGroupsByAccount(r.Context(), accountID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if listenGroups == nil {
		listenGroups = []int64{}
	}
	writeJSON(w, http.StatusOK, configResponse{
		AccountID:       accountID,
		ServerTime:      g.nowMs(),
		ListenGroups:    listenGroups,
		MaxMediaBytes:   MaxMediaBytes,
		ProtocolVersion: ProtocolVersion,
	})
}
