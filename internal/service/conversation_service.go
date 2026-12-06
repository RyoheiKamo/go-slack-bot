package service

import (
	"context"
	"errors"
	"log/slog"
	"regexp"
	"strings"
	"time"
)

// ResetCommand はスレッドの会話履歴を消すコマンド。
const ResetCommand = "/reset"

const (
	resetDoneMessage    = "このスレッドの会話履歴をリセットしました。"
	emptyMessageMessage = "質問内容が空です。メンションに続けて質問を入力してください。"
)

var botMentionPattern = regexp.MustCompile(`<@[A-Z0-9]+(\|[^>]*)?>`)

// 以下は ConversationService が使う依存のインターフェース。

type chatHistoryStore interface {
	GetHistory(ctx context.Context, channel, threadTs string) ([]ChatMessage, error)
	AddUserMessage(ctx context.Context, channel, threadTs, content string, slackUserID int64) error
	AddAssistantMessage(ctx context.Context, channel, threadTs, content string) error
	ClearHistory(ctx context.Context, channel, threadTs string) error
}

type threadLocker interface {
	Lock(ctx context.Context, channel, threadTs string) (func(), error)
}

type replyGenerator interface {
	GenerateReply(ctx context.Context, history []ChatMessage) (string, error)
}

type messageSender interface {
	SendMessage(ctx context.Context, channel, text, threadTs string) error
}

// SlackEntityToucher は Slack ユーザー / チャンネルを登録し、最終利用日時を更新する。
type SlackEntityToucher interface {
	Touch(ctx context.Context, slackID string, now time.Time) (int64, error)
}

// SlackMessage は返信処理の対象になる 1 件のメンション。
type SlackMessage struct {
	Text        string `json:"text"`
	Channel     string `json:"channel"`
	ThreadTs    string `json:"thread_ts"`
	EventID     string `json:"event_id"`
	SlackUserID string `json:"slack_user_id"`
}

// ConversationService は返信処理の本体。
// 履歴の追加・取得、Claude の呼び出し、Slack への返信を行う。
type ConversationService struct {
	history          chatHistoryStore
	locker           threadLocker
	generator        replyGenerator
	sender           messageSender
	users            SlackEntityToucher
	channels         SlackEntityToucher
	maxHistoryTokens int
}

func NewConversationService(
	history chatHistoryStore,
	locker threadLocker,
	generator replyGenerator,
	sender messageSender,
	users SlackEntityToucher,
	channels SlackEntityToucher,
	maxHistoryTokens int,
) *ConversationService {
	return &ConversationService{
		history:          history,
		locker:           locker,
		generator:        generator,
		sender:           sender,
		users:            users,
		channels:         channels,
		maxHistoryTokens: maxHistoryTokens,
	}
}

// Process はメンション 1 件を処理する。同じスレッドの処理は 1 件ずつ順番に行う。
//
// Claude API のエラーなど想定内の失敗（*UserFacingError）は、エラーメッセージを
// スレッドに返信して nil を返す（ジョブは再試行しない）。
// Slack への返信の失敗もログに残すだけで nil を返す。
// Redis や MySQL の障害など想定外のエラーだけを返し、ジョブを再試行させる。
func (s *ConversationService) Process(ctx context.Context, msg SlackMessage) error {
	unlock, err := s.locker.Lock(ctx, msg.Channel, msg.ThreadTs)
	if err != nil {
		return err
	}
	defer unlock()

	err = s.process(ctx, msg)

	ufe, ok := AsUserFacing(err)
	if !ok {
		return err
	}

	slog.Warn("Conversation processing failed",
		"event_id", msg.EventID,
		"message", ufe.Message,
		"error", errString(ufe.Err),
	)

	s.reply(ctx, msg, ufe.Message)

	return nil
}

func (s *ConversationService) process(ctx context.Context, msg SlackMessage) error {
	text := RemoveBotMention(msg.Text)

	if text == ResetCommand {
		if err := s.history.ClearHistory(ctx, msg.Channel, msg.ThreadTs); err != nil {
			return err
		}

		s.reply(ctx, msg, resetDoneMessage)

		return nil
	}

	if text == "" {
		return userFacing(emptyMessageMessage, ErrEmptyMessage)
	}

	now := time.Now().UTC()

	slackUserID, err := s.users.Touch(ctx, msg.SlackUserID, now)
	if err != nil {
		return err
	}

	if _, err := s.channels.Touch(ctx, msg.Channel, now); err != nil {
		return err
	}

	if err := s.history.AddUserMessage(ctx, msg.Channel, msg.ThreadTs, text, slackUserID); err != nil {
		return err
	}

	history, err := s.history.GetHistory(ctx, msg.Channel, msg.ThreadTs)
	if err != nil {
		return err
	}

	reply, err := s.generator.GenerateReply(ctx, LimitHistory(history, s.maxHistoryTokens))
	if err != nil {
		return err
	}

	if err := s.history.AddAssistantMessage(ctx, msg.Channel, msg.ThreadTs, reply); err != nil {
		return err
	}

	s.reply(ctx, msg, reply)

	return nil
}

// reply はスレッドに返信する。失敗は SlackMessageService がログに残すので、ここでは無視する。
func (s *ConversationService) reply(ctx context.Context, msg SlackMessage, text string) {
	_ = s.sender.SendMessage(ctx, msg.Channel, text, msg.ThreadTs)
}

// RemoveBotMention は本文からメンション（<@U123> など）を取り除く。
func RemoveBotMention(text string) string {
	return strings.TrimSpace(botMentionPattern.ReplaceAllString(text, ""))
}

func errString(err error) string {
	if err == nil {
		return ""
	}

	if errors.Is(err, ErrEmptyMessage) {
		return "empty message"
	}

	return err.Error()
}
