package middleware

import (
	"net/http"
	"strings"
)

// Maintenance returns HTTP 503 with Retry-After during planned maintenance windows
// while keeping /healthz, /readyz, and /static/ accessible for probes and branded assets.
func Maintenance(enabled bool, renderErr ErrorRenderer) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		if !enabled {
			return next
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p := r.URL.Path
			if p == "/healthz" || p == "/readyz" || strings.HasPrefix(p, "/static/") {
				next.ServeHTTP(w, r)
				return
			}
			w.Header().Set("Retry-After", "300")
			w.Header().Set("Cache-Control", "no-store")
			if renderErr != nil {
				renderErr(w, r, http.StatusServiceUnavailable, "Scheduled Maintenance", "The voting portal is briefly paused for scheduled maintenance. Please check back in a few minutes.")
				return
			}
			http.Error(w, "Service temporarily unavailable for scheduled maintenance.", http.StatusServiceUnavailable)
		})
	}
}
