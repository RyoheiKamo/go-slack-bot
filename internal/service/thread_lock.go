package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

// ErrLockTimeout はロックを待ちきれなかったときのエラー。
var ErrLockTimeout = errors.New("timed out waiting for thread lock")

// ThreadLocker は Redis を使ってスレッドごとに処理を直列化する。
// 同じスレッドへのメンションが同時に来ても、履歴の読み書きと返信が混ざらないようにする。
// ワーカーが複数プロセスあっても効く。
type ThreadLocker struct {
	redis redis.UniversalClient
	// ttl はロックの有効期限。処理中にワーカーが落ちてもこの時間で解放される。
	// ジョブの制限時間（120 秒）より長くして、処理中に期限が切れないようにする。
	ttl time.Duration
	// wait はロックを待つ最大時間。待ちきれないときはエラーを返し、ジョブの再試行に任せる
	// （待ち時間もジョブの制限時間に含まれるため、長く待ちすぎない）。
	wait time.Duration
	// interval はロックを取り直す間隔。
	interval time.Duration
}

func NewThreadLocker(client redis.UniversalClient) *ThreadLocker {
	return &ThreadLocker{
		redis:    client,
		ttl:      150 * time.Second,
		wait:     20 * time.Second,
		interval: 200 * time.Millisecond,
	}
}

var unlockScript = redis.NewScript(`
if redis.call('GET', KEYS[1]) == ARGV[1] then
  return redis.call('DEL', KEYS[1])
end
return 0
`)

// Lock はスレッドのロックを取り、解放する関数を返す。取れるまで最大 wait 待つ。
func (l *ThreadLocker) Lock(ctx context.Context, channel, threadTs string) (func(), error) {
	key := "slack:lock:" + channel + ":" + threadTs
	token := uuid.NewString()

	deadline := time.Now().Add(l.wait)

	for {
		ok, err := l.redis.SetNX(ctx, key, token, l.ttl).Result()
		if err != nil {
			return nil, fmt.Errorf("acquire thread lock: %w", err)
		}

		if ok {
			return func() {
				// 呼び出し元の ctx が切れていても解放できるように別の ctx を使う
				releaseCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()

				_ = unlockScript.Run(releaseCtx, l.redis, []string{key}, token).Err()
			}, nil
		}

		if time.Now().After(deadline) {
			return nil, ErrLockTimeout
		}

		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(l.interval):
		}
	}
}
