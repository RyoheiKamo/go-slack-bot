// server は Slack のイベントを受け付ける HTTP サーバー（app コンテナ）。
// 署名検証と重複排除だけを行い、返信処理はジョブとして worker に任せる。
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/hibiken/asynq"
	"github.com/redis/go-redis/v9"

	"github.com/RyoheiKamo/go-slack-bot/internal/config"
	"github.com/RyoheiKamo/go-slack-bot/internal/handler"
	"github.com/RyoheiKamo/go-slack-bot/internal/job"
	"github.com/RyoheiKamo/go-slack-bot/internal/logging"
	"github.com/RyoheiKamo/go-slack-bot/internal/service"
)

func main() {
	logging.Setup("server")

	if err := run(); err != nil {
		slog.Error("server stopped with error", "error", err.Error())
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load(config.RequireSlackSigningSecret)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	redisClient := redis.NewClient(cfg.RedisOptions())
	defer redisClient.Close()

	queueClient := asynq.NewClient(cfg.AsynqRedis())
	defer queueClient.Close()

	eventService := service.NewSlackEventService(
		service.NewSlackEventDeduplicationService(redisClient),
		job.NewDispatcher(queueClient),
	)

	srv := &http.Server{
		Addr: cfg.HTTPAddr,
		Handler: handler.NewRouter(
			handler.NewSlackEventHandler(
				service.NewSlackSignatureService(cfg.SlackSigningSecret),
				eventService,
			),
		),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	errCh := make(chan error, 1)

	go func() {
		slog.Info("server started", "addr", cfg.HTTPAddr)

		errCh <- srv.ListenAndServe()
	}()

	select {
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}

		return err

	case <-ctx.Done():
		slog.Info("shutting down server")

		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		return srv.Shutdown(shutdownCtx)
	}
}
