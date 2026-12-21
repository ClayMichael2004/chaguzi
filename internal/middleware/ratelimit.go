package middleware

import (
	"encoding/json"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/ClayMichael2004/chaguzi/internal/cache"
	"github.com/ClayMichael2004/chaguzi/internal/crypto"
)

// ResolveClientIP extracts the caller IP respecting proxy headers only when trustProxy is enabled.
// Malformed or spoofed header values fail net.ParseIP validation and safely fall back to r.RemoteAddr.
func ResolveClientIP(r *http.Request, trustProxy bool) string {
	if trustProxy {
		if cf := strings.TrimSpace(r.Header.Get("CF-Connecting-IP")); cf != "" {
			if parsed := net.ParseIP(cf); parsed != nil {
				return parsed.String()
			}
		}
		if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
			first := strings.TrimSpace(strings.Split(xff, ",")[0])
			if parsed := net.ParseIP(first); parsed != nil {
				return parsed.String()
			}
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// SetRetryAfter writes an integer Retry-After HTTP header (minimum 1 second).
func SetRetryAfter(w http.ResponseWriter, d time.Duration) {
	sec := int64(d.Seconds())
	if sec < 1 {
		sec = 1
	}
	w.Header().Set("Retry-After", strconv.FormatInt(sec, 10))
}

// IPRateLimit enforces a per-IP quota using a keyed HMAC hash of the caller IP so raw IPs are never stored.
// It can run BEFORE AnonymousCastGuard on /ballot/cast to throttle CPU floods while keeping ballot handlers zero-PII.
func IPRateLimit(limiter *cache.RateLimiter, scope string, limit int64, window time.Duration, trustProxy bool, pepper []byte, jsonResp bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if limiter == nil {
				next.ServeHTTP(w, r)
				return
			}
			ip := ResolveClientIP(r, trustProxy)
			ipHash := crypto.HashIdentifier(pepper, ip)
			allowed, _, retryAfter, _ := limiter.AllowWithRetry(r.Context(), scope, ipHash, limit, window)
			if !allowed {
				SetRetryAfter(w, retryAfter)
				if jsonResp {
					w.Header().Set("Content-Type", "application/json")
					w.Header().Set("Cache-Control", "no-store")
					w.WriteHeader(http.StatusTooManyRequests)
					_ = json.NewEncoder(w).Encode(map[string]string{
						"error": "too many requests; wait a moment and retry",
					})
					return
				}
				http.Error(w, "Too many requests. Wait a few minutes and try again.", http.StatusTooManyRequests)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
