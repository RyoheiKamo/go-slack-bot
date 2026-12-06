# server / worker / scheduler / migrate / admin を 1 つのイメージにまとめてビルドする。
# docker-compose.yml の各サービスは command で起動するバイナリを選ぶ。

FROM golang:1.27 AS build

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/ ./cmd/...

FROM gcr.io/distroless/static-debian12:nonroot

COPY --from=build /out/ /usr/local/bin/

EXPOSE 8080

CMD ["/usr/local/bin/server"]
