package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSlackMessageService_SendMessage(t *testing.T) {
	var got map[string]string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat.postMessage" {
			t.Errorf("path = %q", r.URL.Path)
		}

		if r.Header.Get("Authorization") != "Bearer xoxb-test" {
			t.Errorf("Authorization = %q", r.Header.Get("Authorization"))
		}

		_ = json.NewDecoder(r.Body).Decode(&got)
		_, _ = w.Write([]byte(`{"ok":true,"ts":"1.2"}`))
	}))
	defer srv.Close()

	s := NewSlackMessageService(srv.URL, "xoxb-test")

	if err := s.SendMessage(context.Background(), "C1", "hello", "100.1"); err != nil {
		t.Fatal(err)
	}

	if got["channel"] != "C1" || got["text"] != "hello" || got["thread_ts"] != "100.1" {
		t.Errorf("payload = %v", got)
	}
}

func TestSlackMessageService_ReturnsSlackError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"ok":false,"error":"not_in_channel"}`))
	}))
	defer srv.Close()

	s := NewSlackMessageService(srv.URL, "xoxb-test")

	if err := s.SendMessage(context.Background(), "C1", "hello", ""); err == nil {
		t.Fatal("err = nil, want error")
	}
}
