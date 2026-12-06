# 開発ガイド

## ディレクトリ構成

```text
.
├── cmd/
│   ├── server/          HTTP サーバー（app コンテナ）
│   ├── worker/          キューワーカー（worker コンテナ）
│   ├── scheduler/       定期ジョブの投入（scheduler コンテナ）
│   ├── migrate/         マイグレーションの適用（migrate コンテナ）
│   ├── admin/           管理ユーザーの作成・一覧・パスワード変更・削除
│   ├── listhistory/     Redis の会話履歴の一覧（開発・調査用）
│   └── showhistory/     Redis の会話履歴の表示（開発・調査用）
├── internal/
│   ├── admin/           管理 API（認証・一覧・失敗ジョブ）と管理画面の配信
│   ├── config/          環境変数の読み込み、システムプロンプト、履歴のトークン上限
│   ├── database/        MySQL の接続、マイグレーション（migrations/*.sql）
│   ├── handler/         HTTP のエンドポイント（Slack イベント）
│   ├── job/             asynq のジョブ（投入と処理）
│   ├── logging/         ロガーの設定
│   ├── repository/      MySQL のテーブルごとの読み書き
│   └── service/         業務ロジック（Slack / Claude / 会話履歴）
├── admin/               管理画面（React。admin/README.md）
├── docker/app/          Dockerfile
├── docs/                ドキュメント
└── docker-compose.yml
```

Laravel 版との対応は次のとおりです。

| Laravel 版 | Go 版 |
|---|---|
| `app/Http/Controllers/SlackEventController` + `SlackService` | `internal/handler` |
| `app/Services/*` | `internal/service` |
| `app/Jobs/*`、`routes/console.php` | `internal/job` |
| `app/Repositories/*`、`app/Models/*` | `internal/repository` |
| `database/migrations` | `internal/database/migrations` |
| `app/Http/Controllers/Admin/*`、`app/Http/Resources/Admin/*` | `internal/admin` |
| `app/Console/Commands/CreateAdminUser` | `cmd/admin` |
| `admin/` | `admin/`（処理は同じ。`vite.config.ts` のプロキシ先を 8081 に、`base` を `/admin/` にし、Laravel 前提のコメント・テストデータを Go 版に合わせた） |
| `config/openai.php` | `internal/config/assistant.go`（回答の生成は OpenAI ではなく Claude） |
| `php artisan queue:work` / `schedule:work` / `migrate` | `cmd/worker` / `cmd/scheduler` / `cmd/migrate` |

業務ロジックは `internal/service` に置き、ハンドラとジョブは薄く保つ方針です。サービスが使う依存は小さなインターフェースで受け取り、テストでは差し替えています。各型の役割は [architecture.md](architecture.md#主要な型) を参照してください。

## ローカルで動かす

Docker で MySQL と Redis だけを起動し、Go のプロセスを手元で動かすこともできます。

```bash
docker compose up -d mysql redis
```

```bash
set -a && . ./.env && set +a
```

```bash
go run ./cmd/migrate
```

```bash
go run ./cmd/server
```

`worker` と `scheduler` も同じように `go run ./cmd/worker`、`go run ./cmd/scheduler` で起動します。`.env.example` の `DB_*` と `REDIS_ADDR` は、このようにホストから接続する場合の値です。

Claude と Slack の接続先は `ANTHROPIC_BASE_URL`（既定 `https://api.anthropic.com`）と `SLACK_API_BASE_URL`（既定 `https://slack.com/api`）で変えられます。動作確認用の偽サーバーに向けるときに使います。

## テスト

```bash
go test ./...
```

```bash
go test -run TestConversationService ./internal/service/
```

- Redis を使うテストは [miniredis](https://github.com/alicebob/miniredis)（インメモリの Redis）で動くので、Redis の起動は不要です
- 外部 API（Slack / Claude）は `httptest` のサーバーに差し替えており、実際には呼びません
- 管理 API のテスト（`internal/admin`）は、React の `apiFetch` と同じ手順（CSRF Cookie → ログイン → `X-XSRF-TOKEN` 付きのリクエスト）で一連の流れを確かめています。失敗ジョブは miniredis 上の asynq で実際に archived タスクを作って確かめます
- 管理画面のテストは `cd admin && npx vitest run` で動きます（[admin/README.md](../admin/README.md)）
- MySQL を使う結合テスト（`internal/repository`）は、環境変数 `TEST_MYSQL_DSN` があるときだけ動きます。テスト用の DB を指定してください（テーブルの中身を消します）

```bash
docker compose up -d mysql
```

```bash
docker compose exec mysql mysql -uroot -proot -e "CREATE DATABASE IF NOT EXISTS go_slack_bot_test; GRANT ALL ON go_slack_bot_test.* TO 'app'@'%';"
```

```bash
TEST_MYSQL_DSN="app:password@tcp(127.0.0.1:3307)/go_slack_bot_test?parseTime=true&loc=UTC&multiStatements=true&time_zone=%27%2B00%3A00%27&charset=utf8mb4" go test ./...
```

## 品質チェック

CI と同じチェックをローカルで実行できます。

| チェック | コマンド |
|---|---|
| フォーマットの確認 | `gofmt -l .`（何も出なければ OK） |
| フォーマットの自動修正 | `gofmt -w .` |
| 静的解析 | `go vet ./...` |
| 静的解析（staticcheck） | `go run honnef.co/go/tools/cmd/staticcheck@v0.8.2 ./...` |
| 依存関係の整理 | `go mod tidy` |
| テスト（データ競合の検出付き） | `go test -race ./...` |

## CI（GitHub Actions）

`.github/workflows/ci.yml` で、`main` と `feature/**` への push、`main` 向けのプルリクエストのたびに次の 4 ジョブが並列で動きます。

| ジョブ | 内容 |
|---|---|
| `quality` | `go mod tidy` の差分確認、gofmt、`go vet`、staticcheck |
| `test` | MySQL を立てて `go test -race ./...`（結合テストを含む） |
| `admin` | 管理画面の oxlint（警告もエラー扱い）、Vitest、型チェックとビルド |
| `docker` | Docker イメージのビルド（管理画面が同梱されていることも確認） |

同じブランチに新しい push があると、古い実行はキャンセルされます。

## 開発の流れ

1. `main` から `feature/〇〇` ブランチを切る
2. 実装とテストを書き、上の品質チェックを通す
3. `docker compose up -d --build` で動作確認する
4. プルリクエストを作り、CI が通ったらマージする

コミットメッセージは `feat:`、`fix:`、`chore:`、`docs:`、`ci:`、`style:`、`test:` などのプレフィックスを付けています。

## マイグレーションを追加する

`internal/database/migrations/` に、番号を続けた SQL ファイルを追加します（例 `0006_add_xxx.sql`）。ファイル名の順に適用され、適用済みのものは `schema_migrations` に記録されます。1 ファイルに複数の文を書けます。ロールバックの仕組みはないので、戻すときは打ち消す SQL を新しいファイルとして追加してください。

## よく変える設定

| やりたいこと | 場所 |
|---|---|
| ボットの口調・ルールを変える | `internal/config/assistant.go` の `AssistantInstructions` |
| Claude へ送る履歴の量を変える | `internal/config/assistant.go` の `MaxHistoryTokens` |
| モデル・考える深さを変える | `.env` の `ANTHROPIC_MODEL`・`ANTHROPIC_EFFORT` |
| 永続化までの待ち時間（30 分）や実行間隔（5 分）を変える | `internal/job/job.go` の `InactiveAfter` / `DispatchInactiveCron` |
| ジョブの再試行回数・間隔を変える | `internal/job/job.go` の `MaxRetry` / `retryBackoff` |
| Redis に残す履歴の件数（20 件）・保持期間（24 時間）を変える | `internal/service/chat_history_service.go` の定数 |

設定を変えたら `docker compose up -d --build` で反映してください。
