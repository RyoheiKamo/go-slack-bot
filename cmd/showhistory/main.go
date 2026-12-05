// showhistory は Redis に残っている 1 スレッド分の会話履歴を表示する（開発・調査用）。
//
//	go run ./cmd/showhistory <channel> <thread_ts>
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/RyoheiKamo/go-slack-bot/internal/config"
	"github.com/RyoheiKamo/go-slack-bot/internal/service"
)

func main() {
	if len(os.Args) != 3 {
		log.Fatal("usage: go run ./cmd/showhistory <channel> <thread_ts>")
	}

	channel, threadTs := os.Args[1], os.Args[2]

	cfg, err := config.Load(0)
	if err != nil {
		log.Fatal(err)
	}

	client := redis.NewClient(cfg.RedisOptions())
	defer client.Close()

	ctx := context.Background()
	chatHistory := service.NewChatHistoryService(client)

	history, err := chatHistory.GetHistory(ctx, channel, threadTs)
	if err != nil {
		log.Fatalf("failed to get chat history: %v", err)
	}

	if len(history) == 0 {
		fmt.Println("No chat history found.")

		return
	}

	ttl, err := chatHistory.TTL(ctx, channel, threadTs)
	if err != nil {
		log.Fatalf("failed to get TTL: %v", err)
	}

	fmt.Printf("Slack conversation\nchannel  : %s\nthread_ts: %s\nTTL      : %s\n\n", channel, threadTs, ttl)

	for _, m := range history {
		label := m.Role

		switch m.Role {
		case "user":
			label = "User"
		case "assistant":
			label = "Assistant"
		}

		fmt.Printf("%s (%s):\n%s\n\n", label, m.CreatedAt.Local().Format(time.DateTime), m.Content)
	}
}
