// migrate は MySQL のマイグレーション（internal/database/migrations）を適用する。
package main

import (
	"context"
	"log/slog"
	"os"

	"github.com/RyoheiKamo/go-slack-bot/internal/config"
	"github.com/RyoheiKamo/go-slack-bot/internal/database"
	"github.com/RyoheiKamo/go-slack-bot/internal/logging"
)

func main() {
	logging.Setup("migrate")

	if err := run(); err != nil {
		slog.Error("migration failed", "error", err.Error())
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load(0)
	if err != nil {
		return err
	}

	ctx := context.Background()

	db, err := database.Open(ctx, cfg.DB.DSN(true))
	if err != nil {
		return err
	}
	defer db.Close()

	applied, err := database.Migrate(ctx, db)
	if err != nil {
		return err
	}

	if len(applied) == 0 {
		slog.Info("Nothing to migrate")

		return nil
	}

	slog.Info("Migrations completed", "count", len(applied))

	return nil
}
