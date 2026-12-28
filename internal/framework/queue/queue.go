// Package queue implements a Redis Streams backed job queue with retries,
// exponential backoff, delayed dispatch, and a Postgres failed_jobs table.
//
// Streams preserve at-least-once delivery across consumer restarts through the
// consumer group pending list and explicit XACK. Failed jobs after
// max_attempts are archived in Postgres (failed_jobs) so operators can inspect
// and retry them with the goisan CLI, mirroring Laravel's queue:failed tools.
package queue

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

// Handler executes one job payload. Returning an error triggers a retry until
// the job reaches max_attempts.
type Handler func(ctx context.Context, payload json.RawMessage) error

const (
	// DefaultQueue is the queue used when none is specified.
	DefaultQueue = "default"
	// DefaultMaxAttempts is the retry ceiling for a job.
	DefaultMaxAttempts = 3
	// DefaultBackoff is the delay before the first retry; it doubles after each
	// failure and is capped at maxBackoff.
	DefaultBackoff = 5 * time.Second
	// DefaultJobTimeout bounds a single handler invocation.
	DefaultJobTimeout = 60 * time.Second
	maxBackoff        = 5 * time.Minute
	workerGroup       = "workers"
	readBlock         = 2 * time.Second
	promoteInterval   = 500 * time.Millisecond
	promoteBatch      = 50
)

// Options for a single dispatch.
type jobOptions struct {
	maxAttempts int
	backoff     time.Duration
	delay       time.Duration
	timeout     time.Duration
}

// JobOption customises one dispatched job.
type JobOption func(*jobOptions)

// MaxAttempts overrides the default retry ceiling for a job.
func MaxAttempts(n int) JobOption {
	return func(o *jobOptions) {
		if n > 0 {
			o.maxAttempts = n
		}
	}
}

// Backoff sets the base delay before the first retry (doubles afterwards).
func Backoff(d time.Duration) JobOption {
	return func(o *jobOptions) {
		if d > 0 {
			o.backoff = d
		}
	}
}

// Delay postpones first availability of the job by d.
func Delay(d time.Duration) JobOption {
	return func(o *jobOptions) {
		if d > 0 {
			o.delay = d
		}
	}
}

// Timeout bounds a single handler invocation.
func Timeout(d time.Duration) JobOption {
	return func(o *jobOptions) {
		if d > 0 {
			o.timeout = d
		}
	}
}

// QueueOption configures the Queue at construction.
type QueueOption func(*Queue)

// WithDB wires the Postgres pool used for the failed_jobs table.
func WithDB(db *sql.DB) QueueOption {
	return func(q *Queue) { q.db = db }
}

// WithLogger sets the structured logger.
func WithLogger(log *slog.Logger) QueueOption {
	return func(q *Queue) {
		if log != nil {
			q.log = log
		}
	}
}

// Queue is the producer side plus the shared connection state for workers.
type Queue struct {
	rdb    *redis.Client
	db     *sql.DB
	prefix string
	log    *slog.Logger

	mu       sync.RWMutex
	handlers map[string]Handler
}

// New constructs a Queue. prefix should match the app's Redis key prefix.
func New(rdb *redis.Client, prefix string, opts ...QueueOption) *Queue {
	q := &Queue{
		rdb:      rdb,
		prefix:   prefix,
		log:      slog.Default(),
		handlers: make(map[string]Handler),
	}
	for _, opt := range opts {
		opt(q)
	}
	return q
}

// Register binds a job name to its handler. It panics on duplicate names so
// wiring mistakes fail fast at boot.
func (q *Queue) Register(name string, h Handler) {
	if name == "" || h == nil {
		panic("queue: Register requires a name and handler")
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if _, exists := q.handlers[name]; exists {
		panic("queue: duplicate handler for " + name)
	}
	q.handlers[name] = h
}

func (q *Queue) handler(name string) Handler {
	q.mu.RLock()
	defer q.mu.RUnlock()
	return q.handlers[name]
}

// Dispatch enqueues a job on queueName. It satisfies the application's
// JobDispatcher contract (no options).
func (q *Queue) Dispatch(ctx context.Context, queueName, name string, payload any) error {
	if queueName == "" {
		queueName = DefaultQueue
	}
	return q.Enqueue(ctx, queueName, name, payload)
}

// Enqueue marshals payload and pushes it to the stream, or to the delayed
// sorted set when Delay was requested.
func (q *Queue) Enqueue(ctx context.Context, queueName, name string, payload any, opts ...JobOption) error {
	if queueName == "" {
		queueName = DefaultQueue
	}
	if name == "" {
		return errors.New("queue: job name is required")
	}
	if payload == nil {
		payload = struct{}{}
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("queue: marshal payload: %w", err)
	}
	o := jobOptions{maxAttempts: DefaultMaxAttempts, backoff: DefaultBackoff, timeout: DefaultJobTimeout}
	for _, opt := range opts {
		opt(&o)
	}
	job := job{
		Name:        name,
		Payload:     string(raw),
		Attempts:    0,
		MaxAttempts: o.maxAttempts,
		BackoffMS:   o.backoff.Milliseconds(),
		TimeoutMS:   o.timeout.Milliseconds(),
	}
	if o.delay > 0 {
		member, err := json.Marshal(job)
		if err != nil {
			return fmt.Errorf("queue: marshal delayed job: %w", err)
		}
		readyAt := float64(time.Now().Add(o.delay).UnixMilli())
		if err := q.rdb.ZAdd(ctx, q.delayedKey(queueName), redis.Z{Score: readyAt, Member: string(member)}).Err(); err != nil {
			return fmt.Errorf("queue: schedule delayed job: %w", err)
		}
		return nil
	}
	if err := q.pushStream(ctx, queueName, job); err != nil {
		return fmt.Errorf("queue: push job: %w", err)
	}
	return nil
}

func (q *Queue) pushStream(ctx context.Context, queueName string, j job) error {
	args := &redis.XAddArgs{
		Stream: q.streamKey(queueName),
		Values: map[string]any{
			"name":         j.Name,
			"payload":      j.Payload,
			"attempts":     strconv.Itoa(j.Attempts),
			"max_attempts": strconv.Itoa(j.MaxAttempts),
			"backoff_ms":   strconv.FormatInt(j.BackoffMS, 10),
			"timeout_ms":   strconv.FormatInt(j.TimeoutMS, 10),
		},
	}
	return q.rdb.XAdd(ctx, args).Err()
}

func (q *Queue) streamKey(queueName string) string  { return q.prefix + "queue:" + queueName }
func (q *Queue) delayedKey(queueName string) string { return q.prefix + "queue:delayed:" + queueName }

// job is the wire representation of a stream entry.
type job struct {
	Name        string `json:"name"`
	Payload     string `json:"payload"`
	Attempts    int    `json:"attempts"`
	MaxAttempts int    `json:"max_attempts"`
	BackoffMS   int64  `json:"backoff_ms"`
	TimeoutMS   int64  `json:"timeout_ms"`
}

func decodeJob(values map[string]any) (job, bool) {
	j := job{MaxAttempts: DefaultMaxAttempts, BackoffMS: DefaultBackoff.Milliseconds(), TimeoutMS: DefaultJobTimeout.Milliseconds()}
	name, _ := values["name"].(string)
	if name == "" {
		return j, false
	}
	j.Name = name
	j.Payload, _ = values["payload"].(string)
	if v, ok := values["attempts"].(string); ok {
		j.Attempts, _ = strconv.Atoi(v)
	}
	if v, ok := values["max_attempts"].(string); ok {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			j.MaxAttempts = n
		}
	}
	if v, ok := values["backoff_ms"].(string); ok {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n >= 0 {
			j.BackoffMS = n
		}
	}
	if v, ok := values["timeout_ms"].(string); ok {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
			j.TimeoutMS = n
		}
	}
	return j, true
}

// Worker consumes one or more queues with a fixed concurrency per queue.
type Worker struct {
	Queue       *Queue
	Queues      []string
	Concurrency int
	Consumer    string
	Logger      *slog.Logger
	// Metrics receives (queue, outcome) with outcome in
	// processed|retried|failed|released.
	Metrics func(queueName, outcome string)
}

// Run blocks until ctx is cancelled. It starts a delayed-job promoter and
// Concurrency reader goroutines for every queue, then waits for them to drain.
func (w *Worker) Run(ctx context.Context) error {
	if w.Queue == nil {
		return errors.New("queue: worker requires a Queue")
	}
	queues := w.Queues
	if len(queues) == 0 {
		queues = []string{DefaultQueue}
	}
	conc := w.Concurrency
	if conc < 1 {
		conc = 1
	}
	consumer := w.Consumer
	if consumer == "" {
		consumer = "worker-" + uuid.NewString()[:8]
	}
	if w.Logger == nil {
		w.Logger = w.Queue.log
	}

	var wg sync.WaitGroup
	for _, qn := range queues {
		qn := qn
		// Ensure the consumer group exists (ignore BUSYGROUP).
		if err := w.Queue.rdb.XGroupCreateMkStream(ctx, w.Queue.streamKey(qn), workerGroup, "0").Err(); err != nil {
			if !isBusyGroup(err) && ctx.Err() == nil {
				return fmt.Errorf("queue: create group for %s: %w", qn, err)
			}
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			w.promoteLoop(ctx, qn)
		}()
		for i := 0; i < conc; i++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				w.consumeLoop(ctx, qn, fmt.Sprintf("%s-%d", consumer, id))
			}(i)
		}
	}
	wg.Wait()
	return nil
}

func isBusyGroup(err error) bool {
	return err != nil && len(err.Error()) >= 9 && err.Error()[:9] == "BUSYGROUP"
}

func (w *Worker) observe(queueName, outcome string) {
	if w.Metrics != nil {
		w.Metrics(queueName, outcome)
	}
}

func (w *Worker) promoteLoop(ctx context.Context, queueName string) {
	ticker := time.NewTicker(promoteInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			w.promoteDue(ctx, queueName)
		}
	}
}

// promoteDue moves delayed jobs whose ready-at score has passed into the
// stream. ZREM is only issued after a successful XADD so a crash in between
// re-promotes the same job (at-least-once).
func (w *Worker) promoteDue(ctx context.Context, queueName string) {
	key := w.Queue.delayedKey(queueName)
	now := strconv.FormatInt(time.Now().UnixMilli(), 10)
	members, err := w.Queue.rdb.ZRangeArgs(ctx, redis.ZRangeArgs{
		Key:     key,
		Start:   "-inf",
		Stop:    now,
		ByScore: true,
		Count:   promoteBatch,
	}).Result()
	if err != nil || len(members) == 0 {
		return
	}
	for _, member := range members {
		var j job
		if err := json.Unmarshal([]byte(member), &j); err != nil || j.Name == "" {
			_ = w.Queue.rdb.ZRem(ctx, key, member).Err()
			continue
		}
		if err := w.Queue.pushStream(ctx, queueName, j); err != nil {
			w.Logger.Warn("queue: promote delayed job failed", "queue", queueName, "error", err)
			continue
		}
		_ = w.Queue.rdb.ZRem(ctx, key, member).Err()
	}
}

func (w *Worker) consumeLoop(ctx context.Context, queueName, consumer string) {
	stream := w.Queue.streamKey(queueName)
	for {
		if ctx.Err() != nil {
			return
		}
		res, err := w.Queue.rdb.XReadGroup(ctx, &redis.XReadGroupArgs{
			Group:    workerGroup,
			Consumer: consumer,
			Streams:  []string{stream, ">"},
			Count:    1,
			Block:    readBlock,
		}).Result()
		if err != nil {
			if errors.Is(err, redis.Nil) {
				continue
			}
			if ctx.Err() != nil {
				return
			}
			w.Logger.Warn("queue: read failed", "queue", queueName, "error", err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Second):
			}
			continue
		}
		for _, s := range res {
			for _, msg := range s.Messages {
				w.process(ctx, queueName, stream, msg)
			}
		}
	}
}

func (w *Worker) process(ctx context.Context, queueName, stream string, msg redis.XMessage) {
	ack := func() {
		if err := w.Queue.rdb.XAck(ctx, stream, workerGroup, msg.ID).Err(); err != nil && ctx.Err() == nil {
			w.Logger.Warn("queue: ack failed", "queue", queueName, "id", msg.ID, "error", err)
		}
	}
	j, ok := decodeJob(msg.Values)
	if !ok {
		w.Logger.Error("queue: malformed message dropped", "queue", queueName, "id", msg.ID)
		ack()
		_ = w.Queue.rdb.XDel(ctx, stream, msg.ID).Err()
		w.observe(queueName, "failed")
		return
	}
	h := w.Queue.handler(j.Name)
	if h == nil {
		w.archive(ctx, queueName, j, fmt.Errorf("queue: no handler registered for %q", j.Name))
		ack()
		_ = w.Queue.rdb.XDel(ctx, stream, msg.ID).Err()
		w.observe(queueName, "failed")
		return
	}

	timeout := time.Duration(j.TimeoutMS) * time.Millisecond
	if timeout <= 0 {
		timeout = DefaultJobTimeout
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	err := safeRun(runCtx, h, json.RawMessage(j.Payload))
	cancel()

	if err == nil {
		ack()
		_ = w.Queue.rdb.XDel(ctx, stream, msg.ID).Err()
		w.observe(queueName, "processed")
		return
	}
	// Shutdown interrupts are not job failures: leave the message pending so
	// it can be reclaimed, and stop without acking.
	if ctx.Err() != nil {
		w.observe(queueName, "released")
		return
	}

	j.Attempts++
	if j.Attempts < j.MaxAttempts {
		backoff := time.Duration(float64(j.BackoffMS)*math.Pow(2, float64(j.Attempts-1))) * time.Millisecond
		if backoff > maxBackoff {
			backoff = maxBackoff
		}
		if backoff <= 0 {
			backoff = DefaultBackoff
		}
		member, mErr := json.Marshal(j)
		if mErr == nil {
			score := float64(time.Now().Add(backoff).UnixMilli())
			if zErr := w.Queue.rdb.ZAdd(ctx, w.Queue.delayedKey(queueName), redis.Z{Score: score, Member: string(member)}).Err(); zErr != nil {
				w.Logger.Warn("queue: requeue failed", "queue", queueName, "job", j.Name, "error", zErr)
				w.archive(ctx, queueName, j, errors.Join(err, zErr))
				w.observe(queueName, "failed")
			} else {
				w.observe(queueName, "retried")
			}
		}
		ack()
		_ = w.Queue.rdb.XDel(ctx, stream, msg.ID).Err()
		return
	}
	w.archive(ctx, queueName, j, err)
	ack()
	_ = w.Queue.rdb.XDel(ctx, stream, msg.ID).Err()
	w.observe(queueName, "failed")
}

// safeRun converts handler panics into errors so a buggy job cannot crash the
// worker process.
func safeRun(ctx context.Context, h Handler, payload json.RawMessage) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("queue: handler panic: %v", p)
		}
	}()
	return h(ctx, payload)
}

// archive records a permanently failed job in Postgres failed_jobs.
func (w *Worker) archive(ctx context.Context, queueName string, j job, cause error) {
	w.Logger.Error("queue: job failed", "queue", queueName, "job", j.Name, "attempts", j.Attempts, "error", cause)
	if w.Queue.db == nil {
		w.Logger.Error("queue: failed_jobs unavailable (no database wired)", "job", j.Name)
		return
	}
	envelope, err := json.Marshal(failedEnvelope{Name: j.Name, Payload: json.RawMessage(j.Payload)})
	if err != nil {
		envelope = []byte(`{}`)
	}
	insertCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_, err = w.Queue.db.ExecContext(insertCtx,
		`INSERT INTO failed_jobs (uuid, queue, payload, exception) VALUES ($1, $2, $3, $4)`,
		uuid.NewString(), queueName, string(envelope), cause.Error())
	if err != nil {
		w.Logger.Error("queue: could not write failed_jobs", "job", j.Name, "error", err)
	}
}

type failedEnvelope struct {
	Name    string          `json:"name"`
	Payload json.RawMessage `json:"payload"`
}

// FailedJob is one row of the failed_jobs archive.
type FailedJob struct {
	ID        int64     `json:"id"`
	UUID      string    `json:"uuid"`
	Queue     string    `json:"queue"`
	Payload   string    `json:"payload"`
	Exception string    `json:"exception"`
	FailedAt  time.Time `json:"failed_at"`
}

// ListFailed returns the newest failed jobs first.
func (q *Queue) ListFailed(ctx context.Context, limit int) ([]FailedJob, error) {
	if q.db == nil {
		return nil, errors.New("queue: no database wired")
	}
	if limit <= 0 || limit > 500 {
		limit = 50
	}
	rows, err := q.db.QueryContext(ctx,
		`SELECT id, uuid::text, queue, payload, exception, failed_at
		   FROM failed_jobs ORDER BY failed_at DESC LIMIT $1`, limit)
	if err != nil {
		return nil, fmt.Errorf("queue: list failed jobs: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []FailedJob
	for rows.Next() {
		var f FailedJob
		var payload []byte
		if err := rows.Scan(&f.ID, &f.UUID, &f.Queue, &payload, &f.Exception, &f.FailedAt); err != nil {
			return nil, fmt.Errorf("queue: scan failed job: %w", err)
		}
		f.Payload = string(payload)
		out = append(out, f)
	}
	return out, rows.Err()
}

// RetryFailed re-dispatches one archived job by UUID and removes it from the
// archive on success.
func (q *Queue) RetryFailed(ctx context.Context, jobUUID string) error {
	if q.db == nil {
		return errors.New("queue: no database wired")
	}
	var queueName string
	var payload []byte
	err := q.db.QueryRowContext(ctx,
		`SELECT queue, payload FROM failed_jobs WHERE uuid = $1`, jobUUID).Scan(&queueName, &payload)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("queue: failed job %s: %w", jobUUID, ErrFailedJobNotFound)
		}
		return fmt.Errorf("queue: load failed job: %w", err)
	}
	var env failedEnvelope
	if err := json.Unmarshal(payload, &env); err != nil || env.Name == "" {
		return fmt.Errorf("queue: failed job %s has an unreadable payload", jobUUID)
	}
	if err := q.Enqueue(ctx, queueName, env.Name, env.Payload); err != nil {
		return fmt.Errorf("queue: retry failed job: %w", err)
	}
	if _, err := q.db.ExecContext(ctx, `DELETE FROM failed_jobs WHERE uuid = $1`, jobUUID); err != nil {
		return fmt.Errorf("queue: delete retried job: %w", err)
	}
	return nil
}

// RetryAllFailed retries every archived job and returns how many were
// re-dispatched. Jobs that cannot be decoded are left in place.
func (q *Queue) RetryAllFailed(ctx context.Context) (int, error) {
	jobs, err := q.ListFailed(ctx, 500)
	if err != nil {
		return 0, err
	}
	n := 0
	var firstErr error
	for _, f := range jobs {
		if err := q.RetryFailed(ctx, f.UUID); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		n++
	}
	return n, firstErr
}

// FlushFailed deletes all archived jobs.
func (q *Queue) FlushFailed(ctx context.Context) (int64, error) {
	if q.db == nil {
		return 0, errors.New("queue: no database wired")
	}
	res, err := q.db.ExecContext(ctx, `DELETE FROM failed_jobs`)
	if err != nil {
		return 0, fmt.Errorf("queue: flush failed jobs: %w", err)
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// ErrFailedJobNotFound is returned by RetryFailed for an unknown UUID.
var ErrFailedJobNotFound = errors.New("queue: failed job not found")
