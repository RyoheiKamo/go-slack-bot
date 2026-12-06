// Package config は環境変数からアプリケーションの設定を読み込む。
package config

import (
	"errors"
	"fmt"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/hibiken/asynq"
	"github.com/redis/go-redis/v9"
)

// Config はアプリケーション全体の設定。
type Config struct {
	SlackBotToken      string
	SlackSigningSecret string

	SlackAPIBaseURL string

	Anthropic AnthropicConfig

	RedisAddr     string
	RedisPassword string
	RedisDB       int

	DB DBConfig

	HTTPAddr string

	Admin AdminConfig
}

// AdminConfig は管理 API の設定。
type AdminConfig struct {
	// SessionLifetime は最後の操作からログインが切れるまでの時間。
	SessionLifetime time.Duration
	// CookieSecure は Cookie に Secure 属性を付けるか（HTTPS で公開するときは true）。
	CookieSecure bool
	// StaticDir は管理画面のビルド結果（admin/dist）の場所。空なら管理画面を配信しない。
	StaticDir string
	// TrustedProxies は X-Forwarded-For を信用するリバースプロキシの IP / CIDR。
	TrustedProxies []netip.Prefix
}

// DBConfig は MySQL への接続設定。
type DBConfig struct {
	Host     string
	Port     string
	Database string
	Username string
	Password string
}

// DSN は go-sql-driver/mysql 用の接続文字列を返す。
// 時刻はすべて UTC で読み書きする。
func (c DBConfig) DSN(multiStatements bool) string {
	cfg := mysql.NewConfig()
	cfg.User = c.Username
	cfg.Passwd = c.Password
	cfg.Net = "tcp"
	cfg.Addr = c.Host + ":" + c.Port
	cfg.DBName = c.Database
	cfg.ParseTime = true
	cfg.Loc = time.UTC
	cfg.MultiStatements = multiStatements
	cfg.Params = map[string]string{
		"time_zone": "'+00:00'",
		"charset":   "utf8mb4",
	}

	return cfg.FormatDSN()
}

// Requirement はどの設定を必須とするか。コマンドごとに必要なものが違う。
type Requirement int

const (
	RequireSlackSigningSecret Requirement = 1 << iota
	RequireSlackBotToken
	RequireAnthropic
)

// AnthropicConfig は回答を生成する Claude（Anthropic API）の設定。
type AnthropicConfig struct {
	APIKey string
	// BaseURL は Claude API の URL（テスト用のサーバーに向けるときに変える）。
	BaseURL string
	Model   string
	// Effort は考える深さ（low / medium / high / xhigh / max）。
	Effort    string
	MaxTokens int64
	// Timeout は 1 回の回答生成にかける時間の上限（再試行を含む）。
	Timeout time.Duration
	// RefusalFallback は、安全性の判定で断られたときに API 側で別モデルに切り替えるかどうか。
	RefusalFallback bool
}

var validEfforts = map[string]bool{"low": true, "medium": true, "high": true, "xhigh": true, "max": true}

// Load は環境変数から設定を読み込み、required に含まれる項目が空ならエラーを返す。
func Load(required Requirement) (*Config, error) {
	timeout, err := durationSeconds("ANTHROPIC_TIMEOUT", 90)
	if err != nil {
		return nil, err
	}

	if timeout <= 0 {
		return nil, errors.New("ANTHROPIC_TIMEOUT must be positive")
	}

	maxTokens, err := intEnv("ANTHROPIC_MAX_TOKENS", 16000)
	if err != nil {
		return nil, err
	}

	if maxTokens <= 0 {
		return nil, errors.New("ANTHROPIC_MAX_TOKENS must be positive")
	}

	effort := envOr("ANTHROPIC_EFFORT", "medium")
	if !validEfforts[effort] {
		return nil, fmt.Errorf("ANTHROPIC_EFFORT must be one of low, medium, high, xhigh, max: %q", effort)
	}

	refusalFallback, err := boolEnv("ANTHROPIC_REFUSAL_FALLBACK", true)
	if err != nil {
		return nil, err
	}

	redisDB, err := intEnv("REDIS_DB", 0)
	if err != nil {
		return nil, err
	}

	sessionMinutes, err := intEnv("ADMIN_SESSION_LIFETIME", 120)
	if err != nil {
		return nil, err
	}

	if sessionMinutes <= 0 {
		return nil, errors.New("ADMIN_SESSION_LIFETIME must be positive")
	}

	cookieSecure, err := boolEnv("ADMIN_COOKIE_SECURE", false)
	if err != nil {
		return nil, err
	}

	trustedProxies, err := prefixesEnv("TRUSTED_PROXIES")
	if err != nil {
		return nil, err
	}

	cfg := &Config{
		SlackBotToken:      os.Getenv("SLACK_BOT_TOKEN"),
		SlackSigningSecret: os.Getenv("SLACK_SIGNING_SECRET"),
		SlackAPIBaseURL:    envOr("SLACK_API_BASE_URL", "https://slack.com/api"),
		Anthropic: AnthropicConfig{
			APIKey:          os.Getenv("ANTHROPIC_API_KEY"),
			BaseURL:         envOr("ANTHROPIC_BASE_URL", "https://api.anthropic.com"),
			Model:           envOr("ANTHROPIC_MODEL", "claude-opus-5-5"),
			Effort:          effort,
			MaxTokens:       int64(maxTokens),
			Timeout:         timeout,
			RefusalFallback: refusalFallback,
		},
		RedisAddr:     envOr("REDIS_ADDR", "localhost:6379"),
		RedisPassword: os.Getenv("REDIS_PASSWORD"),
		RedisDB:       redisDB,
		DB: DBConfig{
			Host:     envOr("DB_HOST", "localhost"),
			Port:     envOr("DB_PORT", "3306"),
			Database: envOr("DB_DATABASE", "go_slack_bot"),
			Username: envOr("DB_USERNAME", "app"),
			Password: os.Getenv("DB_PASSWORD"),
		},
		HTTPAddr: envOr("HTTP_ADDR", ":8080"),
		Admin: AdminConfig{
			SessionLifetime: time.Duration(sessionMinutes) * time.Minute,
			CookieSecure:    cookieSecure,
			StaticDir:       os.Getenv("ADMIN_STATIC_DIR"),
			TrustedProxies:  trustedProxies,
		},
	}

	var missing []string

	check := func(req Requirement, name, value string) {
		if required&req != 0 && value == "" {
			missing = append(missing, name)
		}
	}

	check(RequireSlackBotToken, "SLACK_BOT_TOKEN", cfg.SlackBotToken)
	check(RequireSlackSigningSecret, "SLACK_SIGNING_SECRET", cfg.SlackSigningSecret)
	check(RequireAnthropic, "ANTHROPIC_API_KEY", cfg.Anthropic.APIKey)

	if len(missing) > 0 {
		return nil, fmt.Errorf("required environment variables are not set: %v", missing)
	}

	return cfg, nil
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}

	return fallback
}

func intEnv(key string, fallback int) (int, error) {
	v := os.Getenv(key)
	if v == "" {
		return fallback, nil
	}

	n, err := strconv.Atoi(v)
	if err != nil {
		return 0, fmt.Errorf("invalid %s: %w", key, err)
	}

	return n, nil
}

func boolEnv(key string, fallback bool) (bool, error) {
	v := os.Getenv(key)
	if v == "" {
		return fallback, nil
	}

	b, err := strconv.ParseBool(v)
	if err != nil {
		return false, fmt.Errorf("invalid %s: %w", key, err)
	}

	return b, nil
}

// prefixesEnv はカンマ区切りの IP / CIDR（例 "10.0.0.0/8,127.0.0.1"）を読む。
func prefixesEnv(key string) ([]netip.Prefix, error) {
	var prefixes []netip.Prefix

	for _, v := range strings.Split(os.Getenv(key), ",") {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}

		if !strings.Contains(v, "/") {
			addr, err := netip.ParseAddr(v)
			if err != nil {
				return nil, fmt.Errorf("invalid %s: %w", key, err)
			}

			addr = addr.Unmap()
			prefixes = append(prefixes, netip.PrefixFrom(addr, addr.BitLen()))

			continue
		}

		p, err := netip.ParsePrefix(v)
		if err != nil {
			return nil, fmt.Errorf("invalid %s: %w", key, err)
		}

		prefixes = append(prefixes, p.Masked())
	}

	return prefixes, nil
}

func durationSeconds(key string, fallback int) (time.Duration, error) {
	n, err := intEnv(key, fallback)
	if err != nil {
		return 0, err
	}

	if n <= 0 {
		return 0, errors.New(key + " must be positive")
	}

	return time.Duration(n) * time.Second, nil
}

// RedisOptions は go-redis の接続設定を返す。
func (c *Config) RedisOptions() *redis.Options {
	return &redis.Options{
		Addr:     c.RedisAddr,
		Password: c.RedisPassword,
		DB:       c.RedisDB,
	}
}

// AsynqRedis は asynq の接続設定を返す。
func (c *Config) AsynqRedis() asynq.RedisClientOpt {
	return asynq.RedisClientOpt{
		Addr:     c.RedisAddr,
		Password: c.RedisPassword,
		DB:       c.RedisDB,
	}
}
