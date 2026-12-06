# Go Slack Bot

Slack でメンションされると、スレッドの会話履歴をふまえて Claude（Anthropic API）で回答を生成し、同じスレッドに返信するボットです（Go 版）。構成は [ai-slack-bot](https://github.com/RyoheiKamo/ai-slack-bot)（Laravel 版）に揃えています（回答の生成は、Laravel 版が OpenAI、Go 版が Claude です）。

## 主な機能

- **Slack での会話**：`@ボット 質問` でスレッド内に回答。同じスレッドでは過去のやり取りを文脈として使う
- **会話のリセット**：`@ボット /reset` でそのスレッドの会話履歴を消去
- **会話履歴の保存**：直近の履歴は Redis に保持し、30 分やり取りがない会話は MySQL へ永続化
- **AI 使用量の記録**：リクエストごとのトークン数を `ai_usage_logs` に保存
- **Slack ユーザー / チャンネルの記録**：初回利用日時と最終利用日時を保存
- **管理画面**：会話履歴・Slack ユーザー・Slack チャンネルの閲覧、失敗ジョブの確認・再実行・削除（React の画面は Laravel 版と共通、管理 API は Go で実装）

## 技術スタック

| 領域 | 使用技術 |
|---|---|
| バックエンド | Go 1.27（標準の `net/http`・`log/slog`） |
| 管理画面 | React 19 + TypeScript + Vite（`admin/`。Laravel 版の画面をもとにしている） |
| ジョブキュー | [asynq](https://github.com/hibiken/asynq)（Redis ベース。再試行・失敗ジョブの保持・定期実行） |
| データストア | MySQL 8.4（永続データ）/ Redis 7（キュー・会話履歴・重複排除） |
| 外部 API | Slack Events API・Web API（`chat.postMessage`）/ Claude（Anthropic Messages API、公式 Go SDK） |
| 実行環境 | Docker Compose（migrate / app / worker / scheduler / mysql / redis） |
| CI | GitHub Actions（gofmt / go vet / staticcheck / go test / 管理画面の lint・テスト・ビルド / Docker ビルド） |

## 全体像

```mermaid
flowchart LR
    Slack[Slack] -- "app_mention イベント" --> App["app :8081<br/>署名検証・重複排除"]
    App -- "ジョブ投入" --> Redis[(Redis)]
    Redis --> Worker["worker"]
    Worker -- "回答生成" --> Claude[Claude API]
    Worker -- "スレッドに返信" --> Slack
    Worker <-- "会話履歴" --> Redis
    Scheduler["scheduler<br/>5 分ごと"] -- "定期ジョブ投入" --> Redis
    Worker -- "永続化" --> MySQL[(MySQL)]
    Admin["管理画面<br/>React"] -- "/api/admin/*" --> App
    App -- "一覧・詳細" --> MySQL
```

処理の詳細は [docs/architecture.md](docs/architecture.md) を参照してください。

## クイックスタート

前提：Docker Desktop

### 1. 環境変数を用意する

```bash
cp .env.example .env
```

`.env` の以下を設定します（Slack アプリの作り方は [docs/slack-app-setup.md](docs/slack-app-setup.md)）。

| 変数 | 内容 |
|---|---|
| `SLACK_BOT_TOKEN` | Slack アプリの Bot User OAuth Token（`xoxb-...`） |
| `SLACK_SIGNING_SECRET` | Slack アプリの Signing Secret |
| `ANTHROPIC_API_KEY` | Claude（Anthropic API）の API キー |
| `ANTHROPIC_MODEL` | 使用するモデル（既定値 `claude-opus-5-5`） |

そのほかの変数（`ANTHROPIC_EFFORT`、`ANTHROPIC_TIMEOUT`、`DB_*`、`REDIS_ADDR`、`LOG_LEVEL` など）は `.env.example` のコメントを参照してください。

OpenAI を使っていた版から更新するときは、`.env` の `OPENAI_*` を削除して `ANTHROPIC_API_KEY` を設定してください。使用量のテーブル（`openai_usage_logs`）は、起動時の `migrate` が `ai_usage_logs` に名前を変えます（記録は残ります）。

### 2. コンテナを起動する

```bash
docker compose up -d --build
```

起動時に `migrate` コンテナがマイグレーションを適用してから、`app` / `worker` / `scheduler` が起動します。

### 3. Slack から使う

`http://localhost:8081/api/slack/events` をトンネルで公開し、Slack アプリの Request URL に設定します（[docs/slack-app-setup.md](docs/slack-app-setup.md)）。

### 4. 管理画面を使う

管理ユーザーを作ります（パスワードを 2 回入力します）。

```bash
docker compose exec app /usr/local/bin/admin create-user admin@example.com
```

一覧・パスワード変更・削除のコマンドは [docs/operations.md](docs/operations.md#管理ユーザー) を参照してください。

http://localhost:8081/admin/ を開いてログインします。管理画面は Docker イメージのビルド時に一緒にビルドされ、`app` が配信します。

画面を開発するときは、Vite の開発サーバーを使うと変更がすぐ反映されます（前提：Node.js 24。http://localhost:5173/admin/ を開く）。

```bash
cd admin && npm install && npm run dev
```

詳しくは [admin/README.md](admin/README.md)、API の仕様は [docs/admin-api.md](docs/admin-api.md)、インターネットに公開する手順は [docs/deployment.md](docs/deployment.md) を参照してください。

## コンテナ構成

| サービス | 役割 | コマンド |
|---|---|---|
| `migrate` | マイグレーションを適用して終了する | `migrate` |
| `app` | HTTP サーバー（Slack のイベントを受け付けてジョブを投入する。管理画面と管理 API も提供する） | `server` |
| `worker` | キューワーカー（Slack メッセージ処理・会話履歴の永続化） | `worker` |
| `scheduler` | 定期処理（5 分ごとに非アクティブな会話の永続化ジョブを投入） | `scheduler` |
| `mysql` / `redis` | データベース / キュー・会話履歴 | — |

- Go のコンテナは同じイメージ（`go-slack-bot:local`）を共有し、起動するバイナリだけを変えています
- ホスト側のポートは `app` が 8081、`mysql` が 3307、`redis` が 6380 です（Laravel 版と同時に動かせるようにずらしています）
- Go のコンテナは MySQL / Redis のヘルスチェックとマイグレーションが通ってから起動し、異常終了時は自動で再起動します
- **Go のコードを変更したら `docker compose up -d --build` で作り直してください**

運用時の操作（ログ、失敗ジョブ、トラブルシューティング）は [docs/operations.md](docs/operations.md) を参照してください。

## ドキュメント

| ドキュメント | 内容 |
|---|---|
| [docs/architecture.md](docs/architecture.md) | 処理の流れ、Redis のデータ構造、DB テーブル、主要な型 |
| [docs/deployment.md](docs/deployment.md) | 本番公開（HTTPS、リバースプロキシ、管理画面の配信、チェックリスト） |
| [docs/admin-api.md](docs/admin-api.md) | 管理 API の仕様（認証、エンドポイント、Laravel 版との違い） |
| [admin/README.md](admin/README.md) | 管理画面（React）の起動とディレクトリ構成 |
| [docs/slack-app-setup.md](docs/slack-app-setup.md) | Slack アプリの作成とローカル環境への接続 |
| [docs/operations.md](docs/operations.md) | 運用手順（ログ、キュー、失敗ジョブ、スケジューラ、トラブルシューティング） |
| [docs/development.md](docs/development.md) | 開発の進め方（ディレクトリ構成、テスト、品質チェック、CI） |
