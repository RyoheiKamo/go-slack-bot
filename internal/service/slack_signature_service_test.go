package service

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"testing"
	"time"
)

func sign(secret, timestamp, body string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("v0:" + timestamp + ":" + body))

	return "v0=" + hex.EncodeToString(mac.Sum(nil))
}

func TestSlackSignatureService_Verify(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	body := `{"type":"event_callback"}`
	ts := strconv.FormatInt(now.Unix(), 10)

	s := NewSlackSignatureService("secret")
	s.now = func() time.Time { return now }

	tests := []struct {
		name      string
		timestamp string
		signature string
		body      string
		want      bool
	}{
		{"valid", ts, sign("secret", ts, body), body, true},
		{"wrong secret", ts, sign("other", ts, body), body, false},
		{"tampered body", ts, sign("secret", ts, body), body + " ", false},
		{"missing signature", ts, "", body, false},
		{"missing timestamp", "", sign("secret", ts, body), body, false},
		{"invalid timestamp", "abc", sign("secret", "abc", body), body, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := s.Verify(tt.timestamp, tt.signature, []byte(tt.body)); got != tt.want {
				t.Errorf("Verify = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestSlackSignatureService_RejectsOutsideTolerance(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	body := "{}"

	s := NewSlackSignatureService("secret")
	s.now = func() time.Time { return now }

	for _, offset := range []time.Duration{-6 * time.Minute, 6 * time.Minute} {
		ts := strconv.FormatInt(now.Add(offset).Unix(), 10)

		if s.Verify(ts, sign("secret", ts, body), []byte(body)) {
			t.Errorf("offset %s: Verify = true, want false", offset)
		}
	}

	for _, offset := range []time.Duration{-4 * time.Minute, 4 * time.Minute} {
		ts := strconv.FormatInt(now.Add(offset).Unix(), 10)

		if !s.Verify(ts, sign("secret", ts, body), []byte(body)) {
			t.Errorf("offset %s: Verify = false, want true", offset)
		}
	}
}
