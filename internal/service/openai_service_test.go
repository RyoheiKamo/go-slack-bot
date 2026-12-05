package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RyoheiKamo/go-slack-bot/internal/repository"
)

type fakeUsageRecorder struct {
	logs []repository.OpenAIUsageLog
	err  error
}

func (f *fakeUsageRecorder) Create(_ context.Context, l repository.OpenAIUsageLog, _ time.Time) error {
	f.logs = append(f.logs, l)

	return f.err
}

func newTestOpenAIService(t *testing.T, h http.HandlerFunc, usage UsageRecorder) *OpenAIService {
	t.Helper()

	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)

	s := NewOpenAIService(srv.URL, "sk-test", "gpt-test", "instructions", 5*time.Second, usage)
	s.retryWait = time.Millisecond

	return s
}

const successBody = `{
  "id": "resp_1",
  "model": "gpt-test-2026",
  "status": "completed",
  "output": [
    {"type": "reasoning", "content": []},
    {"type": "message", "content": [
      {"type": "output_text", "text": "こんにちは"},
      {"type": "output_text", "text": "です"}
    ]}
  ],
  "usage": {"input_tokens": 10, "output_tokens": 5, "total_tokens": 15}
}`

func TestOpenAIService_GenerateReply(t *testing.T) {
	var got openAIRequest

	var path string

	usage := &fakeUsageRecorder{}

	s := newTestOpenAIService(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sk-test" {
			t.Errorf("Authorization = %q", r.Header.Get("Authorization"))
		}

		path = r.URL.Path

		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Fatal(err)
		}

		_, _ = w.Write([]byte(successBody))
	}, usage)

	reply, err := s.GenerateReply(context.Background(), []ChatMessage{
		{ID: "1", Role: "user", Content: "hi"},
		{ID: "2", Role: "system", Content: "ignored"},
		{ID: "3", Role: "assistant", Content: ""},
		{ID: "4", Role: "assistant", Content: "hello"},
	})
	if err != nil {
		t.Fatal(err)
	}

	if path != "/responses" {
		t.Errorf("path = %q, want /responses", path)
	}

	if reply != "こんにちは\nです" {
		t.Errorf("reply = %q", reply)
	}

	if got.Model != "gpt-test" || got.Instructions != "instructions" {
		t.Errorf("request = %+v", got)
	}

	want := []openAIInputItem{{"user", "hi"}, {"assistant", "hello"}}
	if len(got.Input) != len(want) || got.Input[0] != want[0] || got.Input[1] != want[1] {
		t.Errorf("input = %+v, want %+v", got.Input, want)
	}

	if len(usage.logs) != 1 {
		t.Fatalf("usage logs = %d, want 1", len(usage.logs))
	}

	if l := usage.logs[0]; l.Model != "gpt-test-2026" || l.InputTokens != 10 || l.OutputTokens != 5 || l.TotalTokens != 15 {
		t.Errorf("usage = %+v", l)
	}
}

func TestOpenAIService_ErrorCodes(t *testing.T) {
	tests := []struct {
		status int
		code   string
		want   string
	}{
		{http.StatusTooManyRequests, "insufficient_quota", "現在OpenAI APIの利用枠が不足しています。管理者へお問い合わせください。"},
		{http.StatusUnauthorized, "invalid_api_key", "OpenAI APIキーが正しく設定されていません。管理者へお問い合わせください。"},
		{http.StatusTooManyRequests, "rate_limit_exceeded", "現在アクセスが集中しています。しばらくしてから再度お試しください。"},
		{http.StatusBadRequest, "context_length_exceeded", "送信内容が長すぎます。入力内容を短くして再度お試しください。"},
		{http.StatusNotFound, "model_not_found", "指定されたAIモデルが利用できません。管理者へお問い合わせください。"},
		{http.StatusInternalServerError, "", "OpenAI APIで予期しないエラーが発生しました。しばらくしてから再度お試しください。"},
	}

	for _, tt := range tests {
		t.Run(tt.code, func(t *testing.T) {
			s := newTestOpenAIService(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(`{"error":{"code":"` + tt.code + `"}}`))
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

func TestOpenAIService_RetriesServerErrorOnce(t *testing.T) {
	var calls atomic.Int32

	s := newTestOpenAIService(t, func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusBadGateway)

			return
		}

		_, _ = w.Write([]byte(successBody))
	}, nil)

	if _, err := s.GenerateReply(context.Background(), []ChatMessage{{Role: "user", Content: "hi"}}); err != nil {
		t.Fatal(err)
	}

	if calls.Load() != 2 {
		t.Errorf("calls = %d, want 2", calls.Load())
	}
}

func TestOpenAIService_DoesNotRetryClientError(t *testing.T) {
	var calls atomic.Int32

	s := newTestOpenAIService(t, func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusBadRequest)
	}, nil)

	_, _ = s.GenerateReply(context.Background(), []ChatMessage{{Role: "user", Content: "hi"}})

	if calls.Load() != 1 {
		t.Errorf("calls = %d, want 1", calls.Load())
	}
}

func TestOpenAIService_NoTextOutput(t *testing.T) {
	s := newTestOpenAIService(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"id":"resp_1","output":[]}`))
	}, nil)

	_, err := s.GenerateReply(context.Background(), []ChatMessage{{Role: "user", Content: "hi"}})

	if ufe, ok := AsUserFacing(err); !ok || ufe.Message != "OpenAI APIから回答テキストを取得できませんでした。" {
		t.Fatalf("err = %v", err)
	}
}

func TestOpenAIService_EmptyHistory(t *testing.T) {
	s := newTestOpenAIService(t, func(_ http.ResponseWriter, _ *http.Request) {
		t.Error("API must not be called")
	}, nil)

	_, err := s.GenerateReply(context.Background(), []ChatMessage{{Role: "system", Content: "x"}})
	if _, ok := AsUserFacing(err); !ok {
		t.Fatalf("err = %v, want *UserFacingError", err)
	}
}

func TestOpenAIService_UsageFailureDoesNotFailReply(t *testing.T) {
	usage := &fakeUsageRecorder{err: context.DeadlineExceeded}

	s := newTestOpenAIService(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(successBody))
	}, usage)

	if _, err := s.GenerateReply(context.Background(), []ChatMessage{{Role: "user", Content: "hi"}}); err != nil {
		t.Fatalf("err = %v, want nil", err)
	}
}
