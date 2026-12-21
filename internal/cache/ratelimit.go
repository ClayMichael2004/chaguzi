package cache

import (
	"context"
	"strconv"
	"time"
)

// RateLimiter enforces fixed-window request quotas across IP, email, user, and tenant scopes.
type RateLimiter struct {
	store Store
}

func NewRateLimiter(store Store) *RateLimiter {
	return &RateLimiter{store: store}
}

// Allow checks and increments a quota key. Returns allowed=true if count <= limit.
func (rl *RateLimiter) Allow(ctx context.Context, scope, subject string, limit int64, window time.Duration) (bool, int64, error) {
	allowed, count, _, err := rl.AllowWithRetry(ctx, scope, subject, limit, window)
	return allowed, count, err
}

// AllowWithRetry checks and increments a quota key and returns how long until the current window resets.
func (rl *RateLimiter) AllowWithRetry(ctx context.Context, scope, subject string, limit int64, window time.Duration) (allowed bool, count int64, retryAfter time.Duration, err error) {
	winSec := int64(window.Seconds())
	if winSec < 1 {
		winSec = 1
		window = time.Second
	}
	nowSec := time.Now().Unix()
	bucket := nowSec / winSec
	remSec := winSec - (nowSec % winSec)
	if remSec < 1 {
		remSec = 1
	}
	retryAfter = time.Duration(remSec) * time.Second

	key := "rl:" + scope + ":" + subject + ":" + strconv.FormatInt(bucket, 10)
	count, err = rl.store.IncrWithTTL(ctx, key, window)
	if err != nil {
		return false, 0, retryAfter, err
	}
	return count <= limit, count, retryAfter, nil
}
