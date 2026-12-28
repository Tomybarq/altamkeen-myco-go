// Package scheduler runs periodic tasks with a Redis lease so that, across
// multiple app replicas, each window executes on exactly one instance.
package scheduler

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

// Entry is one scheduled task.
type Entry struct {
	Name  string
	Every time.Duration
	Fn    func(ctx context.Context) error
}

// Scheduler owns the registry of periodic tasks and the tick loop.
type Scheduler struct {
	rdb    *redis.Client
	prefix string
	log    *slog.Logger

	mu      sync.RWMutex
	entries []Entry
	names   map[string]struct{}
}

// New constructs a Scheduler bound to Redis for cross-replica leases.
func New(rdb *redis.Client, prefix string, log *slog.Logger) *Scheduler {
	if log == nil {
		log = slog.Default()
	}
	return &Scheduler{
		rdb:    rdb,
		prefix: prefix,
		log:    log,
		names:  make(map[string]struct{}),
	}
}

// Every registers fn to run at most once per interval. It panics on duplicate
// names or non-positive intervals to fail fast at boot.
func (s *Scheduler) Every(name string, every time.Duration, fn func(ctx context.Context) error) {
	if name == "" || fn == nil || every <= 0 {
		panic("scheduler: Every requires a name, interval, and function")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.names[name]; exists {
		panic("scheduler: duplicate task " + name)
	}
	s.names[name] = struct{}{}
	s.entries = append(s.entries, Entry{Name: name, Every: every, Fn: fn})
}

// Entries returns a copy of the registered tasks.
func (s *Scheduler) Entries() []Entry {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Entry, len(s.entries))
	copy(out, s.entries)
	return out
}

// Run blocks until ctx is cancelled, checking every second for due tasks.
func (s *Scheduler) Run(ctx context.Context) error {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	last := make(map[string]time.Time)
	for {
		select {
		case <-ctx.Done():
			return nil
		case now := <-ticker.C:
			for _, e := range s.Entries() {
				if prev, ok := last[e.Name]; ok && now.Sub(prev) < e.Every {
					continue
				}
				last[e.Name] = now
				if !s.acquire(ctx, e) {
					continue
				}
				go s.fire(ctx, e)
			}
		}
	}
}

// RunOnce executes a named task immediately, bypassing the lease. It is used
// by `goisan schedule:run {task}` and tests.
func (s *Scheduler) RunOnce(ctx context.Context, name string) error {
	for _, e := range s.Entries() {
		if e.Name == name {
			return e.Fn(ctx)
		}
	}
	return ErrTaskNotFound
}

// ErrTaskNotFound is returned by RunOnce for an unknown task name.
var ErrTaskNotFound = errTaskNotFound{}

type errTaskNotFound struct{}

func (errTaskNotFound) Error() string { return "scheduler: task not found" }

// acquire takes a per-window lease in Redis: SET key token NX PX every. The
// lease is intentionally not released after the run so no other replica can
// re-execute the same window.
func (s *Scheduler) acquire(ctx context.Context, e Entry) bool {
	if s.rdb == nil {
		return true
	}
	key := s.prefix + "sched:" + e.Name
	ok, err := s.rdb.SetNX(ctx, key, uuid.NewString(), e.Every).Result()
	if err != nil {
		s.log.Warn("scheduler: lease check failed; skipping", "task", e.Name, "error", err)
		return false
	}
	return ok
}

func (s *Scheduler) fire(ctx context.Context, e Entry) {
	start := time.Now()
	defer func() {
		if p := recover(); p != nil {
			s.log.Error("scheduler: task panicked", "task", e.Name, "panic", p)
		}
	}()
	if err := e.Fn(ctx); err != nil {
		s.log.Warn("scheduler: task failed", "task", e.Name, "duration", time.Since(start), "error", err)
		return
	}
	s.log.Debug("scheduler: task finished", "task", e.Name, "duration", time.Since(start))
}
