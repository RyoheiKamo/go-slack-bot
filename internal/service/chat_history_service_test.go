package service

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
)

func TestChatHistoryService_AddAndGet(t *testing.T) {
	mr, client := newTestRedis(t)
	s := NewChatHistoryService(client)
	ctx := context.Background()

	if err := s.AddUserMessage(ctx, "C1", "100.1", "  こんにちは  ", 7); err != nil {
		t.Fatal(err)
	}

	if err := s.AddAssistantMessage(ctx, "C1", "100.1", "はい"); err != nil {
		t.Fatal(err)
	}

	history, err := s.GetHistory(ctx, "C1", "100.1")
	if err != nil {
		t.Fatal(err)
	}

	if len(history) != 2 {
		t.Fatalf("len = %d, want 2", len(history))
	}

	if history[0].Role != "user" || history[0].Content != "こんにちは" || history[0].SlackUserID == nil || *history[0].SlackUserID != 7 {
		t.Errorf("user message = %+v", history[0])
	}

	if history[1].Role != "assistant" || history[1].SlackUserID != nil {
		t.Errorf("assistant message = %+v", history[1])
	}

	if history[0].ID == "" || history[0].ID == history[1].ID {
		t.Errorf("message IDs must be unique: %q %q", history[0].ID, history[1].ID)
	}

	key := ChatHistoryKey("C1", "100.1")

	if ttl := mr.TTL(key); ttl != ChatHistoryTTL {
		t.Errorf("TTL = %s, want %s", ttl, ChatHistoryTTL)
	}

	if _, err := mr.ZScore(ChatHistoryUpdatedKey, key); err != nil {
		t.Errorf("updated set does not contain key: %v", err)
	}
}

func TestChatHistoryService_KeepsLatestMessages(t *testing.T) {
	_, client := newTestRedis(t)
	s := NewChatHistoryService(client)
	ctx := context.Background()

	for i := range ChatHistoryMaxMessages + 5 {
		if err := s.AddAssistantMessage(ctx, "C1", "1", fmt.Sprintf("m%d", i)); err != nil {
			t.Fatal(err)
		}
	}

	history, err := s.GetHistory(ctx, "C1", "1")
	if err != nil {
		t.Fatal(err)
	}

	if len(history) != ChatHistoryMaxMessages {
		t.Fatalf("len = %d, want %d", len(history), ChatHistoryMaxMessages)
	}

	if history[0].Content != "m5" {
		t.Errorf("oldest = %q, want m5", history[0].Content)
	}
}

func TestChatHistoryService_RejectsEmptyMessage(t *testing.T) {
	_, client := newTestRedis(t)
	s := NewChatHistoryService(client)

	err := s.AddAssistantMessage(context.Background(), "C1", "1", "   ")
	if !errors.Is(err, ErrEmptyMessage) {
		t.Fatalf("err = %v, want ErrEmptyMessage", err)
	}
}

func TestChatHistoryService_SkipsBrokenEntries(t *testing.T) {
	mr, client := newTestRedis(t)
	s := NewChatHistoryService(client)
	ctx := context.Background()

	if err := s.AddAssistantMessage(ctx, "C1", "1", "ok"); err != nil {
		t.Fatal(err)
	}

	mr.Lpush(ChatHistoryKey("C1", "1"), "not json")
	mr.Lpush(ChatHistoryKey("C1", "1"), `{"role":"user"}`)

	history, err := s.GetHistory(ctx, "C1", "1")
	if err != nil {
		t.Fatal(err)
	}

	if len(history) != 1 || history[0].Content != "ok" {
		t.Fatalf("history = %+v", history)
	}
}

func TestChatHistoryService_ClearHistory(t *testing.T) {
	mr, client := newTestRedis(t)
	s := NewChatHistoryService(client)
	ctx := context.Background()

	if err := s.AddAssistantMessage(ctx, "C1", "1", "ok"); err != nil {
		t.Fatal(err)
	}

	if err := s.ClearHistory(ctx, "C1", "1"); err != nil {
		t.Fatal(err)
	}

	if mr.Exists(ChatHistoryKey("C1", "1")) {
		t.Error("history key still exists")
	}

	if members, _ := mr.ZMembers(ChatHistoryUpdatedKey); len(members) != 0 {
		t.Errorf("updated set = %v, want empty", members)
	}
}

func TestChatHistoryService_ClearHistoryIfLatest(t *testing.T) {
	_, client := newTestRedis(t)
	s := NewChatHistoryService(client)
	ctx := context.Background()

	if err := s.AddAssistantMessage(ctx, "C1", "1", "first"); err != nil {
		t.Fatal(err)
	}

	history, _ := s.GetHistory(ctx, "C1", "1")
	lastID := history[0].ID

	// 永続化の途中で新しい発言が来た場合は消さない
	if err := s.AddAssistantMessage(ctx, "C1", "1", "second"); err != nil {
		t.Fatal(err)
	}

	cleared, err := s.ClearHistoryIfLatest(ctx, "C1", "1", lastID)
	if err != nil {
		t.Fatal(err)
	}

	if cleared {
		t.Fatal("cleared = true, want false")
	}

	history, _ = s.GetHistory(ctx, "C1", "1")

	cleared, err = s.ClearHistoryIfLatest(ctx, "C1", "1", history[len(history)-1].ID)
	if err != nil {
		t.Fatal(err)
	}

	if !cleared {
		t.Fatal("cleared = false, want true")
	}

	if history, _ = s.GetHistory(ctx, "C1", "1"); len(history) != 0 {
		t.Fatalf("history = %+v, want empty", history)
	}
}

func TestChatHistoryService_GetInactiveConversations(t *testing.T) {
	_, client := newTestRedis(t)
	s := NewChatHistoryService(client)
	ctx := context.Background()

	base := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

	s.now = func() time.Time { return base.Add(-40 * time.Minute) }
	if err := s.AddAssistantMessage(ctx, "C1", "old.1", "old"); err != nil {
		t.Fatal(err)
	}

	s.now = func() time.Time { return base.Add(-10 * time.Minute) }
	if err := s.AddAssistantMessage(ctx, "C2", "new.1", "new"); err != nil {
		t.Fatal(err)
	}

	s.now = func() time.Time { return base }

	got, err := s.GetInactiveConversations(ctx, 30*time.Minute)
	if err != nil {
		t.Fatal(err)
	}

	if len(got) != 1 || got[0] != (Conversation{Channel: "C1", ThreadTs: "old.1"}) {
		t.Fatalf("got = %+v", got)
	}
}

func TestParseChatHistoryKey(t *testing.T) {
	tests := []struct {
		key  string
		want Conversation
		ok   bool
	}{
		{"slack:chat:C1:123.456", Conversation{"C1", "123.456"}, true},
		{"slack:chat:C1:", Conversation{}, false},
		{"slack:chat:C1", Conversation{}, false},
		{"slack:thread:C1:1", Conversation{}, false},
	}

	for _, tt := range tests {
		got, ok := ParseChatHistoryKey(tt.key)
		if got != tt.want || ok != tt.ok {
			t.Errorf("ParseChatHistoryKey(%q) = %+v, %v; want %+v, %v", tt.key, got, ok, tt.want, tt.ok)
		}
	}
}
