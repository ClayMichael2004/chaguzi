package cache

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

var ErrNotFound = errors.New("cache key not found")

const (
	memSweepInterval      = 2 * time.Minute
	memMaxEntries         = 10000
	memInlineEvictBudget  = 64
)

// Store defines key-value, atomic counter, and health operations used for OTPs and rate limits.
type Store interface {
	Get(ctx context.Context, key string) (string, error)
	Set(ctx context.Context, key, val string, ttl time.Duration) error
	Del(ctx context.Context, key string) error
	IncrWithTTL(ctx context.Context, key string, ttl time.Duration) (int64, error)
	Ping(ctx context.Context) error
	Close() error
}

// RedisStore implements Store backed by Redis.
type RedisStore struct {
	client *redis.Client
}

// NewRedisStore parses redisURL and verifies connectivity with Ping.
func NewRedisStore(ctx context.Context, redisURL string) (*RedisStore, error) {
	opts, err := redis.ParseURL(redisURL)
	if err != nil {
		return nil, err
	}
	client := redis.NewClient(opts)
	if err := client.Ping(ctx).Err(); err != nil {
		_ = client.Close()
		return nil, err
	}
	return &RedisStore{client: client}, nil
}

func (r *RedisStore) Get(ctx context.Context, key string) (string, error) {
	val, err := r.client.Get(ctx, key).Result()
	if errors.Is(err, redis.Nil) {
		return "", ErrNotFound
	}
	return val, err
}

func (r *RedisStore) Set(ctx context.Context, key, val string, ttl time.Duration) error {
	return r.client.Set(ctx, key, val, ttl).Err()
}

func (r *RedisStore) Del(ctx context.Context, key string) error {
	return r.client.Del(ctx, key).Err()
}

func (r *RedisStore) IncrWithTTL(ctx context.Context, key string, ttl time.Duration) (int64, error) {
	pipe := r.client.TxPipeline()
	incr := pipe.Incr(ctx, key)
	pipe.ExpireNX(ctx, key, ttl)
	if _, err := pipe.Exec(ctx); err != nil {
		return 0, err
	}
	return incr.Val(), nil
}

func (r *RedisStore) Ping(ctx context.Context) error {
	return r.client.Ping(ctx).Err()
}

func (r *RedisStore) Close() error {
	return r.client.Close()
}

type memEntry struct {
	val       string
	count     int64
	expiresAt time.Time
}

// MemoryStore provides an in-memory Store with bounded expiry sweeping for tests and single-instance dev.
type MemoryStore struct {
	mu     sync.RWMutex
	items  map[string]memEntry
	now    func() time.Time
	stopCh chan struct{}
	once   sync.Once
}

func NewMemoryStore() *MemoryStore {
	m := &MemoryStore{
		items:  make(map[string]memEntry),
		now:    time.Now,
		stopCh: make(chan struct{}),
	}
	go m.sweepLoop()
	return m
}

func (m *MemoryStore) sweepLoop() {
	ticker := time.NewTicker(memSweepInterval)
	defer ticker.Stop()
	for {
		select {
		case <-m.stopCh:
			return
		case <-ticker.C:
			m.EvictExpired()
		}
	}
}

// EvictExpired removes all entries whose TTL has elapsed.
func (m *MemoryStore) EvictExpired() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.evictExpiredLocked(m.now())
}

func (m *MemoryStore) evictExpiredLocked(now time.Time) int {
	removed := 0
	for k, e := range m.items {
		if now.After(e.expiresAt) {
			delete(m.items, k)
			removed++
		}
	}
	return removed
}

// evictSampleLocked inspects at most memInlineEvictBudget entries so inline eviction on writes is strictly O(1).
func (m *MemoryStore) evictSampleLocked(now time.Time) {
	checked := 0
	for k, e := range m.items {
		if now.After(e.expiresAt) {
			delete(m.items, k)
		}
		checked++
		if checked >= memInlineEvictBudget {
			return
		}
	}
}

func (m *MemoryStore) Get(_ context.Context, key string) (string, error) {
	m.mu.RLock()
	e, ok := m.items[key]
	now := m.now()
	expired := ok && now.After(e.expiresAt)
	m.mu.RUnlock()
	if !ok {
		return "", ErrNotFound
	}
	if expired {
		m.mu.Lock()
		if cur, still := m.items[key]; still && m.now().After(cur.expiresAt) {
			delete(m.items, key)
		}
		m.mu.Unlock()
		return "", ErrNotFound
	}
	return e.val, nil
}

func (m *MemoryStore) Set(_ context.Context, key, val string, ttl time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	if len(m.items) > memMaxEntries {
		m.evictSampleLocked(now)
	}
	m.items[key] = memEntry{val: val, expiresAt: now.Add(ttl)}
	return nil
}

func (m *MemoryStore) Del(_ context.Context, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.items, key)
	return nil
}

func (m *MemoryStore) IncrWithTTL(_ context.Context, key string, ttl time.Duration) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	if len(m.items) > memMaxEntries {
		m.evictSampleLocked(now)
	}
	e, ok := m.items[key]
	if !ok || now.After(e.expiresAt) {
		e = memEntry{count: 0, expiresAt: now.Add(ttl)}
	}
	e.count++
	m.items[key] = e
	return e.count, nil
}

func (m *MemoryStore) Ping(_ context.Context) error {
	return nil
}

func (m *MemoryStore) Close() error {
	m.once.Do(func() {
		close(m.stopCh)
	})
	return nil
}
