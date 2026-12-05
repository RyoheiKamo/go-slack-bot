package handler

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/RyoheiKamo/go-slack-bot/internal/service"
)

type fakeVerifier struct{ ok bool }

func (f fakeVerifier) Verify(_, _ string, _ []byte) bool { return f.ok }

type fakeEvents struct {
	eventIDs []string
	events   []service.SlackEvent
	err      error
}

func (f *fakeEvents) Handle(_ context.Context, eventID string, event service.SlackEvent) error {
	f.eventIDs = append(f.eventIDs, eventID)
	f.events = append(f.events, event)

	return f.err
}

func serve(t *testing.T, verified bool, events *fakeEvents, path, body string) *httptest.ResponseRecorder {
	t.Helper()

	router := NewRouter(NewSlackEventHandler(fakeVerifier{ok: verified}, events))

	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	rec := httptest.NewRecorder()

	router.ServeHTTP(rec, req)

	return rec
}

func TestSlackEventHandler_RejectsInvalidSignature(t *testing.T) {
	events := &fakeEvents{}

	rec := serve(t, false, events, "/api/slack/events", `{"type":"event_callback"}`)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}

	if len(events.events) != 0 {
		t.Error("events must not be handled")
	}
}

func TestSlackEventHandler_URLVerification(t *testing.T) {
	rec := serve(t, true, &fakeEvents{}, "/api/slack/events", `{"type":"url_verification","challenge":"abc123"}`)

	if rec.Code != http.StatusOK || rec.Body.String() != "abc123" {
		t.Fatalf("status = %d, body = %q", rec.Code, rec.Body.String())
	}
}

func TestSlackEventHandler_EventCallback(t *testing.T) {
	events := &fakeEvents{}

	for _, path := range []string{"/api/slack/events", "/slack/events"} {
		rec := serve(t, true, events, path,
			`{"type":"event_callback","event_id":"Ev1","event":{"type":"app_mention","user":"U1","text":"hi","channel":"C1","ts":"1.1"}}`)

		if rec.Code != http.StatusOK || rec.Body.String() != `{"ok":true}` {
			t.Fatalf("%s: status = %d, body = %q", path, rec.Code, rec.Body.String())
		}
	}

	if len(events.events) != 2 || events.eventIDs[0] != "Ev1" || events.events[0].Channel != "C1" {
		t.Fatalf("handled = %+v", events.events)
	}
}

func TestSlackEventHandler_EventError(t *testing.T) {
	rec := serve(t, true, &fakeEvents{err: errors.New("redis down")}, "/api/slack/events",
		`{"type":"event_callback","event_id":"Ev1","event":{"type":"app_mention"}}`)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
}

func TestSlackEventHandler_InvalidJSON(t *testing.T) {
	rec := serve(t, true, &fakeEvents{}, "/api/slack/events", `{`)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestSlackEventHandler_MethodNotAllowed(t *testing.T) {
	router := NewRouter(NewSlackEventHandler(fakeVerifier{ok: true}, &fakeEvents{}))

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/slack/events", nil))

	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want 405", rec.Code)
	}
}
