// listhistory は Redis に残っている会話履歴の一覧を表示する（開発・調査用）。
//
//	go run ./cmd/listhistory
package main

import (
	"context"
	"fmt"
	"log"
	"sort"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/RyoheiKamo/go-slack-bot/internal/config"
	"github.com/RyoheiKamo/go-slack-bot/internal/service"
)

func main() {
	cfg, err := config.Load(0)
	if err != nil {
		log.Fatal(err)
	}

	client := redis.NewClient(cfg.RedisOptions())
	defer client.Close()

	ctx := context.Background()

	// 最終更新時刻の Sorted Set に、Redis にある会話がすべて入っている。
	entries, err := client.ZRangeWithScores(ctx, service.ChatHistoryUpdatedKey, 0, -1).Result()
	if err != nil {
		log.Fatalf("failed to read %s: %v", service.ChatHistoryUpdatedKey, err)
	}

	if len(entries) == 0 {
		fmt.Println("No chat histories found.")

		return
	}

	// 新しい順に並べる
	sort.Slice(entries, func(i, j int) bool { return entries[i].Score > entries[j].Score })

	fmt.Printf("Found %d chat histories\n\n", len(entries))

	for _, e := range entries {
		key, _ := e.Member.(string)

		c, ok := service.ParseChatHistoryKey(key)
		if !ok {
			continue
		}

		count, err := client.LLen(ctx, key).Result()
		if err != nil {
			log.Printf("failed to get length: key=%s err=%v", key, err)

			continue
		}

		ttl, err := client.TTL(ctx, key).Result()
		if err != nil {
			log.Printf("failed to get TTL: key=%s err=%v", key, err)

			continue
		}

		fmt.Printf("Channel    : %s\n", c.Channel)
		fmt.Printf("Thread TS  : %s\n", c.ThreadTs)
		fmt.Printf("Messages   : %d\n", count)
		fmt.Printf("Updated at : %s\n", time.Unix(int64(e.Score), 0).Local().Format(time.DateTime))
		fmt.Printf("TTL        : %s\n", ttl)
		fmt.Println()
	}
}
