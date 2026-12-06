package admin

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path"
	"strings"
	"time"
)

// staticPrefix は管理画面（ビルド済みの React アプリ）を配信するパス。
// admin/vite.config.ts の base と合わせる。
const staticPrefix = "/admin/"

// contentSecurityPolicy は管理画面の HTML に付ける CSP。
// ビルド結果は同じオリジンの JS / CSS だけを読み込み、インラインのスクリプトを使わない。
const contentSecurityPolicy = "default-src 'self'; " +
	"script-src 'self'; " +
	"style-src 'self'; " +
	"img-src 'self' data:; " +
	"connect-src 'self'; " +
	"object-src 'none'; " +
	"base-uri 'self'; " +
	"form-action 'self'; " +
	"frame-ancestors 'none'"

// StaticHandler は管理画面のビルド結果（admin/dist）を配信する。
//
//   - ファイルがあればそのまま返す（/admin/assets/ はファイル名にハッシュが入るので長くキャッシュさせる）
//   - ファイルがなく、拡張子もないパス（/admin/conversations/1 など）は index.html を返す
//     （画面の切り替えは React Router が行うため）
type StaticHandler struct {
	files fs.FS
	index []byte
	// modTime は index.html の更新日時（If-Modified-Since への応答に使う）。
	modTime time.Time
}

// NewStaticHandler は dir（admin/dist）を配信するハンドラを作る。index.html がなければエラー。
func NewStaticHandler(dir string) (*StaticHandler, error) {
	files := os.DirFS(dir)

	index, err := fs.ReadFile(files, "index.html")
	if err != nil {
		return nil, fmt.Errorf("admin static files: %w (run `npm run build` in admin/)", err)
	}

	info, err := fs.Stat(files, "index.html")
	if err != nil {
		return nil, fmt.Errorf("admin static files: %w", err)
	}

	return &StaticHandler{files: files, index: index, modTime: info.ModTime()}, nil
}

// Register は管理画面のルートを mux に登録する。
func (s *StaticHandler) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /admin", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, staticPrefix, http.StatusMovedPermanently)
	})
	mux.Handle("GET "+staticPrefix, s)
}

func (s *StaticHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	setSecurityHeaders(w)

	name := strings.TrimPrefix(path.Clean(r.URL.Path), "/admin")
	name = strings.TrimPrefix(name, "/")

	if name != "" && name != "index.html" && fs.ValidPath(name) {
		info, err := fs.Stat(s.files, name)

		switch {
		case err == nil && !info.IsDir():
			if strings.HasPrefix(name, "assets/") {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			} else {
				w.Header().Set("Cache-Control", "no-cache")
			}

			http.ServeFileFS(w, r, s.files, name)

			return

		case err != nil && !errors.Is(err, fs.ErrNotExist):
			writeServerError(w, r, err)

			return
		}

		// JS や画像などのファイルが見つからないときは HTML を返さずに 404 にする
		if strings.HasPrefix(name, "assets/") || path.Ext(name) != "" {
			http.NotFound(w, r)

			return
		}
	}

	// index.html は毎回確認させる（新しいビルドの JS を確実に読ませるため）
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", contentSecurityPolicy)
	http.ServeContent(w, r, "index.html", s.modTime, bytes.NewReader(s.index))
}

func setSecurityHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "same-origin")
}
