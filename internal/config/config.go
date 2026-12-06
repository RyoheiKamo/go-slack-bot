// Package config は環境変数からアプリケーションの設定を読み込む。
package config

import (
	"errors"
	"fmt"
	"os"
	"strconv"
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

	OpenAIAPIKey  string
	OpenAIModel   string
	OpenAITimeout time.Duration
	// OpenAIBaseURL は OpenAI API の URL（互換 API やテスト用のサーバーに向けるときに変える）。
	OpenAIBaseURL string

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
	RequireOpenAI
)

// Load は環境変数から設定を読み込み、required に含まれる項目が空ならエラーを返す。
func Load(required Requirement) (*Config, error) {
	timeout, err := durationSeconds("OPENAI_TIMEOUT", 30)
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

	cfg := &Config{
		SlackBotToken:      os.Getenv("SLACK_BOT_TOKEN"),
		SlackSigningSecret: os.Getenv("SLACK_SIGNING_SECRET"),
		SlackAPIBaseURL:    envOr("SLACK_API_BASE_URL", "https://slack.com/api"),
		OpenAIAPIKey:       os.Getenv("OPENAI_API_KEY"),
		OpenAIBaseURL:      envOr("OPENAI_BASE_URL", "https://api.openai.com/v1"),
		OpenAIModel:        envOr("OPENAI_MODEL", "gpt-5.6"),
		OpenAITimeout:      timeout,
		RedisAddr:          envOr("REDIS_ADDR", "localhost:6379"),
		RedisPassword:      os.Getenv("REDIS_PASSWORD"),
		RedisDB:            redisDB,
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
	check(RequireOpenAI, "OPENAI_API_KEY", cfg.OpenAIAPIKey)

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
