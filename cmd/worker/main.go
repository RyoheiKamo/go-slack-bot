// worker はキューのジョブを処理する（queue-worker コンテナ）。
// 返信処理（Claude → Slack）と、会話履歴の MySQL への永続化を行う。
package main

import (
	"context"
	"log/slog"
	"os"
	"time"

	"github.com/hibiken/asynq"
	"github.com/redis/go-redis/v9"

	"github.com/RyoheiKamo/go-slack-bot/internal/config"
	"github.com/RyoheiKamo/go-slack-bot/internal/database"
	"github.com/RyoheiKamo/go-slack-bot/internal/job"
	"github.com/RyoheiKamo/go-slack-bot/internal/logging"
	"github.com/RyoheiKamo/go-slack-bot/internal/repository"
	"github.com/RyoheiKamo/go-slack-bot/internal/service"
)

const (
	concurrency = 10

	// shutdownTimeout は停止時に処理中のジョブを待つ時間。
	// docker-compose.yml の stop_grace_period はこれより長くすること。
	shutdownTimeout = 130 * time.Second
)

func main() {
	logging.Setup("worker")

	if err := run(); err != nil {
		slog.Error("worker stopped with error", "error", err.Error())
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load(config.RequireSlackBotToken | config.RequireAnthropic)
	if err != nil {
		return err
	}

	db, err := database.Open(context.Background(), cfg.DB.DSN(false))
	if err != nil {
		return err
	}
	defer db.Close()

	redisClient := redis.NewClient(cfg.RedisOptions())
	defer redisClient.Close()

	queueClient := asynq.NewClient(cfg.AsynqRedis())
	defer queueClient.Close()

	// 失敗した永続化ジョブを調べて投入し直すために使う
	inspector := asynq.NewInspector(cfg.AsynqRedis())
	defer inspector.Close()

	chatHistory := service.NewChatHistoryService(redisClient)

	handlers := &job.Handlers{
		Conversation: service.NewConversationService(
			chatHistory,
			service.NewThreadLocker(redisClient),
			service.NewClaudeService(service.ClaudeOptions{
				BaseURL:         cfg.Anthropic.BaseURL,
				APIKey:          cfg.Anthropic.APIKey,
				Model:           cfg.Anthropic.Model,
				Effort:          cfg.Anthropic.Effort,
				MaxTokens:       cfg.Anthropic.MaxTokens,
				Timeout:         cfg.Anthropic.Timeout,
				RefusalFallback: cfg.Anthropic.RefusalFallback,
				MaxRetries:      2,
				System:          config.AssistantInstructions,
				Usage:           repository.NewUsageLogRepository(db),
			}),
			service.NewSlackMessageService(cfg.SlackAPIBaseURL, cfg.SlackBotToken),
			repository.NewSlackUserRepository(db),
			repository.NewSlackChannelRepository(db),
			config.MaxHistoryTokens,
		),
		Persistence: service.NewConversationPersistenceService(
			chatHistory,
			service.NewMySQLConversationStore(db),
		),
		Dispatcher: service.NewChatHistoryPersistenceDispatcher(
			chatHistory,
			job.NewDispatcher(queueClient, inspector),
		),
	}

	mux := asynq.NewServeMux()
	handlers.Register(mux)

	srv := asynq.NewServer(cfg.AsynqRedis(), asynq.Config{
		Concurrency:     concurrency,
		Queues:          map[string]int{job.QueueDefault: 1},
		RetryDelayFunc:  job.RetryDelay,
		ErrorHandler:    asynq.ErrorHandlerFunc(job.ErrorHandler),
		ShutdownTimeout: shutdownTimeout,
		Logger:          logging.NewAsynqLogger(),
	})

	slog.Info("worker started", "concurrency", concurrency)

	// Run は SIGTERM / SIGINT を受けると、処理中のジョブを待ってから戻る。
	return srv.Run(mux)
}
