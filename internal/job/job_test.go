package job

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/hibiken/asynq"

	"github.com/RyoheiKamo/go-slack-bot/internal/service"
)

func TestRetryDelay(t *testing.T) {
	want := []time.Duration{5 * time.Second, 15 * time.Second, 30 * time.Second, 30 * time.Second}

	for n, w := range want {
		if got := RetryDelay(n, nil, nil); got != w {
			t.Errorf("RetryDelay(%d) = %s, want %s", n, got, w)
		}
	}
}

func newTestInspector(t *testing.T) (*Dispatcher, *asynq.Inspector) {
	t.Helper()

	mr := miniredis.RunT(t)
	opt := asynq.RedisClientOpt{Addr: mr.Addr()}

	client := asynq.NewClient(opt)
	inspector := asynq.NewInspector(opt)

	t.Cleanup(func() {
		_ = client.Close()
		_ = inspector.Close()
	})

	return NewDispatcher(client), inspector
}

func TestDispatcher_ProcessSlackMessage(t *testing.T) {
	d, inspector := newTestInspector(t)

	msg := service.SlackMessage{Text: "hi", Channel: "C1", ThreadTs: "1.1", EventID: "Ev1", SlackUserID: "U1"}

	if err := d.DispatchProcessSlackMessage(context.Background(), msg); err != nil {
		t.Fatal(err)
	}

	tasks, err := inspector.ListPendingTasks(QueueDefault)
	if err != nil {
		t.Fatal(err)
	}

	if len(tasks) != 1 || tasks[0].Type != TypeProcessSlackMessage || tasks[0].MaxRetry != MaxRetry {
		t.Fatalf("tasks = %+v", tasks)
	}

	var got service.SlackMessage
	if err := json.Unmarshal(tasks[0].Payload, &got); err != nil {
		t.Fatal(err)
	}

	if got != msg {
		t.Errorf("payload = %+v, want %+v", got, msg)
	}
}

func TestDispatcher_PersistChatHistoryIsDeduplicated(t *testing.T) {
	d, inspector := newTestInspector(t)
	ctx := context.Background()

	for range 2 {
		if err := d.DispatchPersistChatHistory(ctx, "C1", "1.1"); err != nil {
			t.Fatal(err)
		}
	}

	if err := d.DispatchPersistChatHistory(ctx, "C1", "2.2"); err != nil {
		t.Fatal(err)
	}

	tasks, err := inspector.ListPendingTasks(QueueDefault)
	if err != nil {
		t.Fatal(err)
	}

	if len(tasks) != 2 {
		t.Fatalf("pending tasks = %d, want 2", len(tasks))
	}
}

func TestPersistTaskID(t *testing.T) {
	id := PersistTaskID("C1", "1.1")

	parsed, err := uuid.Parse(id)
	if err != nil || parsed.Version() != 5 {
		t.Fatalf("id = %q is not a UUIDv5 (%v)", id, err)
	}

	if PersistTaskID("C1", "1.1") != id || PersistTaskID("C1", "2.2") == id {
		t.Error("task id must be deterministic per conversation")
	}
}
