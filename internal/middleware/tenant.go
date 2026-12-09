package middleware

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/ClayMichael2004/chaguzi/internal/domain"
	"github.com/ClayMichael2004/chaguzi/internal/store"
)

const tenantCtxKey ctxKey = "tenant"

// TenantLookup loads a tenant by slug.
type TenantLookup interface {
	GetTenantBySlug(ctx context.Context, slug string) (domain.Tenant, error)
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
