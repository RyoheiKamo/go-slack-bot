package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RyoheiKamo/go-slack-bot/internal/repository"
)

type fakeUsageRecorder struct {
	logs []repository.UsageLog
	err  error
}

func (f *fakeUsageRecorder) Create(_ context.Context, l repository.UsageLog, _ time.Time) error {
	f.logs = append(f.logs, l)

	return f.err
}

func newTestClaudeService(t *testing.T, h http.HandlerFunc, modify func(*ClaudeOptions)) *ClaudeService {
	t.Helper()

	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)

	opts := ClaudeOptions{
		BaseURL:         srv.URL,
		APIKey:          "sk-ant-test",
		Model:           "claude-test",
		Effort:          "medium",
		MaxTokens:       1000,
		Timeout:         5 * time.Second,
		RefusalFallback: true,
		System:          "instructions",
	}
	if modify != nil {
		modify(&opts)
	}

	return NewClaudeService(opts)
}

func messageBody(stopReason string, content string) string {
	return `{
  "id": "msg_1",
  "type": "message",
  "role": "assistant",
  "model": "claude-test-served",
  "content": ` + content + `,
  "stop_reason": "` + stopReason + `",
  "stop_details": null,
  "usage": {"input_tokens": 10, "cache_creation_input_tokens": 2, "cache_read_input_tokens": 3, "output_tokens": 5}
}`
}

const successContent = `[
  {"type": "thinking", "thinking": "", "signature": "sig"},
  {"type": "text", "text": "こんにちは"},
  {"type": "text", "text": "です"}
]`

// sentRequest は fake サーバーが受け取ったリクエストの中身。
type sentRequest struct {
	Model     string `json:"model"`
	MaxTokens int    `json:"max_tokens"`
	System    []struct {
		Text string `json:"text"`
	} `json:"system"`
	Messages []struct {
		Role    string `json:"role"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	} `json:"messages"`
	OutputConfig struct {
		Effort string `json:"effort"`
	} `json:"output_config"`
	Fallbacks any `json:"fallbacks"`
}

func TestClaudeService_GenerateReply(t *testing.T) {
	var (
		got    sentRequest
		header http.Header
		path   string
	)

	usage := &fakeUsageRecorder{}

	s := newTestClaudeService(t, func(w http.ResponseWriter, r *http.Request) {
		header = r.Header.Clone()
		path = r.URL.Path

		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Fatal(err)
		}

		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("request-id", "req_1")
		_, _ = w.Write([]byte(messageBody("end_turn", successContent)))
	}, func(o *ClaudeOptions) { o.Usage = usage })

	reply, err := s.GenerateReply(context.Background(), []ChatMessage{
		{ID: "0", Role: "assistant", Content: "先頭の assistant は送らない"},
		{ID: "1", Role: "user", Content: "hi"},
		{ID: "2", Role: "system", Content: "ignored"},
		{ID: "3", Role: "assistant", Content: ""},
		{ID: "4", Role: "assistant", Content: "hello"},
		{ID: "5", Role: "user", Content: "one"},
		{ID: "6", Role: "user", Content: "two"},
	})
	if err != nil {
		t.Fatal(err)
	}

	if path != "/v1/messages" {
		t.Errorf("path = %q", path)
	}

	if header.Get("Authorization") != "Bearer sk-ant-test" {
		t.Errorf("Authorization = %q", header.Get("Authorization"))
	}

	if !strings.Contains(header.Get("Anthropic-Beta"), "server-side-fallback-2026-07-01") {
		t.Errorf("anthropic-beta = %q", header.Get("Anthropic-Beta"))
	}

	if reply != "こんにちは\nです" {
		t.Errorf("reply = %q", reply)
	}

	if got.Model != "claude-test" || got.MaxTokens != 1000 || got.OutputConfig.Effort != "medium" || got.Fallbacks != "default" {
		t.Errorf("request = %+v", got)
	}

	if len(got.System) != 1 || got.System[0].Text != "instructions" {
		t.Errorf("system = %+v", got.System)
	}

	// 同じ role が続くメッセージは 1 つにまとめる
	type msg struct {
		role  string
		texts string
	}

	var msgs []msg

	for _, m := range got.Messages {
		var texts []string
		for _, c := range m.Content {
			texts = append(texts, c.Type+":"+c.Text)
		}

		msgs = append(msgs, msg{m.Role, strings.Join(texts, ",")})
	}

	want := []msg{{"user", "text:hi"}, {"assistant", "text:hello"}, {"user", "text:one,text:two"}}
	if len(msgs) != len(want) {
		t.Fatalf("messages = %+v, want %+v", msgs, want)
	}

	for i := range want {
		if msgs[i] != want[i] {
			t.Errorf("messages[%d] = %+v, want %+v", i, msgs[i], want[i])
		}
	}

	if len(usage.logs) != 1 {
		t.Fatalf("usage logs = %d, want 1", len(usage.logs))
	}

	// 入力トークンにはキャッシュの分を含める
	if l := usage.logs[0]; l.Model != "claude-test-served" || l.InputTokens != 15 || l.OutputTokens != 5 || l.TotalTokens != 20 {
		t.Errorf("usage = %+v", l)
	}
}

func TestClaudeService_WithoutFallback(t *testing.T) {
	var (
		got  map[string]any
		beta string
	)

	s := newTestClaudeService(t, func(w http.ResponseWriter, r *http.Request) {
		beta = r.Header.Get("Anthropic-Beta")
		_ = json.NewDecoder(r.Body).Decode(&got)

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(messageBody("end_turn", successContent)))
	}, func(o *ClaudeOptions) { o.RefusalFallback = false })

	if _, err := s.GenerateReply(context.Background(), []ChatMessage{{Role: "user", Content: "hi"}}); err != nil {
		t.Fatal(err)
	}

	if _, ok := got["fallbacks"]; ok || strings.Contains(beta, "fallback") {
		t.Errorf("fallbacks must not be sent: body=%v beta=%q", got, beta)
	}
}

func TestClaudeService_ErrorStatuses(t *testing.T) {
	tests := []struct {
		status    int
		errorType string
		want      string
	}{
		{http.StatusBadRequest, "invalid_request_error", "Claude APIへのリクエストが受け付けられませんでした。管理者へお問い合わせください。"},
		{http.StatusUnauthorized, "authentication_error", "Claude APIキーが正しく設定されていません。管理者へお問い合わせください。"},
		{http.StatusPaymentRequired, "billing_error", "現在Claude APIの利用枠が不足しています。管理者へお問い合わせください。"},
		{http.StatusForbidden, "permission_error", "Claude APIの利用権限がありません。管理者へお問い合わせください。"},
		{http.StatusNotFound, "not_found_error", "指定されたAIモデルが利用できません。管理者へお問い合わせください。"},
		{http.StatusRequestEntityTooLarge, "request_too_large", "送信内容が長すぎます。入力内容を短くして再度お試しください。"},
		{http.StatusTooManyRequests, "rate_limit_error", "現在アクセスが集中しています。しばらくしてから再度お試しください。"},
		{529, "overloaded_error", "現在Claudeが混み合っています。しばらくしてから再度お試しください。"},
		{http.StatusInternalServerError, "api_error", "Claude APIで予期しないエラーが発生しました。しばらくしてから再度お試しください。"},
	}

	for _, tt := range tests {
		t.Run(strconv.Itoa(tt.status), func(t *testing.T) {
			s := newTestClaudeService(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(`{"type":"error","error":{"type":"` + tt.errorType + `","message":"x"},"request_id":"req_1"}`))
			}, nil)

			_, err := s.GenerateReply(context.Background(), []ChatMessage{{Role: "user", Content: "hi"}})

			ufe, ok := AsUserFacing(err)
			if !ok {
				t.Fatalf("err = %v, want *UserFacingError", err)
			}

			if ufe.Message != tt.want {
				t.Errorf("message = %q, want %q", ufe.Message, tt.want)
			}
		})
	}
}

func TestClaudeService_RetriesServerError(t *testing.T) {
	var calls atomic.Int32

	s := newTestClaudeService(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")

		if calls.Add(1) == 1 {
			w.Header().Set("Retry-After-Ms", "1")
			w.WriteHeader(529)
			_, _ = w.Write([]byte(`{"type":"error","error":{"type":"overloaded_error","message":"x"}}`))

			return
		}

		_, _ = w.Write([]byte(messageBody("end_turn", successContent)))
	}, func(o *ClaudeOptions) { o.MaxRetries = 2 })

	if _, err := s.GenerateReply(context.Background(), []ChatMessage{{Role: "user", Content: "hi"}}); err != nil {
		t.Fatal(err)
	}

	if calls.Load() != 2 {
		t.Errorf("calls = %d, want 2", calls.Load())
	}
}

func TestClaudeService_DoesNotRetryClientError(t *testing.T) {
	var calls atomic.Int32

	s := newTestClaudeService(t, func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"x"}}`))
	}, func(o *ClaudeOptions) { o.MaxRetries = 2 })

	_, _ = s.GenerateReply(context.Background(), []ChatMessage{{Role: "user", Content: "hi"}})

	if calls.Load() != 1 {
		t.Errorf("calls = %d, want 1", calls.Load())
	}
}

func TestClaudeService_Refusal(t *testing.T) {
	usage := &fakeUsageRecorder{}

	s := newTestClaudeService(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		body := strings.Replace(messageBody("refusal", `[]`),
			`"stop_details": null`,
			`"stop_details": {"type": "refusal", "category": "cyber", "explanation": "x"}`, 1)
		_, _ = w.Write([]byte(body))
	}, func(o *ClaudeOptions) { o.Usage = usage })

	_, err := s.GenerateReply(context.Background(), []ChatMessage{{Role: "user", Content: "hi"}})

	if ufe, ok := AsUserFacing(err); !ok || ufe.Message != "申し訳ありませんが、この内容にはお答えできません。" {
		t.Fatalf("err = %v", err)
	}

	if len(usage.logs) != 1 {
		t.Errorf("usage must be recorded on refusal: %d", len(usage.logs))
	}
}

func TestClaudeService_MaxTokens(t *testing.T) {
	s := newTestClaudeService(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(messageBody("max_tokens", `[{"type": "text", "text": "途中まで"}]`)))
	}, nil)

	reply, err := s.GenerateReply(context.Background(), []ChatMessage{{Role: "user", Content: "hi"}})
	if err != nil {
		t.Fatal(err)
	}

	if !strings.HasPrefix(reply, "途中まで") || !strings.Contains(reply, "途中で終了しました") {
		t.Errorf("reply = %q", reply)
	}

	// テキストがないまま上限に達したときはエラー
	s = newTestClaudeService(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(messageBody("max_tokens", `[{"type": "thinking", "thinking": "", "signature": "sig"}]`)))
	}, nil)

	if _, err := s.GenerateReply(context.Background(), []ChatMessage{{Role: "user", Content: "hi"}}); err == nil {
		t.Fatal("expected error")
	}
}

func TestClaudeService_NoTextOutput(t *testing.T) {
	s := newTestClaudeService(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(messageBody("end_turn", `[]`)))
	}, nil)

	_, err := s.GenerateReply(context.Background(), []ChatMessage{{Role: "user", Content: "hi"}})

	if ufe, ok := AsUserFacing(err); !ok || ufe.Message != "Claudeから回答テキストを取得できませんでした。" {
		t.Fatalf("err = %v", err)
	}
}

func TestClaudeService_Timeout(t *testing.T) {
	s := newTestClaudeService(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(500 * time.Millisecond):
		}
	}, func(o *ClaudeOptions) { o.Timeout = 50 * time.Millisecond })

	_, err := s.GenerateReply(context.Background(), []ChatMessage{{Role: "user", Content: "hi"}})

	if ufe, ok := AsUserFacing(err); !ok || !strings.Contains(ufe.Message, "時間がかかりすぎた") {
		t.Fatalf("err = %v", err)
	}
}

func TestClaudeService_EmptyHistory(t *testing.T) {
	s := newTestClaudeService(t, func(_ http.ResponseWriter, _ *http.Request) {
		t.Error("API must not be called")
	}, nil)

	for _, history := range [][]ChatMessage{
		{{Role: "system", Content: "x"}},
		{{Role: "assistant", Content: "x"}},
		{{Role: "user", Content: "  "}},
	} {
		_, err := s.GenerateReply(context.Background(), history)
		if _, ok := AsUserFacing(err); !ok {
			t.Fatalf("%v: err = %v, want *UserFacingError", history, err)
		}
	}
}

func TestClaudeService_UsageFailureDoesNotFailReply(t *testing.T) {
	usage := &fakeUsageRecorder{err: context.DeadlineExceeded}

	s := newTestClaudeService(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(messageBody("end_turn", successContent)))
	}, func(o *ClaudeOptions) { o.Usage = usage })

	if _, err := s.GenerateReply(context.Background(), []ChatMessage{{Role: "user", Content: "hi"}}); err != nil {
		t.Fatalf("err = %v, want nil", err)
	}
}
