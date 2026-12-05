// Package logging はアプリ共通のロガーを設定する。
package logging

import (
	"fmt"
	"log/slog"
	"os"
	"strings"
)

// Setup は JSON 形式で標準出力に書くロガーを既定のロガーにする。
// LOG_LEVEL（debug / info / warn / error）でレベルを変えられる。
func Setup(component string) *slog.Logger {
	level := slog.LevelInfo

	switch strings.ToLower(os.Getenv("LOG_LEVEL")) {
	case "debug":
		level = slog.LevelDebug
	case "warn":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	}

	logger := slog.New(
		slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: level}),
	).With("component", component)

	slog.SetDefault(logger)

	return logger
}

// AsynqLogger は asynq のログを slog に流す（asynq.Logger を満たす）。
type AsynqLogger struct {
	logger *slog.Logger
}

func NewAsynqLogger() *AsynqLogger {
	return &AsynqLogger{logger: slog.Default().With("source", "asynq")}
}

func (l *AsynqLogger) Debug(args ...any) { l.logger.Debug(fmt.Sprint(args...)) }
func (l *AsynqLogger) Info(args ...any)  { l.logger.Info(fmt.Sprint(args...)) }
func (l *AsynqLogger) Warn(args ...any)  { l.logger.Warn(fmt.Sprint(args...)) }
func (l *AsynqLogger) Error(args ...any) { l.logger.Error(fmt.Sprint(args...)) }

func (l *AsynqLogger) Fatal(args ...any) {
	l.logger.Error(fmt.Sprint(args...))
	os.Exit(1)
}
