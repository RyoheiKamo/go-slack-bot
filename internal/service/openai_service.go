package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/RyoheiKamo/go-slack-bot/internal/repository"
)

// UserFacingError は、そのまま Slack に返信してよいメッセージを持つエラー。
// 想定内の失敗（OpenAI のエラーなど）に使い、ジョブは再試行しない。
type UserFacingError struct {
	Message string
	Err     error
}

func (e *UserFacingError) Error() string { return e.Message }
func (e *UserFacingError) Unwrap() error { return e.Err }

func userFacing(message string, err error) error {
	return &UserFacingError{Message: message, Err: err}
}

// UsageRecorder は OpenAI のトークン使用量を保存する。
type UsageRecorder interface {
	Create(ctx context.Context, l repository.OpenAIUsageLog, now time.Time) error
}

// OpenAIService は OpenAI Responses API で回答を生成する。
type OpenAIService struct {
	apiKey       string
	model        string
	instructions string
	endpoint     string
	client       *http.Client
	usage        UsageRecorder
	retryWait    time.Duration
}

// NewOpenAIService は baseURL（例 https://api.openai.com/v1）の /responses を呼ぶサービスを作る。
func NewOpenAIService(baseURL, apiKey, model, instructions string, timeout time.Duration, usage UsageRecorder) *OpenAIService {
	return &OpenAIService{
		apiKey:       apiKey,
		model:        model,
		instructions: instructions,
		endpoint:     strings.TrimRight(baseURL, "/") + "/responses",
		client:       &http.Client{Timeout: timeout},
		usage:        usage,
		retryWait:    500 * time.Millisecond,
	}
}

type openAIInputItem struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type openAIRequest struct {
	Model        string            `json:"model"`
	Instructions string            `json:"instructions"`
	Input        []openAIInputItem `json:"input"`
}

type openAIResponse struct {
	ID     string `json:"id"`
	Model  string `json:"model"`
	Status string `json:"status"`
	Output []struct {
		Type    string `json:"type"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	} `json:"output"`
	Usage *struct {
		InputTokens  int `json:"input_tokens"`
		OutputTokens int `json:"output_tokens"`
		TotalTokens  int `json:"total_tokens"`
	} `json:"usage"`
}

type openAIErrorResponse struct {
	Error struct {
		Code    string `json:"code"`
		Type    string `json:"type"`
		Message string `json:"message"`
	} `json:"error"`
}

// GenerateReply は会話履歴を OpenAI に送り、回答のテキストを返す。
// 失敗したときは利用者向けのメッセージを持つ *UserFacingError を返す。
func (s *OpenAIService) GenerateReply(ctx context.Context, history []ChatMessage) (string, error) {
	input := normalizeMessages(history)
	if len(input) == 0 {
		return "", userFacing("OpenAIへ送信可能な会話履歴がありません。", nil)
	}

	body, err := json.Marshal(openAIRequest{
		Model:        s.model,
		Instructions: s.instructions,
		Input:        input,
	})
	if err != nil {
		return "", err
	}

	status, header, respBody, err := s.post(ctx, body)
	if err != nil {
		slog.Error("OpenAI API connection failed", "error", err.Error())

		return "", userFacing("OpenAI APIへの接続に失敗しました。", err)
	}

	if status < 200 || status >= 300 {
		var errResp openAIErrorResponse
		_ = json.Unmarshal(respBody, &errResp)

		slog.Error("OpenAI API request failed",
			"status", status,
			"request_id", header.Get("x-request-id"),
			"error_code", errResp.Error.Code,
			"error_type", errResp.Error.Type,
			"error_message", errResp.Error.Message,
		)

		return "", userFacing(
			openAIErrorMessage(errResp.Error.Code),
			fmt.Errorf("openai status %d: %s", status, errResp.Error.Code),
		)
	}

	var resp openAIResponse
	if err := json.Unmarshal(respBody, &resp); err != nil {
		slog.Error("OpenAI API returned invalid JSON", "error", err.Error())

		return "", userFacing("OpenAI APIから回答テキストを取得できませんでした。", err)
	}

	reply := extractOutputText(resp)
	if reply == "" {
		slog.Warn("OpenAI API returned no text output", "response_id", resp.ID, "status", resp.Status)

		return "", userFacing("OpenAI APIから回答テキストを取得できませんでした。", nil)
	}

	logArgs := []any{
		"response_id", resp.ID,
		"request_id", header.Get("x-request-id"),
		"model", resp.Model,
		"processing_ms", header.Get("openai-processing-ms"),
	}
	if resp.Usage != nil {
		logArgs = append(logArgs,
			"input_tokens", resp.Usage.InputTokens,
			"output_tokens", resp.Usage.OutputTokens,
			"total_tokens", resp.Usage.TotalTokens,
		)
	}

	slog.Info("OpenAI response generated", logArgs...)

	s.recordUsage(ctx, resp)

	return reply, nil
}

// post はリクエストを送る。接続エラー・429・5xx のときは 1 回だけ再試行する。
func (s *OpenAIService) post(ctx context.Context, body []byte) (int, http.Header, []byte, error) {
	const attempts = 2

	var (
		status  int
		header  http.Header
		resBody []byte
		err     error
	)

	for attempt := 1; attempt <= attempts; attempt++ {
		status, header, resBody, err = s.postOnce(ctx, body)

		retryable := err != nil || status == http.StatusTooManyRequests || status >= 500
		if !retryable || attempt == attempts {
			break
		}

		select {
		case <-ctx.Done():
			return 0, nil, nil, ctx.Err()
		case <-time.After(s.retryWait):
		}
	}

	return status, header, resBody, err
}

func (s *OpenAIService) postOnce(ctx context.Context, body []byte) (int, http.Header, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.endpoint, bytes.NewReader(body))
	if err != nil {
		return 0, nil, nil, err
	}

	req.Header.Set("Authorization", "Bearer "+s.apiKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := s.client.Do(req)
	if err != nil {
		return 0, nil, nil, err
	}
	defer resp.Body.Close()

	resBody, err := io.ReadAll(io.LimitReader(resp.Body, 10<<20))
	if err != nil {
		return 0, nil, nil, err
	}

	return resp.StatusCode, resp.Header, resBody, nil
}

// recordUsage は使用量を保存する。保存に失敗しても回答は止めない。
func (s *OpenAIService) recordUsage(ctx context.Context, resp openAIResponse) {
	if s.usage == nil {
		return
	}

	if resp.Usage == nil {
		slog.Warn("OpenAI API returned no usage", "response_id", resp.ID)

		return
	}

	model := resp.Model
	if model == "" {
		model = s.model
	}

	total := resp.Usage.TotalTokens
	if total == 0 {
		total = resp.Usage.InputTokens + resp.Usage.OutputTokens
	}

	now := time.Now().UTC()

	if err := s.usage.Create(ctx, repository.OpenAIUsageLog{
		Model:        model,
		InputTokens:  resp.Usage.InputTokens,
		OutputTokens: resp.Usage.OutputTokens,
		TotalTokens:  total,
		RequestedAt:  now,
	}, now); err != nil {
		slog.Error("Failed to record OpenAI usage", "response_id", resp.ID, "error", err.Error())
	}
}

// normalizeMessages は履歴から role が user / assistant で本文があるものだけを取り出す。
// ID や作成日時などアプリ内部のデータは OpenAI に送らない。
func normalizeMessages(history []ChatMessage) []openAIInputItem {
	input := make([]openAIInputItem, 0, len(history))

	for _, m := range history {
		if (m.Role != "user" && m.Role != "assistant") || m.Content == "" {
			continue
		}

		input = append(input, openAIInputItem{Role: m.Role, Content: m.Content})
	}

	return input
}

// extractOutputText は output の message から output_text をすべてつなげて返す。
func extractOutputText(resp openAIResponse) string {
	var texts []string

	for _, item := range resp.Output {
		if item.Type != "message" {
			continue
		}

		for _, c := range item.Content {
			if c.Type == "output_text" && c.Text != "" {
				texts = append(texts, c.Text)
			}
		}
	}

	return strings.TrimSpace(strings.Join(texts, "\n"))
}

// openAIErrorMessage は OpenAI のエラーコードを利用者向けのメッセージに変換する。
func openAIErrorMessage(code string) string {
	switch code {
	case "insufficient_quota", "credit_balance_exhausted":
		return "現在OpenAI APIの利用枠が不足しています。管理者へお問い合わせください。"
	case "invalid_api_key":
		return "OpenAI APIキーが正しく設定されていません。管理者へお問い合わせください。"
	case "rate_limit_exceeded":
		return "現在アクセスが集中しています。しばらくしてから再度お試しください。"
	case "context_length_exceeded":
		return "送信内容が長すぎます。入力内容を短くして再度お試しください。"
	case "model_not_found":
		return "指定されたAIモデルが利用できません。管理者へお問い合わせください。"
	default:
		return "OpenAI APIで予期しないエラーが発生しました。しばらくしてから再度お試しください。"
	}
}

// AsUserFacing は err が *UserFacingError ならそれを返す。
func AsUserFacing(err error) (*UserFacingError, bool) {
	var ufe *UserFacingError
	ok := errors.As(err, &ufe)

	return ufe, ok
}
