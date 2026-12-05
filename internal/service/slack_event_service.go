package service

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/redis/go-redis/v9"
)

// slackEventDedupTTL のあいだ、同じ event_id のイベントを処理しない。
const slackEventDedupTTL = 10 * time.Minute

// SlackEventDeduplicationService は event_id による重複排除を行う（Slack の再送対策）。
type SlackEventDeduplicationService struct {
	redis redis.UniversalClient
}

func NewSlackEventDeduplicationService(client redis.UniversalClient) *SlackEventDeduplicationService {
	return &SlackEventDeduplicationService{redis: client}
}

// Acquire は初めてのイベントなら true、処理済みなら false を返す。
func (s *SlackEventDeduplicationService) Acquire(ctx context.Context, eventID string) (bool, error) {
	ok, err := s.redis.SetNX(ctx, slackEventKey(eventID), "processed", slackEventDedupTTL).Result()
	if err != nil {
		return false, fmt.Errorf("acquire slack event: %w", err)
	}

	return ok, nil
}

// Release は Acquire の印を消す。ジョブの投入に失敗したとき、Slack の再送で処理し直せるようにする。
func (s *SlackEventDeduplicationService) Release(ctx context.Context, eventID string) error {
	return s.redis.Del(ctx, slackEventKey(eventID)).Err()
}

func slackEventKey(eventID string) string {
	return "slack:event:" + eventID
}

// SlackEvent は event_callback の event 部分。
type SlackEvent struct {
	Type     string `json:"type"`
	User     string `json:"user"`
	BotID    string `json:"bot_id"`
	Text     string `json:"text"`
	Channel  string `json:"channel"`
	Ts       string `json:"ts"`
	ThreadTs string `json:"thread_ts"`
}

// SlackMessageDispatcher は返信処理のジョブを投入する。
type SlackMessageDispatcher interface {
	DispatchProcessSlackMessage(ctx context.Context, msg SlackMessage) error
}

type eventDeduplicator interface {
	Acquire(ctx context.Context, eventID string) (bool, error)
	Release(ctx context.Context, eventID string) error
}

// SlackEventService はイベントを選別し、重複を除いて返信処理のジョブを投入する。
type SlackEventService struct {
	dedup      eventDeduplicator
	dispatcher SlackMessageDispatcher
}

func NewSlackEventService(dedup eventDeduplicator, dispatcher SlackMessageDispatcher) *SlackEventService {
	return &SlackEventService{dedup: dedup, dispatcher: dispatcher}
}

// Handle は event_callback を処理する。対象外のイベントは何もせず nil を返す。
// Redis やキューの障害のときだけエラーを返す（Slack に 500 を返して再送させる）。
func (s *SlackEventService) Handle(ctx context.Context, eventID string, event SlackEvent) error {
	if eventID == "" {
		slog.Warn("Slack event ID is missing")

		return nil
	}

	if event.Type != "app_mention" {
		return nil
	}

	// ボット自身や他のボットの発言は無視する
	if event.BotID != "" {
		return nil
	}

	threadTs := event.ThreadTs
	if threadTs == "" {
		threadTs = event.Ts
	}

	if event.Channel == "" || threadTs == "" || event.User == "" {
		slog.Warn("Slack event missing required fields",
			"event_id", eventID,
			"channel", event.Channel,
			"thread_ts", threadTs,
			"user", event.User,
		)

		return nil
	}

	acquired, err := s.dedup.Acquire(ctx, eventID)
	if err != nil {
		return err
	}

	if !acquired {
		slog.Info("Duplicate Slack event skipped", "event_id", eventID)

		return nil
	}

	if err := s.dispatcher.DispatchProcessSlackMessage(ctx, SlackMessage{
		Text:        event.Text,
		Channel:     event.Channel,
		ThreadTs:    threadTs,
		EventID:     eventID,
		SlackUserID: event.User,
	}); err != nil {
		if relErr := s.dedup.Release(ctx, eventID); relErr != nil {
			slog.Error("Failed to release Slack event", "event_id", eventID, "error", relErr.Error())
		}

		return err
	}

	slog.Info("Slack Event received",
		"event_id", eventID,
		"type", event.Type,
		"channel", event.Channel,
		"user", event.User,
	)

	return nil
}
