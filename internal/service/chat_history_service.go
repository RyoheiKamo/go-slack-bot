package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

const (
	chatHistoryKeyPrefix = "slack:chat"

	// ChatHistoryUpdatedKey は会話ごとの最終更新時刻（UNIX 秒）を持つ Sorted Set。
	ChatHistoryUpdatedKey = "slack:chat:updated"

	// ChatHistoryMaxMessages は 1 スレッドあたりに Redis に残すメッセージ数。
	ChatHistoryMaxMessages = 20

	// ChatHistoryTTL は最終更新から会話履歴が消えるまでの時間。
	ChatHistoryTTL = 24 * time.Hour
)

// ChatMessage は Redis に保存する会話の 1 メッセージ。
type ChatMessage struct {
	ID          string    `json:"id"`
	Role        string    `json:"role"`
	Content     string    `json:"content"`
	CreatedAt   time.Time `json:"created_at"`
	SlackUserID *int64    `json:"slack_user_id"`
}

// Conversation はチャンネルとスレッドの組。
type Conversation struct {
	Channel  string
	ThreadTs string
}

// ErrEmptyMessage は空のメッセージを保存しようとしたときのエラー。
var ErrEmptyMessage = errors.New("保存するメッセージが空です。")

// ChatHistoryService は Redis 上の会話履歴を読み書きする。
type ChatHistoryService struct {
	redis redis.UniversalClient
	now   func() time.Time
}

func NewChatHistoryService(client redis.UniversalClient) *ChatHistoryService {
	return &ChatHistoryService{
		redis: client,
		now:   time.Now,
	}
}

// GetHistory は会話履歴を古い順に返す。壊れた要素は読み飛ばす。
func (s *ChatHistoryService) GetHistory(ctx context.Context, channel, threadTs string) ([]ChatMessage, error) {
	key := ChatHistoryKey(channel, threadTs)

	values, err := s.redis.LRange(ctx, key, 0, -1).Result()
	if err != nil {
		return nil, fmt.Errorf("get chat history: %w", err)
	}

	history := make([]ChatMessage, 0, len(values))

	for _, value := range values {
		var m ChatMessage

		if err := json.Unmarshal([]byte(value), &m); err != nil || m.ID == "" || m.Role == "" || m.Content == "" {
			slog.Warn("Invalid chat history entry skipped", "key", key)

			continue
		}

		history = append(history, m)
	}

	return history, nil
}

// AddUserMessage はユーザーの発言を履歴の末尾に追加する。
func (s *ChatHistoryService) AddUserMessage(ctx context.Context, channel, threadTs, content string, slackUserID int64) error {
	return s.addMessage(ctx, channel, threadTs, "user", content, &slackUserID)
}

// AddAssistantMessage は AI の回答を履歴の末尾に追加する。
func (s *ChatHistoryService) AddAssistantMessage(ctx context.Context, channel, threadTs, content string) error {
	return s.addMessage(ctx, channel, threadTs, "assistant", content, nil)
}

func (s *ChatHistoryService) addMessage(ctx context.Context, channel, threadTs, role, content string, slackUserID *int64) error {
	content = strings.TrimSpace(content)
	if content == "" {
		return ErrEmptyMessage
	}

	now := s.now().UTC()

	value, err := json.Marshal(ChatMessage{
		ID:          uuid.NewString(),
		Role:        role,
		Content:     content,
		CreatedAt:   now,
		SlackUserID: slackUserID,
	})
	if err != nil {
		return err
	}

	key := ChatHistoryKey(channel, threadTs)

	// 追加・件数の切り詰め・有効期限・最終更新時刻をまとめて実行する。
	_, err = s.redis.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
		pipe.RPush(ctx, key, value)
		pipe.LTrim(ctx, key, -ChatHistoryMaxMessages, -1)
		pipe.Expire(ctx, key, ChatHistoryTTL)
		pipe.ZAdd(ctx, ChatHistoryUpdatedKey, redis.Z{
			Score:  float64(now.Unix()),
			Member: key,
		})

		return nil
	})
	if err != nil {
		return fmt.Errorf("add chat message: %w", err)
	}

	return nil
}

// ClearHistory はスレッドの会話履歴を消す。
func (s *ChatHistoryService) ClearHistory(ctx context.Context, channel, threadTs string) error {
	key := ChatHistoryKey(channel, threadTs)

	_, err := s.redis.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
		pipe.Del(ctx, key)
		pipe.ZRem(ctx, ChatHistoryUpdatedKey, key)

		return nil
	})
	if err != nil {
		return fmt.Errorf("clear chat history: %w", err)
	}

	return nil
}

// clearIfLatestScript は、リストの最後の要素の id が ARGV[1] と一致するときだけ削除する。
var clearIfLatestScript = redis.NewScript(`
local last = redis.call('LINDEX', KEYS[1], -1)
if last then
  local ok, decoded = pcall(cjson.decode, last)
  if not ok or decoded['id'] ~= ARGV[1] then
    return 0
  end
end
redis.call('DEL', KEYS[1])
redis.call('ZREM', KEYS[2], KEYS[1])
return 1
`)

// ClearHistoryIfLatest は、最後のメッセージの ID が lastMessageID のままなら履歴を消して true を返す。
// 永続化の途中で新しい発言が追加された場合は消さずに false を返す
// （次回の永続化で改めて保存される）。
func (s *ChatHistoryService) ClearHistoryIfLatest(ctx context.Context, channel, threadTs, lastMessageID string) (bool, error) {
	key := ChatHistoryKey(channel, threadTs)

	n, err := clearIfLatestScript.Run(ctx, s.redis, []string{key, ChatHistoryUpdatedKey}, lastMessageID).Int()
	if err != nil {
		return false, fmt.Errorf("clear chat history: %w", err)
	}

	return n == 1, nil
}

// GetInactiveConversations は最終更新から inactive 以上経った会話を返す。
func (s *ChatHistoryService) GetInactiveConversations(ctx context.Context, inactive time.Duration) ([]Conversation, error) {
	threshold := s.now().Add(-inactive).Unix()

	keys, err := s.redis.ZRangeByScore(ctx, ChatHistoryUpdatedKey, &redis.ZRangeBy{
		Min: "-inf",
		Max: strconv.FormatInt(threshold, 10),
	}).Result()
	if err != nil {
		return nil, fmt.Errorf("get inactive conversations: %w", err)
	}

	conversations := make([]Conversation, 0, len(keys))

	for _, key := range keys {
		c, ok := ParseChatHistoryKey(key)
		if !ok {
			continue
		}

		conversations = append(conversations, c)
	}

	return conversations, nil
}

// TTL は会話履歴が消えるまでの残り時間を返す。
func (s *ChatHistoryService) TTL(ctx context.Context, channel, threadTs string) (time.Duration, error) {
	return s.redis.TTL(ctx, ChatHistoryKey(channel, threadTs)).Result()
}

// ChatHistoryKey は会話履歴の Redis キーを返す。
func ChatHistoryKey(channel, threadTs string) string {
	return chatHistoryKeyPrefix + ":" + channel + ":" + threadTs
}

// ParseChatHistoryKey は会話履歴の Redis キーからチャンネルとスレッドを取り出す。
func ParseChatHistoryKey(key string) (Conversation, bool) {
	rest, ok := strings.CutPrefix(key, chatHistoryKeyPrefix+":")
	if !ok {
		return Conversation{}, false
	}

	channel, threadTs, ok := strings.Cut(rest, ":")
	if !ok || channel == "" || threadTs == "" {
		return Conversation{}, false
	}

	return Conversation{Channel: channel, ThreadTs: threadTs}, true
}
