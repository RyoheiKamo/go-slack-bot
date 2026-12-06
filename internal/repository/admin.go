package repository

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/RyoheiKamo/go-slack-bot/internal/database"
)

// ErrNotFound は対象の行がないときのエラー。
var ErrNotFound = errors.New("not found")

// User は管理画面のログインユーザー。
type User struct {
	ID       int64
	Name     string
	Email    string
	Password string // bcrypt ハッシュ
}

// UserRepository は users テーブルを扱う。
type UserRepository struct {
	db database.DBTX
}

func NewUserRepository(db database.DBTX) *UserRepository {
	return &UserRepository{db: db}
}

// FindByEmail はメールアドレスでユーザーを探す（大文字小文字は区別しない）。
func (r *UserRepository) FindByEmail(ctx context.Context, email string) (*User, error) {
	return r.findOne(ctx, "SELECT id, name, email, password FROM users WHERE email = ?", strings.TrimSpace(email))
}

// FindByID は ID でユーザーを探す。
func (r *UserRepository) FindByID(ctx context.Context, id int64) (*User, error) {
	return r.findOne(ctx, "SELECT id, name, email, password FROM users WHERE id = ?", id)
}

func (r *UserRepository) findOne(ctx context.Context, query string, arg any) (*User, error) {
	var u User

	err := r.db.QueryRowContext(ctx, query, arg).Scan(&u.ID, &u.Name, &u.Email, &u.Password)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}

	if err != nil {
		return nil, err
	}

	return &u, nil
}

// Create はユーザーを作成して ID を返す。passwordHash は bcrypt のハッシュ。
func (r *UserRepository) Create(ctx context.Context, name, email, passwordHash string, now time.Time) (int64, error) {
	res, err := r.db.ExecContext(ctx,
		"INSERT INTO users (name, email, password, created_at, updated_at) VALUES (?, ?, ?, ?, ?)",
		name, email, passwordHash, now, now,
	)
	if err != nil {
		return 0, err
	}

	return res.LastInsertId()
}

// ExistsByEmail はメールアドレスが登録済みかを返す。
func (r *UserRepository) ExistsByEmail(ctx context.Context, email string) (bool, error) {
	var n int
	if err := r.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM users WHERE email = ?", email).Scan(&n); err != nil {
		return false, err
	}

	return n > 0, nil
}

// UserSummary はユーザー一覧の 1 行（パスワードは含めない）。
type UserSummary struct {
	ID        int64
	Name      string
	Email     string
	CreatedAt time.Time
}

// List はユーザーを ID 順に返す。
func (r *UserRepository) List(ctx context.Context) ([]UserSummary, error) {
	rows, err := r.db.QueryContext(ctx, "SELECT id, name, email, created_at FROM users ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var users []UserSummary

	for rows.Next() {
		var u UserSummary
		if err := rows.Scan(&u.ID, &u.Name, &u.Email, &u.CreatedAt); err != nil {
			return nil, err
		}

		users = append(users, u)
	}

	return users, rows.Err()
}

// UpdatePassword はパスワード（bcrypt のハッシュ）を変える。ユーザーがいなければ ErrNotFound。
func (r *UserRepository) UpdatePassword(ctx context.Context, id int64, passwordHash string, now time.Time) error {
	res, err := r.db.ExecContext(ctx,
		"UPDATE users SET password = ?, remember_token = NULL, updated_at = ? WHERE id = ?",
		passwordHash, now, id,
	)
	if err != nil {
		return err
	}

	return requireAffected(res)
}

// Delete はユーザーを消す。ユーザーがいなければ ErrNotFound。
func (r *UserRepository) Delete(ctx context.Context, id int64) error {
	res, err := r.db.ExecContext(ctx, "DELETE FROM users WHERE id = ?", id)
	if err != nil {
		return err
	}

	return requireAffected(res)
}

func requireAffected(res sql.Result) error {
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}

	if n == 0 {
		return ErrNotFound
	}

	return nil
}

// Page は一覧のページ指定。
type Page struct {
	Number  int // 1 始まり
	PerPage int
}

func (p Page) offset() int { return (p.Number - 1) * p.PerPage }

// ConversationSummary は会話一覧の 1 行。
type ConversationSummary struct {
	ID            int64
	Channel       string
	ThreadTs      string
	MessageCount  int
	LatestMessage sql.NullString
	StartedAt     sql.NullTime
	CreatedAt     sql.NullTime
	UpdatedAt     sql.NullTime
}

// ConversationMessageRow は会話詳細のメッセージ 1 件。
type ConversationMessageRow struct {
	ID               int64
	MessageID        string
	Role             string
	Content          string
	MessageCreatedAt time.Time
}

// ConversationFilter は会話一覧の絞り込み条件（空なら絞り込まない）。
type ConversationFilter struct {
	Channel  string
	ThreadTs string
}

// AdminQueryRepository は管理画面の一覧・詳細を読む。
type AdminQueryRepository struct {
	db database.DBTX
}

func NewAdminQueryRepository(db database.DBTX) *AdminQueryRepository {
	return &AdminQueryRepository{db: db}
}

// 最新・最古のメッセージは message_created_at、同時刻なら id で決める。
const conversationSummaryColumns = `
	c.id, c.channel, c.thread_ts,
	(SELECT COUNT(*) FROM conversation_messages m WHERE m.conversation_id = c.id),
	(SELECT m.content FROM conversation_messages m WHERE m.conversation_id = c.id
		ORDER BY m.message_created_at DESC, m.id DESC LIMIT 1),
	(SELECT m.message_created_at FROM conversation_messages m WHERE m.conversation_id = c.id
		ORDER BY m.message_created_at ASC, m.id ASC LIMIT 1),
	c.created_at, c.updated_at`

// ListConversations は最新メッセージの日時が新しい順に会話を返す。
func (r *AdminQueryRepository) ListConversations(ctx context.Context, f ConversationFilter, p Page) ([]ConversationSummary, int, error) {
	where, args := whereEquals(map[string]string{"c.channel": f.Channel, "c.thread_ts": f.ThreadTs}, []string{"c.channel", "c.thread_ts"})

	total, err := r.count(ctx, "SELECT COUNT(*) FROM conversations c"+where, args)
	if err != nil {
		return nil, 0, err
	}

	rows, err := r.db.QueryContext(ctx, `
		SELECT`+conversationSummaryColumns+`
		FROM conversations c`+where+`
		ORDER BY (SELECT MAX(m.message_created_at) FROM conversation_messages m WHERE m.conversation_id = c.id) DESC, c.id DESC
		LIMIT ? OFFSET ?`,
		append(args, p.PerPage, p.offset())...,
	)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var list []ConversationSummary

	for rows.Next() {
		s, err := scanConversationSummary(rows)
		if err != nil {
			return nil, 0, err
		}

		list = append(list, s)
	}

	return list, total, rows.Err()
}

// FindConversation は会話とメッセージ（古い順）を返す。
func (r *AdminQueryRepository) FindConversation(ctx context.Context, id int64) (*ConversationSummary, []ConversationMessageRow, error) {
	row := r.db.QueryRowContext(ctx, "SELECT"+conversationSummaryColumns+" FROM conversations c WHERE c.id = ?", id)

	s, err := scanConversationSummary(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, ErrNotFound
	}

	if err != nil {
		return nil, nil, err
	}

	rows, err := r.db.QueryContext(ctx, `
		SELECT id, message_id, role, content, message_created_at
		FROM conversation_messages
		WHERE conversation_id = ?
		ORDER BY message_created_at ASC, id ASC`, id)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()

	var messages []ConversationMessageRow

	for rows.Next() {
		var m ConversationMessageRow
		if err := rows.Scan(&m.ID, &m.MessageID, &m.Role, &m.Content, &m.MessageCreatedAt); err != nil {
			return nil, nil, err
		}

		messages = append(messages, m)
	}

	return &s, messages, rows.Err()
}

type scanner interface {
	Scan(dest ...any) error
}

func scanConversationSummary(s scanner) (ConversationSummary, error) {
	var c ConversationSummary

	err := s.Scan(&c.ID, &c.Channel, &c.ThreadTs, &c.MessageCount, &c.LatestMessage, &c.StartedAt, &c.CreatedAt, &c.UpdatedAt)

	return c, err
}

// SlackUserRow は Slack ユーザー一覧の 1 行。
type SlackUserRow struct {
	ID           int64
	SlackUserID  string
	DisplayName  sql.NullString
	RealName     sql.NullString
	FirstUsedAt  sql.NullTime
	LastUsedAt   sql.NullTime
	MessageCount int
	CreatedAt    sql.NullTime
	UpdatedAt    sql.NullTime
}

// SlackUserFilter は Slack ユーザー一覧の絞り込み条件。
type SlackUserFilter struct {
	SlackUserID string
	DisplayName string
}

// ListSlackUsers は最終利用日時が新しい順に Slack ユーザーを返す。
func (r *AdminQueryRepository) ListSlackUsers(ctx context.Context, f SlackUserFilter, p Page) ([]SlackUserRow, int, error) {
	where, args := whereEquals(map[string]string{"u.slack_user_id": f.SlackUserID, "u.display_name": f.DisplayName}, []string{"u.slack_user_id", "u.display_name"})

	total, err := r.count(ctx, "SELECT COUNT(*) FROM slack_users u"+where, args)
	if err != nil {
		return nil, 0, err
	}

	rows, err := r.db.QueryContext(ctx, `
		SELECT u.id, u.slack_user_id, u.display_name, u.real_name, u.first_used_at, u.last_used_at,
			(SELECT COUNT(*) FROM conversation_messages m WHERE m.slack_user_id = u.id),
			u.created_at, u.updated_at
		FROM slack_users u`+where+`
		ORDER BY u.last_used_at DESC, u.id DESC
		LIMIT ? OFFSET ?`,
		append(args, p.PerPage, p.offset())...,
	)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var list []SlackUserRow

	for rows.Next() {
		var u SlackUserRow
		if err := rows.Scan(&u.ID, &u.SlackUserID, &u.DisplayName, &u.RealName, &u.FirstUsedAt, &u.LastUsedAt, &u.MessageCount, &u.CreatedAt, &u.UpdatedAt); err != nil {
			return nil, 0, err
		}

		list = append(list, u)
	}

	return list, total, rows.Err()
}

// SlackChannelRow は Slack チャンネル一覧の 1 行。
type SlackChannelRow struct {
	ID             int64
	SlackChannelID string
	Name           sql.NullString
	FirstUsedAt    sql.NullTime
	LastUsedAt     sql.NullTime
	CreatedAt      sql.NullTime
	UpdatedAt      sql.NullTime
}

// SlackChannelFilter は Slack チャンネル一覧の絞り込み条件。
type SlackChannelFilter struct {
	SlackChannelID string
	Name           string
}

// ListSlackChannels は最終利用日時が新しい順に Slack チャンネルを返す。
func (r *AdminQueryRepository) ListSlackChannels(ctx context.Context, f SlackChannelFilter, p Page) ([]SlackChannelRow, int, error) {
	where, args := whereEquals(map[string]string{"slack_channel_id": f.SlackChannelID, "name": f.Name}, []string{"slack_channel_id", "name"})

	total, err := r.count(ctx, "SELECT COUNT(*) FROM slack_channels"+where, args)
	if err != nil {
		return nil, 0, err
	}

	rows, err := r.db.QueryContext(ctx, `
		SELECT id, slack_channel_id, name, first_used_at, last_used_at, created_at, updated_at
		FROM slack_channels`+where+`
		ORDER BY last_used_at DESC, id DESC
		LIMIT ? OFFSET ?`,
		append(args, p.PerPage, p.offset())...,
	)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var list []SlackChannelRow

	for rows.Next() {
		var c SlackChannelRow
		if err := rows.Scan(&c.ID, &c.SlackChannelID, &c.Name, &c.FirstUsedAt, &c.LastUsedAt, &c.CreatedAt, &c.UpdatedAt); err != nil {
			return nil, 0, err
		}

		list = append(list, c)
	}

	return list, total, rows.Err()
}

func (r *AdminQueryRepository) count(ctx context.Context, query string, args []any) (int, error) {
	var n int
	err := r.db.QueryRowContext(ctx, query, args...).Scan(&n)

	return n, err
}

// whereEquals は値が空でない列だけを「列 = ?」でつないだ WHERE 句を作る。
// 列名はコード内の定数だけを渡すこと（利用者の入力を列名にしない）。
func whereEquals(values map[string]string, order []string) (string, []any) {
	var (
		conds []string
		args  []any
	)

	for _, col := range order {
		if v := values[col]; v != "" {
			conds = append(conds, col+" = ?")
			args = append(args, v)
		}
	}

	if len(conds) == 0 {
		return "", nil
	}

	return " WHERE " + strings.Join(conds, " AND "), args
}
