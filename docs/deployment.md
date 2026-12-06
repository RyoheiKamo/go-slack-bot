# 本番公開

管理画面を含めて、インターネットに公開するときの手順です。

## 構成

```mermaid
flowchart LR
    Browser["ブラウザ<br/>管理画面"] -- "HTTPS" --> Proxy["リバースプロキシ<br/>Caddy / nginx など<br/>TLS 終端"]
    Slack[Slack] -- "HTTPS" --> Proxy
    Proxy -- "HTTP" --> App["app :8080<br/>/admin/ 管理画面<br/>/api/admin/* 管理 API<br/>/api/slack/events"]
```

- **管理画面は `app`（Go サーバー）が `/admin/` で配信します。** Docker イメージのビルド時に `admin/` をビルドして同梱しているので、Node.js のサーバーは不要です
- 管理画面・管理 API・Slack のイベント受付が同じオリジンになるので、Cookie による認証がそのまま使えます（CORS の設定は不要）
- Go サーバーは HTTP だけを話します。**HTTPS はリバースプロキシで終端してください**

## 管理画面の配信

| パス | 返すもの |
|---|---|
| `/admin` | `/admin/` へリダイレクト |
| `/admin/assets/*` | ビルドした JS / CSS（ファイル名にハッシュが入るので 1 年キャッシュ） |
| `/admin/favicon.svg` など | ビルド結果のファイル |
| 上記以外の `/admin/*` | `index.html`（`/admin/conversations/12` などを直接開いても表示できるように） |

- 見つからない JS・画像など（拡張子付きのパス）は `404` で、HTML は返しません
- 画面には `Content-Security-Policy`（同じオリジンの JS / CSS だけを許可、`frame-ancestors 'none'`）、`X-Frame-Options: DENY`、`X-Content-Type-Options: nosniff`、`Referrer-Policy: same-origin` を付けます
- 配信元のディレクトリは `ADMIN_STATIC_DIR` で指定します。Docker イメージでは `/usr/local/share/go-slack-bot/admin` が設定済みです。空にすると管理画面を配信しません（管理 API は動きます）

## 設定

`.env` に次を設定します。

| 変数 | 本番での値 | 内容 |
|---|---|---|
| `ADMIN_COOKIE_SECURE` | `true` | Cookie に `Secure` 属性を付け、HTTPS のときだけ送らせる |
| `TRUSTED_PROXIES` | リバースプロキシの IP / CIDR | このプロキシからの `X-Forwarded-For` を信用し、ログイン試行の制限とログに本当の接続元 IP を使う |
| `ADMIN_SESSION_LIFETIME` | 必要に応じて（既定 120） | 最後の操作からログインが切れるまでの分数 |
| `DB_PASSWORD` | 推測されにくい値 | MySQL のパスワード（MySQL のデータを作る前に決める） |

`TRUSTED_PROXIES` の例：

- プロキシを同じ Docker ネットワークのコンテナで動かす、またはホストで動かして公開ポートへ転送する場合：`172.16.0.0/12`（Docker の既定のアドレス範囲）
- プロキシが同じホストの `127.0.0.1` から直接つなぐ場合：`127.0.0.1`

未設定だと `X-Forwarded-For` は使いません。プロキシの後ろで未設定のままにすると、ログイン試行の制限がすべて「プロキシの IP」で数えられ、同じメールアドレスへの失敗が全員分まとめて数えられます。逆に、利用者が直接つなげる経路があるのに広い範囲を指定すると、`X-Forwarded-For` を偽装できてしまうので注意してください。

## リバースプロキシの例

### Caddy

証明書の取得・更新を自動で行います。`X-Forwarded-For` も自動で付けます。

```text
bot.example.com {
	reverse_proxy 127.0.0.1:8081
}
```

### nginx

```nginx
server {
    listen 443 ssl;
    server_name bot.example.com;

    ssl_certificate     /etc/letsencrypt/live/bot.example.com/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/bot.example.com/privkey.pem;

    location / {
        proxy_pass http://127.0.0.1:8081;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
    }
}

server {
    listen 80;
    server_name bot.example.com;
    return 301 https://$host$request_uri;
}
```

Slack アプリの Request URL は `https://bot.example.com/api/slack/events`、管理画面は `https://bot.example.com/admin/` になります。

## 公開前のチェックリスト

- [ ] `.env` に `ADMIN_COOKIE_SECURE=true` と `TRUSTED_PROXIES` を設定した
- [ ] `DB_PASSWORD` を推測されにくい値にした
- [ ] `docker-compose.yml` のポート公開を絞った。`app`（8081）はリバースプロキシからだけつながるように `127.0.0.1:8081:8080` にする。`mysql`（3307）・`redis`（6380）は外に公開しない
- [ ] `docker compose up -d --build` でイメージを作り直した（管理画面もこのときビルドされる）
- [ ] 管理ユーザーを作った：`docker compose exec app /usr/local/bin/admin create-user <email>`
- [ ] `https://<ドメイン>/admin/` でログインでき、ブラウザの開発者ツールで Cookie に `Secure` が付いていることを確かめた
- [ ] Slack アプリの Request URL を本番のドメインに変えた

## 管理画面を更新する

`admin/` を変更したら、イメージを作り直すだけで反映されます。

```bash
docker compose up -d --build app
```

`index.html` はキャッシュさせない（`Cache-Control: no-cache`）ため、ブラウザを再読み込みすれば新しい画面になります。
