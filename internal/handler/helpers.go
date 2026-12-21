package handler

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"

	"github.com/ClayMichael2004/chaguzi/internal/domain"
	"github.com/ClayMichael2004/chaguzi/internal/middleware"
	"github.com/ClayMichael2004/chaguzi/internal/storage"
	"github.com/ClayMichael2004/chaguzi/web/templates"
	"github.com/a-h/templ"
	"github.com/google/uuid"
)

const (
	flashCookieName   = "chaguzi_flash"
	maxPooledRenderBuf = 256 << 10
)

var renderBufPool = sync.Pool{
	New: func() any {
		return bytes.NewBuffer(make([]byte, 0, 8192))
	},
}

func acquireRenderBuf() *bytes.Buffer {
	buf := renderBufPool.Get().(*bytes.Buffer)
	buf.Reset()
	return buf
}

func releaseRenderBuf(buf *bytes.Buffer) {
	if buf.Cap() <= maxPooledRenderBuf {
		buf.Reset()
		renderBufPool.Put(buf)
	}
}

// render buffers template output before writing headers so a template error never sends
// a half-rendered 200 OK page silently.
func render(w http.ResponseWriter, r *http.Request, status int, c templ.Component) {
	buf := acquireRenderBuf()
	defer releaseRenderBuf(buf)
	if err := c.Render(r.Context(), buf); err != nil {
		slog.Error("template_render_failed",
			"request_id", middleware.GetRequestID(r.Context()),
			"method", r.Method,
			"path", r.URL.Path,
			"err", err,
		)
		renderError(w, r, http.StatusInternalServerError, "Page Render Error", "We could not display this page cleanly. Please refresh or share the reference code below.")
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(buf.Bytes())
}

// renderError renders a branded HTML error page (or structured JSON for API endpoints)
// with the correlation request ID and zero stack/internal error leakage.
func renderError(w http.ResponseWriter, r *http.Request, status int, title, message string) {
	reqID := middleware.GetRequestID(r.Context())
	w.Header().Set("Cache-Control", "no-store")

	accept := strings.ToLower(r.Header.Get("Accept"))
	isJSON := strings.Contains(accept, "application/json") ||
		strings.Contains(r.URL.Path, "/ballot/issue-tokens") ||
		strings.Contains(r.URL.Path, "/ballot/cast") ||
		r.URL.Path == "/readyz"

	if isJSON {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]string{
			"error":      message,
			"request_id": reqID,
		})
		return
	}

	backHref := "/"
	backLabel := "Return to Home"
	if slug := strings.TrimSpace(r.PathValue("orgSlug")); slug != "" {
		backHref = "/o/" + slug
		backLabel = "Back to Portal"
	}
	meta := templates.PageMeta{
		Title:    title + " — Chaguzi",
		Subtitle: "Institutional E-Voting",
	}
	buf := acquireRenderBuf()
	defer releaseRenderBuf(buf)
	if err := templates.ErrorPage(meta, status, title, message, reqID, backHref, backLabel).Render(r.Context(), buf); err != nil {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(title + ": " + message))
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(buf.Bytes())
}

func setFlash(w http.ResponseWriter, kind, msg string, secure bool) {
	raw := kind + "|" + strings.ReplaceAll(msg, "\n", " ")
	val := base64.RawURLEncoding.EncodeToString([]byte(raw))
	http.SetCookie(w, &http.Cookie{
		Name:     flashCookieName,
		Value:    val,
		Path:     "/",
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   60,
	})
}

func consumeFlash(w http.ResponseWriter, r *http.Request, secure bool) (string, string) {
	c, err := r.Cookie(flashCookieName)
	if err != nil || c.Value == "" {
		return "", ""
	}
	http.SetCookie(w, &http.Cookie{
		Name:     flashCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
	decoded, err := base64.RawURLEncoding.DecodeString(c.Value)
	if err != nil {
		return "", ""
	}
	parts := strings.SplitN(string(decoded), "|", 2)
	if len(parts) != 2 {
		return "", ""
	}
	return parts[0], parts[1]
}

func clientIP(r *http.Request, trustProxy bool) string {
	if trustProxy {
		if cf := strings.TrimSpace(r.Header.Get("CF-Connecting-IP")); cf != "" {
			return cf
		}
		if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
			first := strings.TrimSpace(strings.Split(xff, ",")[0])
			if first != "" {
				return first
			}
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func buildOrgPageMeta(w http.ResponseWriter, r *http.Request, tenant domain.Tenant, store storage.ObjectStore, secure bool, title string, links []templates.NavLink) templates.PageMeta {
	fType, fMsg := consumeFlash(w, r, secure)
	logoURL := ""
	if store != nil && tenant.LogoKey != "" {
		logoURL = store.PublicURL(tenant.LogoKey)
	}
	return templates.PageMeta{
		Title:      title,
		OrgName:    tenant.Name,
		OrgSlug:    tenant.Slug,
		OrgLogoURL: logoURL,
		FlashType:  fType,
		FlashMsg:   fMsg,
		NavLinks:   links,
	}
}

func buildAdminSidebar(
	tenant domain.Tenant,
	adminUser domain.OrgUser,
	st storage.ObjectStore,
	activeSection string,
	elections []domain.Election,
	active *domain.Election,
	hasProfileModal bool,
) *templates.AdminSidebar {
	logoURL := ""
	avatarURL := ""
	if st != nil {
		if tenant.LogoKey != "" {
			logoURL = st.PublicURL(tenant.LogoKey)
		}
		if adminUser.AvatarKey != "" {
			avatarURL = st.PublicURL(adminUser.AvatarKey)
		}
	}
	sb := &templates.AdminSidebar{
		OrgSlug:         tenant.Slug,
		OrgName:         tenant.Name,
		OrgLogoURL:      logoURL,
		ActiveSection:   activeSection,
		Role:            adminUser.Role,
		AdminName:       adminUser.FullName,
		AdminEmail:      adminUser.Email,
		AvatarURL:       avatarURL,
		HasProfileModal: hasProfileModal,
	}
	if active != nil {
		sb.ActiveElection = &templates.SidebarElection{
			ID:     active.ID.String(),
			Title:  active.Title,
			Slug:   active.Slug,
			Status: active.Status,
		}
	}
	for _, el := range elections {
		sb.Elections = append(sb.Elections, templates.SidebarElection{
			ID:     el.ID.String(),
			Title:  el.Title,
			Slug:   el.Slug,
			Status: el.Status,
		})
	}
	return sb
}

func adminNavLinks(orgSlug, active string, role domain.OrgRole) []templates.NavLink {
	links := []templates.NavLink{
		{Label: "Dashboard", Href: "/o/" + orgSlug + "/admin", Active: active == "dashboard"},
		{Label: "Audit Log", Href: "/o/" + orgSlug + "/admin/audit", Active: active == "audit"},
	}
	if role.CanManageOrg() {
		links = append(links, templates.NavLink{Label: "Team", Href: "/o/" + orgSlug + "/admin/team", Active: active == "team"})
	}
	links = append(links, templates.NavLink{Label: "Sign Out", Href: "/o/" + orgSlug + "/admin/logout", Danger: true})
	return links
}

type AuditAppender interface {
	Append(ctx context.Context, tenantID uuid.UUID, electionID *uuid.UUID, actorID *uuid.UUID, actorRole, action string, details map[string]any) error
}

func mustTenant(w http.ResponseWriter, r *http.Request) (domain.Tenant, bool) {
	t, ok := middleware.CurrentTenant(r.Context())
	if !ok {
		renderError(w, r, http.StatusNotFound, "Organization Not Found", "We could not find an organization matching this address. Double-check the link and try again.")
		return domain.Tenant{}, false
	}
	return t, true
}
