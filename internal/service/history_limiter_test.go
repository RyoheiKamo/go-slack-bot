package service

import (
	"strings"
	"testing"
)

func msgs(contents ...string) []ChatMessage {
	out := make([]ChatMessage, len(contents))
	for i, c := range contents {
		out[i] = ChatMessage{Role: "user", Content: c}
	}

	return out
}

func TestLimitHistory_KeepsAllWithinLimit(t *testing.T) {
	got := LimitHistory(msgs("abc", "def", "ghi"), 100)

	if len(got) != 3 {
		t.Fatalf("len = %d, want 3", len(got))
	}
}

func TestLimitHistory_DropsOldestOverLimit(t *testing.T) {
	// 各 3 文字 = 1 トークン。上限 2 なら新しい 2 件だけ残る
	got := LimitHistory(msgs("aaa", "bbb", "ccc"), 2)

	if len(got) != 2 || got[0].Content != "bbb" || got[1].Content != "ccc" {
		t.Fatalf("got = %+v", got)
	}
}

func TestLimitHistory_AlwaysKeepsLatest(t *testing.T) {
	long := strings.Repeat("あ", 300) // 100 トークン

	got := LimitHistory(msgs("old", long), 10)

	if len(got) != 1 || got[0].Content != long {
		t.Fatalf("got = %+v", got)
	}
}

func TestLimitHistory_Empty(t *testing.T) {
	if got := LimitHistory(nil, 10); len(got) != 0 {
		t.Fatalf("got = %+v", got)
	}
}

func TestEstimateTokens(t *testing.T) {
	tests := map[string]int{
		"":     0,
		"a":    1,
		"abc":  1,
		"abcd": 2,
		"日本語":  1,
		"日本語で": 2,
	}

	for in, want := range tests {
		if got := EstimateTokens(in); got != want {
			t.Errorf("EstimateTokens(%q) = %d, want %d", in, got, want)
		}
	}
}
