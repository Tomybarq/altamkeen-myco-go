package middleware

import (
	"fmt"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/altamkeen/myco/internal/framework/apperr"
	"github.com/altamkeen/myco/internal/framework/httpx"
)

// tokenBucketScript implements a token bucket in one round trip.
// KEYS[1] = bucket key. ARGV: rate (tokens/s), burst, now (unix ms), ttl (s).
// Returns {allowed (0|1), tokens_left}.
var tokenBucketScript = redis.NewScript(`
local key = KEYS[1]
local rate = tonumber(ARGV[1])
local burst = tonumber(ARGV[2])
local now = tonumber(ARGV[3])
local ttl = tonumber(ARGV[4])
local data = redis.call('HMGET', key, 'tokens', 'ts')
local tokens = tonumber(data[1])
local ts = tonumber(data[2])
if tokens == nil then
  tokens = burst
  ts = now
end
local elapsed = math.max(0, now - ts) / 1000.0
tokens = math.min(burst, tokens + elapsed * rate)
local allowed = 0
if tokens >= 1 then
  tokens = tokens - 1
  allowed = 1
end
redis.call('HSET', key, 'tokens', tokens, 'ts', now)
redis.call('EXPIRE', key, ttl)
return {allowed, math.floor(tokens * 1000)}
`)

// RateLimitConfig configures the Redis token-bucket limiter.
type RateLimitConfig struct {
	// Name scopes the bucket keys ("api", "login").
	Name string
	// Rate is the sustained tokens per second (refill rate).
	Rate float64
	// Burst is the bucket capacity.
	Burst int
	// KeyFunc identifies the subject; defaults to client IP.
	KeyFunc func(*http.Request) string
	// Prefix is the Redis key prefix (config.Redis.Prefix).
	Prefix string
}

// RateLimit returns a per-subject token-bucket middleware backed by Redis.
// When Redis is unreachable the limiter fails open so an outage of the cache
// never takes down the API.
func RateLimit(rdb *redis.Client, cfg RateLimitConfig) Middleware {
	if cfg.Rate <= 0 {
		cfg.Rate = 10
	}
	if cfg.Burst <= 0 {
		cfg.Burst = int(math.Ceil(cfg.Rate * 2))
	}
	if cfg.Name == "" {
		cfg.Name = "default"
	}
	keyFn := cfg.KeyFunc
	if keyFn == nil {
		keyFn = clientIP
	}
	prefix := cfg.Prefix + "rl:" + cfg.Name + ":"
	ttlSeconds := int(math.Ceil(float64(cfg.Burst)/cfg.Rate)) + 60

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if rdb == nil {
				next.ServeHTTP(w, r)
				return
			}
			key := prefix + keyFn(r)
			nowMs := time.Now().UnixMilli()
			res, err := tokenBucketScript.Run(r.Context(), rdb,
				[]string{key},
				cfg.Rate, cfg.Burst, nowMs, ttlSeconds,
			).Result()
			if err != nil {
				// Fail open: the rate limiter protects capacity, it must not
				// become a single point of failure.
				next.ServeHTTP(w, r)
				return
			}
			values, ok := res.([]any)
			if !ok || len(values) < 2 {
				next.ServeHTTP(w, r)
				return
			}
			allowed := toInt64(values[0]) == 1
			remaining := toInt64(values[1]) / 1000
			w.Header().Set("X-RateLimit-Limit", strconv.Itoa(cfg.Burst))
			w.Header().Set("X-RateLimit-Remaining", strconv.FormatInt(remaining, 10))
			if !allowed {
				retryAfter := int(math.Ceil(1.0 / cfg.Rate))
				if retryAfter < 1 {
					retryAfter = 1
				}
				w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
				httpx.Error(w, r, apperr.TooManyRequests(fmt.Sprintf("Too many requests. Retry after %d seconds.", retryAfter)))
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func toInt64(v any) int64 {
	switch x := v.(type) {
	case int64:
		return x
	case int:
		return int64(x)
	case float64:
		return int64(x)
	}
	return 0
}

// LoginKey buckets by IP + submitted email so credential stuffing from one
// address against many accounts and many addresses against one account are
// both throttled.
func LoginKey(prefix string) func(*http.Request) string {
	return func(r *http.Request) string {
		ip := clientIP(r)
		if r.Method == http.MethodPost {
			// Parsing the form here is safe: the login handler calls
			// ParseForm itself and net/http caches the parsed values.
			if err := r.ParseForm(); err == nil {
				if email := r.PostForm.Get("email"); email != "" && len(email) < 256 {
					return prefix + ip + "|" + email
				}
			}
		}
		return prefix + ip
	}
}
