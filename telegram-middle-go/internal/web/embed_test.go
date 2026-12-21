package web

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

func sampleFS() fstest.MapFS {
	return fstest.MapFS{
		"index.html":                 {Data: []byte("<html>index</html>")},
		"assets/app-abc123.js":       {Data: []byte("console.log(1)")},
		"assets/app-abc123.css":      {Data: []byte("body{}")},
		"favicon.ico":                {Data: []byte("ico")},
		"robots.txt":                 {Data: []byte("User-agent: *")},
		"assets/nested/chunk-def.js": {Data: []byte("chunk")},
	}
}

func TestAdminRedirect(t *testing.T) {
	h := newHandler(sampleFS())
	req := httptest.NewRequest(http.MethodGet, "/admin?x=1", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusFound {
		t.Fatalf("status = %d", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "/admin/?x=1" {
		t.Fatalf("location = %q", loc)
	}
}

func TestAdminIndexAndFallback(t *testing.T) {
	h := newHandler(sampleFS())
	for _, p := range []string{"/admin/", "/admin/dashboard", "/admin/accounts/acc1", "/admin/settings/rates"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
		if rec.Code != 200 {
			t.Fatalf("%s status = %d", p, rec.Code)
		}
		if body := rec.Body.String(); !strings.Contains(body, "index") {
			t.Fatalf("%s body = %q", p, body)
		}
		if cc := rec.Header().Get("Cache-Control"); cc != "no-cache" {
			t.Fatalf("%s cache-control = %q", p, cc)
		}
		if csp := rec.Header().Get("Content-Security-Policy"); csp != ContentSecurityPolicy {
			t.Fatalf("%s csp = %q", p, csp)
		}
		if strings.Contains(ContentSecurityPolicy, "unsafe-eval") {
			t.Fatal("CSP must not allow unsafe-eval")
		}
		if !strings.Contains(ContentSecurityPolicy, "style-src 'self' 'unsafe-inline'") {
			t.Fatalf("CSP style-src missing unsafe-inline: %q", ContentSecurityPolicy)
		}
	}
}

func TestAdminAssetsCaching(t *testing.T) {
	h := newHandler(sampleFS())
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/admin/assets/app-abc123.js", nil))
	if rec.Code != 200 || rec.Body.String() != "console.log(1)" {
		t.Fatalf("asset status=%d body=%q", rec.Code, rec.Body.String())
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "public, max-age=31536000, immutable" {
		t.Fatalf("asset cache-control = %q", cc)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/javascript") {
		t.Fatalf("asset content-type = %q", ct)
	}
	// 嵌套 assets 同样长缓存
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/admin/assets/nested/chunk-def.js", nil))
	if rec.Code != 200 || rec.Header().Get("Cache-Control") != "public, max-age=31536000, immutable" {
		t.Fatalf("nested asset status=%d cc=%q", rec.Code, rec.Header().Get("Cache-Control"))
	}
	// 缺失的 assets 文件 → 404（不回退 index.html）
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/admin/assets/missing.js", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing asset status = %d", rec.Code)
	}
	// public 下静态文件直出
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/admin/favicon.ico", nil))
	if rec.Code != 200 || rec.Body.String() != "ico" {
		t.Fatalf("favicon status=%d body=%q", rec.Code, rec.Body.String())
	}
}

func TestAdminPathTraversalAndMethods(t *testing.T) {
	h := newHandler(sampleFS())
	// 穿越尝试：清理后回退 index.html（不会读到 dist 之外）
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/admin/../../etc/passwd", nil))
	if rec.Code == 200 && strings.Contains(rec.Body.String(), "root:") {
		t.Fatal("path traversal leaked file")
	}
	// 非 GET/HEAD → 405
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/admin/", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST status = %d", rec.Code)
	}
	// 非 /admin 路径 → 404
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/other", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("other path status = %d", rec.Code)
	}
	// HEAD 返回头无 body
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodHead, "/admin/", nil))
	if rec.Code != 200 || rec.Body.Len() != 0 {
		t.Fatalf("HEAD status=%d bodyLen=%d", rec.Code, rec.Body.Len())
	}
}

func TestEmbeddedDistHasIndex(t *testing.T) {
	// 校验内嵌占位 index.html 存在，且 Handler("") 走内嵌产物
	rec := httptest.NewRecorder()
	Handler("").ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/admin/", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "<html") {
		t.Fatalf("embedded index status=%d body=%q", rec.Code, rec.Body.String())
	}
}

func TestWebDirOverride(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "assets"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("<html>external</html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "assets", "x.js"), []byte("ext"), 0o644); err != nil {
		t.Fatal(err)
	}
	h := Handler(dir)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/admin/", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "external") {
		t.Fatalf("webdir index status=%d body=%q", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/admin/assets/x.js", nil))
	if rec.Code != 200 || rec.Body.String() != "ext" {
		t.Fatalf("webdir asset status=%d body=%q", rec.Code, rec.Body.String())
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "public, max-age=31536000, immutable" {
		t.Fatalf("webdir asset cache-control = %q", cc)
	}
}
