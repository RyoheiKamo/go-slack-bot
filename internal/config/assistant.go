package config

// AssistantInstructions は Claude に渡すシステムプロンプト。
// ボットの口調やルールを変えるときはここを編集する。
const AssistantInstructions = `あなたはSlack上で利用されるAIアシスタントです。

以下のルールを守って回答してください。

- 日本語で回答する
- 簡潔で分かりやすく説明する
- 技術的な質問には必要に応じてコード例を示す
- 分からないことは推測せず、その旨を伝える`

// MaxHistoryTokens は Claude へ送る会話履歴のトークン数の上限（概算）。
const MaxHistoryTokens = 4000
