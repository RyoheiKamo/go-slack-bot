package admin

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"strconv"

	"github.com/RyoheiKamo/go-slack-bot/internal/repository"
)

// UserStore は管理画面のログインユーザーを読む。
type UserStore interface {
	FindByEmail(ctx context.Context, email string) (*repository.User, error)
	FindByID(ctx context.Context, id int64) (*repository.User, error)
}

// QueryStore は管理画面の一覧・詳細を読む。
type QueryStore interface {
	ListConversations(ctx context.Context, f repository.ConversationFilter, p repository.Page) ([]repository.ConversationSummary, int, error)
	FindConversation(ctx context.Context, id int64) (*repository.ConversationSummary, []repository.ConversationMessageRow, error)
	ListSlackUsers(ctx context.Context, f repository.SlackUserFilter, p repository.Page) ([]repository.SlackUserRow, int, error)
	ListSlackChannels(ctx context.Context, f repository.SlackChannelFilter, p repository.Page) ([]repository.SlackChannelRow, int, error)
}

// Handler は管理 API の HTTP ハンドラ。
type Handler struct {
	users          UserStore
	queries        QueryStore
	failedJobs     FailedJobStore
	sessions       *SessionStore
	limiter        *LoginLimiter
	secureCookies  bool
	trustedProxies []netip.Prefix
}

// Options は Handler の設定。
type Options struct {
	Users      UserStore
	Queries    QueryStore
	FailedJobs FailedJobStore
	Sessions   *SessionStore
	Limiter    *LoginLimiter
	// SecureCookies は Cookie に Secure 属性を付けるか（HTTPS で公開するときは true）。
	SecureCookies bool
	// TrustedProxies は X-Forwarded-For を信用するプロキシ（リバースプロキシの後ろで動かすとき）。
	TrustedProxies []netip.Prefix
}

func NewHandler(o Options) *Handler {
	return &Handler{
		users:          o.Users,
		queries:        o.Queries,
		failedJobs:     o.FailedJobs,
		sessions:       o.Sessions,
		limiter:        o.Limiter,
		secureCookies:  o.SecureCookies,
		trustedProxies: o.TrustedProxies,
	}
}

// Register は管理 API のルートを mux に登録する。
func (h *Handler) Register(mux *http.ServeMux) {
	// セッションの読み込み → CSRF の確認 →（必要なら）ログインの確認、の順に通す
	guest := func(f http.HandlerFunc) http.Handler {
		return h.withSession(h.verifyCSRF(f))
	}
	auth := func(f http.HandlerFunc) http.Handler {
		return guest(h.requireAuth(f).ServeHTTP)
	}

	mux.Handle("GET /sanctum/csrf-cookie", guest(h.csrfCookie))

	mux.Handle("POST /api/admin/login", guest(h.login))
	mux.Handle("POST /api/admin/logout", auth(h.logout))
	mux.Handle("GET /api/admin/me", auth(h.me))

	mux.Handle("GET /api/admin/conversations", auth(h.listConversations))
	mux.Handle("GET /api/admin/conversations/{id}", auth(h.showConversation))
	mux.Handle("GET /api/admin/slack-users", auth(h.listSlackUsers))
	mux.Handle("GET /api/admin/slack-channels", auth(h.listSlackChannels))

	mux.Handle("GET /api/admin/failed-jobs", auth(h.listFailedJobs))
	mux.Handle("GET /api/admin/failed-jobs/{uuid}", auth(h.showFailedJob))
	mux.Handle("POST /api/admin/failed-jobs/{uuid}/retry", auth(h.retryFailedJob))
	mux.Handle("DELETE /api/admin/failed-jobs/{uuid}", auth(h.deleteFailedJob))

	// 上のどれにも当たらない /api/admin/ は JSON の 404 にする
	mux.HandleFunc("/api/admin/", func(w http.ResponseWriter, _ *http.Request) {
		writeMessage(w, http.StatusNotFound, "Not Found")
	})
}

func page(r *http.Request) (int, repository.Page) {
	n := pageParam(r)

	return n, repository.Page{Number: n, PerPage: perPage}
}

type conversationPayload struct {
	ID            int64   `json:"id"`
	Channel       string  `json:"channel"`
	ThreadTs      string  `json:"thread_ts"`
	MessageCount  int     `json:"message_count"`
	LatestMessage *string `json:"latest_message"`
	StartedAt     *string `json:"started_at"`
	CreatedAt     *string `json:"created_at"`
	UpdatedAt     *string `json:"updated_at"`
}

type conversationMessagePayload struct {
	ID               int64  `json:"id"`
	MessageID        string `json:"message_id"`
	Role             string `json:"role"`
	Content          string `json:"content"`
	MessageCreatedAt string `json:"message_created_at"`
}

type conversationDetailPayload struct {
	conversationPayload
	Messages []conversationMessagePayload `json:"messages"`
}

func toConversationPayload(c *repository.ConversationSummary) conversationPayload {
	return conversationPayload{
		ID:            c.ID,
		Channel:       c.Channel,
		ThreadTs:      c.ThreadTs,
		MessageCount:  c.MessageCount,
		LatestMessage: nullString(c.LatestMessage),
		StartedAt:     nullTime(c.StartedAt),
		CreatedAt:     nullTime(c.CreatedAt),
		UpdatedAt:     nullTime(c.UpdatedAt),
	}
}

// listConversations は GET /api/admin/conversations（?channel= ?thread_ts= ?page=）。
func (h *Handler) listConversations(w http.ResponseWriter, r *http.Request) {
	n, p := page(r)
	q := r.URL.Query()

	list, total, err := h.queries.ListConversations(r.Context(), repository.ConversationFilter{
		Channel:  q.Get("channel"),
		ThreadTs: q.Get("thread_ts"),
	}, p)
	if err != nil {
		writeServerError(w, r, err)

		return
	}

	data := make([]conversationPayload, 0, len(list))
	for i := range list {
		data = append(data, toConversationPayload(&list[i]))
	}

	writeJSON(w, http.StatusOK, listResponse{Data: data, Meta: newMeta(n, total)})
}

// showConversation は GET /api/admin/conversations/{id}。
func (h *Handler) showConversation(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		writeMessage(w, http.StatusNotFound, "Not Found")

		return
	}

	c, messages, err := h.queries.FindConversation(r.Context(), id)
	if errors.Is(err, repository.ErrNotFound) {
		writeMessage(w, http.StatusNotFound, "Not Found")

		return
	}

	if err != nil {
		writeServerError(w, r, err)

		return
	}

	detail := conversationDetailPayload{
		conversationPayload: toConversationPayload(c),
		Messages:            make([]conversationMessagePayload, 0, len(messages)),
	}

	for _, m := range messages {
		detail.Messages = append(detail.Messages, conversationMessagePayload{
			ID:               m.ID,
			MessageID:        m.MessageID,
			Role:             m.Role,
			Content:          m.Content,
			MessageCreatedAt: isoTime(m.MessageCreatedAt),
		})
	}

	writeJSON(w, http.StatusOK, dataResponse{Data: detail})
}

type slackUserPayload struct {
	ID           int64   `json:"id"`
	SlackUserID  string  `json:"slack_user_id"`
	DisplayName  *string `json:"display_name"`
	RealName     *string `json:"real_name"`
	FirstUsedAt  *string `json:"first_used_at"`
	LastUsedAt   *string `json:"last_used_at"`
	MessageCount int     `json:"message_count"`
	CreatedAt    *string `json:"created_at"`
	UpdatedAt    *string `json:"updated_at"`
}

// listSlackUsers は GET /api/admin/slack-users（?slack_user_id= ?display_name= ?page=）。
func (h *Handler) listSlackUsers(w http.ResponseWriter, r *http.Request) {
	n, p := page(r)
	q := r.URL.Query()

	list, total, err := h.queries.ListSlackUsers(r.Context(), repository.SlackUserFilter{
		SlackUserID: q.Get("slack_user_id"),
		DisplayName: q.Get("display_name"),
	}, p)
	if err != nil {
		writeServerError(w, r, err)

		return
	}

	data := make([]slackUserPayload, 0, len(list))
	for _, u := range list {
		data = append(data, slackUserPayload{
			ID:           u.ID,
			SlackUserID:  u.SlackUserID,
			DisplayName:  nullString(u.DisplayName),
			RealName:     nullString(u.RealName),
			FirstUsedAt:  nullTime(u.FirstUsedAt),
			LastUsedAt:   nullTime(u.LastUsedAt),
			MessageCount: u.MessageCount,
			CreatedAt:    nullTime(u.CreatedAt),
			UpdatedAt:    nullTime(u.UpdatedAt),
		})
	}

	writeJSON(w, http.StatusOK, listResponse{Data: data, Meta: newMeta(n, total)})
}

type slackChannelPayload struct {
	ID             int64   `json:"id"`
	SlackChannelID string  `json:"slack_channel_id"`
	Name           *string `json:"name"`
	FirstUsedAt    *string `json:"first_used_at"`
	LastUsedAt     *string `json:"last_used_at"`
	CreatedAt      *string `json:"created_at"`
	UpdatedAt      *string `json:"updated_at"`
}

// listSlackChannels は GET /api/admin/slack-channels（?slack_channel_id= ?name= ?page=）。
func (h *Handler) listSlackChannels(w http.ResponseWriter, r *http.Request) {
	n, p := page(r)
	q := r.URL.Query()

	list, total, err := h.queries.ListSlackChannels(r.Context(), repository.SlackChannelFilter{
		SlackChannelID: q.Get("slack_channel_id"),
		Name:           q.Get("name"),
	}, p)
	if err != nil {
		writeServerError(w, r, err)

		return
	}

	data := make([]slackChannelPayload, 0, len(list))
	for _, c := range list {
		data = append(data, slackChannelPayload{
			ID:             c.ID,
			SlackChannelID: c.SlackChannelID,
			Name:           nullString(c.Name),
			FirstUsedAt:    nullTime(c.FirstUsedAt),
			LastUsedAt:     nullTime(c.LastUsedAt),
			CreatedAt:      nullTime(c.CreatedAt),
			UpdatedAt:      nullTime(c.UpdatedAt),
		})
	}

	writeJSON(w, http.StatusOK, listResponse{Data: data, Meta: newMeta(n, total)})
}
