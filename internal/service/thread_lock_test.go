package service

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestThreadLocker_Serializes(t *testing.T) {
	_, client := newTestRedis(t)
	l := NewThreadLocker(client)
	l.interval = time.Millisecond

	var (
		running atomic.Int32
		maxSeen atomic.Int32
		wg      sync.WaitGroup
	)

	for range 5 {
		wg.Add(1)

		go func() {
			defer wg.Done()

			unlock, err := l.Lock(context.Background(), "C1", "1.1")
			if err != nil {
				t.Error(err)

				return
			}
			defer unlock()

			n := running.Add(1)
			if n > maxSeen.Load() {
				maxSeen.Store(n)
			}

			time.Sleep(5 * time.Millisecond)
			running.Add(-1)
		}()
	}

	wg.Wait()

	if maxSeen.Load() != 1 {
		t.Fatalf("max concurrent = %d, want 1", maxSeen.Load())
	}
}

func TestThreadLocker_OtherThreadsDoNotWait(t *testing.T) {
	_, client := newTestRedis(t)
	l := NewThreadLocker(client)
	l.wait = 10 * time.Millisecond

	unlock, err := l.Lock(context.Background(), "C1", "1.1")
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()

	unlock2, err := l.Lock(context.Background(), "C1", "2.2")
	if err != nil {
		t.Fatalf("other thread: %v", err)
	}
	unlock2()
}

func TestThreadLocker_Timeout(t *testing.T) {
	_, client := newTestRedis(t)
	l := NewThreadLocker(client)
	l.wait = 20 * time.Millisecond
	l.interval = time.Millisecond

	unlock, err := l.Lock(context.Background(), "C1", "1.1")
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()

	if _, err := l.Lock(context.Background(), "C1", "1.1"); !errors.Is(err, ErrLockTimeout) {
		t.Fatalf("err = %v, want ErrLockTimeout", err)
	}
}

func TestThreadLocker_UnlockOnlyOwnLock(t *testing.T) {
	mr, client := newTestRedis(t)
	l := NewThreadLocker(client)

	unlock, err := l.Lock(context.Background(), "C1", "1.1")
	if err != nil {
		t.Fatal(err)
	}

	// 期限切れで他のワーカーがロックを取り直した状態
	mr.Set("slack:lock:C1:1.1", "someone-else")

	unlock()

	if got, _ := mr.Get("slack:lock:C1:1.1"); got != "someone-else" {
		t.Fatalf("lock value = %q, other worker's lock must remain", got)
	}
}
