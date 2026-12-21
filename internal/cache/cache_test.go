package cache

import (
	"context"
	"sync"
	"testing"
	"time"
)

func TestMemoryStoreTTLExpiryAndConcurrentRateLimiter(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	store := NewMemoryStore()
	store.now = func() time.Time { return now }
	defer store.Close()

	if err := store.Set(ctx, "otp:1", "hashval", 5*time.Minute); err != nil {
		t.Fatalf("Set failed: %v", err)
	}
	got, err := store.Get(ctx, "otp:1")
	if err != nil || got != "hashval" {
		t.Fatalf("Get mismatch: got=%q err=%v", got, err)
	}

	// Advance clock past TTL -> MUST expire
	now = now.Add(6 * time.Minute)
	if _, err := store.Get(ctx, "otp:1"); err != ErrNotFound {
		t.Fatalf("expected ErrNotFound after TTL expiry, got %v", err)
	}

	// Delete check
	_ = store.Set(ctx, "otp:2", "v2", time.Minute)
	if err := store.Del(ctx, "otp:2"); err != nil {
		t.Fatalf("Del failed: %v", err)
	}
	if _, err := store.Get(ctx, "otp:2"); err != ErrNotFound {
		t.Fatalf("expected ErrNotFound after Del, got %v", err)
	}

	// Concurrent rate limit stress test (20 goroutines, limit 10 -> strictly 10 allowed)
	rl := NewRateLimiter(store)
	var wg sync.WaitGroup
	var mu sync.Mutex
	allowedCount := 0
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, _, err := rl.Allow(ctx, "otp_email", "concurrent@school.ac.ke", 10, time.Minute)
			if err != nil {
				t.Errorf("Allow error: %v", err)
				return
			}
			if ok {
				mu.Lock()
				allowedCount++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if allowedCount != 10 {
		t.Fatalf("expected exactly 10 allowed requests under concurrency, got %d", allowedCount)
	}

	// Sub-second window safety (must not divide by zero / panic) & positive Retry-After
	ok, cnt, retry, err := rl.AllowWithRetry(ctx, "subsec", "ip-1", 1, 100*time.Millisecond)
	if err != nil || !ok || cnt != 1 || retry < time.Second {
		t.Fatalf("unexpected sub-second AllowWithRetry result: ok=%v cnt=%d retry=%v err=%v", ok, cnt, retry, err)
	}
	ok2, _, retry2, err := rl.AllowWithRetry(ctx, "subsec", "ip-1", 1, 100*time.Millisecond)
	if err != nil || ok2 || retry2 < time.Second {
		t.Fatalf("expected second call blocked with retry>=1s: ok=%v retry=%v err=%v", ok2, retry2, err)
	}

	// Explicit expiry sweep cleans up expired entries
	_ = store.Set(ctx, "short", "v", time.Second)
	now = now.Add(2 * time.Second)
	if removed := store.EvictExpired(); removed == 0 {
		t.Fatal("expected EvictExpired to remove expired entries")
	}
}
