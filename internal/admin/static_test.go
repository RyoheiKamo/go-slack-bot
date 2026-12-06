package admin

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newTestStatic(t *testing.T) *http.ServeMux {
	t.Helper()

	dir := t.TempDir()

	files := map[string]string{
		"index.html":       `<!doctype html><div id="root"></div>`,
		"favicon.svg":      `<svg></svg>`,
		"assets/app-1.js":  `console.log("app")`,
		"assets/app-1.css": `body{}`,
	}

	for name, body := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	s, err := NewStaticHandler(dir)
	if err != nil {
		t.Fatal(err)
	}

	mux := http.NewServeMux()
	s.Register(mux)

	return mux
}

func TestStaticHandler(t *testing.T) {
	mux := newTestStatic(t)

	tests := []struct {
		path        string
		status      int
		body        string
		contentType string
		cache       string
	}{
		{"/admin/", 200, `<div id="root">`, "text/html", "no-cache"},
		{"/admin/index.html", 200, `<div id="root">`, "text/html", "no-cache"},
		// React Router の画面は index.html を返す
		{"/admin/login", 200, `<div id="root">`, "text/html", "no-cache"},
		{"/admin/conversations/12", 200, `<div id="root">`, "text/html", "no-cache"},
		{"/admin/failed-jobs/9b2f6c1e-0000-4000-8000-000000000001", 200, `<div id="root">`, "text/html", "no-cache"},
		// ディレクトリは一覧を出さずに index.html
		{"/admin/assets/", 200, `<div id="root">`, "text/html", "no-cache"},
		{"/admin/assets/app-1.js", 200, `console.log`, "javascript", "immutable"},
		{"/admin/assets/app-1.css", 200, `body{}`, "text/css", "immutable"},
		{"/admin/favicon.svg", 200, `<svg>`, "image/svg+xml", "no-cache"},
		// ファイルが見つからないときは HTML を返さない
		{"/admin/assets/missing.js", 404, "", "", ""},
		{"/admin/missing.png", 404, "", "", ""},
		// ディレクトリの外は読めない
		{"/admin/../go.mod", 404, "", "", ""},
	}

	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tt.path, nil)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)

			if tt.path == "/admin/../go.mod" {
				// ServeMux がパスを整えてリダイレクトするか、404 になる。どちらでも中身は返さない
				if rec.Code == 200 {
					t.Fatalf("status = 200 for %s", tt.path)
				}

				return
			}

			if rec.Code != tt.status {
				t.Fatalf("status = %d, want %d", rec.Code, tt.status)
			}

			if tt.status != 200 {
				return
			}

			if !strings.Contains(rec.Body.String(), tt.body) {
				t.Errorf("body = %q", rec.Body.String())
			}

			if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, tt.contentType) {
				t.Errorf("Content-Type = %q", ct)
			}

			if cc := rec.Header().Get("Cache-Control"); !strings.Contains(cc, tt.cache) {
				t.Errorf("Cache-Control = %q", cc)
			}

			if rec.Header().Get("X-Frame-Options") != "DENY" || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
				t.Errorf("security headers = %v", rec.Header())
			}

			if strings.Contains(tt.contentType, "html") && !strings.Contains(rec.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'") {
				t.Errorf("CSP = %q", rec.Header().Get("Content-Security-Policy"))
			}
		})
	}
}

func TestStaticHandler_RedirectsAdminWithoutSlash(t *testing.T) {
	mux := newTestStatic(t)

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/admin", nil))

	if rec.Code != http.StatusMovedPermanently || rec.Header().Get("Location") != "/admin/" {
		t.Fatalf("status = %d location = %q", rec.Code, rec.Header().Get("Location"))
	}
}

func TestStaticHandler_DoesNotShadowAdminAPI(t *testing.T) {
	mux := newTestStatic(t)
	mux.HandleFunc("GET /api/admin/me", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	})

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/admin/me", nil))

	if rec.Code != http.StatusTeapot {
		t.Fatalf("status = %d", rec.Code)
	}
}

func TestNewStaticHandler_RequiresIndex(t *testing.T) {
	if _, err := NewStaticHandler(t.TempDir()); err == nil {
		t.Fatal("expected error when index.html is missing")
	}
}

func TestClientIP(t *testing.T) {
	h := &Handler{trustedProxies: []netip.Prefix{
		netip.MustParsePrefix("10.0.0.0/8"),
		netip.MustParsePrefix("127.0.0.1/32"),
	}}

	tests := []struct {
		name   string
		remote string
		xff    []string
		want   string
	}{
		{"direct connection ignores X-Forwarded-For", "203.0.113.5:1234", []string{"198.51.100.1"}, "203.0.113.5"},
		{"trusted proxy uses X-Forwarded-For", "10.0.0.2:1234", []string{"198.51.100.1"}, "198.51.100.1"},
		{"spoofed left-most value is ignored", "10.0.0.2:1234", []string{"1.1.1.1, 198.51.100.1"}, "198.51.100.1"},
		{"multiple trusted hops are skipped", "127.0.0.1:1234", []string{"198.51.100.1, 10.0.0.3"}, "198.51.100.1"},
		{"multiple headers are joined", "10.0.0.2:1234", []string{"1.1.1.1", "198.51.100.1"}, "198.51.100.1"},
		{"no header falls back to proxy", "10.0.0.2:1234", nil, "10.0.0.2"},
		{"invalid value falls back to proxy", "10.0.0.2:1234", []string{"not-an-ip"}, "10.0.0.2"},
		{"IPv4-mapped IPv6", "[::ffff:10.0.0.2]:1234", []string{"::ffff:198.51.100.1"}, "198.51.100.1"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "/api/admin/login", nil)
			r.RemoteAddr = tt.remote

			for _, v := range tt.xff {
				r.Header.Add("X-Forwarded-For", v)
			}

			if got := h.clientIP(r); got != tt.want {
				t.Errorf("clientIP = %q, want %q", got, tt.want)
			}
		})
	}
}
