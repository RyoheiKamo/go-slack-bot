// scheduler は定期ジョブをキューに投入する（scheduler コンテナ）。
// 5 分ごとに「非アクティブな会話の永続化ジョブを投入する」ジョブを投入する。
package main

import (
	"log/slog"
	"os"
	"time"

	"github.com/hibiken/asynq"

	"github.com/RyoheiKamo/go-slack-bot/internal/config"
	"github.com/RyoheiKamo/go-slack-bot/internal/job"
	"github.com/RyoheiKamo/go-slack-bot/internal/logging"
)

func main() {
	logging.Setup("scheduler")

	if err := run(); err != nil {
		slog.Error("scheduler stopped with error", "error", err.Error())
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load(0)
	if err != nil {
		return err
	}

	scheduler := asynq.NewScheduler(cfg.AsynqRedis(), &asynq.SchedulerOpts{
		Location: time.UTC,
		Logger:   logging.NewAsynqLogger(),
		PostEnqueueFunc: func(info *asynq.TaskInfo, err error) {
			if err != nil {
				slog.Error("Scheduled job enqueue failed", "error", err.Error())

				return
			}

			slog.Info("Scheduled job enqueued", "type", info.Type, "task_id", info.ID)
		},
	})

	entryID, err := scheduler.Register(job.DispatchInactiveCron, job.NewDispatchInactiveTask())
	if err != nil {
		return err
	}

	slog.Info("scheduler started",
		"entry_id", entryID,
		"cron", job.DispatchInactiveCron,
		"type", job.TypeDispatchInactive,
	)

	// Run は SIGTERM / SIGINT を受けるまで戻らない。
	return scheduler.Run()
}
