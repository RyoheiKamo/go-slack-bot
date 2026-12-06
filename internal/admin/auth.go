package admin

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/mail"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/RyoheiKamo/go-slack-bot/internal/repository"
)

const (
	// SessionCookieName はセッション ID を入れる Cookie（JavaScript からは読めない）。
	SessionCookieName = "go_slack_bot_session"

	// XSRFCookieName は CSRF トークンを入れる Cookie（React が読んで X-XSRF-TOKEN ヘッダーに入れる）。
	XSRFCookieName = "XSRF-TOKEN"

	xsrfHeaderName = "X-XSRF-TOKEN"

	invalidCredentialsMessage = "メールアドレスまたはパスワードが正しくありません。"
)

// dummyPasswordHash は、存在しないメールアドレスでも bcrypt の比較を行い、
// 応答時間からアカウントの有無が分からないようにするためのハッシュ。
var dummyPasswordHash, _ = bcrypt.GenerateFromPassword([]byte("dummy-password-for-timing"), bcrypt.DefaultCost)

type ctxKey int

const (
	ctxSession ctxKey = iota
	ctxUser
)

func sessionFrom(ctx context.Context) *Session {
	s, _ := ctx.Value(ctxSession).(*Session)

	return s
}

func userFrom(ctx context.Context) *repository.User {
	u, _ := ctx.Value(ctxUser).(*repository.User)

	return u
}

// withSession は Cookie のセッションを読み込み、あれば Cookie の有効期限を延ばす。
func (h *Handler) withSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var id string
		if c, err := r.Cookie(SessionCookieName); err == nil {
			id = c.Value
		}

		sess, err := h.sessions.Get(r.Context(), id)
		if err != nil {
			writeServerError(w, r, err)

			return
		}

		if sess != nil {
			h.setSessionCookies(w, sess)
			r = r.WithContext(context.WithValue(r.Context(), ctxSession, sess))
		}

		next.ServeHTTP(w, r)
	})
}

// verifyCSRF は状態を変えるリクエストの X-XSRF-TOKEN を確かめる。不一致なら 419。
func (h *Handler) verifyCSRF(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			next.ServeHTTP(w, r)

			return
		}

		sess := sessionFrom(r.Context())
		token := r.Header.Get(xsrfHeaderName)

		if sess == nil || token == "" || subtle.ConstantTimeCompare([]byte(token), []byte(sess.CSRFToken)) != 1 {
			writeMessage(w, 419, "CSRF token mismatch.")

			return
		}

		next.ServeHTTP(w, r)
	})
}

// requireAuth はログイン中のユーザーを読み込む。未ログインなら 401。
func (h *Handler) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sess := sessionFrom(r.Context())
		if sess == nil || sess.UserID == 0 {
			writeMessage(w, http.StatusUnauthorized, "Unauthenticated.")

			return
		}

		user, err := h.users.FindByID(r.Context(), sess.UserID)
		if err != nil && !errors.Is(err, repository.ErrNotFound) {
			writeServerError(w, r, err)

			return
		}

		// ログイン後にユーザーが削除された、またはパスワードが変わった場合は、セッションを消して未ログインに戻す
		if user == nil || subtle.ConstantTimeCompare(
			[]byte(sess.PasswordFingerprint), []byte(passwordFingerprint(user.Password)),
		) != 1 {
			if err := h.sessions.Destroy(r.Context(), sess.ID); err != nil {
				writeServerError(w, r, err)

				return
			}

			h.replaceSessionCookies(w, nil)
			writeMessage(w, http.StatusUnauthorized, "Unauthenticated.")

			return
		}

		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxUser, user)))
	})
}

// csrfCookie は GET /sanctum/csrf-cookie。セッションがなければ作り、Cookie を返す。
func (h *Handler) csrfCookie(w http.ResponseWriter, r *http.Request) {
	if sessionFrom(r.Context()) == nil {
		sess, err := h.sessions.New(r.Context())
		if err != nil {
			writeServerError(w, r, err)

			return
		}

		h.setSessionCookies(w, sess)
	}

	w.WriteHeader(http.StatusNoContent)
}

type loginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

type userPayload struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Email string `json:"email"`
}

func toUserPayload(u *repository.User) userPayload {
	return userPayload{ID: u.ID, Name: u.Name, Email: u.Email}
}

// login は POST /api/admin/login。
func (h *Handler) login(w http.ResponseWriter, r *http.Request) {
	var req loginRequest

	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<16))
	if err == nil && len(body) > 0 {
		_ = json.Unmarshal(body, &req)
	}

	// 同じメールアドレスと IP の組み合わせで 1 分 5 回まで（成功・失敗を問わず数える）
	allowed, retryAfter, err := h.limiter.Hit(r.Context(), strings.ToLower(req.Email)+"|"+h.clientIP(r))
	if err != nil {
		writeServerError(w, r, err)

		return
	}

	if !allowed {
		w.Header().Set("Retry-After", strconv.Itoa(int(retryAfter.Round(time.Second).Seconds())))
		writeMessage(w, http.StatusTooManyRequests, "Too Many Attempts.")

		return
	}

	if errs := validateLogin(req); len(errs) > 0 {
		writeValidationErrors(w, errs)

		return
	}

	user, err := h.users.FindByEmail(r.Context(), req.Email)

	switch {
	case errors.Is(err, repository.ErrNotFound):
		_ = bcrypt.CompareHashAndPassword(dummyPasswordHash, []byte(req.Password))
		user = nil
	case err != nil:
		writeServerError(w, r, err)

		return
	case bcrypt.CompareHashAndPassword(normalizeBcrypt(user.Password), []byte(req.Password)) != nil:
		user = nil
	}

	if user == nil {
		slog.Warn("Admin login failed", "email", req.Email, "ip", h.clientIP(r))
		writeValidationErrors(w, map[string][]string{"email": {invalidCredentialsMessage}})

		return
	}

	// セッション固定攻撃を防ぐため、ログインのたびにセッションと CSRF トークンを作り直す
	if old := sessionFrom(r.Context()); old != nil {
		if err := h.sessions.Destroy(r.Context(), old.ID); err != nil {
			writeServerError(w, r, err)

			return
		}
	}

	sess, err := h.sessions.New(r.Context())
	if err != nil {
		writeServerError(w, r, err)

		return
	}

	sess.UserID = user.ID
	sess.PasswordFingerprint = passwordFingerprint(user.Password)

	if err := h.sessions.Save(r.Context(), sess); err != nil {
		writeServerError(w, r, err)

		return
	}

	h.replaceSessionCookies(w, sess)

	slog.Info("Admin login succeeded", "user_id", user.ID)

	writeJSON(w, http.StatusOK, dataResponse{Data: toUserPayload(user)})
}

// logout は POST /api/admin/logout。
func (h *Handler) logout(w http.ResponseWriter, r *http.Request) {
	if sess := sessionFrom(r.Context()); sess != nil {
		if err := h.sessions.Destroy(r.Context(), sess.ID); err != nil {
			writeServerError(w, r, err)

			return
		}
	}

	h.replaceSessionCookies(w, nil)
	w.WriteHeader(http.StatusNoContent)
}

// me は GET /api/admin/me。
func (h *Handler) me(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, dataResponse{Data: toUserPayload(userFrom(r.Context()))})
}

func validateLogin(req loginRequest) map[string][]string {
	errs := map[string][]string{}

	switch {
	case strings.TrimSpace(req.Email) == "":
		errs["email"] = []string{"メールアドレスを入力してください。"}
	case !isEmail(req.Email):
		errs["email"] = []string{"メールアドレスの形式が正しくありません。"}
	}

	if req.Password == "" {
		errs["password"] = []string{"パスワードを入力してください。"}
	}

	return errs
}

func isEmail(s string) bool {
	addr, err := mail.ParseAddress(s)

	return err == nil && addr.Address == s
}

// writeValidationErrors は Laravel と同じ形の 422 を返す。
func writeValidationErrors(w http.ResponseWriter, errs map[string][]string) {
	message := ""

	for _, field := range []string{"email", "password"} {
		if m := errs[field]; len(m) > 0 {
			message = m[0]

			break
		}
	}

	writeJSON(w, http.StatusUnprocessableEntity, map[string]any{
		"message": message,
		"errors":  errs,
	})
}

// normalizeBcrypt は PHP の bcrypt（$2y$）を Go の bcrypt が読める形（$2a$）にする。
// 中身は同じアルゴリズムなので、Laravel 版で作ったパスワードもそのまま使える。
func normalizeBcrypt(hash string) []byte {
	if strings.HasPrefix(hash, "$2y$") {
		return []byte("$2a$" + hash[4:])
	}

	return []byte(hash)
}

// clientIP はリクエスト元の IP を返す。
//
// 直接の接続元が信頼するプロキシ（TRUSTED_PROXIES）のときだけ X-Forwarded-For を読み、
// 右から見て最初の「信頼するプロキシではない」IP を使う。それ以外は X-Forwarded-For を信用しない
// （利用者が自由に書き換えられるため）。
func (h *Handler) clientIP(r *http.Request) string {
	remote := r.RemoteAddr
	if host, _, err := net.SplitHostPort(remote); err == nil {
		remote = host
	}

	if !h.isTrustedProxy(remote) {
		return remote
	}

	var hops []string
	for _, v := range r.Header.Values("X-Forwarded-For") {
		for _, hop := range strings.Split(v, ",") {
			if hop = strings.TrimSpace(hop); hop != "" {
				hops = append(hops, hop)
			}
		}
	}

	for i := len(hops) - 1; i >= 0; i-- {
		addr, err := netip.ParseAddr(hops[i])
		if err != nil {
			// 形式が正しくない値より左は信用できない
			return remote
		}

		if !h.isTrustedProxy(addr.String()) {
			return addr.Unmap().String()
		}
	}

	return remote
}

func (h *Handler) isTrustedProxy(ip string) bool {
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return false
	}

	addr = addr.Unmap()

	for _, p := range h.trustedProxies {
		if p.Contains(addr) {
			return true
		}
	}

	return false
}

func (h *Handler) setSessionCookies(w http.ResponseWriter, sess *Session) {
	maxAge := int(h.sessions.TTL().Seconds())

	http.SetCookie(w, h.cookie(SessionCookieName, sess.ID, maxAge, true))
	http.SetCookie(w, h.cookie(XSRFCookieName, sess.CSRFToken, maxAge, false))
}

// replaceSessionCookies は、このレスポンスですでに付けた Cookie を消してから付け直す。
// sess が nil なら Cookie を削除する。
func (h *Handler) replaceSessionCookies(w http.ResponseWriter, sess *Session) {
	w.Header().Del("Set-Cookie")

	if sess != nil {
		h.setSessionCookies(w, sess)

		return
	}

	http.SetCookie(w, h.cookie(SessionCookieName, "", -1, true))
	http.SetCookie(w, h.cookie(XSRFCookieName, "", -1, false))
}

func (h *Handler) cookie(name, value string, maxAge int, httpOnly bool) *http.Cookie {
	return &http.Cookie{
		Name:     name,
		Value:    value,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: httpOnly,
		Secure:   h.secureCookies,
		SameSite: http.SameSiteLaxMode,
	}
}
