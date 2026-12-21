package middleware

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/ClayMichael2004/chaguzi/internal/crypto"
	"github.com/ClayMichael2004/chaguzi/internal/domain"
	"github.com/ClayMichael2004/chaguzi/internal/store"
	"github.com/google/uuid"
)

const (
	AdminCookieName   = "chaguzi_admin"
	VoterCookieName   = "chaguzi_voter"
	PendingCookieName = "chaguzi_pending"

	adminCtxKey ctxKey = "admin_user"
	voterCtxKey ctxKey = "voter_claims"
)

type VoterClaims struct {
	TenantID   uuid.UUID `json:"t"`
	ElectionID uuid.UUID `json:"e"`
	VoterID    uuid.UUID `json:"v"`
	ExpiresAt  int64     `json:"exp"`
}

type PendingChallenge struct {
	TenantID   uuid.UUID `json:"t"`
	ElectionID uuid.UUID `json:"e,omitempty"`
	UserID     uuid.UUID `json:"u,omitempty"`
	Purpose    string    `json:"p"`
	Subject    string    `json:"s"`
	ExpiresAt  int64     `json:"exp"`
}

// AdminSessionStore abstracts session/user verification for RBAC middleware.
type AdminSessionStore interface {
	GetAdminSession(ctx context.Context, tenantID uuid.UUID, tokenHash string) (domain.AdminSession, error)
	GetUserByID(ctx context.Context, tenantID, userID uuid.UUID) (domain.OrgUser, error)
}

// AdminSessionWithUserStore is an optional single-query fast path that avoids
// two sequential database transactions on every authenticated admin request.
type AdminSessionWithUserStore interface {
	GetAdminSessionWithUser(ctx context.Context, tenantID uuid.UUID, tokenHash string) (domain.AdminSession, domain.OrgUser, error)
}

func CurrentAdmin(ctx context.Context) (domain.OrgUser, bool) {
	u, ok := ctx.Value(adminCtxKey).(domain.OrgUser)
	return u, ok
}

func CurrentVoter(ctx context.Context) (VoterClaims, bool) {
	v, ok := ctx.Value(voterCtxKey).(VoterClaims)
	return v, ok
}

// SignPayload creates an authenticated base64url(json).hmac token.
func SignPayload(secret []byte, payload any) (string, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	b64 := base64.RawURLEncoding.EncodeToString(raw)
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte("cookie:"))
	mac.Write([]byte(b64))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return b64 + "." + sig, nil
}

// VerifyPayload verifies and unmarshals a signed cookie payload.
func VerifyPayload(secret []byte, token string, out any) error {
	parts := strings.SplitN(token, ".", 2)
	if len(parts) != 2 {
		return errors.New("malformed signed token")
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte("cookie:"))
	mac.Write([]byte(parts[0]))
	expected := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if subtle.ConstantTimeCompare([]byte(parts[1]), []byte(expected)) != 1 {
		return errors.New("invalid token signature")
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}

func SetAdminCookie(w http.ResponseWriter, orgSlug, rawToken string, secure bool) {
	SetAdminCookieWithTTL(w, orgSlug, rawToken, 8*time.Hour, secure)
}

func SetAdminCookieWithTTL(w http.ResponseWriter, orgSlug, rawToken string, ttl time.Duration, secure bool) {
	if ttl <= 0 {
		ttl = 8 * time.Hour
	}
	http.SetCookie(w, &http.Cookie{
		Name:     AdminCookieName,
		Value:    rawToken,
		Path:     "/o/" + orgSlug,
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   int(ttl.Seconds()),
	})
}

func ClearAdminCookie(w http.ResponseWriter, orgSlug string, secure bool) {
	http.SetCookie(w, &http.Cookie{
		Name:     AdminCookieName,
		Value:    "",
		Path:     "/o/" + orgSlug,
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   -1,
	})
}

func SetVoterCookie(w http.ResponseWriter, secret []byte, orgSlug, electionSlug string, claims VoterClaims, secure bool) error {
	return SetVoterCookieWithTTL(w, secret, orgSlug, electionSlug, claims, 30*time.Minute, secure)
}

func SetVoterCookieWithTTL(w http.ResponseWriter, secret []byte, orgSlug, electionSlug string, claims VoterClaims, ttl time.Duration, secure bool) error {
	if ttl <= 0 {
		ttl = 30 * time.Minute
	}
	val, err := SignPayload(secret, claims)
	if err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{
		Name:     VoterCookieName,
		Value:    val,
		Path:     "/o/" + orgSlug + "/e/" + electionSlug,
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   int(ttl.Seconds()),
	})
	return nil
}

func ClearVoterCookie(w http.ResponseWriter, orgSlug, electionSlug string, secure bool) {
	http.SetCookie(w, &http.Cookie{
		Name:     VoterCookieName,
		Value:    "",
		Path:     "/o/" + orgSlug + "/e/" + electionSlug,
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   -1,
	})
}

// RequireAdmin verifies the signed admin session cookie scoped to CurrentTenant(ctx) and checks RBAC roles.
func RequireAdmin(sessions AdminSessionStore, pepper []byte, allowedRoles ...domain.OrgRole) func(http.Handler) http.Handler {
	allowed := make(map[domain.OrgRole]bool, len(allowedRoles))
	for _, r := range allowedRoles {
		allowed[r] = true
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			tenant, ok := CurrentTenant(r.Context())
			if !ok {
				http.NotFound(w, r)
				return
			}
			c, err := r.Cookie(AdminCookieName)
			if err != nil || c.Value == "" {
				http.Redirect(w, r, "/o/"+tenant.Slug+"/admin/login", http.StatusSeeOther)
				return
			}

			tokenHash := crypto.HashIdentifier(pepper, c.Value)
			var user domain.OrgUser
			if fast, ok := sessions.(AdminSessionWithUserStore); ok {
				_, user, err = fast.GetAdminSessionWithUser(r.Context(), tenant.ID, tokenHash)
				if err != nil {
					if errors.Is(err, store.ErrNotFound) {
						http.Redirect(w, r, "/o/"+tenant.Slug+"/admin/login", http.StatusSeeOther)
						return
					}
					http.Error(w, "Session verification failed", http.StatusInternalServerError)
					return
				}
				if !user.IsActive {
					http.Redirect(w, r, "/o/"+tenant.Slug+"/admin/login", http.StatusSeeOther)
					return
				}
			} else {
				sess, sessErr := sessions.GetAdminSession(r.Context(), tenant.ID, tokenHash)
				if sessErr != nil {
					if errors.Is(sessErr, store.ErrNotFound) {
						http.Redirect(w, r, "/o/"+tenant.Slug+"/admin/login", http.StatusSeeOther)
						return
					}
					http.Error(w, "Session verification failed", http.StatusInternalServerError)
					return
				}

				user, err = sessions.GetUserByID(r.Context(), tenant.ID, sess.UserID)
				if err != nil || !user.IsActive {
					http.Redirect(w, r, "/o/"+tenant.Slug+"/admin/login", http.StatusSeeOther)
					return
				}
			}

			if len(allowed) > 0 && !allowed[user.Role] {
				http.Error(w, "Forbidden: insufficient role permissions", http.StatusForbidden)
				return
			}

			ctx := context.WithValue(r.Context(), adminCtxKey, user)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// RequireVoter verifies the short-lived, single-election voter session cookie.
func RequireVoter(secret []byte) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			tenant, ok := CurrentTenant(r.Context())
			if !ok {
				http.NotFound(w, r)
				return
			}
			c, err := r.Cookie(VoterCookieName)
			if err != nil || c.Value == "" {
				http.Error(w, "Voter verification required", http.StatusUnauthorized)
				return
			}
			var claims VoterClaims
			if err := VerifyPayload(secret, c.Value, &claims); err != nil {
				http.Error(w, "Invalid voter session", http.StatusUnauthorized)
				return
			}
			if claims.TenantID != tenant.ID || time.Now().Unix() > claims.ExpiresAt {
				http.Error(w, "Voter session expired or scoped to another organization", http.StatusUnauthorized)
				return
			}

			ctx := context.WithValue(r.Context(), voterCtxKey, claims)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}
