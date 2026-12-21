// 管理后台鉴权（docs/05 §5.2）：单密码登录（ADMIN_TOKEN）、HMAC 签名会话 cookie、登录限流。
//
//	POST /v1/admin/login   {token} → 204 + Set-Cookie（失败 401；限流 429；未配置 ADMIN_TOKEN 503）
//	POST /v1/admin/logout  → 204，清 cookie
//	GET  /v1/admin/me      → 200 {ok:true, actor:'admin', auth:'cookie'|'token'|'open'}；否则 401
//
// 会话 cookie：admin_session=<base64url(JSON{exp,iat,nonce})>.<base64url(HMAC-SHA256(secret, payload))>；
// secret = ADMIN_SESSION_SECRET，空则 sha256(ADMIN_TOKEN + ":session")；有效期 12h；服务端无状态。
package api

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	adminCookieName  = "admin_session"
	adminSessionTTL  = 12 * time.Hour
	loginWindow      = time.Minute
	loginMaxFailures = 5
)

// adminSessionPayload 会话 cookie 载荷（exp / iat 为 Unix 毫秒）。
type adminSessionPayload struct {
	Exp   int64  `json:"exp"`
	Iat   int64  `json:"iat"`
	Nonce string `json:"nonce"`
}

// sessionSecret 返回会话签名密钥：
//
//	base   = ADMIN_SESSION_SECRET，空则 sha256(ADMIN_TOKEN + ":session")
//	secret = sha256(base || ":" || sha256(ADMIN_TOKEN))
//
// 文档 §5.2 的公式是 HMAC(ADMIN_SESSION_SECRET 或 sha256(ADMIN_TOKEN+":session"), payload)，
// 这里额外混入 ADMIN_TOKEN 的摘要，以满足「改 ADMIN_TOKEN 或 ADMIN_SESSION_SECRET 后旧会话全部失效」：
// 只改 ADMIN_SESSION_SECRET 时 base 变化，只改 ADMIN_TOKEN 时第二项变化，两者都会让旧签名失效。
func (s *Server) sessionSecret() []byte {
	base := s.deps.SessionSecret
	if base == "" {
		sum := sha256.Sum256([]byte(s.deps.AdminToken + ":session"))
		base = string(sum[:])
	}
	tokenSum := sha256.Sum256([]byte(s.deps.AdminToken))
	mix := sha256.Sum256([]byte(base + ":" + hex.EncodeToString(tokenSum[:])))
	return mix[:]
}

func (s *Server) signSession(payload string) string {
	mac := hmac.New(sha256.New, s.sessionSecret())
	_, _ = mac.Write([]byte(payload))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// mintSessionCookie 生成新的会话 cookie（12h）。
func (s *Server) mintSessionCookie(r *http.Request, now time.Time) (*http.Cookie, error) {
	nonce := make([]byte, 16)
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(adminSessionPayload{
		Exp:   now.Add(adminSessionTTL).UnixMilli(),
		Iat:   now.UnixMilli(),
		Nonce: hex.EncodeToString(nonce),
	})
	if err != nil {
		return nil, err
	}
	p := base64.RawURLEncoding.EncodeToString(raw)
	value := p + "." + s.signSession(p)
	return &http.Cookie{
		Name:     adminCookieName,
		Value:    value,
		Path:     "/",
		MaxAge:   int(adminSessionTTL.Seconds()),
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   s.cookieSecure(r),
	}, nil
}

// cookieSecure HTTPS（r.TLS 非空或反代声明 X-Forwarded-Proto: https）或 ADMIN_COOKIE_SECURE=1 时加 Secure。
func (s *Server) cookieSecure(r *http.Request) bool {
	if s.deps.CookieSecure || r.TLS != nil {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https")
}

// verifySessionCookie 校验 cookie 值：签名正确且未过期。
func (s *Server) verifySessionCookie(value string, now time.Time) bool {
	p, sig, ok := strings.Cut(value, ".")
	if !ok || p == "" || sig == "" {
		return false
	}
	expected := s.signSession(p)
	if subtle.ConstantTimeCompare([]byte(sig), []byte(expected)) != 1 {
		return false
	}
	raw, err := base64.RawURLEncoding.DecodeString(p)
	if err != nil {
		return false
	}
	var payload adminSessionPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return false
	}
	if payload.Exp <= now.UnixMilli() {
		return false
	}
	return true
}

// tokenDigestEqual 对两个 token 做 sha256 后常量时间比较（不泄露长度差异）。
func tokenDigestEqual(a, b string) bool {
	ha := sha256.Sum256([]byte(a))
	hb := sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(ha[:], hb[:]) == 1
}

// handleAdminLogin POST /v1/admin/login
func (s *Server) handleAdminLogin(w http.ResponseWriter, r *http.Request) {
	if s.deps.AdminToken == "" {
		writeError(w, http.StatusServiceUnavailable, "login_disabled", "服务端未配置 ADMIN_TOKEN，无法登录")
		return
	}
	ip := remoteIP(r)
	now := s.now()
	if s.loginLimiter.blocked(ip, now) {
		writeError(w, http.StatusTooManyRequests, "too_many_attempts", "尝试过于频繁，请 1 分钟后再试")
		return
	}
	body, err := decodeJSONObject(r)
	if err != nil {
		s.writeDecodeError(w, err)
		return
	}
	token, _ := body["token"].(string)
	if token == "" || !tokenDigestEqual(token, s.deps.AdminToken) {
		s.loginLimiter.fail(ip, now)
		writeError(w, http.StatusUnauthorized, "unauthorized", "Token 不正确")
		return
	}
	cookie, err := s.mintSessionCookie(r, now)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	s.loginLimiter.reset(ip)
	http.SetCookie(w, cookie)
	w.WriteHeader(http.StatusNoContent)
}

// handleAdminLogout POST /v1/admin/logout → 204，清 cookie（Max-Age=0）。
func (s *Server) handleAdminLogout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     adminCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1, // 输出 Max-Age=0
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   s.cookieSecure(r),
	})
	w.WriteHeader(http.StatusNoContent)
}

// handleAdminMe GET /v1/admin/me → {ok:true, actor:'admin', auth:'cookie'|'token'}。
// 未配置 ADMIN_TOKEN/ADMIN_SESSION_SECRET 的本机放行（open）按接口契约归入 'token'。
func (s *Server) handleAdminMe(w http.ResponseWriter, r *http.Request) {
	auth := string(authKindFrom(r.Context()))
	if auth != string(authKindCookie) {
		auth = string(authKindToken)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "actor": "admin", "auth": auth})
}

// remoteIP 取请求来源 IP（RemoteAddr 去端口；不信任 X-Forwarded-For，防伪造绕过限流/本机判定）。
func remoteIP(r *http.Request) string {
	host := r.RemoteAddr
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return strings.Trim(host, "[]")
}

// loginLimiter 登录失败限流：同 IP 1 分钟最多 5 次失败，超出返回 429（docs/05 §5.2、§7 第 6 条）。
// 进程内存实现（单实例足够）。
type loginLimiter struct {
	mu       sync.Mutex
	attempts map[string][]time.Time
}

func newLoginLimiter() *loginLimiter {
	return &loginLimiter{attempts: map[string][]time.Time{}}
}

// prune 去掉窗口外的记录（调用方持锁）。
func (l *loginLimiter) prune(ip string, now time.Time) []time.Time {
	cutoff := now.Add(-loginWindow)
	list := l.attempts[ip]
	keep := list[:0]
	for _, t := range list {
		if t.After(cutoff) {
			keep = append(keep, t)
		}
	}
	if len(keep) == 0 {
		delete(l.attempts, ip)
		return nil
	}
	l.attempts[ip] = keep
	return keep
}

// blocked 该 IP 在最近 1 分钟内是否已失败达到上限。
func (l *loginLimiter) blocked(ip string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.prune(ip, now)) >= loginMaxFailures
}

// fail 记录一次失败；同时清理过期 IP，防止 map 无限增长。
func (l *loginLimiter) fail(ip string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.attempts) > 4096 {
		for k := range l.attempts {
			l.prune(k, now)
		}
	}
	l.attempts[ip] = append(l.prune(ip, now), now)
}

// reset 登录成功后清除该 IP 的失败记录。
func (l *loginLimiter) reset(ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.attempts, ip)
}
