// Package cache is a read-through Redis cache in front of any
// contracts.AnalyticsRepository (ClickHouse in production). Dashboards see the
// same interface; the cache never talks to Postgres.
//
// Keys are scoped by association (or "platform" for operator views) and by a
// hash of the normalised arguments. Ranges are truncated to the minute before
// they reach the store, so dashboards that pass time.Now() still share entries
// for up to a minute. Redis failures fail open: the query goes to the store.
package cache

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sync/atomic"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/altamkeen/myco/app/contracts"
)

// Store is the minimal key/value surface the cache needs (Redis in production).
type Store interface {
	Get(ctx context.Context, key string) (val []byte, found bool, err error)
	Set(ctx context.Context, key string, val []byte, ttl time.Duration) error
}

// Repo decorates an AnalyticsRepository with a read-through cache.
type Repo struct {
	inner     contracts.AnalyticsRepository
	store     Store
	prefix    string
	ttl       map[string]time.Duration
	defTTL    time.Duration
	opTimeout time.Duration
	group     singleflight.Group

	hits, misses, storeErrors atomic.Uint64
}

// Option configures Repo.
type Option func(*Repo)

// WithTTL overrides the TTL of one method (e.g. "BondFunnel").
func WithTTL(method string, ttl time.Duration) Option {
	return func(r *Repo) { r.ttl[method] = ttl }
}

// WithPrefix sets the key prefix (default "ana:v1"). Bump it when a result
// struct changes shape so old entries are ignored.
func WithPrefix(p string) Option { return func(r *Repo) { r.prefix = p } }

// New wraps inner. Default TTL 60s; slow-moving reads get longer TTLs.
func New(inner contracts.AnalyticsRepository, store Store, opts ...Option) *Repo {
	r := &Repo{
		inner: inner, store: store, prefix: "ana:v1",
		defTTL: 60 * time.Second, opTimeout: 50 * time.Millisecond,
		ttl: map[string]time.Duration{
			"MonthlyDonations":  10 * time.Minute,
			"DonorRetention":    10 * time.Minute,
			"CauseProgressByID": 30 * time.Second,
			"OperatorAccess":    30 * time.Second,
		},
	}
	for _, o := range opts {
		o(r)
	}
	return r
}

var _ contracts.AnalyticsRepository = (*Repo)(nil)

// Stats reports cache hits, misses and Redis errors since start.
func (r *Repo) Stats() (hits, misses, storeErrors uint64) {
	return r.hits.Load(), r.misses.Load(), r.storeErrors.Load()
}

func minute(t time.Time) time.Time { return t.UTC().Truncate(time.Minute) }

func norm(q contracts.RangeQuery) contracts.RangeQuery {
	q.From, q.To = minute(q.From), minute(q.To)
	return q
}

func (r *Repo) key(scope, method string, args any) (string, error) {
	b, err := json.Marshal(args)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return fmt.Sprintf("%s:%s:%s:%s", r.prefix, scope, method, hex.EncodeToString(sum[:12])), nil
}

func scopeOf(assoc uint64) string { return fmt.Sprintf("a%d", assoc) }

// cached is the read-through path shared by every method.
func cached[T any](ctx context.Context, r *Repo, scope, method string, args any,
	load func(context.Context) (T, error)) (T, error) {
	var zero T
	key, err := r.key(scope, method, args)
	if err != nil {
		return load(ctx)
	}
	if v, ok := r.get(ctx, key); ok {
		var out T
		if json.Unmarshal(v, &out) == nil {
			r.hits.Add(1)
			return out, nil
		}
	}
	r.misses.Add(1)
	v, err, _ := r.group.Do(key, func() (any, error) {
		res, err := load(ctx)
		if err != nil {
			return nil, err
		}
		if b, e := json.Marshal(res); e == nil {
			r.set(ctx, key, b, r.ttlFor(method))
		}
		return res, nil
	})
	if err != nil {
		return zero, err
	}
	return v.(T), nil
}

func (r *Repo) ttlFor(method string) time.Duration {
	if t, ok := r.ttl[method]; ok {
		return t
	}
	return r.defTTL
}

func (r *Repo) get(ctx context.Context, key string) ([]byte, bool) {
	c, cancel := context.WithTimeout(ctx, r.opTimeout)
	defer cancel()
	v, ok, err := r.store.Get(c, key)
	if err != nil {
		r.storeErrors.Add(1)
		return nil, false
	}
	return v, ok
}

func (r *Repo) set(ctx context.Context, key string, b []byte, ttl time.Duration) {
	c, cancel := context.WithTimeout(context.WithoutCancel(ctx), r.opTimeout)
	defer cancel()
	if err := r.store.Set(c, key, b, ttl); err != nil {
		r.storeErrors.Add(1)
	}
}

// validate keeps tenancy and range checks in front of the cache, so an
// invalid request never creates a key.
func validate(q contracts.RangeQuery) error {
	if err := q.Validate(); err != nil {
		return err
	}
	if !minute(q.From).Before(minute(q.To)) {
		return contracts.ErrInvalidRange
	}
	return nil
}

func needAssoc(id uint64) error {
	if id == 0 {
		return contracts.ErrAssociationRequired
	}
	return nil
}
