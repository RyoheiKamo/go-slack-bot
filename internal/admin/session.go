// Package admin は管理画面（admin/ の React アプリ）が使う管理 API を提供する。
//
// 認証は Laravel Sanctum の SPA 認証と同じ手順にしている（React 側を変えずに使うため）。
//
//  1. GET /sanctum/csrf-cookie でセッション Cookie と XSRF-TOKEN Cookie を受け取る
//  2. POST / DELETE では XSRF-TOKEN Cookie の値を X-XSRF-TOKEN ヘッダーに入れて送る
//  3. POST /api/admin/login に成功すると、以降はセッション Cookie で認証される
//
// 未ログインは 401、CSRF トークンの不一致は 419 を返す。
package admin

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

const sessionKeyPrefix = "admin:session:"

// Session はブラウザ 1 つ分のセッション。UserID が 0 なら未ログイン。
type Session struct {
	ID        string `json:"-"`
	CSRFToken string `json:"csrf_token"`
	UserID    int64  `json:"user_id"`
	// PasswordFingerprint はログインしたときのパスワードハッシュから作った値。
	// パスワードが変わると一致しなくなり、そのセッションは使えなくなる。
	PasswordFingerprint string `json:"password_fingerprint,omitempty"`
}

// passwordFingerprint はパスワードハッシュ（bcrypt）から、セッションに入れる値を作る。
// ハッシュそのものを Redis に置かないように、さらに SHA-256 をとる。
func passwordFingerprint(passwordHash string) string {
	sum := sha256.Sum256([]byte("admin-session:" + passwordHash))

	return hex.EncodeToString(sum[:])
}

// SessionStore はセッションを Redis に保存する。最後のアクセスから ttl で消える。
type SessionStore struct {
	redis redis.UniversalClient
	ttl   time.Duration
}

func NewSessionStore(client redis.UniversalClient, ttl time.Duration) *SessionStore {
	return &SessionStore{redis: client, ttl: ttl}
}

// New は未ログインの新しいセッションを作る。
func (s *SessionStore) New(ctx context.Context) (*Session, error) {
	id, err := randomToken()
	if err != nil {
		return nil, err
	}

	csrf, err := randomToken()
	if err != nil {
		return nil, err
	}

	sess := &Session{ID: id, CSRFToken: csrf}

	if err := s.Save(ctx, sess); err != nil {
		return nil, err
	}

	return sess, nil
}

// Get はセッションを返す。見つからなければ nil を返す。読むたびに有効期限を延ばす。
func (s *SessionStore) Get(ctx context.Context, id string) (*Session, error) {
	if id == "" {
		return nil, nil
	}

	value, err := s.redis.GetEx(ctx, sessionKeyPrefix+id, s.ttl).Result()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("get session: %w", err)
	}

	var sess Session
	if err := json.Unmarshal([]byte(value), &sess); err != nil {
		return nil, nil
	}

	sess.ID = id

	return &sess, nil
}

// Save はセッションを保存する。
func (s *SessionStore) Save(ctx context.Context, sess *Session) error {
	value, err := json.Marshal(sess)
	if err != nil {
		return err
	}

	if err := s.redis.Set(ctx, sessionKeyPrefix+sess.ID, value, s.ttl).Err(); err != nil {
		return fmt.Errorf("save session: %w", err)
	}

	return nil
}

// Destroy はセッションを消す。
func (s *SessionStore) Destroy(ctx context.Context, id string) error {
	return s.redis.Del(ctx, sessionKeyPrefix+id).Err()
}

// TTL はセッションの有効期間を返す。
func (s *SessionStore) TTL() time.Duration { return s.ttl }

func randomToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}

	return base64.RawURLEncoding.EncodeToString(b), nil
}

// LoginLimiter はログインの試行回数を、メールアドレスと IP の組ごとに制限する。
type LoginLimiter struct {
	redis  redis.UniversalClient
	limit  int64
	window time.Duration
}

func NewLoginLimiter(client redis.UniversalClient, limit int64, window time.Duration) *LoginLimiter {
	return &LoginLimiter{redis: client, limit: limit, window: window}
}

// Hit は試行を 1 回数え、上限を超えていれば false と再試行までの時間を返す。
func (l *LoginLimiter) Hit(ctx context.Context, key string) (bool, time.Duration, error) {
	k := "admin:login-attempts:" + key

	n, err := l.redis.Incr(ctx, k).Result()
	if err != nil {
		return false, 0, fmt.Errorf("count login attempts: %w", err)
	}

	// 最初の試行から window の間を数える
	if n == 1 {
		if err := l.redis.Expire(ctx, k, l.window).Err(); err != nil {
			return false, 0, fmt.Errorf("count login attempts: %w", err)
		}
	}

	if n <= l.limit {
		return true, 0, nil
	}

	ttl, err := l.redis.TTL(ctx, k).Result()
	if err != nil || ttl < 0 {
		ttl = l.window
	}

	return false, ttl, nil
}
