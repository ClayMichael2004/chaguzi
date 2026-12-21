package middleware

import (
	"log"
	"net/http"
	"strings"
)

// Recoverer catches unexpected panics in HTTP handlers, logs a sanitized route summary without
// PII or cookies, and responds with a generic 500 Internal Server Error.
func Recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				log.Printf("[panic] %s %s recovered: %v", r.Method, r.URL.Path, rec)
				w.Header().Set("Cache-Control", "no-store")
				http.Error(w, "Internal Server Error", http.StatusInternalServerError)
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// MaxBodyBytes caps incoming request body sizes to defend against memory-exhaustion uploads.
func MaxBodyBytes(defaultLimit, multipartLimit int64) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Body != nil && r.Method != http.MethodGet && r.Method != http.MethodHead {
				limit := defaultLimit
				if strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "multipart/form-data") {
					limit = multipartLimit
				}
				if limit > 0 {
					r.Body = http.MaxBytesReader(w, r.Body, limit)
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}
