package service

import (
	"context"
	"errors"
	"testing"
	"time"
)

type fakeConversationStore struct {
	saved  [][]ChatMessage
	err    error
	during func()
}

func (f *fakeConversationStore) SaveConversation(_ context.Context, _, _ string, messages []ChatMessage) error {
	if f.during != nil {
		f.during()
	}

	if f.err != nil {
		return f.err
	}

	f.saved = append(f.saved, messages)

	return nil
}

func TestConversationPersistenceService_Persist(t *testing.T) {
	_, client := newTestRedis(t)
	history := NewChatHistoryService(client)
	store := &fakeConversationStore{}
	s := NewConversationPersistenceService(history, store)
	ctx := context.Background()

	_ = history.AddUserMessage(ctx, "C1", "1", "q", 1)
	_ = history.AddAssistantMessage(ctx, "C1", "1", "a")

	if err := s.Persist(ctx, "C1", "1"); err != nil {
		t.Fatal(err)
	}

	if len(store.saved) != 1 || len(store.saved[0]) != 2 {
		t.Fatalf("saved = %+v", store.saved)
	}

	if h, _ := history.GetHistory(ctx, "C1", "1"); len(h) != 0 {
		t.Errorf("redis history = %+v, want cleared", h)
	}
}

func TestConversationPersistenceService_KeepsHistoryOnSaveError(t *testing.T) {
	_, client := newTestRedis(t)
	history := NewChatHistoryService(client)
	s := NewConversationPersistenceService(history, &fakeConversationStore{err: errors.New("mysql down")})
	ctx := context.Background()

	_ = history.AddAssistantMessage(ctx, "C1", "1", "a")

	if err := s.Persist(ctx, "C1", "1"); err == nil {
		t.Fatal("err = nil, want error")
	}

	if h, _ := history.GetHistory(ctx, "C1", "1"); len(h) != 1 {
		t.Errorf("redis history = %+v, want kept", h)
	}
}

func TestConversationPersistenceService_KeepsNewMessages(t *testing.T) {
	_, client := newTestRedis(t)
	history := NewChatHistoryService(client)
	ctx := context.Background()

	store := &fakeConversationStore{
		during: func() { _ = history.AddUserMessage(ctx, "C1", "1", "new", 1) },
	}
	s := NewConversationPersistenceService(history, store)

	_ = history.AddAssistantMessage(ctx, "C1", "1", "old")

	if err := s.Persist(ctx, "C1", "1"); err != nil {
		t.Fatal(err)
	}

	if h, _ := history.GetHistory(ctx, "C1", "1"); len(h) != 2 {
		t.Errorf("redis history = %+v, want kept (2 messages)", h)
	}
}

func TestConversationPersistenceService_NoHistory(t *testing.T) {
	mr, client := newTestRedis(t)
	store := &fakeConversationStore{}
	s := NewConversationPersistenceService(NewChatHistoryService(client), store)

	// 履歴は有効期限で消えたが、最終更新時刻の記録だけ残っている状態
	if _, err := mr.ZAdd(ChatHistoryUpdatedKey, 1, ChatHistoryKey("C1", "1")); err != nil {
		t.Fatal(err)
	}

	if err := s.Persist(context.Background(), "C1", "1"); err != nil {
		t.Fatal(err)
	}

	if len(store.saved) != 0 {
		t.Error("nothing should be saved")
	}

	if members, _ := mr.ZMembers(ChatHistoryUpdatedKey); len(members) != 0 {
		t.Errorf("updated set = %v, want empty", members)
	}
}

type fakePersistDispatcher struct {
	dispatched []Conversation
}

func (f *fakePersistDispatcher) DispatchPersistChatHistory(_ context.Context, channel, threadTs string) error {
	f.dispatched = append(f.dispatched, Conversation{channel, threadTs})

	return nil
}

func TestChatHistoryPersistenceDispatcher(t *testing.T) {
	_, client := newTestRedis(t)
	history := NewChatHistoryService(client)
	ctx := context.Background()

	now := time.Now()

	history.now = func() time.Time { return now.Add(-time.Hour) }
	_ = history.AddAssistantMessage(ctx, "C1", "old", "a")

	history.now = func() time.Time { return now }
	_ = history.AddAssistantMessage(ctx, "C1", "new", "a")

	d := &fakePersistDispatcher{}

	count, err := NewChatHistoryPersistenceDispatcher(history, d).DispatchInactiveConversations(ctx, 30*time.Minute)
	if err != nil {
		t.Fatal(err)
	}

	if count != 1 || len(d.dispatched) != 1 || d.dispatched[0] != (Conversation{"C1", "old"}) {
		t.Fatalf("count = %d, dispatched = %+v", count, d.dispatched)
	}
}
