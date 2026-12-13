package middleware

import (
	"net/http"
)

// AnonymousCastGuard isolates the anonymous ballot casting endpoint from identifying metadata.
// It strips cookies, authorization headers, forwarding IPs, user-agent, and referrer headers before
// handing the request to the ballot box handler.
func AnonymousCastGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cloned := r.Clone(r.Context())
		cloned.RemoteAddr = ""
		for _, hdr := range []string{
			"Cookie",
			"Authorization",
			"X-Forwarded-For",
			"X-Real-Ip",
			"Cf-Connecting-Ip",
			"True-Client-Ip",
			"User-Agent",
			"Referer",
		} {
			cloned.Header.Del(hdr)
		}
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, cloned)
	})
}
