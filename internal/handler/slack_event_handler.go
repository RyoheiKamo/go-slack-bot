// Package handler は HTTP のエンドポイントを定義する。
package handler

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"

	"github.com/RyoheiKamo/go-slack-bot/internal/service"
)

// maxSlackBodyBytes を超えるリクエストボディは受け付けない。
const maxSlackBodyBytes = 1 << 20

type signatureVerifier interface {
	Verify(timestamp, signature string, body []byte) bool
}

type eventHandler interface {
	Handle(ctx context.Context, eventID string, event service.SlackEvent) error
}

type slackEventRequest struct {
	Type      string             `json:"type"`
	Challenge string             `json:"challenge"`
	EventID   string             `json:"event_id"`
	Event     service.SlackEvent `json:"event"`
}

// SlackEventHandler は POST /api/slack/events を処理する。
// 署名を検証し、url_verification には challenge を返し、
// event_callback は SlackEventService に渡してすぐに 200 を返す（重い処理はジョブで行う）。
type SlackEventHandler struct {
	verifier signatureVerifier
	events   eventHandler
}

func NewSlackEventHandler(verifier signatureVerifier, events eventHandler) *SlackEventHandler {
	return &SlackEventHandler{verifier: verifier, events: events}
}

func (h *SlackEventHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxSlackBodyBytes))
	if err != nil {
		http.Error(w, "Bad Request", http.StatusBadRequest)

		return
	}

	if !h.verifier.Verify(
		r.Header.Get("X-Slack-Request-Timestamp"),
		r.Header.Get("X-Slack-Signature"),
		body,
	) {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)

		return
	}

	var req slackEventRequest
	if err := json.Unmarshal(body, &req); err != nil {
		http.Error(w, "Bad Request", http.StatusBadRequest)

		return
	}

	switch req.Type {
	case "url_verification":
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.WriteString(w, req.Challenge)

		return

	case "event_callback":
		if err := h.events.Handle(r.Context(), req.EventID, req.Event); err != nil {
			slog.Error("Slack event handling failed", "event_id", req.EventID, "error", err.Error())
			http.Error(w, "Internal Server Error", http.StatusInternalServerError)

			return
		}
	}

	writeOK(w)
}

func writeOK(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, `{"ok":true}`)
}

// NewRouter はアプリのルーティングを返す。
// register には、ほかのルート（管理 API など）を登録する関数を渡す。
func NewRouter(slackEvents http.Handler, register ...func(*http.ServeMux)) http.Handler {
	mux := http.NewServeMux()

	for _, f := range register {
		f(mux)
	}

	mux.Handle("POST /api/slack/events", slackEvents)
	// 以前の Request URL（/slack/events）で設定済みの Slack アプリ向けの互換パス
	mux.Handle("POST /slack/events", slackEvents)

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeOK(w)
	})

	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "go-slack-bot\n")
	})

	return mux
}
