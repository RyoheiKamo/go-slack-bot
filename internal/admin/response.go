package admin

import (
	"database/sql"
	"encoding/json"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"time"
)

// perPage は一覧の 1 ページあたりの件数。
const perPage = 20

type listMeta struct {
	CurrentPage int `json:"current_page"`
	LastPage    int `json:"last_page"`
	PerPage     int `json:"per_page"`
	Total       int `json:"total"`
}

type listResponse struct {
	Data any      `json:"data"`
	Meta listMeta `json:"meta"`
}

type dataResponse struct {
	Data any `json:"data"`
}

func newMeta(page, total int) listMeta {
	last := int(math.Ceil(float64(total) / perPage))
	if last < 1 {
		last = 1
	}

	return listMeta{CurrentPage: page, LastPage: last, PerPage: perPage, Total: total}
}

// pageParam は ?page= を読む。数字でない・1 未満なら 1。
func pageParam(r *http.Request) int {
	n, err := strconv.Atoi(r.URL.Query().Get("page"))
	if err != nil || n < 1 {
		return 1
	}

	return n
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)

	if err := json.NewEncoder(w).Encode(v); err != nil {
		slog.Error("failed to write admin response", "error", err.Error())
	}
}

func writeMessage(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"message": message})
}

func writeServerError(w http.ResponseWriter, r *http.Request, err error) {
	slog.Error("Admin API request failed", "method", r.Method, "path", r.URL.Path, "error", err.Error())
	writeMessage(w, http.StatusInternalServerError, "Server Error")
}

// isoTime は Laravel の JSON と同じ形式（UTC、マイクロ秒まで）で日時を返す。
func isoTime(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.000000Z")
}

func nullTime(t sql.NullTime) *string {
	if !t.Valid {
		return nil
	}

	s := isoTime(t.Time)

	return &s
}

func nullString(s sql.NullString) *string {
	if !s.Valid {
		return nil
	}

	return &s.String
}
