// Package repository は MySQL のテーブルを読み書きする。
//
// 「なければ作る、あれば更新する」処理は、MySQL の
// INSERT ... ON DUPLICATE KEY UPDATE id = LAST_INSERT_ID(id) で 1 文にまとめ、
// 同時に呼ばれても行が重複しないようにしている。
package repository

import (
	"context"
	"database/sql"
	"time"

	"github.com/RyoheiKamo/go-slack-bot/internal/database"
)

// SlackUserRepository は slack_users テーブルを扱う。
type SlackUserRepository struct {
	db database.DBTX
}

func NewSlackUserRepository(db database.DBTX) *SlackUserRepository {
	return &SlackUserRepository{db: db}
}

// Touch は Slack ユーザーを登録し（初回のみ）、最終利用日時を更新して ID を返す。
func (r *SlackUserRepository) Touch(ctx context.Context, slackUserID string, now time.Time) (int64, error) {
	return upsertReturningID(ctx, r.db, `
		INSERT INTO slack_users (slack_user_id, first_used_at, last_used_at, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?)
		ON DUPLICATE KEY UPDATE id = LAST_INSERT_ID(id), last_used_at = ?, updated_at = ?`,
		slackUserID, now, now, now, now, now, now,
	)
}

// SlackChannelRepository は slack_channels テーブルを扱う。
type SlackChannelRepository struct {
	db database.DBTX
}

func NewSlackChannelRepository(db database.DBTX) *SlackChannelRepository {
	return &SlackChannelRepository{db: db}
}

// Touch は Slack チャンネルを登録し（初回のみ）、最終利用日時を更新して ID を返す。
func (r *SlackChannelRepository) Touch(ctx context.Context, slackChannelID string, now time.Time) (int64, error) {
	return upsertReturningID(ctx, r.db, `
		INSERT INTO slack_channels (slack_channel_id, first_used_at, last_used_at, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?)
		ON DUPLICATE KEY UPDATE id = LAST_INSERT_ID(id), last_used_at = ?, updated_at = ?`,
		slackChannelID, now, now, now, now, now, now,
	)
}

// ConversationRepository は conversations テーブルを扱う。
type ConversationRepository struct {
	db database.DBTX
}

func NewConversationRepository(db database.DBTX) *ConversationRepository {
	return &ConversationRepository{db: db}
}

// FindOrCreate は channel と threadTs の組に対応する会話の ID を返す。なければ作る。
func (r *ConversationRepository) FindOrCreate(ctx context.Context, channel, threadTs string, now time.Time) (int64, error) {
	return upsertReturningID(ctx, r.db, `
		INSERT INTO conversations (channel, thread_ts, created_at, updated_at)
		VALUES (?, ?, ?, ?)
		ON DUPLICATE KEY UPDATE id = LAST_INSERT_ID(id), updated_at = ?`,
		channel, threadTs, now, now, now,
	)
}

// ConversationMessage は conversation_messages に保存する 1 件のメッセージ。
type ConversationMessage struct {
	ConversationID int64
	SlackUserID    *int64
	MessageID      string
	Role           string
	Content        string
	CreatedAt      time.Time
}

// ConversationMessageRepository は conversation_messages テーブルを扱う。
type ConversationMessageRepository struct {
	db database.DBTX
}

func NewConversationMessageRepository(db database.DBTX) *ConversationMessageRepository {
	return &ConversationMessageRepository{db: db}
}

// CreateIfNotExists は message_id が未登録のときだけメッセージを保存する。
// ジョブが再実行されても同じメッセージが重複しない。
func (r *ConversationMessageRepository) CreateIfNotExists(ctx context.Context, m ConversationMessage, now time.Time) error {
	var slackUserID sql.NullInt64
	if m.SlackUserID != nil {
		slackUserID = sql.NullInt64{Int64: *m.SlackUserID, Valid: true}
	}

	_, err := r.db.ExecContext(ctx, `
		INSERT INTO conversation_messages
			(conversation_id, slack_user_id, message_id, role, content, message_created_at, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON DUPLICATE KEY UPDATE id = id`,
		m.ConversationID, slackUserID, m.MessageID, m.Role, m.Content, m.CreatedAt.UTC(), now, now,
	)

	return err
}

// OpenAIUsageLog は openai_usage_logs に保存する 1 回分の使用量。
type OpenAIUsageLog struct {
	Model        string
	InputTokens  int
	OutputTokens int
	TotalTokens  int
	RequestedAt  time.Time
}

// OpenAIUsageLogRepository は openai_usage_logs テーブルを扱う。
type OpenAIUsageLogRepository struct {
	db database.DBTX
}

func NewOpenAIUsageLogRepository(db database.DBTX) *OpenAIUsageLogRepository {
	return &OpenAIUsageLogRepository{db: db}
}

// Create は使用量を 1 件保存する。
func (r *OpenAIUsageLogRepository) Create(ctx context.Context, l OpenAIUsageLog, now time.Time) error {
	_, err := r.db.ExecContext(ctx, `
		INSERT INTO openai_usage_logs
			(model, input_tokens, output_tokens, total_tokens, requested_at, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		l.Model, l.InputTokens, l.OutputTokens, l.TotalTokens, l.RequestedAt.UTC(), now, now,
	)

	return err
}

func upsertReturningID(ctx context.Context, db database.DBTX, query string, args ...any) (int64, error) {
	res, err := db.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}

	return res.LastInsertId()
}
