# アーキテクチャ

このドキュメントでは、Slack のメンションから返信までの処理の流れ、会話履歴の保存方法、データ構造を説明します。

## 処理の全体像

処理は大きく 2 つの流れに分かれます。

1. **返信の流れ**：Slack からのイベントを受け取り、Claude で回答を作ってスレッドに返す（リアルタイム）
2. **永続化の流れ**：しばらくやり取りのない会話を Redis から MySQL へ移す（定期実行）

### 1. 返信の流れ

```mermaid
sequenceDiagram
    participant S as Slack
    participant A as app（server）
    participant R as Redis
    participant W as worker
    participant O as Claude
    participant D as MySQL

    S->>A: POST /api/slack/events（app_mention）
    A->>A: 署名検証（SlackSignatureService）
    A->>R: event_id で重複チェック（SET NX, 10 分）
    A->>R: slack:process_message ジョブを投入
    A-->>S: 200 {"ok": true}（3 秒以内に応答）
    R->>W: ジョブ取得
    W->>R: スレッドのロックを取得
    W->>D: Slack ユーザー / チャンネルを登録・更新
    W->>R: ユーザー発言を会話履歴に追加
    W->>R: 会話履歴を取得
    W->>W: トークン上限で履歴を切り詰め
    W->>O: Responses API で回答生成
    W->>D: トークン使用量を記録
    W->>R: 回答を会話履歴に追加
    W->>S: chat.postMessage でスレッドに返信
    W->>R: スレッドのロックを解放
```

ポイント：

- **すぐに 200 を返し、重い処理はキューで行う**。Slack はイベントに 3 秒以内の応答を求め、応答がないと同じイベントを再送します。
- **再送は `event_id` で弾く**。Redis に `slack:event:{event_id}` を `SET NX`（10 分で失効）で書き込み、すでにあれば処理しません。ジョブの投入に失敗したときは印を消して 500 を返し、Slack の再送で処理し直せるようにしています。
- **対象は `app_mention` のみ**。ボット自身や他のボットの発言（`bot_id` 付き）は無視します。
- **スレッド単位で会話を区別する**。キーは `channel` と `thread_ts`（スレッド外のメンションならそのメッセージの `ts`）です。
- **同じスレッドの処理は 1 件ずつ**。Redis のロック（`slack:lock:{channel}:{thread_ts}`）で直列化し、同時に来たメンションで履歴が混ざらないようにしています。ワーカーを複数動かしても効きます。
- **`/reset`**：メンションを除いた本文が `/reset` のときは、Claude を呼ばずにそのスレッドの履歴を消して完了を返信します。
- **エラー時もユーザーに伝える**。Claude API の利用枠不足・レート制限・API キー不備や、安全性の判定で回答を断られた場合などは、利用者向けのメッセージに変換してスレッドに返信します（`UserFacingError`）。メンションだけで本文が空のときも、その旨を返信します。

### 2. 永続化の流れ

```mermaid
sequenceDiagram
    participant Sch as scheduler
    participant R as Redis
    participant W as worker
    participant D as MySQL

    loop 5 分ごと
        Sch->>R: chat_history:dispatch_inactive ジョブを投入
    end
    R->>W: ジョブ取得
    W->>R: 最終更新から 30 分以上経った会話を検索
    W->>R: 会話ごとに chat_history:persist ジョブを投入
    R->>W: ジョブ取得
    W->>R: 会話履歴を取得
    W->>D: conversations / conversation_messages に保存（トランザクション）
    W->>R: Redis の会話履歴を削除
```

- スケジュールと待ち時間は `internal/job/job.go` の `DispatchInactiveCron`（`*/5 * * * *`、UTC）と `InactiveAfter`（30 分）です。
- メッセージは Redis 上で発行した UUID（`message_id`）を一意キーとして保存するため、ジョブが再実行されても重複しません。
- 同じ会話の永続化ジョブは、キューに残っている間は重ねて投入しません（asynq のタスク ID）。
- 保存の途中で同じスレッドに新しい発言があった場合は、Redis の履歴を消さずに残し、次回の永続化で改めて保存します。
- 有効期限切れなどで Redis の履歴がすでに空なら、最終更新時刻の記録だけを消します。
- 永続化後に同じスレッドでやり取りが再開した場合、Claude へ送る文脈は Redis に残っている分（再開後の発言）だけです。

## ジョブ

ジョブキューには asynq を使っています。キューは `default` の 1 本です。

| ジョブ（タイプ） | 投入元 | 内容 |
|---|---|---|
| `slack:process_message` | app | メンションへの返信 |
| `chat_history:persist` | worker（下のジョブ） | 1 会話を MySQL へ保存 |
| `chat_history:dispatch_inactive` | scheduler（5 分ごと） | 非アクティブな会話を探して `chat_history:persist` を投入 |

- 最大 3 回実行し（`MaxRetry` 2）、再試行までの間隔は 5 / 15 / 30 秒、1 回の制限時間は 120 秒です（`dispatch_inactive` は再試行なし。次の 5 分後に再実行されるため）
- 再試行し尽くしたジョブは asynq の **archived** に移ります（Laravel の `failed_jobs` に相当）。管理画面から確認・再実行・削除できます（[operations.md](operations.md#失敗ジョブ)）
- `chat_history:persist` のタスク ID は会話（チャンネルとスレッド）ごとに決まる UUIDv5 です。同じ会話のジョブが二重に投入されるのを防ぎ、管理画面で UUID として扱えます
- 同じ ID のジョブが失敗して archived に残っていると新しく投入できないため、`dispatch_inactive` が archived の `chat_history:persist` を見つけたら、失敗から 5 分（`PersistRecoverAfter`）以上経っていれば消して投入し直します。放っておくと、Redis の会話履歴（24 時間で消える）が保存されずに失われるためです（[operations.md](operations.md#会話履歴の永続化ジョブは自動で投入し直される)）
- 想定内の失敗（Claude API のエラーなど `UserFacingError`）と Slack への返信の失敗は、ログに残してジョブ自体は成功扱いにします。再試行されるのは、MySQL や Redis の障害など想定外のエラーだけです

## Redis のデータ構造

| キー | 型 | 内容 | 有効期限 |
|---|---|---|---|
| `slack:chat:{channel}:{thread_ts}` | List | 会話履歴。各要素は `{"id", "role", "content", "created_at", "slack_user_id"}` の JSON | 最終更新から 24 時間 |
| `slack:chat:updated` | Sorted Set | 会話ごとの最終更新時刻（score は UNIX 時刻）。永続化対象の検索に使う | なし |
| `slack:event:{event_id}` | String | 処理済みイベントの印（重複排除） | 10 分 |
| `slack:lock:{channel}:{thread_ts}` | String | スレッドのロック（返信処理中だけ存在） | 150 秒 |
| `admin:session:{ID}` | String | 管理画面のセッション（CSRF トークンとログイン中のユーザー ID の JSON） | 最後のアクセスから 120 分 |
| `admin:login-attempts:{email}\|{IP}` | String | ログインの試行回数 | 最初の試行から 1 分 |
| `asynq:*` | いろいろ | asynq のキュー・スケジューラの状態 | — |

会話履歴は 1 スレッドあたり最新 20 件まで保持します（`internal/service/chat_history_service.go` の定数）。

## Claude の呼び出し

`ClaudeService`（`internal/service/claude_service.go`）が、Anthropic の公式 Go SDK（`github.com/anthropics/anthropic-sdk-go/v2`）で Messages API を呼びます。

- システムプロンプトは `internal/config/assistant.go` の `AssistantInstructions` です
- モデルは `ANTHROPIC_MODEL`、考える深さは `ANTHROPIC_EFFORT`（`output_config.effort`）、回答の最大トークン数は `ANTHROPIC_MAX_TOKENS` で決めます。思考（thinking）の中身は Slack には返しません
- 履歴は role が `user` / `assistant` のものだけを送ります。同じ role が続くときは 1 つのメッセージにまとめ、先頭と末尾は `user` にそろえます
- 接続エラー・429・5xx・529（混雑）のときは SDK が 2 回まで再試行します。再試行を含めた全体の時間の上限は `ANTHROPIC_TIMEOUT`（既定 90 秒）です
- 安全性の判定で回答を断られたとき（`stop_reason` が `refusal`）は、API 側で別のモデルに切り替えて回答させます（`ANTHROPIC_REFUSAL_FALLBACK`。ベータ機能のサーバー側フォールバック）。それでも断られたときは、その旨をスレッドに返信します
- 回答が `ANTHROPIC_MAX_TOKENS` に達して途中で切れたときは、途中までの回答に「途中で終了しました」と添えて返信します

### 送る履歴の上限

`LimitHistory`（`internal/service/history_limiter.go`）が、新しいメッセージから順にトークン数を見積もり、`internal/config/assistant.go` の `MaxHistoryTokens`（4000）を超えない範囲だけを送ります。

- トークン数は「文字数 ÷ 3」で概算しています（正確なトークナイザーは使っていません）
- 最新のメッセージは上限を超えても必ず含めます

## データベース

```mermaid
erDiagram
    conversations ||--o{ conversation_messages : "has"
    slack_users ||--o{ conversation_messages : "sends"

    conversations {
        bigint id PK
        string channel "Slack チャンネル ID"
        string thread_ts "スレッドの ts（channel と組で一意）"
    }
    conversation_messages {
        bigint id PK
        bigint conversation_id FK
        bigint slack_user_id FK "assistant の発言は NULL"
        char message_id "Redis 上で発行した UUID（一意）"
        string role "user / assistant"
        text content
        timestamp message_created_at
    }
    slack_users {
        bigint id PK
        string slack_user_id "Slack のユーザー ID（一意）"
        string display_name
        string real_name
        timestamp first_used_at
        timestamp last_used_at
    }
    slack_channels {
        bigint id PK
        string slack_channel_id "一意"
        string name
        timestamp first_used_at
        timestamp last_used_at
    }
    ai_usage_logs {
        bigint id PK
        string model
        int input_tokens
        int output_tokens
        int total_tokens
        timestamp requested_at
    }
    users {
        bigint id PK
        string name
        string email "一意"
        string password "bcrypt"
    }
```

- テーブル定義は Laravel 版と同じです。各テーブルに `created_at` / `updated_at` があります
- `users` は管理画面のログインユーザーです（全員が管理者扱い。`admin` コマンドで作成・一覧・パスワード変更・削除する）
- `slack_channels` と `conversations.channel` は同じチャンネル ID を持ちますが、外部キーではつないでいません
- `display_name` / `real_name` / `name` は今のところ保存していません（列だけ用意しています）
- 時刻はすべて UTC で保存します
- マイグレーションは `internal/database/migrations/*.sql` にあり、適用済みのものは `schema_migrations` テーブルに記録されます

## 主要な型

| 型・関数 | 場所 | 役割 |
|---|---|---|
| `SlackEventHandler` | `internal/handler` | エンドポイント。署名検証、`url_verification` への応答 |
| `SlackSignatureService` | `internal/service` | `X-Slack-Signature` の検証（前後 5 分を超えるリクエストは拒否） |
| `SlackEventService` | `internal/service` | イベントの選別、重複排除、返信ジョブの投入 |
| `SlackEventDeduplicationService` | `internal/service` | `event_id` による重複排除（Redis） |
| `ConversationService` | `internal/service` | 返信処理の本体（履歴の追加・取得、Claude の呼び出し、返信） |
| `ThreadLocker` | `internal/service` | スレッドごとのロック（Redis） |
| `ChatHistoryService` | `internal/service` | Redis 上の会話履歴の読み書き |
| `LimitHistory` | `internal/service` | Claude へ送る履歴のトークン上限による切り詰め |
| `ClaudeService` | `internal/service` | Claude（Messages API）の呼び出し、エラーの変換、使用量の記録 |
| `SlackMessageService` | `internal/service` | `chat.postMessage` による返信 |
| `ChatHistoryPersistenceDispatcher` | `internal/service` | 非アクティブな会話を探して永続化ジョブを投入 |
| `ConversationPersistenceService` | `internal/service` | Redis の会話履歴を MySQL へ保存して Redis から削除 |
| `MySQLConversationStore` | `internal/service` | 会話とメッセージをトランザクションで保存 |
| `*Repository` | `internal/repository` | MySQL のテーブルごとの読み書き |
| `Dispatcher` / `Handlers` | `internal/job` | ジョブの投入と、ワーカーでの処理 |
| `admin.Handler` | `internal/admin` | 管理 API（認証、一覧・詳細、失敗ジョブの操作）。仕様は [admin-api.md](admin-api.md) |
| `SessionStore` / `LoginLimiter` | `internal/admin` | 管理画面のセッションとログイン試行回数の制限（Redis） |
| `AsynqFailedJobStore` | `internal/admin` | asynq の archived タスクを失敗ジョブとして扱う |
| `StaticHandler` | `internal/admin` | 管理画面のビルド結果を `/admin/` で配信する（[deployment.md](deployment.md#管理画面の配信)） |
| `AdminQueryRepository` / `UserRepository` | `internal/repository` | 管理画面の一覧・詳細の読み込み / ログインユーザー |
