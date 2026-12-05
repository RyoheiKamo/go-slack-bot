package service

import (
	"context"
	"errors"
	"testing"
)

type conversationFixture struct {
	history   *ChatHistoryService
	generator *fakeGenerator
	sender    *fakeSender
	users     *fakeToucher
	channels  *fakeToucher
	service   *ConversationService
}

func newConversationFixture(t *testing.T) *conversationFixture {
	t.Helper()

	_, client := newTestRedis(t)

	f := &conversationFixture{
		history:   NewChatHistoryService(client),
		generator: &fakeGenerator{reply: "回答です"},
		sender:    &fakeSender{},
		users:     &fakeToucher{id: 42},
		channels:  &fakeToucher{id: 1},
	}

	f.service = NewConversationService(f.history, NewThreadLocker(client), f.generator, f.sender, f.users, f.channels, 4000)

	return f
}

func mention(text string) SlackMessage {
	return SlackMessage{
		Text:        text,
		Channel:     "C1",
		ThreadTs:    "100.1",
		EventID:     "Ev1",
		SlackUserID: "U1",
	}
}

func TestConversationService_Process(t *testing.T) {
	f := newConversationFixture(t)
	ctx := context.Background()

	if err := f.service.Process(ctx, mention("<@UBOT> 質問です")); err != nil {
		t.Fatal(err)
	}

	if len(f.generator.received) != 1 {
		t.Fatalf("GenerateReply calls = %d, want 1", len(f.generator.received))
	}

	if sent := f.generator.received[0]; len(sent) != 1 || sent[0].Content != "質問です" {
		t.Errorf("history sent to OpenAI = %+v", sent)
	}

	if len(f.sender.sent) != 1 || f.sender.sent[0] != (sentMessage{"C1", "回答です", "100.1"}) {
		t.Errorf("sent = %+v", f.sender.sent)
	}

	if len(f.users.touched) != 1 || f.users.touched[0] != "U1" {
		t.Errorf("users touched = %v", f.users.touched)
	}

	if len(f.channels.touched) != 1 || f.channels.touched[0] != "C1" {
		t.Errorf("channels touched = %v", f.channels.touched)
	}

	history, _ := f.history.GetHistory(ctx, "C1", "100.1")
	if len(history) != 2 || history[0].Role != "user" || history[1].Role != "assistant" {
		t.Fatalf("history = %+v", history)
	}

	if history[0].SlackUserID == nil || *history[0].SlackUserID != 42 {
		t.Errorf("user message slack_user_id = %v, want 42", history[0].SlackUserID)
	}

	// 2 回目は前のやり取りが文脈として送られる
	if err := f.service.Process(ctx, mention("<@UBOT> 続きです")); err != nil {
		t.Fatal(err)
	}

	if sent := f.generator.received[1]; len(sent) != 3 {
		t.Errorf("second call history len = %d, want 3", len(sent))
	}
}

func TestConversationService_Reset(t *testing.T) {
	f := newConversationFixture(t)
	ctx := context.Background()

	if err := f.history.AddAssistantMessage(ctx, "C1", "100.1", "old"); err != nil {
		t.Fatal(err)
	}

	if err := f.service.Process(ctx, mention("<@UBOT> /reset")); err != nil {
		t.Fatal(err)
	}

	if history, _ := f.history.GetHistory(ctx, "C1", "100.1"); len(history) != 0 {
		t.Errorf("history = %+v, want empty", history)
	}

	if len(f.generator.received) != 0 {
		t.Error("OpenAI must not be called on /reset")
	}

	if len(f.sender.sent) != 1 || f.sender.sent[0].Text != resetDoneMessage {
		t.Errorf("sent = %+v", f.sender.sent)
	}
}

func TestConversationService_UserFacingErrorIsReplied(t *testing.T) {
	f := newConversationFixture(t)
	f.generator.err = userFacing("利用枠が不足しています。", errors.New("insufficient_quota"))

	if err := f.service.Process(context.Background(), mention("<@UBOT> 質問")); err != nil {
		t.Fatalf("err = %v, want nil (no retry)", err)
	}

	if len(f.sender.sent) != 1 || f.sender.sent[0].Text != "利用枠が不足しています。" {
		t.Errorf("sent = %+v", f.sender.sent)
	}
}

func TestConversationService_EmptyMessage(t *testing.T) {
	f := newConversationFixture(t)

	if err := f.service.Process(context.Background(), mention("<@UBOT>  ")); err != nil {
		t.Fatalf("err = %v, want nil", err)
	}

	if len(f.generator.received) != 0 {
		t.Error("OpenAI must not be called for an empty message")
	}

	if len(f.sender.sent) != 1 || f.sender.sent[0].Text != emptyMessageMessage {
		t.Errorf("sent = %+v", f.sender.sent)
	}
}

func TestConversationService_UnexpectedErrorIsReturned(t *testing.T) {
	f := newConversationFixture(t)
	f.users.err = errors.New("mysql down")

	if err := f.service.Process(context.Background(), mention("<@UBOT> 質問")); err == nil {
		t.Fatal("err = nil, want error (job should retry)")
	}

	if len(f.sender.sent) != 0 {
		t.Errorf("sent = %+v, want nothing", f.sender.sent)
	}
}

func TestConversationService_SlackFailureDoesNotFailJob(t *testing.T) {
	f := newConversationFixture(t)
	f.sender.err = errors.New("not_in_channel")

	if err := f.service.Process(context.Background(), mention("<@UBOT> 質問")); err != nil {
		t.Fatalf("err = %v, want nil", err)
	}
}

func TestRemoveBotMention(t *testing.T) {
	tests := map[string]string{
		"<@U123ABC> こんにちは":              "こんにちは",
		"こんにちは <@U123ABC>":              "こんにちは",
		"<@U1> <@W2|name> /reset":       "/reset",
		"リンク <https://example.com> を見て": "リンク <https://example.com> を見て",
	}

	for in, want := range tests {
		if got := RemoveBotMention(in); got != want {
			t.Errorf("RemoveBotMention(%q) = %q, want %q", in, got, want)
		}
	}
}
