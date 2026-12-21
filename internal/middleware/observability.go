package middleware

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"
)

const requestIDCtxKey ctxKey = "request_id"

var validRequestID = regexp.MustCompile(`^[A-Za-z0-9._-]{8,64}$`)

// GetRequestID returns the trace/reference ID attached to the request context.
func GetRequestID(ctx context.Context) string {
	if v, ok := ctx.Value(requestIDCtxKey).(string); ok {
		return v
	}
	return ""
}

// RequestID assigns a correlation ID to every request (reusing a safe upstream X-Request-ID
// or CF-Ray header when present) and echoes it in the X-Request-ID response header.
func RequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rid := strings.TrimSpace(r.Header.Get("X-Request-ID"))
		if !validRequestID.MatchString(rid) {
			rid = strings.TrimSpace(r.Header.Get("CF-Ray"))
		}
		if !validRequestID.MatchString(rid) {
			buf := make([]byte, 16)
			_, _ = rand.Read(buf)
			rid = hex.EncodeToString(buf)
		}
		w.Header().Set("X-Request-ID", rid)
		ctx := context.WithValue(r.Context(), requestIDCtxKey, rid)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
	bytes  int
	wrote  bool
}

func (sr *statusRecorder) WriteHeader(code int) {
	if sr.wrote {
		return
	}
	sr.status = code
	sr.wrote = true
	sr.ResponseWriter.WriteHeader(code)
}

func (sr *statusRecorder) Write(b []byte) (int, error) {
	if !sr.wrote {
		sr.WriteHeader(http.StatusOK)
	}
	n, err := sr.ResponseWriter.Write(b)
	sr.bytes += n
	return n, err
}

// StructuredLogger emits zero-PII structured slog entries for every HTTP request.
// For anonymous ballot casting and receipt endpoints, identifying metadata (IP, cookies,
// query strings, user-agent, receipt hash) is strictly excluded.
func StructuredLogger(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sr := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(sr, r)

		durationMs := time.Since(start).Milliseconds()
		rid := GetRequestID(r.Context())
		path := r.URL.Path

		// Skip noisy healthy static/liveness probes at Info level.
		if sr.status < 400 && (path == "/healthz" || strings.HasPrefix(path, "/static/")) {
			return
		}

		isAnonRoute := strings.HasSuffix(path, "/ballot/cast") || strings.HasSuffix(path, "/receipt")
		logPath := path
		if isAnonRoute {
			if strings.HasSuffix(path, "/ballot/cast") {
				logPath = "/ballot/cast"
			} else {
				logPath = "/receipt"
			}
		}

		level := slog.LevelInfo
		if sr.status >= 500 {
			level = slog.LevelError
		} else if sr.status >= 400 {
			level = slog.LevelWarn
		}

		if isAnonRoute {
			slog.Log(r.Context(), level, "http_request",
				"request_id", rid,
				"method", r.Method,
				"route", logPath,
				"status", sr.status,
				"duration_ms", durationMs,
			)
			return
		}

		slog.Log(r.Context(), level, "http_request",
			"request_id", rid,
			"method", r.Method,
			"path", logPath,
			"status", sr.status,
			"bytes", sr.bytes,
			"duration_ms", durationMs,
		)
	})
}
