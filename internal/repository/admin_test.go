package repository_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/RyoheiKamo/go-slack-bot/internal/repository"
	"github.com/RyoheiKamo/go-slack-bot/internal/service"
)

func TestUserRepository(t *testing.T) {
	db := openTestDB(t)
	repo := repository.NewUserRepository(db)
	ctx := context.Background()

	id, err := repo.Create(ctx, "admin", "admin@example.com", "$2a$10$hash", time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}

	// 大文字小文字を区別しない（utf8mb4_unicode_ci）
	u, err := repo.FindByEmail(ctx, "Admin@Example.com")
	if err != nil {
		t.Fatal(err)
	}

	if u.ID != id || u.Name != "admin" || u.Password != "$2a$10$hash" {
		t.Errorf("user = %+v", u)
	}

	if _, err := repo.FindByID(ctx, id+100); !errors.Is(err, repository.ErrNotFound) {
		t.Errorf("FindByID missing err = %v", err)
	}

	if exists, err := repo.ExistsByEmail(ctx, "admin@example.com"); err != nil || !exists {
		t.Errorf("exists = %v %v", exists, err)
	}

	if _, err := repo.Create(ctx, "dup", "admin@example.com", "x", time.Now().UTC()); err == nil {
		t.Error("duplicate email must fail")
	}

	otherID, err := repo.Create(ctx, "other", "other@example.com", "$2a$10$other", time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}

	list, err := repo.List(ctx)
	if err != nil || len(list) != 2 || list[0].ID != id || list[1].Email != "other@example.com" {
		t.Fatalf("list = %+v %v", list, err)
	}

	if err := repo.UpdatePassword(ctx, id, "$2a$10$changed", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}

	if u, err := repo.FindByID(ctx, id); err != nil || u.Password != "$2a$10$changed" {
		t.Errorf("after update = %+v %v", u, err)
	}

	if err := repo.UpdatePassword(ctx, otherID+100, "x", time.Now().UTC()); !errors.Is(err, repository.ErrNotFound) {
		t.Errorf("update missing err = %v", err)
	}

	if err := repo.Delete(ctx, otherID); err != nil {
		t.Fatal(err)
	}

	if err := repo.Delete(ctx, otherID); !errors.Is(err, repository.ErrNotFound) {
		t.Errorf("delete twice err = %v", err)
	}

	if list, _ := repo.List(ctx); len(list) != 1 {
		t.Errorf("list after delete = %+v", list)
	}
}

func TestAdminQueryRepository_Conversations(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	store := service.NewMySQLConversationStore(db)

	userID, err := repository.NewSlackUserRepository(db).Touch(ctx, "U1", time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}

	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	msg := func(content string, at time.Time) service.ChatMessage {
		return service.ChatMessage{ID: uuid.NewString(), Role: "user", Content: content, CreatedAt: at, SlackUserID: &userID}
	}

	// 古い会話（メッセージ 2 件）と新しい会話（1 件）
	if err := store.SaveConversation(ctx, "C1", "1.1", []service.ChatMessage{msg("old-1", base), msg("old-2", base.Add(time.Minute))}); err != nil {
		t.Fatal(err)
	}

	if err := store.SaveConversation(ctx, "C2", "2.2", []service.ChatMessage{msg("new", base.Add(time.Hour))}); err != nil {
		t.Fatal(err)
	}

	repo := repository.NewAdminQueryRepository(db)

	list, total, err := repo.ListConversations(ctx, repository.ConversationFilter{}, repository.Page{Number: 1, PerPage: 20})
	if err != nil {
		t.Fatal(err)
	}

	if total != 2 || len(list) != 2 || list[0].Channel != "C2" || list[1].Channel != "C1" {
		t.Fatalf("list = %+v total = %d", list, total)
	}

	old := list[1]
	if old.MessageCount != 2 || old.LatestMessage.String != "old-2" || !old.StartedAt.Time.Equal(base) {
		t.Errorf("summary = %+v", old)
	}

	list, total, err = repo.ListConversations(ctx, repository.ConversationFilter{Channel: "C1", ThreadTs: "1.1"}, repository.Page{Number: 1, PerPage: 20})
	if err != nil || total != 1 || len(list) != 1 {
		t.Fatalf("filtered = %+v %d %v", list, total, err)
	}

	list, total, err = repo.ListConversations(ctx, repository.ConversationFilter{}, repository.Page{Number: 2, PerPage: 1})
	if err != nil || total != 2 || len(list) != 1 || list[0].Channel != "C1" {
		t.Fatalf("page 2 = %+v %d %v", list, total, err)
	}

	summary, messages, err := repo.FindConversation(ctx, old.ID)
	if err != nil {
		t.Fatal(err)
	}

	if summary.Channel != "C1" || len(messages) != 2 || messages[0].Content != "old-1" || messages[1].Content != "old-2" {
		t.Errorf("detail = %+v %+v", summary, messages)
	}

	if _, _, err := repo.FindConversation(ctx, old.ID+100); !errors.Is(err, repository.ErrNotFound) {
		t.Errorf("missing err = %v", err)
	}

	users, total, err := repo.ListSlackUsers(ctx, repository.SlackUserFilter{SlackUserID: "U1"}, repository.Page{Number: 1, PerPage: 20})
	if err != nil || total != 1 || len(users) != 1 || users[0].MessageCount != 3 {
		t.Errorf("slack users = %+v %d %v", users, total, err)
	}
}

func TestAdminQueryRepository_SlackChannels(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	channels := repository.NewSlackChannelRepository(db)

	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	if _, err := channels.Touch(ctx, "C1", base); err != nil {
		t.Fatal(err)
	}

	if _, err := channels.Touch(ctx, "C2", base.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}

	repo := repository.NewAdminQueryRepository(db)

	list, total, err := repo.ListSlackChannels(ctx, repository.SlackChannelFilter{}, repository.Page{Number: 1, PerPage: 20})
	if err != nil || total != 2 || len(list) != 2 || list[0].SlackChannelID != "C2" {
		t.Fatalf("channels = %+v %d %v", list, total, err)
	}

	list, total, err = repo.ListSlackChannels(ctx, repository.SlackChannelFilter{SlackChannelID: "C1"}, repository.Page{Number: 1, PerPage: 20})
	if err != nil || total != 1 || len(list) != 1 || list[0].SlackChannelID != "C1" {
		t.Fatalf("filtered = %+v %d %v", list, total, err)
	}
}
