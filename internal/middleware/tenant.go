package middleware

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/ClayMichael2004/chaguzi/internal/domain"
	"github.com/ClayMichael2004/chaguzi/internal/store"
)

const tenantCtxKey ctxKey = "tenant"

const defaultTenantCacheMaxEntries = 512

// TenantLookup loads a tenant by slug.
type TenantLookup interface {
	GetTenantBySlug(ctx context.Context, slug string) (domain.Tenant, error)
}

type cachedTenantEntry struct {
	tenant    domain.Tenant
	expiresAt time.Time
}

// CachedTenantLookup wraps a TenantLookup with a bounded, short-TTL in-memory cache
// so hot voting routes resolve organizations in O(1) without hitting PostgreSQL on every request.
// Errors (including store.ErrNotFound) are never cached.
type CachedTenantLookup struct {
	inner      TenantLookup
	ttl        time.Duration
	maxEntries int
	now        func() time.Time

	mu      sync.RWMutex
	entries map[string]cachedTenantEntry
}

func NewCachedTenantLookup(inner TenantLookup, ttl time.Duration) *CachedTenantLookup {
	if ttl <= 0 {
		ttl = 30 * time.Second
	}
	return &CachedTenantLookup{
		inner:      inner,
		ttl:        ttl,
		maxEntries: defaultTenantCacheMaxEntries,
		now:        time.Now,
		entries:    make(map[string]cachedTenantEntry),
	}
}

func (c *CachedTenantLookup) GetTenantBySlug(ctx context.Context, slug string) (domain.Tenant, error) {
	key := strings.ToLower(strings.TrimSpace(slug))
	now := c.now()

	c.mu.RLock()
	ent, ok := c.entries[key]
	c.mu.RUnlock()
	if ok && now.Before(ent.expiresAt) {
		return ent.tenant, nil
	}

	tenant, err := c.inner.GetTenantBySlug(ctx, key)
	if err != nil {
		return tenant, err
	}

	c.mu.Lock()
	if len(c.entries) >= c.maxEntries {
		for k := range c.entries {
			delete(c.entries, k)
			break // O(1) single-entry eviction
		}
	}
	c.entries[key] = cachedTenantEntry{
		tenant:    tenant,
		expiresAt: now.Add(c.ttl),
	}
	c.mu.Unlock()
	return tenant, nil
}

// Invalidate removes a tenant slug from the cache immediately.
func (c *CachedTenantLookup) Invalidate(slug string) {
	key := strings.ToLower(strings.TrimSpace(slug))
	c.mu.Lock()
	delete(c.entries, key)
	c.mu.Unlock()
}

// CurrentTenant extracts the resolved organization tenant from context.
func CurrentTenant(ctx context.Context) (domain.Tenant, bool) {
	t, ok := ctx.Value(tenantCtxKey).(domain.Tenant)
	return t, ok
}

// WithTenant puts a tenant into context (useful in handlers and tests).
func WithTenant(ctx context.Context, t domain.Tenant) context.Context {
	return context.WithValue(ctx, tenantCtxKey, t)
}

// RequireTenant resolves the organization tenant from path parameter {orgSlug}
// or custom subdomain and guarantees cross-tenant isolation in context.
func RequireTenant(lookup TenantLookup, baseDomain string) func(http.Handler) http.Handler {
	baseDomain = strings.ToLower(strings.TrimSpace(baseDomain))
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			slug := strings.ToLower(strings.TrimSpace(r.PathValue("orgSlug")))
			if slug == "" && baseDomain != "" {
				host := strings.Split(strings.ToLower(r.Host), ":")[0]
				if strings.HasSuffix(host, "."+baseDomain) {
					sub := strings.TrimSuffix(host, "."+baseDomain)
					if sub != "" && sub != "www" && !strings.Contains(sub, ".") {
						slug = sub
					}
				}
			}
			if slug == "" {
				http.NotFound(w, r)
				return
			}

			tenant, err := lookup.GetTenantBySlug(r.Context(), slug)
			if err != nil {
				if errors.Is(err, store.ErrNotFound) {
					http.NotFound(w, r)
					return
				}
				http.Error(w, "Unable to resolve organization", http.StatusInternalServerError)
				return
			}

			ctx := WithTenant(r.Context(), tenant)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}
