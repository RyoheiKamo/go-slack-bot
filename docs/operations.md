# 運用手順

## 起動・停止

```bash
docker compose up -d --build
```

```bash
docker compose down
```

`docker compose down -v` は MySQL のボリュームも消えるので注意してください。

## ログ

すべてのコンテナが JSON 形式のログを標準出力に出します。`component`（`server` / `worker` / `scheduler` / `migrate`）でどのプロセスのログか分かります。

```bash
docker compose logs -f app worker scheduler
```

ログレベルは `.env` の `LOG_LEVEL`（`debug` / `info` / `warn` / `error`）で変えられます。

主なログメッセージ：

| メッセージ | 意味 |
|---|---|
| `Slack Event received` | メンションを受け付けてジョブを投入した |
| `Duplicate Slack event skipped` | Slack の再送を重複として無視した |
| `Slack event handling failed` | ジョブの投入などに失敗し、Slack に 500 を返した（Slack が再送する） |
| `ProcessSlackMessageJob started` | 返信処理を開始した |
| `Claude response generated` | Claude から回答を受け取った（モデル・トークン数・かかった時間を含む） |
| `Claude API request failed` | Claude API がエラーを返した（`status`・`error_type`・`request_id` を含む） |
| `Claude API connection failed` | Claude API に接続できなかった、または `ANTHROPIC_TIMEOUT` を超えた |
| `Claude declined to answer` | 安全性の判定で回答を断られた（`category` を含む） |
| `Claude response reached max_tokens` | 回答が `ANTHROPIC_MAX_TOKENS` に達して途中で切れた |
| `Conversation processing failed` | 返信処理に失敗し、エラーメッセージをスレッドに返信した |
| `Slack message sending failed` | Slack への返信が失敗した（`error` に Slack のエラーコード） |
| `Scheduled job enqueued` | scheduler が定期ジョブを投入した |
| `Inactive chat histories dispatched` | 永続化ジョブを投入した（`count` は件数） |
| `PersistChatHistoryJob completed` | 会話を MySQL に保存した |
| `… attempt failed, will retry` | ジョブが失敗し、再試行を待っている |
| `… failed` | ジョブが再試行し尽くして archived に移った |

## 管理ユーザー

管理画面のログインユーザーは `admin` コマンドで管理します。`users` テーブルのユーザーは全員が管理者扱いです。

| 操作 | コマンド |
|---|---|
| 作成 | `docker compose exec app /usr/local/bin/admin create-user <email> [--name=表示名]` |
| 一覧 | `docker compose exec app /usr/local/bin/admin list-users` |
| パスワード変更 | `docker compose exec app /usr/local/bin/admin change-password <email>` |
| 削除 | `docker compose exec app /usr/local/bin/admin delete-user <email> [--yes]` |

- パスワード（8 文字以上）は画面に表示せずに 2 回入力します
- **パスワードを変えたり、ユーザーを削除したりすると、そのユーザーのログイン中のセッションはすべて無効になります。** ブラウザは次の操作でログイン画面に戻ります
- 削除の前には確認が出ます（`y` で削除）。`--yes` を付けると確認しません。最後の 1 人を消すときは注意が出ます（`create-user` で作り直せます）
- `app` が止まっているときは、`exec` の代わりに `docker compose run --rm app /usr/local/bin/admin …` を使います

## キューワーカー

- 同時に 10 件まで処理します（`cmd/worker/main.go` の `concurrency`）
- ジョブは最大 3 回実行し、再試行の間隔は 5 / 15 / 30 秒、1 回の制限時間は 120 秒です（`internal/job/job.go`）
- 停止時は処理中のジョブが終わるまで最大 130 秒待ちます。`docker-compose.yml` の `stop_grace_period`（140 秒）はこれより長くしてください
- ワーカーは複数動かせます（`docker compose up -d --scale worker=2`）。同じスレッドの処理は Redis のロックで 1 件ずつになります
- **Go のコードや `.env` を変えたらコンテナを作り直してください**

```bash
docker compose up -d --build
```

## 失敗ジョブ

再試行し尽くしたジョブは asynq の **archived** に残ります（保持期間は asynq の既定で 90 日、最大 10,000 件）。

**管理画面の「失敗ジョブ」**（`/admin/failed-jobs`）で、一覧・エラー内容・ジョブの内容を確認し、再実行・削除できます。再実行と削除はログ（`Failed job retried from admin` / `Failed job deleted from admin`）に残ります。

asynq の CLI でも同じ操作ができます。CLI のインストール：

```bash
go install github.com/hibiken/asynq/tools/asynq@latest
```

Redis の接続先はホスト側のポート（6380）を指定します。

```bash
asynq --uri=localhost:6380 task ls --queue=default --state=archived
```

```bash
asynq --uri=localhost:6380 task run --queue=default --id=<task_id>
```

```bash
asynq --uri=localhost:6380 task delete --queue=default --id=<task_id>
```

キュー全体の状況は `asynq --uri=localhost:6380 dash` で見られます。ブラウザで見たい場合は [Asynqmon](https://github.com/hibiken/asynqmon) も使えます。

**再実行の前に原因を取り除いてください。**

### 会話履歴の永続化ジョブは自動で投入し直される

`chat_history:persist`（`PersistChatHistoryJob`）が失敗して archived に残っていても、定期ジョブ（5 分ごと）がその会話を見つけたときに、**失敗してから 5 分以上経っていれば archived のジョブを消して投入し直します**（再試行の回数もリセットされます）。ログには `PersistChatHistoryJob re-dispatched after failure` が `last_error` 付きで出ます。

- MySQL の一時的な障害などは、復旧すれば手を出さなくても保存されます
- 原因が残っている間は、5 分おきに失敗と投入し直しを繰り返します。`re-dispatched after failure` が続くときは `last_error` を見て原因を取り除いてください
- Redis の会話履歴は最終更新から 24 時間で消えます。それまでに保存できなかった会話は失われます（履歴が消えた後のジョブは何もせず成功し、繰り返しも止まります）
- 管理画面で永続化ジョブを「削除」しても、会話が Redis に残っている間は次の定期ジョブでまた投入されます

なお返信処理（`slack:process_message`）は、Claude API のエラーなど想定内の失敗ではジョブを失敗させず、エラーメッセージをスレッドに返信して終了します。Slack への返信の失敗もログ（`Slack message sending failed`）に残すだけで、ジョブは成功扱いです。archived に残るのは、MySQL や Redis の障害など想定外のエラーです。

## スケジューラ

`scheduler` コンテナが asynq のスケジューラを常駐させています。

| 頻度 | 処理 |
|---|---|
| 5 分ごと（UTC の `*/5 * * * *`） | 最終更新から 30 分以上経った会話の永続化ジョブを投入する |

スケジューラは定期ジョブを**投入するだけ**で、実際の処理は worker が行います。scheduler を複数動かすと、ジョブが重複して投入されるので 1 つだけにしてください（永続化ジョブ自体は重複しても安全です）。

## Redis の会話履歴を見る

開発・調査用のコマンドがあります。`.env` の `REDIS_ADDR`（ホスト側 `127.0.0.1:6380`）に接続します。

```bash
go run ./cmd/listhistory
```

```bash
go run ./cmd/showhistory <channel> <thread_ts>
```

## AI の使用量

リクエストごとのトークン数が `ai_usage_logs` に記録されます（`input_tokens` にはプロンプトキャッシュの分も含みます。`output_tokens` には思考の分も含みます）。OpenAI を使っていたころの記録（旧 `openai_usage_logs`）もそのまま残っており、`model` で見分けられます。例：日別・モデル別の集計。

```sql
SELECT DATE(requested_at) AS day, model, COUNT(*) AS requests, SUM(total_tokens) AS tokens
FROM ai_usage_logs
GROUP BY day, model
ORDER BY day DESC;
```

```bash
docker compose exec mysql mysql -u app -ppassword go_slack_bot
```

## トラブルシューティング

### メンションしても返信がない

上から順に確認します。

1. **イベントが届いているか**：`docker compose logs app` に `Slack Event received` が出ているか
   - 出ていない場合：トンネルが動いているか、Slack の Request URL が合っているか、ボットがチャンネルに招待されているか
   - 401 になっている場合：`SLACK_SIGNING_SECRET` が正しいか。サーバーの時刻が 5 分以上ずれていても拒否されます
2. **ワーカーが動いているか**：`docker compose ps` で `worker` が `Up` か、`docker compose logs worker` にエラーがないか
3. **Claude でエラーになっていないか**：`Claude API request failed` の `status` と `error_type` を確認（`401` は `ANTHROPIC_API_KEY`、`402` は利用枠、`404` は `ANTHROPIC_MODEL`、`429` / `529` は混雑）
4. **Slack への返信が失敗していないか**：`Slack message sending failed` が出ていないか（`error` が `invalid_auth` なら `SLACK_BOT_TOKEN`、`missing_scope` ならスコープ、`not_in_channel` ならチャンネルへの招待を確認）
5. **失敗ジョブに残っていないか**：`asynq task ls --state=archived`

### 同じメッセージに 2 回返信される

`event_id` による重複排除（Redis、10 分）が効いていない可能性があります。Redis が再起動していないか、複数の環境が同じ Slack アプリにつながっていないかを確認してください。

### 起動しない

- `migrate` が失敗していると、ほかの Go コンテナは起動しません。`docker compose logs migrate` を確認してください
- `required environment variables are not set` が出ている場合は、`.env` の必須項目（`SLACK_*`、`ANTHROPIC_API_KEY`）が空です

### 直近の会話が MySQL にない

会話は、最後のやり取りから 30 分以上経ってから MySQL に保存されます。それまでは Redis にだけあります。スケジューラが動いているかは `docker compose logs scheduler` で確認できます。
