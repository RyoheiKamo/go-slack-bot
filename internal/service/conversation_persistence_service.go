package service

import (
	"context"
	"database/sql"
	"log/slog"
	"time"

	"github.com/RyoheiKamo/go-slack-bot/internal/database"
	"github.com/RyoheiKamo/go-slack-bot/internal/repository"
)

// ConversationStore は会話とメッセージを MySQL に保存する。
type ConversationStore interface {
	SaveConversation(ctx context.Context, channel, threadTs string, messages []ChatMessage) error
}

// MySQLConversationStore は会話とメッセージを 1 つのトランザクションで保存する。
type MySQLConversationStore struct {
	db *sql.DB
}

func NewMySQLConversationStore(db *sql.DB) *MySQLConversationStore {
	return &MySQLConversationStore{db: db}
}

func (s *MySQLConversationStore) SaveConversation(ctx context.Context, channel, threadTs string, messages []ChatMessage) error {
	now := time.Now().UTC()

	return database.WithTx(ctx, s.db, func(tx *sql.Tx) error {
		conversationID, err := repository.NewConversationRepository(tx).FindOrCreate(ctx, channel, threadTs, now)
		if err != nil {
			return err
		}

		messageRepo := repository.NewConversationMessageRepository(tx)

		for _, m := range messages {
			if err := messageRepo.CreateIfNotExists(ctx, repository.ConversationMessage{
				ConversationID: conversationID,
				SlackUserID:    m.SlackUserID,
				MessageID:      m.ID,
				Role:           m.Role,
				Content:        m.Content,
				CreatedAt:      m.CreatedAt,
			}, now); err != nil {
				return err
			}
		}

		return nil
	})
}

type chatHistoryArchiver interface {
	GetHistory(ctx context.Context, channel, threadTs string) ([]ChatMessage, error)
	ClearHistory(ctx context.Context, channel, threadTs string) error
	ClearHistoryIfLatest(ctx context.Context, channel, threadTs, lastMessageID string) (bool, error)
}

// ConversationPersistenceService は Redis の会話履歴を MySQL に移す。
type ConversationPersistenceService struct {
	history chatHistoryArchiver
	store   ConversationStore
}

func NewConversationPersistenceService(history chatHistoryArchiver, store ConversationStore) *ConversationPersistenceService {
	return &ConversationPersistenceService{history: history, store: store}
}

// Persist は会話履歴を MySQL に保存し、Redis から消す。
// 保存の途中で新しい発言があった場合は Redis に残し、次回に改めて保存する
// （message_id が一意なので、保存済みのメッセージは重複しない）。
func (s *ConversationPersistenceService) Persist(ctx context.Context, channel, threadTs string) error {
	history, err := s.history.GetHistory(ctx, channel, threadTs)
	if err != nil {
		return err
	}

	// 有効期限切れなどで履歴が空なら、最終更新時刻の記録だけ消す
	// （残すと 5 分ごとに永続化ジョブが空振りし続ける）
	if len(history) == 0 {
		return s.history.ClearHistory(ctx, channel, threadTs)
	}

	if err := s.store.SaveConversation(ctx, channel, threadTs, history); err != nil {
		return err
	}

	cleared, err := s.history.ClearHistoryIfLatest(ctx, channel, threadTs, history[len(history)-1].ID)
	if err != nil {
		return err
	}

	if !cleared {
		slog.Info("Chat history kept because new messages arrived during persistence",
			"channel", channel,
			"thread_ts", threadTs,
		)
	}

	return nil
}

// PersistJobDispatcher は永続化ジョブを投入する。
type PersistJobDispatcher interface {
	DispatchPersistChatHistory(ctx context.Context, channel, threadTs string) error
}

type inactiveConversationFinder interface {
	GetInactiveConversations(ctx context.Context, inactive time.Duration) ([]Conversation, error)
}

// ChatHistoryPersistenceDispatcher は非アクティブな会話を探して永続化ジョブを投入する。
type ChatHistoryPersistenceDispatcher struct {
	finder     inactiveConversationFinder
	dispatcher PersistJobDispatcher
}

func NewChatHistoryPersistenceDispatcher(finder inactiveConversationFinder, dispatcher PersistJobDispatcher) *ChatHistoryPersistenceDispatcher {
	return &ChatHistoryPersistenceDispatcher{finder: finder, dispatcher: dispatcher}
}

// DispatchInactiveConversations は最終更新から inactive 以上経った会話ごとにジョブを投入し、件数を返す。
func (d *ChatHistoryPersistenceDispatcher) DispatchInactiveConversations(ctx context.Context, inactive time.Duration) (int, error) {
	conversations, err := d.finder.GetInactiveConversations(ctx, inactive)
	if err != nil {
		return 0, err
	}

	count := 0

	for _, c := range conversations {
		if err := d.dispatcher.DispatchPersistChatHistory(ctx, c.Channel, c.ThreadTs); err != nil {
			return count, err
		}

		count++
	}

	return count, nil
}
