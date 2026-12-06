package admin

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/hibiken/asynq"
	"github.com/redis/go-redis/v9"
	"golang.org/x/crypto/bcrypt"

	"github.com/RyoheiKamo/go-slack-bot/internal/job"
	"github.com/RyoheiKamo/go-slack-bot/internal/repository"
)

const (
	testEmail    = "admin@example.com"
	testPassword = "password123"
)

type fakeUsers struct {
	users []*repository.User
}

func (f *fakeUsers) FindByEmail(_ context.Context, email string) (*repository.User, error) {
	for _, u := range f.users {
		if strings.EqualFold(u.Email, email) {
			return u, nil
		}
	}

	return nil, repository.ErrNotFound
}

func (f *fakeUsers) FindByID(_ context.Context, id int64) (*repository.User, error) {
	for _, u := range f.users {
		if u.ID == id {
			return u, nil
		}
	}

	return nil, repository.ErrNotFound
}

type fakeQueries struct {
	lastConversationFilter repository.ConversationFilter
	lastPage               repository.Page
}

var testTime = time.Date(2026, 12, 1, 1, 2, 3, 456789000, time.UTC)

func validTime(t time.Time) sql.NullTime { return sql.NullTime{Time: t, Valid: true} }

func (f *fakeQueries) ListConversations(_ context.Context, filter repository.ConversationFilter, p repository.Page) ([]repository.ConversationSummary, int, error) {
	f.lastConversationFilter = filter
	f.lastPage = p

	return []repository.ConversationSummary{{
		ID: 1, Channel: "C1", ThreadTs: "1.1", MessageCount: 2,
		LatestMessage: sql.NullString{String: "hello", Valid: true},
		StartedAt:     validTime(testTime), CreatedAt: validTime(testTime), UpdatedAt: validTime(testTime),
	}}, 41, nil
}

func (f *fakeQueries) FindConversation(_ context.Context, id int64) (*repository.ConversationSummary, []repository.ConversationMessageRow, error) {
	if id != 1 {
		return nil, nil, repository.ErrNotFound
	}

	return &repository.ConversationSummary{ID: 1, Channel: "C1", ThreadTs: "1.1", MessageCount: 1, CreatedAt: validTime(testTime), UpdatedAt: validTime(testTime)},
		[]repository.ConversationMessageRow{{ID: 10, MessageID: "m1", Role: "user", Content: "hi", MessageCreatedAt: testTime}},
		nil
}

func (f *fakeQueries) ListSlackUsers(context.Context, repository.SlackUserFilter, repository.Page) ([]repository.SlackUserRow, int, error) {
	return []repository.SlackUserRow{{ID: 1, SlackUserID: "U1", MessageCount: 3}}, 1, nil
}

func (f *fakeQueries) ListSlackChannels(context.Context, repository.SlackChannelFilter, repository.Page) ([]repository.SlackChannelRow, int, error) {
	return []repository.SlackChannelRow{{ID: 1, SlackChannelID: "C1", Name: sql.NullString{String: "general", Valid: true}}}, 1, nil
}

type testEnv struct {
	users     *fakeUsers
	server    *httptest.Server
	client    *http.Client
	queries   *fakeQueries
	inspector *asynq.Inspector
	asynq     *asynq.Client
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	opt := asynq.RedisClientOpt{Addr: mr.Addr()}
	inspector := asynq.NewInspector(opt)
	client := asynq.NewClient(opt)

	t.Cleanup(func() {
		_ = inspector.Close()
		_ = client.Close()
	})

	hash, err := bcrypt.GenerateFromPassword([]byte(testPassword), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}

	queries := &fakeQueries{}
	users := &fakeUsers{users: []*repository.User{{ID: 7, Name: "admin", Email: testEmail, Password: string(hash)}}}

	h := NewHandler(Options{
		Users:      users,
		Queries:    queries,
		FailedJobs: NewAsynqFailedJobStore(inspector),
		Sessions:   NewSessionStore(rdb, time.Hour),
		Limiter:    NewLoginLimiter(rdb, 5, time.Minute),
	})

	mux := http.NewServeMux()
	h.Register(mux)

	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}

	return &testEnv{
		users:     users,
		server:    srv,
		client:    &http.Client{Jar: jar},
		queries:   queries,
		inspector: inspector,
		asynq:     client,
	}
}

func (e *testEnv) cookie(t *testing.T, name string) string {
	t.Helper()

	u, _ := url.Parse(e.server.URL)

	for _, c := range e.client.Jar.Cookies(u) {
		if c.Name == name {
			return c.Value
		}
	}

	return ""
}

// do は React の apiFetch と同じように、状態を変えるリクエストへ X-XSRF-TOKEN を付けて送る。
func (e *testEnv) do(t *testing.T, method, path string, body any) (int, map[string]any) {
	t.Helper()

	var r io.Reader

	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}

		r = bytes.NewReader(b)
	}

	req, err := http.NewRequest(method, e.server.URL+path, r)
	if err != nil {
		t.Fatal(err)
	}

	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")

	if method != http.MethodGet {
		if token := e.cookie(t, XSRFCookieName); token != "" {
			req.Header.Set(xsrfHeaderName, token)
		}
	}

	res, err := e.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()

	raw, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}

	var out map[string]any
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("%s %s: invalid JSON %q", method, path, raw)
		}
	}

	return res.StatusCode, out
}

func (e *testEnv) login(t *testing.T) {
	t.Helper()

	if status, _ := e.do(t, http.MethodGet, "/sanctum/csrf-cookie", nil); status != http.StatusNoContent {
		t.Fatalf("csrf-cookie status = %d", status)
	}

	status, body := e.do(t, http.MethodPost, "/api/admin/login", map[string]string{"email": testEmail, "password": testPassword})
	if status != http.StatusOK {
		t.Fatalf("login status = %d body = %v", status, body)
	}
}

func TestAuthFlow(t *testing.T) {
	e := newTestEnv(t)

	if status, body := e.do(t, http.MethodGet, "/api/admin/me", nil); status != http.StatusUnauthorized || body["message"] != "Unauthenticated." {
		t.Fatalf("me before login = %d %v", status, body)
	}

	// CSRF Cookie を取る前のログインは 419
	if status, _ := e.do(t, http.MethodPost, "/api/admin/login", map[string]string{"email": testEmail, "password": testPassword}); status != 419 {
		t.Fatalf("login without csrf = %d, want 419", status)
	}

	if status, _ := e.do(t, http.MethodGet, "/sanctum/csrf-cookie", nil); status != http.StatusNoContent {
		t.Fatalf("csrf-cookie = %d", status)
	}

	guestSession := e.cookie(t, SessionCookieName)
	if guestSession == "" || e.cookie(t, XSRFCookieName) == "" {
		t.Fatal("session / XSRF cookies are not set")
	}

	status, body := e.do(t, http.MethodPost, "/api/admin/login", map[string]string{"email": testEmail, "password": "wrong-password"})
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("login with wrong password = %d", status)
	}

	errs, _ := body["errors"].(map[string]any)
	if msgs, _ := errs["email"].([]any); len(msgs) != 1 || msgs[0] != invalidCredentialsMessage {
		t.Fatalf("errors = %v", body)
	}

	status, body = e.do(t, http.MethodPost, "/api/admin/login", map[string]string{"email": testEmail, "password": testPassword})
	if status != http.StatusOK {
		t.Fatalf("login = %d %v", status, body)
	}

	if data, _ := body["data"].(map[string]any); data["email"] != testEmail || data["id"] != float64(7) || data["name"] != "admin" {
		t.Fatalf("login data = %v", body)
	}

	if s := e.cookie(t, SessionCookieName); s == "" || s == guestSession {
		t.Fatal("session id must be regenerated on login")
	}

	if status, body := e.do(t, http.MethodGet, "/api/admin/me", nil); status != http.StatusOK {
		t.Fatalf("me = %d %v", status, body)
	}

	if status, _ := e.do(t, http.MethodPost, "/api/admin/logout", nil); status != http.StatusNoContent {
		t.Fatalf("logout = %d", status)
	}

	if status, _ := e.do(t, http.MethodGet, "/api/admin/me", nil); status != http.StatusUnauthorized {
		t.Fatalf("me after logout = %d", status)
	}
}

func TestLoginValidation(t *testing.T) {
	e := newTestEnv(t)
	e.do(t, http.MethodGet, "/sanctum/csrf-cookie", nil)

	status, body := e.do(t, http.MethodPost, "/api/admin/login", map[string]string{"email": "not-an-email", "password": ""})
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d", status)
	}

	errs, _ := body["errors"].(map[string]any)
	if errs["email"] == nil || errs["password"] == nil {
		t.Fatalf("errors = %v", body)
	}
}

func TestLoginIsThrottled(t *testing.T) {
	e := newTestEnv(t)
	e.do(t, http.MethodGet, "/sanctum/csrf-cookie", nil)

	for i := range 5 {
		if status, _ := e.do(t, http.MethodPost, "/api/admin/login", map[string]string{"email": testEmail, "password": "wrong-password"}); status != http.StatusUnprocessableEntity {
			t.Fatalf("attempt %d = %d", i+1, status)
		}
	}

	// メールアドレスの大文字小文字を変えても同じ枠で数える
	if status, _ := e.do(t, http.MethodPost, "/api/admin/login", map[string]string{"email": strings.ToUpper(testEmail), "password": testPassword}); status != http.StatusTooManyRequests {
		t.Fatalf("6th attempt = %d, want 429", status)
	}
}

func TestCSRFMismatch(t *testing.T) {
	e := newTestEnv(t)
	e.login(t)

	req, _ := http.NewRequest(http.MethodPost, e.server.URL+"/api/admin/logout", nil)
	req.Header.Set(xsrfHeaderName, "wrong-token")

	res, err := e.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()

	if res.StatusCode != 419 {
		t.Fatalf("status = %d, want 419", res.StatusCode)
	}
}

func TestListEndpoints(t *testing.T) {
	e := newTestEnv(t)

	for _, path := range []string{"/api/admin/conversations", "/api/admin/conversations/1", "/api/admin/slack-users", "/api/admin/slack-channels", "/api/admin/failed-jobs"} {
		if status, _ := e.do(t, http.MethodGet, path, nil); status != http.StatusUnauthorized {
			t.Errorf("%s without login = %d", path, status)
		}
	}

	e.login(t)

	status, body := e.do(t, http.MethodGet, "/api/admin/conversations?page=3&channel=C1&thread_ts=1.1", nil)
	if status != http.StatusOK {
		t.Fatalf("conversations = %d", status)
	}

	if e.queries.lastConversationFilter != (repository.ConversationFilter{Channel: "C1", ThreadTs: "1.1"}) ||
		e.queries.lastPage != (repository.Page{Number: 3, PerPage: 20}) {
		t.Errorf("filter = %+v page = %+v", e.queries.lastConversationFilter, e.queries.lastPage)
	}

	meta, _ := body["meta"].(map[string]any)
	if meta["current_page"] != float64(3) || meta["last_page"] != float64(3) || meta["per_page"] != float64(20) || meta["total"] != float64(41) {
		t.Errorf("meta = %v", meta)
	}

	data, _ := body["data"].([]any)
	first, _ := data[0].(map[string]any)

	if first["latest_message"] != "hello" || first["started_at"] != "2026-12-01T01:02:03.456789Z" || first["message_count"] != float64(2) {
		t.Errorf("conversation = %v", first)
	}

	status, body = e.do(t, http.MethodGet, "/api/admin/conversations/1", nil)
	if status != http.StatusOK {
		t.Fatalf("conversation detail = %d", status)
	}

	detail, _ := body["data"].(map[string]any)
	if detail["latest_message"] != nil || detail["started_at"] != nil {
		t.Errorf("null fields = %v", detail)
	}

	if messages, _ := detail["messages"].([]any); len(messages) != 1 {
		t.Errorf("messages = %v", detail["messages"])
	}

	for _, path := range []string{"/api/admin/conversations/2", "/api/admin/conversations/abc", "/api/admin/unknown"} {
		if status, _ := e.do(t, http.MethodGet, path, nil); status != http.StatusNotFound {
			t.Errorf("%s = %d, want 404", path, status)
		}
	}

	status, body = e.do(t, http.MethodGet, "/api/admin/slack-users", nil)
	if users, _ := body["data"].([]any); status != http.StatusOK || len(users) != 1 {
		t.Errorf("slack-users = %d %v", status, body)
	}

	status, body = e.do(t, http.MethodGet, "/api/admin/slack-channels", nil)
	if channels, _ := body["data"].([]any); status != http.StatusOK || len(channels) != 1 {
		t.Errorf("slack-channels = %d %v", status, body)
	}
}

func TestFailedJobs(t *testing.T) {
	e := newTestEnv(t)
	e.login(t)

	taskID := job.PersistTaskID("C1", "1.1")

	info, err := e.asynq.Enqueue(asynq.NewTask(job.TypePersistChatHistory, []byte(`{"channel":"C1","thread_ts":"1.1"}`)),
		asynq.Queue(job.QueueDefault), asynq.MaxRetry(job.MaxRetry), asynq.TaskID(taskID))
	if err != nil {
		t.Fatal(err)
	}

	if err := e.inspector.ArchiveTask(info.Queue, info.ID); err != nil {
		t.Fatal(err)
	}

	status, body := e.do(t, http.MethodGet, "/api/admin/failed-jobs", nil)
	if status != http.StatusOK {
		t.Fatalf("list = %d", status)
	}

	data, _ := body["data"].([]any)
	if len(data) != 1 {
		t.Fatalf("data = %v", body)
	}

	item, _ := data[0].(map[string]any)
	if item["uuid"] != taskID || item["job_name"] != "PersistChatHistoryJob" || item["connection"] != "redis" || item["queue"] != "default" {
		t.Errorf("item = %v", item)
	}

	if status, body := e.do(t, http.MethodGet, "/api/admin/failed-jobs?queue=other", nil); status != http.StatusOK || len(body["data"].([]any)) != 0 {
		t.Errorf("queue filter = %d %v", status, body)
	}

	status, body = e.do(t, http.MethodGet, "/api/admin/failed-jobs/"+taskID, nil)
	if status != http.StatusOK {
		t.Fatalf("show = %d", status)
	}

	detail, _ := body["data"].(map[string]any)
	if detail["max_tries"] != float64(job.MaxRetry+1) || !strings.Contains(detail["payload"].(string), `"thread_ts": "1.1"`) {
		t.Errorf("detail = %v", detail)
	}

	if status, body := e.do(t, http.MethodPost, "/api/admin/failed-jobs/"+taskID+"/retry", nil); status != http.StatusAccepted || body["message"] != "ジョブを再実行キューへ投入しました。" {
		t.Fatalf("retry = %d %v", status, body)
	}

	pending, err := e.inspector.ListPendingTasks(job.QueueDefault)
	if err != nil || len(pending) != 1 {
		t.Fatalf("pending = %v %v", pending, err)
	}

	// 再実行したので失敗ジョブではなくなっている
	if status, _ := e.do(t, http.MethodGet, "/api/admin/failed-jobs/"+taskID, nil); status != http.StatusNotFound {
		t.Errorf("show after retry = %d, want 404", status)
	}

	if err := e.inspector.ArchiveTask(job.QueueDefault, taskID); err != nil {
		t.Fatal(err)
	}

	if status, _ := e.do(t, http.MethodDelete, "/api/admin/failed-jobs/"+taskID, nil); status != http.StatusNoContent {
		t.Fatalf("delete = %d", status)
	}

	if _, err := e.inspector.GetTaskInfo(job.QueueDefault, taskID); err == nil {
		t.Error("task must be deleted")
	}

	if status, body := e.do(t, http.MethodDelete, "/api/admin/failed-jobs/"+taskID, nil); status != http.StatusNotFound || body["message"] != failedJobNotFound {
		t.Errorf("delete missing = %d %v", status, body)
	}
}

func TestExceptionSummary(t *testing.T) {
	if got := exceptionSummary("  first line\nsecond line"); got != "first line" {
		t.Errorf("got %q", got)
	}

	long := strings.Repeat("あ", 250)
	if got := exceptionSummary(long); got != strings.Repeat("あ", 200)+"..." {
		t.Errorf("got %q", got)
	}
}

func TestNormalizeBcrypt(t *testing.T) {
	hash, _ := bcrypt.GenerateFromPassword([]byte("secret-password"), bcrypt.MinCost)
	php := "$2y$" + string(hash)[4:]

	if err := bcrypt.CompareHashAndPassword(normalizeBcrypt(php), []byte("secret-password")); err != nil {
		t.Fatal(err)
	}
}

func TestPasswordChangeEndsExistingSessions(t *testing.T) {
	e := newTestEnv(t)
	e.login(t)

	if status, _ := e.do(t, http.MethodGet, "/api/admin/me", nil); status != http.StatusOK {
		t.Fatalf("me = %d", status)
	}

	// admin change-password と同じく、DB のパスワードハッシュが変わる
	newHash, err := bcrypt.GenerateFromPassword([]byte("new-password-456"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}

	e.users.users[0].Password = string(newHash)

	if status, _ := e.do(t, http.MethodGet, "/api/admin/me", nil); status != http.StatusUnauthorized {
		t.Fatalf("me after password change = %d, want 401", status)
	}

	if e.cookie(t, SessionCookieName) != "" {
		t.Error("session cookie must be cleared")
	}

	// 古いパスワードではログインできず、新しいパスワードではログインできる
	e.do(t, http.MethodGet, "/sanctum/csrf-cookie", nil)

	if status, _ := e.do(t, http.MethodPost, "/api/admin/login", map[string]string{"email": testEmail, "password": testPassword}); status != http.StatusUnprocessableEntity {
		t.Fatalf("login with old password = %d", status)
	}

	if status, _ := e.do(t, http.MethodPost, "/api/admin/login", map[string]string{"email": testEmail, "password": "new-password-456"}); status != http.StatusOK {
		t.Fatalf("login with new password = %d", status)
	}

	if status, _ := e.do(t, http.MethodGet, "/api/admin/me", nil); status != http.StatusOK {
		t.Fatalf("me after re-login = %d", status)
	}
}

func TestDeletedUserIsLoggedOut(t *testing.T) {
	e := newTestEnv(t)
	e.login(t)

	e.users.users = nil

	if status, _ := e.do(t, http.MethodGet, "/api/admin/conversations", nil); status != http.StatusUnauthorized {
		t.Fatalf("conversations after delete = %d, want 401", status)
	}
}
