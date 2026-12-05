package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"
)

// SlackMessageService は chat.postMessage でメッセージを投稿する。
type SlackMessageService struct {
	botToken string
	endpoint string
	client   *http.Client
}

// NewSlackMessageService は baseURL（例 https://slack.com/api）の chat.postMessage を呼ぶサービスを作る。
func NewSlackMessageService(baseURL, botToken string) *SlackMessageService {
	return &SlackMessageService{
		botToken: botToken,
		endpoint: strings.TrimRight(baseURL, "/") + "/chat.postMessage",
		client:   &http.Client{Timeout: 10 * time.Second},
	}
}

type slackPostMessageRequest struct {
	Channel  string `json:"channel"`
	Text     string `json:"text"`
	ThreadTs string `json:"thread_ts,omitempty"`
}

type slackPostMessageResponse struct {
	OK    bool   `json:"ok"`
	Error string `json:"error"`
	Ts    string `json:"ts"`
}

// SendMessage はチャンネル（threadTs があればそのスレッド）にメッセージを投稿する。
// 失敗したときはログに残してエラーを返す。
func (s *SlackMessageService) SendMessage(ctx context.Context, channel, text, threadTs string) error {
	body, err := json.Marshal(slackPostMessageRequest{
		Channel:  channel,
		Text:     text,
		ThreadTs: threadTs,
	})
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}

	req.Header.Set("Authorization", "Bearer "+s.botToken)
	req.Header.Set("Content-Type", "application/json; charset=utf-8")

	resp, err := s.client.Do(req)
	if err != nil {
		slog.Error("Slack message sending failed", "channel", channel, "error", err.Error())

		return fmt.Errorf("post slack message: %w", err)
	}
	defer resp.Body.Close()

	var result slackPostMessageResponse

	decodeErr := json.NewDecoder(resp.Body).Decode(&result)

	if resp.StatusCode < 200 || resp.StatusCode >= 300 || decodeErr != nil || !result.OK {
		slog.Error("Slack message sending failed",
			"channel", channel,
			"status", resp.StatusCode,
			"error", result.Error,
		)

		return fmt.Errorf("slack API error: status=%d error=%s", resp.StatusCode, result.Error)
	}

	slog.Info("Slack message sent", "channel", channel, "ts", result.Ts)

	return nil
}
