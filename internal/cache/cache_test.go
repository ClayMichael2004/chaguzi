package cache

import (
	"context"
	"testing"
	"time"
)

func TestMemoryStoreAndRateLimiter(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	defer store.Close()

	if err := store.Set(ctx, "otp:1", "hashval", time.Minute); err != nil {
		t.Fatalf("Set failed: %v", err)
	}
	got, err := store.Get(ctx, "otp:1")
	if err != nil || got != "hashval" {
		t.Fatalf("Get mismatch: got=%q err=%v", got, err)
	}
	if err := store.Del(ctx, "otp:1"); err != nil {
		t.Fatalf("Del failed: %v", err)
	}
	if _, err := store.Get(ctx, "otp:1"); err != ErrNotFound {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}

	rl := NewRateLimiter(store)
	for i := 1; i <= 3; i++ {
		ok, count, err := rl.Allow(ctx, "otp_email", "user@school.ac.ke", 3, time.Minute)
		if err != nil || !ok || count != int64(i) {
			t.Fatalf("attempt %d should succeed: ok=%v count=%d err=%v", i, ok, count, err)
		}
	}
	ok, count, err := rl.Allow(ctx, "otp_email", "user@school.ac.ke", 3, time.Minute)
	if err != nil || ok || count != 4 {
		t.Fatalf("4th attempt should be rate limited: ok=%v count=%d err=%v", ok, count, err)
	}
}
