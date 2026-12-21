// Package web 内嵌管理后台前端构建产物（Vite 产物 internal/web/dist）并按 docs/05 §6 托管：
//
//	/admin      → 302 /admin/
//	/admin/...  → 静态文件直出（assets/* 长缓存）；未命中且非资源路径 → 回 index.html（history 路由回退）
//	WEB_DIR 非空 → 用外部目录覆盖内嵌 dist（便于不改二进制替换前端）
//
// CSP 见 docs/05 §7：default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'
// （Element Plus 需要 inline style）。
package web

import (
	"embed"
	"io/fs"
	"net/http"
	"os"
	"path"
	"strings"
)

// Dist 内嵌的前端构建产物（internal/web/dist）。前端子任务用 vite build 覆盖该目录。
//
//go:embed all:dist
var Dist embed.FS

// ContentSecurityPolicy 管理后台页面的 CSP（docs/05 §7 第 2 条）。
const ContentSecurityPolicy = "default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'"

// FS 返回以 dist 根为起点的文件系统：webDir 非空时用 os.DirFS(webDir) 覆盖内嵌产物。
func FS(webDir string) fs.FS {
	if webDir != "" {
		return os.DirFS(webDir)
	}
	sub, err := fs.Sub(Dist, "dist")
	if err != nil {
		// all:dist 保证 dist 存在；这里仅作兜底。
		return Dist
	}
	return sub
}

// Handler 返回托管 /admin 页面的 http.Handler（需挂在 "/admin" 与 "/admin/" 上，由调用方路由）。
// 返回的 handler 只处理以 /admin 开头的路径。
func Handler(webDir string) http.Handler {
	return newHandler(FS(webDir))
}

func newHandler(fsys fs.FS) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		// /admin → 302 /admin/（保留查询串）
		if p == "/admin" {
			target := "/admin/"
			if r.URL.RawQuery != "" {
				target += "?" + r.URL.RawQuery
			}
			http.Redirect(w, r, target, http.StatusFound)
			return
		}
		if !strings.HasPrefix(p, "/admin/") {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", ContentSecurityPolicy)
		w.Header().Set("Referrer-Policy", "same-origin")

		rel := strings.TrimPrefix(p, "/admin/")
		// 清理路径，防止 ../ 穿越；fs.FS 本身也拒绝非法路径。
		rel = strings.TrimPrefix(path.Clean("/"+rel), "/")
		if rel == "" || rel == "." {
			serveIndex(w, r, fsys)
			return
		}
		// 带扩展名或位于 assets/ 下的视为静态资源：命中直出，未命中 404（不回退 index.html）。
		if isAssetPath(rel) {
			data, err := fs.ReadFile(fsys, rel)
			if err != nil {
				http.NotFound(w, r)
				return
			}
			setAssetCacheHeaders(w, rel)
			w.Header().Set("Content-Type", contentTypeByExt(rel))
			w.WriteHeader(http.StatusOK)
			if r.Method != http.MethodHead {
				_, _ = w.Write(data)
			}
			return
		}
		// 其它 /admin/* 路径：若恰好是静态文件（如 vite 的 public 下文件）则直出，否则回退 index.html。
		if info, err := fs.Stat(fsys, rel); err == nil && !info.IsDir() {
			data, err := fs.ReadFile(fsys, rel)
			if err == nil {
				w.Header().Set("Cache-Control", "no-cache")
				w.Header().Set("Content-Type", contentTypeByExt(rel))
				w.WriteHeader(http.StatusOK)
				if r.Method != http.MethodHead {
					_, _ = w.Write(data)
				}
				return
			}
		}
		serveIndex(w, r, fsys)
	})
}

func serveIndex(w http.ResponseWriter, r *http.Request, fsys fs.FS) {
	data, err := fs.ReadFile(fsys, "index.html")
	if err != nil {
		http.Error(w, "admin frontend not built", http.StatusNotFound)
		return
	}
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(data)
	}
}

// isAssetPath 判断是否按静态资源处理（不回退 index.html）：
// assets/ 目录下任何文件，或路径末段带扩展名（如 favicon.ico、robots.txt）。
func isAssetPath(rel string) bool {
	if strings.HasPrefix(rel, "assets/") {
		return true
	}
	base := path.Base(rel)
	return strings.Contains(base, ".")
}

func setAssetCacheHeaders(w http.ResponseWriter, rel string) {
	if strings.HasPrefix(rel, "assets/") {
		// Vite 产物 assets/ 下文件名带内容 hash，可长缓存。
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		return
	}
	w.Header().Set("Cache-Control", "no-cache")
}

func contentTypeByExt(rel string) string {
	switch strings.ToLower(path.Ext(rel)) {
	case ".html":
		return "text/html; charset=utf-8"
	case ".js", ".mjs":
		return "text/javascript; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".json":
		return "application/json; charset=utf-8"
	case ".svg":
		return "image/svg+xml"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".ico":
		return "image/x-icon"
	case ".woff":
		return "font/woff"
	case ".woff2":
		return "font/woff2"
	case ".ttf":
		return "font/ttf"
	case ".map":
		return "application/json; charset=utf-8"
	case ".txt":
		return "text/plain; charset=utf-8"
	default:
		return "application/octet-stream"
	}
}
