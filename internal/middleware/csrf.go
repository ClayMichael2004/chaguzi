package middleware

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"net/http"
	"strings"
)

const (
	csrfCookieName = "chaguzi_csrf"
	csrfCtxKey     ctxKey = "csrf_token"
)

// CSRFToken returns the synchronizer CSRF token for the current request.
func CSRFToken(ctx context.Context) string {
	if v, ok := ctx.Value(csrfCtxKey).(string); ok {
		return v
	}
	return ""
}

// CSRF protects state-changing requests using an HttpOnly SameSite=Strict signed token
// matched against X-CSRF-Token or form field csrf_token, plus Sec-Fetch-Site verification.
// Paths in exemptSuffixes (such as the cookie-free anonymous /ballot/cast endpoint) bypass cookie CSRF.
func CSRF(secret []byte, secureCookie bool, exemptSuffixes ...string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			for _, suffix := range exemptSuffixes {
				if strings.HasSuffix(r.URL.Path, suffix) {
					next.ServeHTTP(w, r)
					return
				}
			}

			// Static assets, media, and health probes never render forms or use CSRF tokens.
			if (r.Method == http.MethodGet || r.Method == http.MethodHead) && isNonHTMLAssetPath(r.URL.Path) {
				next.ServeHTTP(w, r)
				return
			}

			token, validCookie := readValidCSRFCookie(r, secret)
			if !validCookie {
				token = issueCSRFCookie(w, secret, secureCookie)
			}
			ctx := context.WithValue(r.Context(), csrfCtxKey, token)

			switch r.Method {
			case http.MethodGet, http.MethodHead, http.MethodOptions:
				next.ServeHTTP(w, r.WithContext(ctx))
				return
			}

			// Verify Sec-Fetch-Site if sent by browser
			if sfs := r.Header.Get("Sec-Fetch-Site"); sfs != "" {
				if sfs != "same-origin" && sfs != "none" {
					http.Error(w, "Forbidden: cross-site request blocked", http.StatusForbidden)
					return
				}
			}

			if !validCookie {
				http.Error(w, "Security check failed: missing or expired session token. Refresh the page and try again.", http.StatusForbidden)
				return
			}

			submitted := r.Header.Get("X-CSRF-Token")
			if submitted == "" {
				ct := r.Header.Get("Content-Type")
				if strings.HasPrefix(ct, "multipart/form-data") {
					_ = r.ParseMultipartForm(8 << 20)
				} else {
					_ = r.ParseForm()
				}
				submitted = r.FormValue("csrf_token")
			}

			if submitted == "" || len(submitted) != len(token) || subtle.ConstantTimeCompare([]byte(submitted), []byte(token)) != 1 {
				http.Error(w, "Security check failed: invalid session token. Refresh the page and try again.", http.StatusForbidden)
				return
			}

			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func issueCSRFCookie(w http.ResponseWriter, secret []byte, secure bool) string {
	raw := make([]byte, 24)
	_, _ = rand.Read(raw)
	nonce := base64.RawURLEncoding.EncodeToString(raw)
	sig := signCSRF(secret, nonce)
	token := nonce + "." + sig

	http.SetCookie(w, &http.Cookie{
		Name:     csrfCookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   12 * 3600,
	})
	return token
}

func readValidCSRFCookie(r *http.Request, secret []byte) (string, bool) {
	c, err := r.Cookie(csrfCookieName)
	if err != nil || c.Value == "" {
		return "", false
	}
	parts := strings.SplitN(c.Value, ".", 2)
	if len(parts) != 2 {
		return "", false
	}
	expected := signCSRF(secret, parts[0])
	if subtle.ConstantTimeCompare([]byte(parts[1]), []byte(expected)) != 1 {
		return "", false
	}
	return c.Value, true
}

func signCSRF(secret []byte, nonce string) string {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte("csrf:"))
	mac.Write([]byte(nonce))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}
