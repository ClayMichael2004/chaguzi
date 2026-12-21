package middleware

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"net/http"
	"strings"
)

type ctxKey string

const cspNonceKey ctxKey = "csp_nonce"

func isNonHTMLAssetPath(path string) bool {
	return path == "/healthz" || path == "/readyz" ||
		strings.HasPrefix(path, "/static/") || strings.HasPrefix(path, "/media/")
}

// CSPNonce returns the per-request CSP script nonce.
func CSPNonce(ctx context.Context) string {
	if v, ok := ctx.Value(cspNonceKey).(string); ok {
		return v
	}
	return ""
}

// SecurityHeaders attaches strict CSP, anti-clickjacking, anti-sniffing, and no-referrer headers.
func SecurityHeaders(mediaBaseURL string, enableHSTS bool) func(http.Handler) http.Handler {
	imgSrc := "'self' data:"
	if mediaBaseURL != "" {
		imgSrc += " " + mediaBaseURL
	}
	cspPrefix := "default-src 'self'; script-src 'self' 'nonce-"
	cspSuffix := "' https://challenges.cloudflare.com; style-src 'self'; img-src " + imgSrc + "; connect-src 'self'; frame-src https://challenges.cloudflare.com; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'"
	staticCSP := "default-src 'none'; style-src 'self'; img-src " + imgSrc + "; frame-ancestors 'none'; base-uri 'none'"

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			h := w.Header()
			h.Set("X-Content-Type-Options", "nosniff")
			h.Set("X-Frame-Options", "DENY")
			h.Set("Referrer-Policy", "no-referrer")
			h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
			h.Set("Cross-Origin-Opener-Policy", "same-origin")
			h.Set("Cross-Origin-Resource-Policy", "same-origin")
			if enableHSTS {
				h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
			}

			if isNonHTMLAssetPath(r.URL.Path) {
				h.Set("Content-Security-Policy", staticCSP)
				next.ServeHTTP(w, r)
				return
			}

			var nonceBytes [16]byte
			var nonceBuf [22]byte
			_, _ = rand.Read(nonceBytes[:])
			base64.RawStdEncoding.Encode(nonceBuf[:], nonceBytes[:])
			nonce := string(nonceBuf[:])

			h.Set("Content-Security-Policy", cspPrefix+nonce+cspSuffix)
			ctx := context.WithValue(r.Context(), cspNonceKey, nonce)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}
