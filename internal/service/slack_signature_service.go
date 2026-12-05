package service

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"time"
)

// slackSignatureTolerance より時刻がずれたリクエストは拒否する（リプレイ攻撃対策）。
const slackSignatureTolerance = 5 * time.Minute

// SlackSignatureService は X-Slack-Signature を検証する。
type SlackSignatureService struct {
	signingSecret []byte
	now           func() time.Time
}

func NewSlackSignatureService(signingSecret string) *SlackSignatureService {
	return &SlackSignatureService{
		signingSecret: []byte(signingSecret),
		now:           time.Now,
	}
}

// Verify は署名が正しく、タイムスタンプが前後 5 分以内なら true を返す。
func (s *SlackSignatureService) Verify(timestamp, signature string, body []byte) bool {
	if timestamp == "" || signature == "" {
		return false
	}

	ts, err := strconv.ParseInt(timestamp, 10, 64)
	if err != nil {
		return false
	}

	diff := s.now().Sub(time.Unix(ts, 0))
	if diff < -slackSignatureTolerance || diff > slackSignatureTolerance {
		return false
	}

	mac := hmac.New(sha256.New, s.signingSecret)
	mac.Write([]byte("v0:" + timestamp + ":"))
	mac.Write(body)

	expected := "v0=" + hex.EncodeToString(mac.Sum(nil))

	return hmac.Equal([]byte(expected), []byte(signature))
}
