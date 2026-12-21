package middleware

import (
	"net"
	"net/http"
	"strings"
)

func isHealthProbePath(path string) bool {
	return path == "/healthz" || path == "/readyz"
}

// ConcurrencyLimit enforces a non-blocking in-flight request bulkhead so sudden DDoS
// spikes shed excess traffic immediately with 503 + Retry-After instead of exhausting RAM or DB pools.
func ConcurrencyLimit(maxInFlight int) func(http.Handler) http.Handler {
	if maxInFlight <= 0 {
		return func(next http.Handler) http.Handler { return next }
	}
	sem := make(chan struct{}, maxInFlight)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if isHealthProbePath(r.URL.Path) {
				next.ServeHTTP(w, r)
				return
			}
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
				next.ServeHTTP(w, r)
			default:
				SetRetryAfter(w, 2_000_000_000) // 2s
				w.Header().Set("Cache-Control", "no-store")
				http.Error(w, "Server is busy handling peak voting traffic. Please retry in a moment.", http.StatusServiceUnavailable)
			}
		})
	}
}

// HostValidation rejects requests whose Host header is not in the configured allowlist
// to prevent Host-header spoofing and cache-poisoning attacks. Health probes are exempt.
func HostValidation(allowedHosts []string) func(http.Handler) http.Handler {
	if len(allowedHosts) == 0 {
		return func(next http.Handler) http.Handler { return next }
	}
	allowed := make(map[string]struct{}, len(allowedHosts))
	for _, h := range allowedHosts {
		clean := strings.ToLower(strings.TrimSpace(h))
		if host, _, err := net.SplitHostPort(clean); err == nil {
			clean = host
		}
		if clean != "" {
			allowed[clean] = struct{}{}
		}
	}
	if len(allowed) == 0 {
		return func(next http.Handler) http.Handler { return next }
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if isHealthProbePath(r.URL.Path) {
				next.ServeHTTP(w, r)
				return
			}
			host := strings.ToLower(strings.TrimSpace(r.Host))
			if h, _, err := net.SplitHostPort(host); err == nil {
				host = h
			}
			if _, ok := allowed[host]; !ok {
				http.Error(w, "Invalid Host header", http.StatusBadRequest)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
