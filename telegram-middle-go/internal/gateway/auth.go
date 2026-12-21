// 账号鉴权：每账号独立 token（tg_accounts.token_hash = sha256(token)）→ accountId 绑定。
// 全局 API_TOKEN 仅作本地开发兜底（此时 accountId 由请求路径 / hello 帧提供），生产请为每个账号配独立 token。
//
// 对应 TS src/gateway/accountAuth.ts。
package gateway

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"net/http"
	"strings"

	"telegram-cs-go/internal/repo"
)

// HashAccountToken 计算账号 token 的 sha256 十六进制摘要（对应 TS hashAccountToken）。
func HashAccountToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// ResolvedAuth 鉴权结果（对应 TS ResolvedAuth）。
type ResolvedAuth struct {
	// AccountID 每账号 token 绑定的账号；全局 API_TOKEN 兜底时为 ""（由路径 / hello 帧提供 accountId）
	AccountID string
	// ViaGlobal 是否由全局 API_TOKEN 兜底通过
	ViaGlobal bool
}

// AccountAuthOptions 鉴权选项（对应 TS AccountAuthOptions）。
type AccountAuthOptions struct {
	// GlobalAPIToken 全局兜底 token（对应环境变量 API_TOKEN）；空串 = 不启用兜底
	GlobalAPIToken string
}

// AccountAuth 账号 token 鉴权器（对应 TS AccountAuth）。
type AccountAuth struct {
	repo        repo.Repository
	globalToken string
}

// NewAccountAuth 创建鉴权器（对应 TS new AccountAuth）。
func NewAccountAuth(r repo.Repository, opts *AccountAuthOptions) *AccountAuth {
	var o AccountAuthOptions
	if opts != nil {
		o = *opts
	}
	return &AccountAuth{repo: r, globalToken: o.GlobalAPIToken}
}

// isGlobalToken 常量时间比较全局兜底 token（对应 TS isGlobalToken）。
func (a *AccountAuth) isGlobalToken(token string) bool {
	if a.globalToken == "" {
		return false
	}
	if len(token) != len(a.globalToken) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(token), []byte(a.globalToken)) == 1
}

// ResolveToken 解析 token：先按 sha256 查每账号 token，再核对全局兜底 token。
// 未通过返回 (nil, nil)；仓储错误返回 (nil, err)。对应 TS resolveToken。
func (a *AccountAuth) ResolveToken(ctx context.Context, token string) (*ResolvedAuth, error) {
	if token == "" {
		return nil, nil
	}
	acc, err := a.repo.FindAccountByTokenHash(ctx, HashAccountToken(token))
	if err != nil {
		return nil, err
	}
	if acc != nil {
		return &ResolvedAuth{AccountID: acc.AccountID, ViaGlobal: false}, nil
	}
	if a.isGlobalToken(token) {
		return &ResolvedAuth{AccountID: "", ViaGlobal: true}, nil
	}
	return nil, nil
}

// ExtractToken 从请求头 / 查询参数取 token：
// Authorization: Bearer → x-account-token → x-api-token → ?token=。对应 TS extractToken。
func ExtractToken(headers http.Header, queryToken string) string {
	auth := headers.Get("Authorization")
	if len(auth) > 7 && strings.EqualFold(auth[:7], "bearer ") {
		t := strings.TrimSpace(auth[7:])
		if t != "" {
			return t
		}
	}
	if acc := headers.Get("X-Account-Token"); acc != "" {
		return acc
	}
	if api := headers.Get("X-Api-Token"); api != "" {
		return api
	}
	if queryToken != "" {
		return queryToken
	}
	return ""
}
