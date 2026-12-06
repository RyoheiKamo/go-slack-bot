// Package job は asynq（Redis ベースのジョブキュー）で動かすジョブを定義する。
//
//   - TypeProcessSlackMessage   … メンションへの返信（Slack イベントの受付時に投入）
//   - TypePersistChatHistory    … 会話履歴を MySQL へ保存（下の定期ジョブが投入）
//   - TypeDispatchInactive      … 非アクティブな会話を探して永続化ジョブを投入（scheduler が 5 分ごとに投入）
package job

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/hibiken/asynq"

	"github.com/RyoheiKamo/go-slack-bot/internal/service"
)

const (
	TypeProcessSlackMessage = "slack:process_message"
	TypePersistChatHistory  = "chat_history:persist"
	TypeDispatchInactive    = "chat_history:dispatch_inactive"

	// QueueDefault はすべてのジョブが使うキュー名。
	QueueDefault = "default"

	// MaxRetry は再試行の回数（最初の 1 回と合わせて最大 3 回実行する）。
	MaxRetry = 2

	// Timeout は 1 回の実行の制限時間。
	Timeout = 60 * time.Second

	// InactiveAfter は最終更新からこの時間が経った会話を永続化する。
	InactiveAfter = 30 * time.Minute

	// DispatchInactiveCron は TypeDispatchInactive を投入するスケジュール。
	DispatchInactiveCron = "*/5 * * * *"
)

// retryBackoff は再試行までの待ち時間（1 回目、2 回目、それ以降）。
var retryBackoff = []time.Duration{5 * time.Second, 15 * time.Second, 30 * time.Second}

// RetryDelay は asynq.Config.RetryDelayFunc に渡す関数。n はそれまでの再試行回数。
func RetryDelay(n int, _ error, _ *asynq.Task) time.Duration {
	if n < len(retryBackoff) {
		return retryBackoff[n]
	}

	return retryBackoff[len(retryBackoff)-1]
}

type persistPayload struct {
	Channel  string `json:"channel"`
	ThreadTs string `json:"thread_ts"`
}

// Dispatcher はジョブをキューに投入する。
type Dispatcher struct {
	client *asynq.Client
}

func NewDispatcher(client *asynq.Client) *Dispatcher {
	return &Dispatcher{client: client}
}

// DispatchProcessSlackMessage は返信処理のジョブを投入する。
func (d *Dispatcher) DispatchProcessSlackMessage(ctx context.Context, msg service.SlackMessage) error {
	payload, err := json.Marshal(msg)
	if err != nil {
		return err
	}

	_, err = d.client.EnqueueContext(ctx,
		asynq.NewTask(TypeProcessSlackMessage, payload),
		defaultOptions()...,
	)
	if err != nil {
		return fmt.Errorf("enqueue %s: %w", TypeProcessSlackMessage, err)
	}

	return nil
}

// DispatchPersistChatHistory は永続化ジョブを投入する。
// 同じ会話のジョブがキューに残っている間は投入しない（タスク ID で重複を防ぐ）。
func (d *Dispatcher) DispatchPersistChatHistory(ctx context.Context, channel, threadTs string) error {
	payload, err := json.Marshal(persistPayload{Channel: channel, ThreadTs: threadTs})
	if err != nil {
		return err
	}

	opts := append(defaultOptions(), asynq.TaskID(PersistTaskID(channel, threadTs)))

	_, err = d.client.EnqueueContext(ctx, asynq.NewTask(TypePersistChatHistory, payload), opts...)
	if errors.Is(err, asynq.ErrTaskIDConflict) {
		slog.Debug("PersistChatHistoryJob already queued", "channel", channel, "thread_ts", threadTs)

		return nil
	}

	if err != nil {
		return fmt.Errorf("enqueue %s: %w", TypePersistChatHistory, err)
	}

	return nil
}

// persistTaskNamespace は永続化ジョブのタスク ID（UUIDv5）を作るための名前空間。
var persistTaskNamespace = uuid.NewSHA1(uuid.NameSpaceURL, []byte("go-slack-bot:"+TypePersistChatHistory))

// PersistTaskID は会話ごとに決まる永続化ジョブのタスク ID を返す。
// 管理画面で失敗ジョブを UUID で扱えるように、UUID の形にしている。
func PersistTaskID(channel, threadTs string) string {
	return uuid.NewSHA1(persistTaskNamespace, []byte(channel+":"+threadTs)).String()
}

func defaultOptions() []asynq.Option {
	return []asynq.Option{
		asynq.Queue(QueueDefault),
		asynq.MaxRetry(MaxRetry),
		asynq.Timeout(Timeout),
	}
}

// NewDispatchInactiveTask は scheduler が定期投入するタスクを作る。
func NewDispatchInactiveTask() *asynq.Task {
	return asynq.NewTask(TypeDispatchInactive, nil, asynq.Queue(QueueDefault), asynq.MaxRetry(0), asynq.Timeout(Timeout))
}

// Handlers はワーカーが処理するジョブのハンドラ。
type Handlers struct {
	Conversation *service.ConversationService
	Persistence  *service.ConversationPersistenceService
	Dispatcher   *service.ChatHistoryPersistenceDispatcher
}

// Register はハンドラを mux に登録する。
func (h *Handlers) Register(mux *asynq.ServeMux) {
	mux.HandleFunc(TypeProcessSlackMessage, h.processSlackMessage)
	mux.HandleFunc(TypePersistChatHistory, h.persistChatHistory)
	mux.HandleFunc(TypeDispatchInactive, h.dispatchInactive)
}

func (h *Handlers) processSlackMessage(ctx context.Context, t *asynq.Task) error {
	var msg service.SlackMessage
	if err := json.Unmarshal(t.Payload(), &msg); err != nil {
		return fmt.Errorf("decode payload: %v: %w", err, asynq.SkipRetry)
	}

	slog.Info("ProcessSlackMessageJob started",
		"event_id", msg.EventID,
		"channel", msg.Channel,
		"thread_ts", msg.ThreadTs,
		"slack_user_id", msg.SlackUserID,
	)

	return h.Conversation.Process(ctx, msg)
}

func (h *Handlers) persistChatHistory(ctx context.Context, t *asynq.Task) error {
	var p persistPayload
	if err := json.Unmarshal(t.Payload(), &p); err != nil {
		return fmt.Errorf("decode payload: %v: %w", err, asynq.SkipRetry)
	}

	slog.Info("PersistChatHistoryJob started", "channel", p.Channel, "thread_ts", p.ThreadTs)

	if err := h.Persistence.Persist(ctx, p.Channel, p.ThreadTs); err != nil {
		return err
	}

	slog.Info("PersistChatHistoryJob completed", "channel", p.Channel, "thread_ts", p.ThreadTs)

	return nil
}

func (h *Handlers) dispatchInactive(ctx context.Context, _ *asynq.Task) error {
	count, err := h.Dispatcher.DispatchInactiveConversations(ctx, InactiveAfter)
	if err != nil {
		return err
	}

	slog.Info("Inactive chat histories dispatched", "count", count)

	return nil
}

// JobName はタスクの種類に対応するジョブ名（ログや管理画面に出す名前）を返す。
func JobName(taskType string) string {
	if name := jobNames[taskType]; name != "" {
		return name
	}

	return taskType
}

// jobNames はログに出すジョブ名。
var jobNames = map[string]string{
	TypeProcessSlackMessage: "ProcessSlackMessageJob",
	TypePersistChatHistory:  "PersistChatHistoryJob",
	TypeDispatchInactive:    "DispatchInactiveChatHistoriesJob",
}

// ErrorHandler はジョブが失敗するたびにログを残す。再試行し尽くしたときは「failed」として記録する。
// 再試行し尽くしたジョブは asynq の archived（Laravel の failed_jobs に相当）に移る。
func ErrorHandler(ctx context.Context, t *asynq.Task, err error) {
	retried, _ := asynq.GetRetryCount(ctx)
	maxRetry, _ := asynq.GetMaxRetry(ctx)
	taskID, _ := asynq.GetTaskID(ctx)

	name := JobName(t.Type())

	args := []any{
		"task_id", taskID,
		"type", t.Type(),
		"retried", retried,
		"max_retry", maxRetry,
		"error", err.Error(),
	}

	if retried >= maxRetry || errors.Is(err, asynq.SkipRetry) {
		slog.Error(name+" failed", args...)

		return
	}

	slog.Warn(name+" attempt failed, will retry", args...)
}
