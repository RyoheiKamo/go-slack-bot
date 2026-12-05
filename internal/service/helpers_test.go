package service

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

// newTestRedis はテスト用のインメモリ Redis とクライアントを返す。
func newTestRedis(t *testing.T) (*miniredis.Miniredis, *redis.Client) {
	t.Helper()

	mr := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: mr.Addr()})

	t.Cleanup(func() { _ = client.Close() })

	return mr, client
}

// fakeToucher は SlackEntityToucher のテスト用実装。
type fakeToucher struct {
	id      int64
	err     error
	touched []string
}

func (f *fakeToucher) Touch(_ context.Context, slackID string, _ time.Time) (int64, error) {
	f.touched = append(f.touched, slackID)

	return f.id, f.err
}

// fakeSender は messageSender のテスト用実装。
type fakeSender struct {
	sent []sentMessage
	err  error
}

type sentMessage struct {
	Channel  string
	Text     string
	ThreadTs string
}

func (f *fakeSender) SendMessage(_ context.Context, channel, text, threadTs string) error {
	f.sent = append(f.sent, sentMessage{Channel: channel, Text: text, ThreadTs: threadTs})

	return f.err
}

// fakeGenerator は replyGenerator のテスト用実装。
type fakeGenerator struct {
	reply    string
	err      error
	received [][]ChatMessage
}

func (f *fakeGenerator) GenerateReply(_ context.Context, history []ChatMessage) (string, error) {
	f.received = append(f.received, history)

	return f.reply, f.err
}
