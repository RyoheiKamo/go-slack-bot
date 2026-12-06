# server / worker / scheduler / migrate / admin を 1 つのイメージにまとめてビルドする。
# docker-compose.yml の各サービスは command で起動するバイナリを選ぶ。
# 管理画面（admin/）もここでビルドし、server が /admin/ で配信する。

FROM node:24-slim AS admin

WORKDIR /admin

COPY admin/package.json admin/package-lock.json ./
RUN npm ci --no-audit --no-fund

COPY admin/ ./
RUN npm run build

FROM golang:1.27 AS build

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/ ./cmd/...

FROM gcr.io/distroless/static-debian12:nonroot

COPY --from=build /out/ /usr/local/bin/
COPY --from=admin /admin/dist/ /usr/local/share/go-slack-bot/admin/

# 管理画面の配信元（空にすると配信しない）
ENV ADMIN_STATIC_DIR=/usr/local/share/go-slack-bot/admin

EXPOSE 8080

CMD ["/usr/local/bin/server"]
