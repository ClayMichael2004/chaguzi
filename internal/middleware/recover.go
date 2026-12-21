package middleware

import (
	"log/slog"
	"net/http"
	"runtime/debug"
	"strings"
)

// ErrorRenderer writes a safe, branded HTML or JSON error response for the given HTTP status.
type ErrorRenderer func(w http.ResponseWriter, r *http.Request, status int, title, message string)

// Recoverer catches unexpected panics in HTTP handlers, logs a sanitized structured error
// without PII or cookies, and responds with a generic 500 Internal Server Error.
func Recoverer(next http.Handler) http.Handler {
	return RecovererWithRenderer(nil)(next)
}

// RecovererWithRenderer catches panics and renders a branded error response carrying X-Request-ID.
func RecovererWithRenderer(renderErr ErrorRenderer) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				if rec := recover(); rec != nil {
					rid := GetRequestID(r.Context())
					path := r.URL.Path
					if strings.HasSuffix(path, "/ballot/cast") {
						path = "/ballot/cast"
					} else if strings.HasSuffix(path, "/receipt") {
						path = "/receipt"
					}
					slog.Error("http_panic_recovered",
						"request_id", rid,
						"method", r.Method,
						"path", path,
						"panic", rec,
						"stack", string(debug.Stack()),
					)
					w.Header().Set("Cache-Control", "no-store")
					if renderErr != nil {
						renderErr(w, r, http.StatusInternalServerError, "Unexpected Error", "Something went wrong on our side. Your request has been logged — please try again or share the reference code below with support.")
						return
					}
					http.Error(w, "Internal Server Error", http.StatusInternalServerError)
				}
			}()
			next.ServeHTTP(w, r)
		})
	}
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
