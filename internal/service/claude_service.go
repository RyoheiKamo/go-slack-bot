package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"

	"github.com/RyoheiKamo/go-slack-bot/internal/repository"
)

// UserFacingError は、そのまま Slack に返信してよいメッセージを持つエラー。
// 想定内の失敗（Claude API のエラーなど）に使い、ジョブは再試行しない。
type UserFacingError struct {
	Message string
	Err     error
}

func (e *UserFacingError) Error() string { return e.Message }
func (e *UserFacingError) Unwrap() error { return e.Err }

func userFacing(message string, err error) error {
	return &UserFacingError{Message: message, Err: err}
}

// AsUserFacing は err が *UserFacingError ならそれを返す。
func AsUserFacing(err error) (*UserFacingError, bool) {
	var ufe *UserFacingError
	ok := errors.As(err, &ufe)

	return ufe, ok
}

// UsageRecorder は AI のトークン使用量を保存する。
type UsageRecorder interface {
	Create(ctx context.Context, l repository.UsageLog, now time.Time) error
}

// ClaudeOptions は ClaudeService の設定。
type ClaudeOptions struct {
	// BaseURL は Claude API の URL（テスト用のサーバーに向けるときに変える）。
	BaseURL string
	APIKey  string
	Model   string
	// Effort は考える深さ（low / medium / high / xhigh / max）。
	Effort string
	// MaxTokens は 1 回の回答で使う最大トークン数（思考を含む）。
	MaxTokens int64
	// Timeout は 1 回の回答生成にかける時間の上限（SDK の再試行を含む）。
	Timeout time.Duration
	// RefusalFallback が true なら、安全性の判定で断られたときに API 側で別モデルに切り替えて回答させる。
	RefusalFallback bool
	// MaxRetries は接続エラー・429・5xx などのときに SDK が再試行する回数。
	MaxRetries int
	// System はシステムプロンプト。
	System string
	Usage  UsageRecorder
}

// ClaudeService は Claude（Anthropic Messages API）で回答を生成する。
type ClaudeService struct {
	client anthropic.Client
	opts   ClaudeOptions
}

// NewClaudeService は公式 SDK のクライアントを作る。
func NewClaudeService(opts ClaudeOptions) *ClaudeService {
	clientOpts := []option.RequestOption{
		option.WithAPIKey(opts.APIKey),
		option.WithMaxRetries(opts.MaxRetries),
	}
	if opts.BaseURL != "" {
		clientOpts = append(clientOpts, option.WithBaseURL(opts.BaseURL))
	}

	return &ClaudeService{client: anthropic.NewClient(clientOpts...), opts: opts}
}

// GenerateReply は会話履歴を Claude に送り、回答のテキストを返す。
// 失敗したときは利用者向けのメッセージを持つ *UserFacingError を返す。
func (s *ClaudeService) GenerateReply(ctx context.Context, history []ChatMessage) (string, error) {
	messages := toClaudeMessages(history)
	if len(messages) == 0 {
		return "", userFacing("Claudeへ送信可能な会話履歴がありません。", nil)
	}

	params := anthropic.BetaMessageNewParams{
		Model:     s.opts.Model,
		MaxTokens: s.opts.MaxTokens,
		Messages:  messages,
	}
	if s.opts.System != "" {
		params.System = []anthropic.BetaTextBlockParam{{Text: s.opts.System}}
	}
	if s.opts.Effort != "" {
		params.OutputConfig = anthropic.BetaOutputConfigParam{Effort: anthropic.BetaOutputConfigEffort(s.opts.Effort)}
	}
	if s.opts.RefusalFallback {
		params.Betas = []anthropic.AnthropicBeta{anthropic.AnthropicBetaServerSideFallback2026_07_01}
		params.Fallbacks = anthropic.BetaFallbacksParamOfDefault()
	}

	if s.opts.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, s.opts.Timeout)
		defer cancel()
	}

	started := time.Now()

	var httpResp *http.Response

	resp, err := s.client.Beta.Messages.New(ctx, params, option.WithResponseInto(&httpResp))
	if err != nil {
		return "", s.convertError(err)
	}

	requestID := ""
	if httpResp != nil {
		requestID = httpResp.Header.Get("request-id")
	}

	logArgs := []any{
		"message_id", resp.ID,
		"request_id", requestID,
		"model", string(resp.Model),
		"stop_reason", string(resp.StopReason),
		"elapsed_ms", time.Since(started).Milliseconds(),
		"input_tokens", resp.Usage.InputTokens,
		"cache_creation_input_tokens", resp.Usage.CacheCreationInputTokens,
		"cache_read_input_tokens", resp.Usage.CacheReadInputTokens,
		"output_tokens", resp.Usage.OutputTokens,
	}

	// 断られた回答・途中で切れた回答にもトークンは使われているので、先に記録する
	s.recordUsage(ctx, resp)

	if resp.StopReason == anthropic.BetaStopReasonRefusal {
		slog.Warn("Claude declined to answer", append(logArgs,
			"category", string(resp.StopDetails.Category),
			"explanation", resp.StopDetails.Explanation,
		)...)

		return "", userFacing("申し訳ありませんが、この内容にはお答えできません。", nil)
	}

	reply := extractText(resp.Content)

	if resp.StopReason == anthropic.BetaStopReasonMaxTokens {
		slog.Warn("Claude response reached max_tokens", logArgs...)

		if reply == "" {
			return "", userFacing("回答が長くなりすぎたため生成できませんでした。質問を分けて再度お試しください。", nil)
		}

		reply += "\n\n（回答が長いため途中で終了しました）"
	}

	if reply == "" {
		slog.Warn("Claude returned no text output", logArgs...)

		return "", userFacing("Claudeから回答テキストを取得できませんでした。", nil)
	}

	slog.Info("Claude response generated", logArgs...)

	return reply, nil
}

// convertError は SDK のエラーを利用者向けのメッセージに変換する。
// エラーメッセージの文言は変わることがあるため、ステータスコードで判断する。
func (s *ClaudeService) convertError(err error) error {
	var apiErr *anthropic.Error
	if !errors.As(err, &apiErr) {
		slog.Error("Claude API connection failed", "error", err.Error())

		if errors.Is(err, context.DeadlineExceeded) {
			return userFacing("Claudeの回答に時間がかかりすぎたため中断しました。しばらくしてから再度お試しください。", err)
		}

		return userFacing("Claude APIへの接続に失敗しました。", err)
	}

	slog.Error("Claude API request failed",
		"status", apiErr.StatusCode,
		"request_id", apiErr.RequestID,
		"error_type", string(apiErr.Type()),
		"error_message", apiErr.Message,
	)

	return userFacing(claudeErrorMessage(apiErr.StatusCode), fmt.Errorf("claude status %d: %w", apiErr.StatusCode, err))
}

// claudeErrorMessage は HTTP ステータスを利用者向けのメッセージに変換する。
func claudeErrorMessage(status int) string {
	switch status {
	case http.StatusBadRequest:
		return "Claude APIへのリクエストが受け付けられませんでした。管理者へお問い合わせください。"
	case http.StatusUnauthorized:
		return "Claude APIキーが正しく設定されていません。管理者へお問い合わせください。"
	case http.StatusPaymentRequired:
		return "現在Claude APIの利用枠が不足しています。管理者へお問い合わせください。"
	case http.StatusForbidden:
		return "Claude APIの利用権限がありません。管理者へお問い合わせください。"
	case http.StatusNotFound:
		return "指定されたAIモデルが利用できません。管理者へお問い合わせください。"
	case http.StatusRequestEntityTooLarge:
		return "送信内容が長すぎます。入力内容を短くして再度お試しください。"
	case http.StatusTooManyRequests:
		return "現在アクセスが集中しています。しばらくしてから再度お試しください。"
	case 529:
		return "現在Claudeが混み合っています。しばらくしてから再度お試しください。"
	default:
		return "Claude APIで予期しないエラーが発生しました。しばらくしてから再度お試しください。"
	}
}

// recordUsage は使用量を保存する。保存に失敗しても回答は止めない。
func (s *ClaudeService) recordUsage(ctx context.Context, resp *anthropic.BetaMessage) {
	if s.opts.Usage == nil {
		return
	}

	model := string(resp.Model)
	if model == "" {
		model = s.opts.Model
	}

	// キャッシュを使った分も入力トークンに含める
	input := resp.Usage.InputTokens + resp.Usage.CacheCreationInputTokens + resp.Usage.CacheReadInputTokens
	output := resp.Usage.OutputTokens
	now := time.Now().UTC()

	// 回答生成の制限時間ぎりぎりでも保存できるように、呼び出し元の期限とは別にする
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()

	if err := s.opts.Usage.Create(ctx, repository.UsageLog{
		Model:        model,
		InputTokens:  int(input),
		OutputTokens: int(output),
		TotalTokens:  int(input + output),
		RequestedAt:  now,
	}, now); err != nil {
		slog.Error("Failed to record AI usage", "message_id", resp.ID, "error", err.Error())
	}
}

// toClaudeMessages は履歴から role が user / assistant で本文があるものだけを取り出す。
// ID や作成日時などアプリ内部のデータは送らない。
// 同じ role が続くときは 1 つのメッセージにまとめ、先頭と末尾は user にそろえる
// （先頭の assistant と、末尾の assistant は送らない）。
func toClaudeMessages(history []ChatMessage) []anthropic.BetaMessageParam {
	type turn struct {
		role  string
		texts []string
	}

	var turns []turn

	for _, m := range history {
		if (m.Role != "user" && m.Role != "assistant") || strings.TrimSpace(m.Content) == "" {
			continue
		}

		if len(turns) == 0 && m.Role == "assistant" {
			continue
		}

		if n := len(turns); n > 0 && turns[n-1].role == m.Role {
			turns[n-1].texts = append(turns[n-1].texts, m.Content)

			continue
		}

		turns = append(turns, turn{role: m.Role, texts: []string{m.Content}})
	}

	for len(turns) > 0 && turns[len(turns)-1].role != "user" {
		turns = turns[:len(turns)-1]
	}

	messages := make([]anthropic.BetaMessageParam, 0, len(turns))

	for _, t := range turns {
		blocks := make([]anthropic.BetaContentBlockParamUnion, 0, len(t.texts))
		for _, text := range t.texts {
			blocks = append(blocks, anthropic.NewBetaTextBlock(text))
		}

		if t.role == "user" {
			messages = append(messages, anthropic.NewBetaUserMessage(blocks...))
		} else {
			messages = append(messages, anthropic.BetaMessageParam{OfAssistant: &anthropic.BetaAssistantMessageParam{Content: blocks}})
		}
	}

	return messages
}

// extractText は回答の text ブロックをすべてつなげて返す（思考のブロックは使わない）。
func extractText(content []anthropic.BetaContentBlockUnion) string {
	var texts []string

	for _, block := range content {
		if b, ok := block.AsAny().(anthropic.BetaTextBlock); ok && b.Text != "" {
			texts = append(texts, b.Text)
		}
	}

	return strings.TrimSpace(strings.Join(texts, "\n"))
}
