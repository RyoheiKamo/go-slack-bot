package repository_test

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/RyoheiKamo/go-slack-bot/internal/database"
	"github.com/RyoheiKamo/go-slack-bot/internal/repository"
	"github.com/RyoheiKamo/go-slack-bot/internal/service"
)

// openTestDB は TEST_MYSQL_DSN の DB にマイグレーションを適用して返す。
// 未設定ならテストをスキップする。テーブルの中身は毎回消す。
func openTestDB(t *testing.T) *sql.DB {
	t.Helper()

	dsn := os.Getenv("TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("TEST_MYSQL_DSN is not set")
	}

	ctx := context.Background()

	db, err := database.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = db.Close() })

	if _, err := database.Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}

	for _, table := range []string{"conversation_messages", "conversations", "slack_users", "slack_channels", "openai_usage_logs", "users"} {
		if _, err := db.ExecContext(ctx, "DELETE FROM "+table); err != nil {
			t.Fatal(err)
		}
	}

	return db
}

func count(t *testing.T, db *sql.DB, query string, args ...any) int {
	t.Helper()

	var n int
	if err := db.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}

	return n
}

func TestSlackUserRepository_Touch(t *testing.T) {
	db := openTestDB(t)
	repo := repository.NewSlackUserRepository(db)
	ctx := context.Background()

	first := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	later := first.Add(time.Hour)

	id1, err := repo.Touch(ctx, "U1", first)
	if err != nil {
		t.Fatal(err)
	}

	id2, err := repo.Touch(ctx, "U1", later)
	if err != nil {
		t.Fatal(err)
	}

	// 同じ時刻でもう一度（行が変わらない場合も ID が返ること）
	id3, err := repo.Touch(ctx, "U1", later)
	if err != nil {
		t.Fatal(err)
	}

	other, err := repo.Touch(ctx, "U2", first)
	if err != nil {
		t.Fatal(err)
	}

	if id1 == 0 || id1 != id2 || id1 != id3 || other == id1 {
		t.Fatalf("ids = %d %d %d %d", id1, id2, id3, other)
	}

	var firstUsed, lastUsed time.Time
	if err := db.QueryRow("SELECT first_used_at, last_used_at FROM slack_users WHERE id = ?", id1).Scan(&firstUsed, &lastUsed); err != nil {
		t.Fatal(err)
	}

	if !firstUsed.Equal(first) || !lastUsed.Equal(later) {
		t.Errorf("first_used_at = %s, last_used_at = %s", firstUsed, lastUsed)
	}
}

func TestSlackChannelRepository_Touch(t *testing.T) {
	db := openTestDB(t)
	repo := repository.NewSlackChannelRepository(db)
	ctx := context.Background()
	now := time.Now().UTC()

	id1, err := repo.Touch(ctx, "C1", now)
	if err != nil {
		t.Fatal(err)
	}

	id2, err := repo.Touch(ctx, "C1", now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}

	if id1 == 0 || id1 != id2 {
		t.Fatalf("ids = %d %d", id1, id2)
	}

	if n := count(t, db, "SELECT COUNT(*) FROM slack_channels"); n != 1 {
		t.Errorf("rows = %d, want 1", n)
	}
}

func TestOpenAIUsageLogRepository_Create(t *testing.T) {
	db := openTestDB(t)
	now := time.Now().UTC()

	err := repository.NewOpenAIUsageLogRepository(db).Create(context.Background(), repository.OpenAIUsageLog{
		Model: "gpt-test", InputTokens: 1, OutputTokens: 2, TotalTokens: 3, RequestedAt: now,
	}, now)
	if err != nil {
		t.Fatal(err)
	}

	if n := count(t, db, "SELECT COUNT(*) FROM openai_usage_logs WHERE model = 'gpt-test' AND total_tokens = 3"); n != 1 {
		t.Errorf("rows = %d, want 1", n)
	}
}

func TestMySQLConversationStore_SaveConversation(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()

	userID, err := repository.NewSlackUserRepository(db).Touch(ctx, "U1", time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}

	created := time.Date(2026, 1, 1, 9, 0, 0, 0, time.UTC)

	messages := []service.ChatMessage{
		{ID: uuid.NewString(), Role: "user", Content: "質問 🙂", CreatedAt: created, SlackUserID: &userID},
		{ID: uuid.NewString(), Role: "assistant", Content: "回答", CreatedAt: created.Add(time.Second)},
	}

	store := service.NewMySQLConversationStore(db)

	// 2 回保存しても重複しない（ジョブの再実行を想定）
	for range 2 {
		if err := store.SaveConversation(ctx, "C1", "1.1", messages); err != nil {
			t.Fatal(err)
		}
	}

	if n := count(t, db, "SELECT COUNT(*) FROM conversations WHERE channel = 'C1' AND thread_ts = '1.1'"); n != 1 {
		t.Errorf("conversations = %d, want 1", n)
	}

	if n := count(t, db, "SELECT COUNT(*) FROM conversation_messages"); n != 2 {
		t.Errorf("conversation_messages = %d, want 2", n)
	}

	var (
		content     string
		slackUserID sql.NullInt64
		createdAt   time.Time
	)

	if err := db.QueryRow(
		"SELECT content, slack_user_id, message_created_at FROM conversation_messages WHERE message_id = ?",
		messages[0].ID,
	).Scan(&content, &slackUserID, &createdAt); err != nil {
		t.Fatal(err)
	}

	if content != "質問 🙂" || !slackUserID.Valid || slackUserID.Int64 != userID || !createdAt.Equal(created) {
		t.Errorf("row = %q %v %s", content, slackUserID, createdAt)
	}

	// 新しいメッセージを足して保存すると、同じ会話に追加される
	messages = append(messages, service.ChatMessage{ID: uuid.NewString(), Role: "user", Content: "続き", CreatedAt: created.Add(time.Minute)})

	if err := store.SaveConversation(ctx, "C1", "1.1", messages); err != nil {
		t.Fatal(err)
	}

	if n := count(t, db, "SELECT COUNT(*) FROM conversation_messages"); n != 3 {
		t.Errorf("conversation_messages = %d, want 3", n)
	}
}

func TestMigrate_IsIdempotent(t *testing.T) {
	db := openTestDB(t)

	applied, err := database.Migrate(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}

	if len(applied) != 0 {
		t.Errorf("applied = %v, want none on second run", applied)
	}
}
