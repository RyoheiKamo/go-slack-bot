package service

import "unicode/utf8"

// LimitHistory は、新しいメッセージから順にトークン数を見積もり、
// maxTokens を超えない範囲のメッセージだけを古い順に返す。
// 最新のメッセージは上限を超えても必ず含める。
func LimitHistory(messages []ChatMessage, maxTokens int) []ChatMessage {
	if len(messages) == 0 {
		return messages
	}

	start := len(messages) - 1
	total := EstimateTokens(messages[start].Content)

	for i := start - 1; i >= 0; i-- {
		tokens := EstimateTokens(messages[i].Content)

		if total+tokens > maxTokens {
			break
		}

		total += tokens
		start = i
	}

	return messages[start:]
}

// EstimateTokens はトークン数を「文字数 ÷ 3（切り上げ）」で概算する。
func EstimateTokens(text string) int {
	return (utf8.RuneCountInString(text) + 2) / 3
}
