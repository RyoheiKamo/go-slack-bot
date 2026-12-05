package service

import (
	"context"
	"errors"
	"testing"
)

type fakeMessageDispatcher struct {
	dispatched []SlackMessage
	err        error
}

func (f *fakeMessageDispatcher) DispatchProcessSlackMessage(_ context.Context, msg SlackMessage) error {
	if f.err != nil {
		return f.err
	}

	f.dispatched = append(f.dispatched, msg)

	return nil
}

func newEventService(t *testing.T) (*SlackEventService, *fakeMessageDispatcher) {
	t.Helper()

	_, client := newTestRedis(t)
	dispatcher := &fakeMessageDispatcher{}

	return NewSlackEventService(NewSlackEventDeduplicationService(client), dispatcher), dispatcher
}

func appMention() SlackEvent {
	return SlackEvent{
		Type:    "app_mention",
		User:    "U1",
		Text:    "<@UBOT> hi",
		Channel: "C1",
		Ts:      "200.2",
	}
}

func TestSlackEventService_DispatchesAppMention(t *testing.T) {
	s, d := newEventService(t)

	if err := s.Handle(context.Background(), "Ev1", appMention()); err != nil {
		t.Fatal(err)
	}

	want := SlackMessage{Text: "<@UBOT> hi", Channel: "C1", ThreadTs: "200.2", EventID: "Ev1", SlackUserID: "U1"}

	if len(d.dispatched) != 1 || d.dispatched[0] != want {
		t.Fatalf("dispatched = %+v, want %+v", d.dispatched, want)
	}
}

func TestSlackEventService_UsesThreadTs(t *testing.T) {
	s, d := newEventService(t)

	e := appMention()
	e.ThreadTs = "100.1"

	if err := s.Handle(context.Background(), "Ev1", e); err != nil {
		t.Fatal(err)
	}

	if d.dispatched[0].ThreadTs != "100.1" {
		t.Errorf("thread_ts = %q, want 100.1", d.dispatched[0].ThreadTs)
	}
}

func TestSlackEventService_SkipsDuplicate(t *testing.T) {
	s, d := newEventService(t)
	ctx := context.Background()

	for range 2 {
		if err := s.Handle(ctx, "Ev1", appMention()); err != nil {
			t.Fatal(err)
		}
	}

	if len(d.dispatched) != 1 {
		t.Fatalf("dispatched = %d, want 1", len(d.dispatched))
	}
}

func TestSlackEventService_IgnoresOtherEvents(t *testing.T) {
	tests := map[string]func(*SlackEvent){
		"message type": func(e *SlackEvent) { e.Type = "message" },
		"bot message":  func(e *SlackEvent) { e.BotID = "B1" },
		"no user":      func(e *SlackEvent) { e.User = "" },
		"no channel":   func(e *SlackEvent) { e.Channel = "" },
	}

	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			s, d := newEventService(t)

			e := appMention()
			mutate(&e)

			if err := s.Handle(context.Background(), "Ev1", e); err != nil {
				t.Fatal(err)
			}

			if len(d.dispatched) != 0 {
				t.Errorf("dispatched = %+v, want none", d.dispatched)
			}
		})
	}
}

func TestSlackEventService_IgnoresMissingEventID(t *testing.T) {
	s, d := newEventService(t)

	if err := s.Handle(context.Background(), "", appMention()); err != nil {
		t.Fatal(err)
	}

	if len(d.dispatched) != 0 {
		t.Error("event without ID must be ignored")
	}
}

func TestSlackEventService_ReleasesWhenDispatchFails(t *testing.T) {
	s, d := newEventService(t)
	ctx := context.Background()

	d.err = errors.New("redis down")

	if err := s.Handle(ctx, "Ev1", appMention()); err == nil {
		t.Fatal("err = nil, want error")
	}

	// Slack の再送は処理し直せる
	d.err = nil

	if err := s.Handle(ctx, "Ev1", appMention()); err != nil {
		t.Fatal(err)
	}

	if len(d.dispatched) != 1 {
		t.Fatalf("dispatched = %d, want 1", len(d.dispatched))
	}
}
