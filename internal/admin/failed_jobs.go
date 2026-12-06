package admin

import (
	"encoding/json"
	"errors"
	"hash/fnv"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/hibiken/asynq"

	"github.com/RyoheiKamo/go-slack-bot/internal/job"
)

const (
	exceptionSummaryLength = 200
	failedJobConnection    = "redis"
	failedJobNotFound      = "指定された失敗ジョブは存在しません。"
)

// FailedJob は再試行し尽くして失敗したジョブ（asynq の archived タスク）。
type FailedJob struct {
	ID       string
	Queue    string
	Type     string
	Payload  []byte
	Error    string
	Retried  int
	MaxRetry int
	FailedAt time.Time
}

// FailedJobStore は失敗したジョブの一覧・再実行・削除を行う。
type FailedJobStore interface {
	// List は失敗日時が新しい順に返す。queue が空ならすべてのキュー。
	List(queue string) ([]FailedJob, error)
	// Find は ID で探す。なければ ErrFailedJobNotFound。
	Find(id string) (*FailedJob, error)
	// Retry はジョブを元のキューへ戻す（失敗ジョブからは消える）。
	Retry(job *FailedJob) error
	// Delete はジョブを消す。
	Delete(job *FailedJob) error
}

// ErrFailedJobNotFound は失敗ジョブが見つからないときのエラー。
var ErrFailedJobNotFound = errors.New("failed job not found")

// AsynqFailedJobStore は asynq の archived タスクを失敗ジョブとして扱う。
type AsynqFailedJobStore struct {
	inspector *asynq.Inspector
}

func NewAsynqFailedJobStore(inspector *asynq.Inspector) *AsynqFailedJobStore {
	return &AsynqFailedJobStore{inspector: inspector}
}

// listPageSize は asynq から一度に読む件数。
// archived タスクは asynq が上限（既定 10,000 件・90 日）で消すので、全件読んで並べ替える。
const listPageSize = 1000

func (s *AsynqFailedJobStore) queues(queue string) ([]string, error) {
	if queue != "" {
		return []string{queue}, nil
	}

	return s.inspector.Queues()
}

func (s *AsynqFailedJobStore) List(queue string) ([]FailedJob, error) {
	queues, err := s.queues(queue)
	if err != nil {
		return nil, err
	}

	var jobs []FailedJob

	for _, q := range queues {
		for page := 1; ; page++ {
			tasks, err := s.inspector.ListArchivedTasks(q, asynq.Page(page), asynq.PageSize(listPageSize))
			if errors.Is(err, asynq.ErrQueueNotFound) {
				break
			}

			if err != nil {
				return nil, err
			}

			for _, t := range tasks {
				jobs = append(jobs, fromTaskInfo(t))
			}

			if len(tasks) < listPageSize {
				break
			}
		}
	}

	slices.SortStableFunc(jobs, func(a, b FailedJob) int {
		if c := b.FailedAt.Compare(a.FailedAt); c != 0 {
			return c
		}

		return strings.Compare(b.ID, a.ID)
	})

	return jobs, nil
}

func (s *AsynqFailedJobStore) Find(id string) (*FailedJob, error) {
	queues, err := s.inspector.Queues()
	if err != nil {
		return nil, err
	}

	for _, q := range queues {
		info, err := s.inspector.GetTaskInfo(q, id)
		if errors.Is(err, asynq.ErrTaskNotFound) || errors.Is(err, asynq.ErrQueueNotFound) {
			continue
		}

		if err != nil {
			return nil, err
		}

		if info.State != asynq.TaskStateArchived {
			continue
		}

		j := fromTaskInfo(info)

		return &j, nil
	}

	return nil, ErrFailedJobNotFound
}

func (s *AsynqFailedJobStore) Retry(j *FailedJob) error {
	return notFoundIfMissing(s.inspector.RunTask(j.Queue, j.ID))
}

func (s *AsynqFailedJobStore) Delete(j *FailedJob) error {
	return notFoundIfMissing(s.inspector.DeleteTask(j.Queue, j.ID))
}

// notFoundIfMissing は、確認した後に別の操作で消された場合を ErrFailedJobNotFound にする。
func notFoundIfMissing(err error) error {
	if errors.Is(err, asynq.ErrTaskNotFound) || errors.Is(err, asynq.ErrQueueNotFound) {
		return ErrFailedJobNotFound
	}

	return err
}

func fromTaskInfo(t *asynq.TaskInfo) FailedJob {
	failedAt := t.LastFailedAt
	if failedAt.IsZero() {
		failedAt = time.Unix(0, 0)
	}

	return FailedJob{
		ID:       t.ID,
		Queue:    t.Queue,
		Type:     t.Type,
		Payload:  t.Payload,
		Error:    t.LastErr,
		Retried:  t.Retried,
		MaxRetry: t.MaxRetry,
		FailedAt: failedAt,
	}
}

type failedJobSummary struct {
	ID               int64  `json:"id"`
	UUID             string `json:"uuid"`
	Connection       string `json:"connection"`
	Queue            string `json:"queue"`
	JobName          string `json:"job_name"`
	ExceptionSummary string `json:"exception_summary"`
	FailedAt         string `json:"failed_at"`
}

type failedJobDetail struct {
	failedJobSummary
	Attempts  int    `json:"attempts"`
	MaxTries  int    `json:"max_tries"`
	Exception string `json:"exception"`
	Payload   string `json:"payload"`
}

func toFailedJobSummary(j *FailedJob) failedJobSummary {
	return failedJobSummary{
		ID:               numericID(j.ID),
		UUID:             j.ID,
		Connection:       failedJobConnection,
		Queue:            j.Queue,
		JobName:          job.JobName(j.Type),
		ExceptionSummary: exceptionSummary(j.Error),
		FailedAt:         j.FailedAt.UTC().Format("2006-01-02T15:04:05-07:00"),
	}
}

func toFailedJobDetail(j *FailedJob) failedJobDetail {
	return failedJobDetail{
		failedJobSummary: toFailedJobSummary(j),
		// 失敗した時点で Retried 回再試行しているので、実行回数はそれに最初の 1 回を足したもの
		Attempts:  j.Retried + 1,
		MaxTries:  j.MaxRetry + 1,
		Exception: j.Error,
		Payload:   prettyPayload(j),
	}
}

// numericID は管理画面の型（id: number）に合わせて、タスク ID から数値の ID を作る。
// JavaScript の Number で正確に表せる 53 ビットに収める。
func numericID(id string) int64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(id))

	return int64(h.Sum64() & (1<<53 - 1))
}

// exceptionSummary はエラーの 1 行目を 200 文字までにする（Laravel の Str::limit と同じく「...」を付ける）。
func exceptionSummary(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	line = strings.TrimRight(line, "\r")

	if utf8.RuneCountInString(line) <= exceptionSummaryLength {
		return line
	}

	runes := []rune(line)

	return strings.TrimRight(string(runes[:exceptionSummaryLength]), " ") + "..."
}

// prettyPayload はジョブの内容を読みやすい JSON にする。
func prettyPayload(j *FailedJob) string {
	var data any

	if len(j.Payload) > 0 {
		if err := json.Unmarshal(j.Payload, &data); err != nil {
			data = string(j.Payload)
		}
	}

	out, err := json.MarshalIndent(map[string]any{
		"uuid":        j.ID,
		"displayName": job.JobName(j.Type),
		"job":         j.Type,
		"queue":       j.Queue,
		"maxTries":    j.MaxRetry + 1,
		"attempts":    j.Retried + 1,
		"data":        data,
	}, "", "    ")
	if err != nil {
		return string(j.Payload)
	}

	return string(out)
}

// listFailedJobs は GET /api/admin/failed-jobs。
func (h *Handler) listFailedJobs(w http.ResponseWriter, r *http.Request) {
	jobs, err := h.failedJobs.List(r.URL.Query().Get("queue"))
	if err != nil {
		writeServerError(w, r, err)

		return
	}

	page := pageParam(r)
	start := min((page-1)*perPage, len(jobs))
	end := min(start+perPage, len(jobs))

	data := make([]failedJobSummary, 0, end-start)
	for i := start; i < end; i++ {
		data = append(data, toFailedJobSummary(&jobs[i]))
	}

	writeJSON(w, http.StatusOK, listResponse{Data: data, Meta: newMeta(page, len(jobs))})
}

func (h *Handler) findFailedJob(w http.ResponseWriter, r *http.Request) *FailedJob {
	j, err := h.failedJobs.Find(r.PathValue("uuid"))
	if errors.Is(err, ErrFailedJobNotFound) {
		writeMessage(w, http.StatusNotFound, failedJobNotFound)

		return nil
	}

	if err != nil {
		writeServerError(w, r, err)

		return nil
	}

	return j
}

// showFailedJob は GET /api/admin/failed-jobs/{uuid}。
func (h *Handler) showFailedJob(w http.ResponseWriter, r *http.Request) {
	j := h.findFailedJob(w, r)
	if j == nil {
		return
	}

	writeJSON(w, http.StatusOK, dataResponse{Data: toFailedJobDetail(j)})
}

// retryFailedJob は POST /api/admin/failed-jobs/{uuid}/retry。
func (h *Handler) retryFailedJob(w http.ResponseWriter, r *http.Request) {
	h.changeFailedJob(w, r, h.failedJobs.Retry, "Failed job retried from admin", func() {
		writeMessage(w, http.StatusAccepted, "ジョブを再実行キューへ投入しました。")
	})
}

// deleteFailedJob は DELETE /api/admin/failed-jobs/{uuid}。
func (h *Handler) deleteFailedJob(w http.ResponseWriter, r *http.Request) {
	h.changeFailedJob(w, r, h.failedJobs.Delete, "Failed job deleted from admin", func() {
		w.WriteHeader(http.StatusNoContent)
	})
}

func (h *Handler) changeFailedJob(w http.ResponseWriter, r *http.Request, action func(*FailedJob) error, logMessage string, respond func()) {
	j := h.findFailedJob(w, r)
	if j == nil {
		return
	}

	err := action(j)
	if errors.Is(err, ErrFailedJobNotFound) {
		writeMessage(w, http.StatusNotFound, failedJobNotFound)

		return
	}

	if err != nil {
		writeServerError(w, r, err)

		return
	}

	attrs := []any{"uuid", j.ID, "job_name", job.JobName(j.Type)}
	if u := userFrom(r.Context()); u != nil {
		attrs = append(attrs, "admin_user_id", u.ID)
	}

	slog.Info(logMessage, attrs...)

	respond()
}
