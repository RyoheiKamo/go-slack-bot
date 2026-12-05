# Slack アプリのセットアップ

ボットを Slack ワークスペースで動かすための、Slack アプリの作成手順です。

## 1. アプリを作る

1. https://api.slack.com/apps で **Create New App** → **From scratch** を選ぶ
2. アプリ名とインストール先のワークスペースを指定する

## 2. Bot Token のスコープを設定する

**OAuth & Permissions** → **Scopes** → **Bot Token Scopes** に次を追加します。

| スコープ | 用途 |
|---|---|
| `app_mentions:read` | ボットへのメンション（`app_mention` イベント）を受け取る |
| `chat:write` | スレッドへの返信（`chat.postMessage`） |

## 3. ワークスペースにインストールする

**OAuth & Permissions** → **Install to Workspace** を実行し、表示される **Bot User OAuth Token**（`xoxb-...`）を `.env` の `SLACK_BOT_TOKEN` に設定します。

**Basic Information** → **App Credentials** の **Signing Secret** を `SLACK_SIGNING_SECRET` に設定します。

```dotenv
SLACK_BOT_TOKEN=xoxb-...
SLACK_SIGNING_SECRET=...
```

`.env` を変えたら、コンテナを作り直して反映します。

```bash
docker compose up -d
```

## 4. ローカル環境を外部に公開する

Slack からのイベントはインターネット経由で届くため、ローカルで動かす場合は `localhost:8081` をトンネルで公開します。例：

```bash
ngrok http 8081
```

```bash
cloudflared tunnel --url http://localhost:8081
```

表示された `https://...` の URL を次の手順で使います。トンネルの設定ファイル置き場（`.ngrok/`、`.cloudflare/`）は `.gitignore` に入っています。

## 5. イベントの受信を設定する

**Event Subscriptions** を開き、**Enable Events** をオンにします。

- **Request URL**：`https://<公開URL>/api/slack/events`
  - 保存時に Slack が `url_verification` を送り、アプリが `challenge` を返すと **Verified** になります
  - 失敗する場合は `SLACK_SIGNING_SECRET` とトンネルの状態を確認してください（署名が合わないと 401 を返します）
  - 以前の `/slack/events` も互換のため受け付けます
- **Subscribe to bot events**：`app_mention` を追加

変更を保存すると、アプリの再インストールを求められる場合があります。

## 6. 動作確認

1. ボットを使いたいチャンネルに招待する（`/invite @アプリ名`）
2. `@アプリ名 こんにちは` と投稿する
3. 数秒でスレッドに返信が付けば成功です

返信が来ない場合は [operations.md のトラブルシューティング](operations.md#トラブルシューティング) を参照してください。

## 使い方

| 操作 | 動作 |
|---|---|
| `@アプリ名 質問` | スレッドに回答する。同じスレッドでは前のやり取りを文脈として使う |
| スレッド内で再度 `@アプリ名 質問` | 続きの質問として回答する |
| `@アプリ名 /reset` | そのスレッドの会話履歴を消去する |

ボットはメンションされたメッセージにだけ反応します。スレッド内でもメンションが必要です。
