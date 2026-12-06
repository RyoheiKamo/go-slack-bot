# 管理 API リファレンス

管理画面（`admin/`）が使う API です（実装は `internal/admin`）。ベース URL は `http://localhost:8081/api/admin` です（管理画面の開発サーバーからは Vite のプロキシ経由で `/api/admin`）。

[ai-slack-bot](https://github.com/RyoheiKamo/ai-slack-bot)（Laravel 版）の管理 API と同じパス・同じレスポンスの形にしているため、React の管理画面は処理を変えずに使えます（変えたのはプロキシ先と、コメント・テストデータの文言だけ）。Laravel 版との違いは [Laravel 版との違い](#laravel-版との違い) にまとめています。

## 認証

Laravel Sanctum の **SPA 認証（Cookie セッション）** と同じ手順です。トークンは発行しません。

1. `GET /sanctum/csrf-cookie` でセッション Cookie（`go_slack_bot_session`）と `XSRF-TOKEN` Cookie を受け取る（`204`）
2. `POST /api/admin/login` に、`XSRF-TOKEN` Cookie の値を `X-XSRF-TOKEN` ヘッダーに入れて送る
3. 以降はセッション Cookie で認証される。`POST` / `DELETE` には毎回 `X-XSRF-TOKEN` が必要

仕様：

- 未ログインは `401`（`{"message":"Unauthenticated."}`）、CSRF トークンの不一致やセッション切れは `419`（`{"message":"CSRF token mismatch."}`）です
- セッションは Redis（`admin:session:{ID}`）に保存し、最後のアクセスから `ADMIN_SESSION_LIFETIME` 分（既定 120 分）で切れます
- ログインに成功するとセッション ID と CSRF トークンを作り直します（セッション固定攻撃の対策）
- ログインは、同じメールアドレス（大文字小文字は区別しない）と IP の組み合わせで 1 分 5 回までです（超えると `429` と `Retry-After` ヘッダー）
- Cookie は `HttpOnly`（セッション）・`SameSite=Lax` です。HTTPS で公開するときは `ADMIN_COOKIE_SECURE=true` にして `Secure` 属性を付けてください（[deployment.md](deployment.md)）
- ログイン試行の制限に使う IP は接続元です。リバースプロキシの後ろでは `TRUSTED_PROXIES` に指定したプロキシからの `X-Forwarded-For` を使います
- 管理画面は API と同じオリジン（Vite のプロキシ、または同じドメインのリバースプロキシ）から使う前提です。CORS には対応していません
- パスワードが変わった、またはユーザーが削除されたセッションは、次のリクエストで破棄して `401` を返します（ログイン時のパスワードハッシュから作った値をセッションに入れて照合しています）
- 管理ユーザーは `admin` コマンド（`create-user` / `list-users` / `change-password` / `delete-user`）で管理します。使い方は [operations.md](operations.md#管理ユーザー) を参照してください。パスワードは bcrypt で保存し、Laravel 版で作ったユーザー（`$2y$` のハッシュ）もそのままログインできます

## 共通仕様

- レスポンスはすべて JSON です
- 一覧は 20 件ずつのページングで、`?page=N` でページを指定します（数字でない・1 未満は 1 ページ目）。レスポンスの形は次のとおりです

```json
{
  "data": [ ... ],
  "meta": { "current_page": 1, "last_page": 3, "per_page": 20, "total": 45 }
}
```

- 日時は ISO 8601 形式の UTC です（例 `2026-12-01T10:00:00.000000Z`。失敗ジョブの `failed_at` だけは `2026-12-01T10:00:00+00:00`）
- バリデーションエラーは `422` で、`message` と、`errors` にフィールドごとのメッセージが入ります
- 存在しないパス・ID は `404`（`{"message":"Not Found"}`）、サーバーのエラーは `500`（`{"message":"Server Error"}`、詳細はログ）です

## エンドポイント一覧

| メソッド | パス | 内容 | 認証 |
|---|---|---|---|
| GET | `/sanctum/csrf-cookie` | セッションと CSRF トークンの Cookie を発行 | 不要 |
| POST | `/api/admin/login` | ログイン | 不要 |
| POST | `/api/admin/logout` | ログアウト | 必要 |
| GET | `/api/admin/me` | ログイン中のユーザー | 必要 |
| GET | `/api/admin/conversations` | 会話一覧 | 必要 |
| GET | `/api/admin/conversations/{id}` | 会話詳細（メッセージ付き） | 必要 |
| GET | `/api/admin/slack-users` | Slack ユーザー一覧 | 必要 |
| GET | `/api/admin/slack-channels` | Slack チャンネル一覧 | 必要 |
| GET | `/api/admin/failed-jobs` | 失敗ジョブ一覧 | 必要 |
| GET | `/api/admin/failed-jobs/{uuid}` | 失敗ジョブ詳細 | 必要 |
| POST | `/api/admin/failed-jobs/{uuid}/retry` | 失敗ジョブの再実行 | 必要 |
| DELETE | `/api/admin/failed-jobs/{uuid}` | 失敗ジョブの削除 | 必要 |

## ログイン・ログアウト

### `POST /login`

```json
{ "email": "admin@example.com", "password": "..." }
```

成功すると `200` でユーザー情報を返し、セッションを開始します。

```json
{ "data": { "id": 1, "name": "Admin", "email": "admin@example.com" } }
```

メールアドレスかパスワードが違うときは `422` です（どちらが違うかは返しません）。

```json
{
  "message": "メールアドレスまたはパスワードが正しくありません。",
  "errors": { "email": ["メールアドレスまたはパスワードが正しくありません。"] }
}
```

### `POST /logout`

セッションを破棄し、Cookie を削除します。`204`。

### `GET /me`

`/login` の成功時と同じ形でユーザー情報を返します。

## 会話履歴

MySQL に永続化済みの会話だけが対象です。Redis にしかない直近の会話は含まれません（[architecture.md](architecture.md)）。

### `GET /conversations`

| クエリ | 内容 |
|---|---|
| `channel` | チャンネル ID で絞り込み（完全一致） |
| `thread_ts` | スレッドの ts で絞り込み（完全一致） |

最新メッセージの日時が新しい順です。各要素は `id`、`channel`、`thread_ts`、`message_count`、`latest_message`、`started_at`（最初のメッセージの日時）、`created_at`、`updated_at` です。

### `GET /conversations/{id}`

一覧の項目に加えて、`messages`（古い順）を返します。各メッセージは `id`、`message_id`、`role`（`user` / `assistant`）、`content`、`message_created_at` です。存在しない ID は `404` です。

## Slack ユーザー

### `GET /slack-users`

| クエリ | 内容 |
|---|---|
| `slack_user_id` | Slack ユーザー ID で絞り込み（完全一致） |
| `display_name` | 表示名で絞り込み（完全一致） |

最終利用日時が新しい順です。各要素は `id`、`slack_user_id`、`display_name`、`real_name`、`first_used_at`、`last_used_at`、`message_count`、`created_at`、`updated_at` です。

## Slack チャンネル

### `GET /slack-channels`

| クエリ | 内容 |
|---|---|
| `slack_channel_id` | チャンネル ID で絞り込み（完全一致） |
| `name` | チャンネル名で絞り込み（完全一致） |

最終利用日時が新しい順です。各要素は `id`、`slack_channel_id`、`name`、`first_used_at`、`last_used_at`、`created_at`、`updated_at` です。

## 失敗ジョブ

再試行し尽くして失敗したジョブです。Go 版では asynq の **archived タスク**（Laravel の `failed_jobs` テーブルに相当）を扱います。asynq は archived タスクを最大 10,000 件・90 日まで保持し、それを超えたものは自動で消します。

### `GET /failed-jobs`

| クエリ | 内容 |
|---|---|
| `queue` | キュー名で絞り込み（完全一致。現在のキューは `default` だけ） |

失敗日時が新しい順です。各要素は次のとおりです。

| 項目 | 内容 |
|---|---|
| `id` | 数値の ID（タスク ID から作った値。画面の表示用） |
| `uuid` | タスク ID（詳細・再実行・削除に使う） |
| `connection` / `queue` | 常に `redis` / キュー名 |
| `job_name` | ジョブ名（`ProcessSlackMessageJob`、`PersistChatHistoryJob`、`DispatchInactiveChatHistoriesJob`） |
| `exception_summary` | エラーメッセージの 1 行目（最大 200 文字） |
| `failed_at` | 最後に失敗した日時 |

### `GET /failed-jobs/{uuid}`

一覧の項目に加えて、`attempts`（実行回数）、`max_tries`（最大実行回数）、`exception`（エラーメッセージ全文）、`payload`（ジョブの内容を整形した JSON 文字列）を返します。

### `POST /failed-jobs/{uuid}/retry`

ジョブを元のキューに戻します（失敗ジョブの一覧からは消えます）。`202`。

```json
{ "message": "ジョブを再実行キューへ投入しました。" }
```

### `DELETE /failed-jobs/{uuid}`

ジョブを再実行せずに削除します。`204`。ただし `PersistChatHistoryJob` は、会話が Redis に残っている間は定期ジョブ（5 分ごと）がまた投入します（[operations.md](operations.md#会話履歴の永続化ジョブは自動で投入し直される)）。

失敗ジョブの 3 つの API はいずれも、存在しない UUID（すでに再実行・削除されたものを含む）に `404`（`{"message":"指定された失敗ジョブは存在しません。"}`）を返します。再実行と削除はアプリのログに記録されます（`Failed job retried from admin` / `Failed job deleted from admin`）。

## Laravel 版との違い

| 項目 | Laravel 版 | Go 版 |
|---|---|---|
| ベース URL | `http://localhost:8080` | `http://localhost:8081` |
| セッション | Laravel のセッション（Cookie 名は `APP_NAME` から決まる） | Redis（Cookie 名 `go_slack_bot_session`） |
| リクエスト元の確認 | `SANCTUM_STATEFUL_DOMAINS` の Origin / Referer | 確認しない（同じオリジンからの利用が前提。CSRF トークンと `SameSite=Lax` で防ぐ） |
| 失敗ジョブ | `failed_jobs` テーブル | asynq の archived タスク |
| `job_name` | `App\Jobs\ProcessSlackMessageJob` などのクラス名 | `ProcessSlackMessageJob` などの名前 |
| `exception` | スタックトレースを含む例外 | エラーメッセージ（Go のエラーにはスタックトレースがない） |
| 管理ユーザーの作成 | `php artisan admin:create-user` | `admin create-user`（同じ引数） |
| 管理ユーザーの一覧・パスワード変更・削除 | なし | `admin list-users` / `change-password` / `delete-user` |
