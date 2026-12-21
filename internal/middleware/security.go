package middleware

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"net/http"
)

type ctxKey string

const cspNonceKey ctxKey = "csp_nonce"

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
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			nonceBytes := make([]byte, 16)
			_, _ = rand.Read(nonceBytes)
			nonce := base64.RawStdEncoding.EncodeToString(nonceBytes)

			ctx := context.WithValue(r.Context(), cspNonceKey, nonce)

			csp := fmt.Sprintf(
				"default-src 'self'; script-src 'self' 'nonce-%s' https://challenges.cloudflare.com; style-src 'self'; img-src %s; connect-src 'self'; frame-src https://challenges.cloudflare.com; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'",
				nonce, imgSrc,
			)
			h := w.Header()
			h.Set("Content-Security-Policy", csp)
			h.Set("X-Content-Type-Options", "nosniff")
			h.Set("X-Frame-Options", "DENY")
			h.Set("Referrer-Policy", "no-referrer")
			h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
			h.Set("Cross-Origin-Opener-Policy", "same-origin")
			h.Set("Cross-Origin-Resource-Policy", "same-origin")
			if enableHSTS {
				h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
			}

			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}
