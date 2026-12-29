package cache

import (
	"context"
	"errors"
	"time"

	"github.com/redis/go-redis/v9"
)

// RedisStore adapts a go-redis client to Store.
type RedisStore struct{ C redis.UniversalClient }

// Get returns (nil, false, nil) on a miss.
func (s RedisStore) Get(ctx context.Context, key string) ([]byte, bool, error) {
	v, err := s.C.Get(ctx, key).Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return v, true, nil
}

// Set stores val with ttl.
func (s RedisStore) Set(ctx context.Context, key string, val []byte, ttl time.Duration) error {
	return s.C.Set(ctx, key, val, ttl).Err()
}
