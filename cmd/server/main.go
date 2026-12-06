// server は Slack のイベントと管理 API を受け付ける HTTP サーバー（app コンテナ）。
// Slack のイベントは署名検証と重複排除だけを行い、返信処理はジョブとして worker に任せる。
// 管理 API（/api/admin/*）は admin/ の React アプリから使う。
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

	"github.com/RyoheiKamo/go-slack-bot/internal/admin"
	"github.com/RyoheiKamo/go-slack-bot/internal/config"
	"github.com/RyoheiKamo/go-slack-bot/internal/database"
	"github.com/RyoheiKamo/go-slack-bot/internal/handler"
	"github.com/RyoheiKamo/go-slack-bot/internal/job"
	"github.com/RyoheiKamo/go-slack-bot/internal/logging"
	"github.com/RyoheiKamo/go-slack-bot/internal/repository"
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

	inspector := asynq.NewInspector(cfg.AsynqRedis())
	defer inspector.Close()

	db, err := database.Open(ctx, cfg.DB.DSN(false))
	if err != nil {
		return err
	}
	defer db.Close()

	adminHandler := admin.NewHandler(admin.Options{
		Users:          repository.NewUserRepository(db),
		Queries:        repository.NewAdminQueryRepository(db),
		FailedJobs:     admin.NewAsynqFailedJobStore(inspector),
		Sessions:       admin.NewSessionStore(redisClient, cfg.Admin.SessionLifetime),
		Limiter:        admin.NewLoginLimiter(redisClient, 5, time.Minute),
		SecureCookies:  cfg.Admin.CookieSecure,
		TrustedProxies: cfg.Admin.TrustedProxies,
	})

	routes := []func(*http.ServeMux){adminHandler.Register}

	// 管理画面（ビルド済みの React アプリ）を /admin/ で配信する
	if cfg.Admin.StaticDir != "" {
		static, err := admin.NewStaticHandler(cfg.Admin.StaticDir)
		if err != nil {
			return err
		}

		routes = append(routes, static.Register)

		slog.Info("serving admin UI", "dir", cfg.Admin.StaticDir, "path", "/admin/")
	}

	eventService := service.NewSlackEventService(
		service.NewSlackEventDeduplicationService(redisClient),
		job.NewDispatcher(queueClient, inspector),
	)

	srv := &http.Server{
		Addr: cfg.HTTPAddr,
		Handler: handler.NewRouter(
			handler.NewSlackEventHandler(
				service.NewSlackSignatureService(cfg.SlackSigningSecret),
				eventService,
			),
			routes...,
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
