package gateway

import (
	"context"
	"net/http"
	"testing"
	"time"

	"telegram-cs-go/internal/repo"
	"telegram-cs-go/internal/scenario"
)

func authTestRepo(t *testing.T) *repo.MemoryRepository {
	t.Helper()
	pack, err := scenario.LoadDir("../../scenario-packs/pix")
	if err != nil {
		t.Fatalf("加载场景包失败: %v", err)
	}
	return repo.NewMemory(pack, &repo.MemoryOptions{Now: func() time.Time { return time.UnixMilli(1767607200000).UTC() }})
}

func TestHashAccountToken(t *testing.T) {
	// sha256("abc") = ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad
	if got := HashAccountToken("abc"); got != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" {
		t.Fatalf("HashAccountToken(abc) = %s", got)
	}
}

func TestExtractToken(t *testing.T) {
	cases := []struct {
		name    string
		headers map[string]string
		query   string
		want    string
	}{
		{"bearer", map[string]string{"Authorization": "Bearer tok1"}, "", "tok1"},
		{"bearer 小写与大写混合", map[string]string{"Authorization": "bEaReR tok2"}, "", "tok2"},
		{"bearer 带首尾空白", map[string]string{"Authorization": "Bearer   tok3  "}, "", "tok3"},
		{"bearer 空 token 回退 x-account-token", map[string]string{"Authorization": "Bearer   ", "x-account-token": "acc"}, "", "acc"},
		{"非 bearer 回退", map[string]string{"Authorization": "Basic x", "x-account-token": "acc"}, "", "acc"},
		{"x-account-token 优先于 x-api-token", map[string]string{"x-account-token": "acc", "x-api-token": "api"}, "", "acc"},
		{"x-api-token", map[string]string{"x-api-token": "api"}, "", "api"},
		{"query 兜底", map[string]string{}, "qtok", "qtok"},
		{"全部缺失", map[string]string{}, "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := http.Header{}
			for k, v := range tc.headers {
				h.Set(k, v)
			}
			if got := ExtractToken(h, tc.query); got != tc.want {
				t.Fatalf("ExtractToken = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestAccountAuthResolveToken(t *testing.T) {
	ctx := context.Background()
	r := authTestRepo(t)
	_ = r.SetAccountToken(ctx, "acc1", HashAccountToken("tok-acc1-xxxx"))
	auth := NewAccountAuth(r, &AccountAuthOptions{GlobalAPIToken: "global-api-token"})

	// 每账号 token
	res, err := auth.ResolveToken(ctx, "tok-acc1-xxxx")
	if err != nil || res == nil || res.AccountID != "acc1" || res.ViaGlobal {
		t.Fatalf("resolve per-account: %+v, %v", res, err)
	}
	// 全局兜底
	res, err = auth.ResolveToken(ctx, "global-api-token")
	if err != nil || res == nil || res.AccountID != "" || !res.ViaGlobal {
		t.Fatalf("resolve global: %+v, %v", res, err)
	}
	// 错误 token
	res, err = auth.ResolveToken(ctx, "wrong-token")
	if err != nil || res != nil {
		t.Fatalf("resolve wrong: %+v, %v", res, err)
	}
	// 空 token
	res, err = auth.ResolveToken(ctx, "")
	if err != nil || res != nil {
		t.Fatalf("resolve empty: %+v, %v", res, err)
	}
	// 未配置全局 token 时不兜底
	authNoGlobal := NewAccountAuth(r, nil)
	res, err = authNoGlobal.ResolveToken(ctx, "global-api-token")
	if err != nil || res != nil {
		t.Fatalf("resolve without global: %+v, %v", res, err)
	}
}
