package cache

import (
	"context"
	"fmt"
	"time"
)

// RateLimiter enforces fixed-window request quotas across IP, email, and tenant scopes.
type RateLimiter struct {
	store Store
}

func NewRateLimiter(store Store) *RateLimiter {
	return &RateLimiter{store: store}
}

// Allow checks and increments a quota key. Returns allowed=true if count <= limit.
func (rl *RateLimiter) Allow(ctx context.Context, scope, subject string, limit int64, window time.Duration) (bool, int64, error) {
	bucket := time.Now().Unix() / int64(window.Seconds())
	key := fmt.Sprintf("rl:%s:%s:%d", scope, subject, bucket)
	count, err := rl.store.IncrWithTTL(ctx, key, window)
	if err != nil {
		return false, 0, err
	}
	return count <= limit, count, nil
}
