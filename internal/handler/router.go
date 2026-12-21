package handler

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/ClayMichael2004/chaguzi/internal/analytics"
	"github.com/ClayMichael2004/chaguzi/internal/cache"
	"github.com/ClayMichael2004/chaguzi/internal/config"
	"github.com/ClayMichael2004/chaguzi/internal/domain"
	"github.com/ClayMichael2004/chaguzi/internal/mailer"
	"github.com/ClayMichael2004/chaguzi/internal/middleware"
	"github.com/ClayMichael2004/chaguzi/internal/service"
	"github.com/ClayMichael2004/chaguzi/internal/storage"
	"github.com/ClayMichael2004/chaguzi/internal/store"
	"github.com/ClayMichael2004/chaguzi/web"
)

// DBPinger abstracts database readiness probes without leaking pool internals.
type DBPinger interface {
	Ping(ctx context.Context) error
}

type RouterDeps struct {
	Config        *config.Config
	DB            DBPinger
	Cache         cache.Store
	Mailer        mailer.Sender
	SMSSender     mailer.SMSSender
	Storage       storage.ObjectStore
	TenantStore   *store.TenantStore
	ElectionStore *store.ElectionStore
	BallotStore   *store.BallotConfigStore
	VoterStore    *store.VoterStore
	TokenStore    *store.TokenStore
	BoxStore      *store.BallotStore
	TallyStore    *store.TallyStore
	AuditStore    *store.AuditStore
	PurgeService  *service.PurgeService
	Analytics     *analytics.Client
}

// NewRouter wires all HTTP routes, security headers, CSRF protection, tenant resolution, RBAC, and zero-PII ballot guards.
func NewRouter(d RouterDeps) http.Handler {
	cfg := d.Config
	baseDomain := ""
	if u, err := url.Parse(cfg.BaseURL); err == nil {
		baseDomain = strings.Split(u.Hostname(), ":")[0]
	}

	turnstile := middleware.NewTurnstileVerifier(cfg.TurnstileSecretKey)
	turnstile.SetEndpoint(cfg.TurnstileVerifyURL)
	limiter := cache.NewRateLimiter(d.Cache)

	electionSvc := service.NewElectionService(d.ElectionStore, d.BallotStore, d.VoterStore, d.TokenStore, d.AuditStore, cfg.KeyEncryptionKey)
	votingSvc := service.NewVotingService(d.ElectionStore, d.BallotStore, d.VoterStore, d.TokenStore, d.BoxStore, d.Cache, d.Mailer, cfg.KeyEncryptionKey, cfg.OTPPepper)
	votingSvc.SetOTPTTL(cfg.OTPTTL)
	votingSvc.SetVoterSessionTTL(cfg.VoterSessionTTL)
	voterIPLimit := cfg.VoterIPRateLimit
	if voterIPLimit <= 0 {
		voterIPLimit = 1500
	}
	votingSvc.SetVoterIPRateLimit(voterIPLimit)
	if d.SMSSender != nil {
		votingSvc.SetSMSSender(d.SMSSender)
	}
	tallySvc := service.NewTallyService(d.ElectionStore, d.BallotStore, d.VoterStore, d.TokenStore, d.BoxStore, d.TallyStore, d.AuditStore, cfg.KeyEncryptionKey)

	pub := NewPublicHandler(d.TenantStore, d.AuditStore, cfg.CookieSecure)
	pub.SetRateLimiter(limiter, cfg.TrustProxyHeaders)
	pub.SetSetupAccessCode(cfg.SetupAccessCode)
	pub.SetTurnstile(turnstile, cfg.TurnstileSiteKey)
	adminAuth := NewAdminAuthHandler(cfg, d.TenantStore, d.AuditStore, d.Cache, d.Mailer, d.Storage)
	adminDash := NewAdminDashboardHandler(cfg, d.ElectionStore, d.BallotStore, d.VoterStore, d.TenantStore, d.AuditStore, d.Storage)
	adminBallot := NewAdminBallotHandler(cfg, d.ElectionStore, d.BallotStore, d.VoterStore, electionSvc, d.AuditStore, d.Storage)
	voter := NewVoterHandler(cfg, d.ElectionStore, d.BallotStore, votingSvc, turnstile, d.Storage)
	voter.SetRateLimiter(limiter)
	results := NewResultsHandler(cfg, d.ElectionStore, d.BallotStore, d.TallyStore, d.VoterStore, d.Storage)
	analyticsClient := d.Analytics
	if analyticsClient == nil {
		analyticsClient = analytics.NewClientWithOptions(cfg.AnalyticsURL, cfg.AnalyticsAPISecret, cfg.AnalyticsTimeout, cfg.AnalyticsCacheTTL)
	}
	adminReports := NewAdminReportsHandler(cfg, d.ElectionStore, d.BallotStore, d.TallyStore, d.VoterStore, d.Cache, analyticsClient, d.Storage)
	auditH := NewAuditHandler(cfg, d.AuditStore, tallySvc, d.PurgeService, d.Storage)

	mux := http.NewServeMux()

	// Static assets & local media fallback
	mux.Handle("GET /static/", http.StripPrefix("/static/", web.StaticHandler()))
	if cfg.StorageProvider == "local" {
		fs := http.FileServer(http.Dir(cfg.LocalStorageDir))
		mux.Handle("GET /media/", http.StripPrefix("/media/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Content-Type-Options", "nosniff")
			fs.ServeHTTP(w, r)
		})))
	}

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		dbStatus := "ok"
		cacheStatus := "ok"
		healthy := true
		if d.DB != nil {
			if err := d.DB.Ping(ctx); err != nil {
				dbStatus = "error"
				healthy = false
			}
		} else {
			dbStatus = "unconfigured"
		}
		if d.Cache != nil {
			if err := d.Cache.Ping(ctx); err != nil {
				cacheStatus = "error"
				healthy = false
			}
		} else {
			cacheStatus = "unconfigured"
		}
		code := http.StatusOK
		overall := "ready"
		if !healthy {
			code = http.StatusServiceUnavailable
			overall = "degraded"
		}
		writeJSON(w, code, map[string]string{
			"status":           overall,
			"database":         dbStatus,
			"cache":            cacheStatus,
			"email_provider":   cfg.EmailProvider,
			"storage_provider": cfg.StorageProvider,
		})
	})

	// Public landing & organization setup
	mux.HandleFunc("GET /", pub.Landing)
	mux.HandleFunc("POST /setup", pub.SetupOrg)

	tenantCacheTTL := cfg.TenantCacheTTL
	if tenantCacheTTL <= 0 {
		tenantCacheTTL = 30 * time.Second
	}
	cachedTenants := middleware.NewCachedTenantLookup(d.TenantStore, tenantCacheTTL)
	withTenant := middleware.RequireTenant(cachedTenants, baseDomain)
	withAnyAdmin := func(h http.HandlerFunc) http.Handler {
		return withTenant(middleware.RequireAdmin(d.TenantStore, cfg.OTPPepper,
			domain.RoleOwner, domain.RoleReturningOfficer, domain.RoleObserver,
		)(h))
	}
	withVoter := func(h http.HandlerFunc) http.Handler {
		return withTenant(middleware.RequireVoter(cfg.SessionSecret)(h))
	}

	mux.Handle("GET /o/{orgSlug}", withTenant(http.HandlerFunc(voter.OrgHub)))

	// Admin Authentication & Recovery
	mux.Handle("GET /o/{orgSlug}/admin/login", withTenant(http.HandlerFunc(adminAuth.LoginForm)))
	mux.Handle("POST /o/{orgSlug}/admin/login", withTenant(http.HandlerFunc(adminAuth.LoginSubmit)))
	mux.Handle("GET /o/{orgSlug}/admin/verify-otp", withTenant(http.HandlerFunc(adminAuth.VerifyOTPForm)))
	mux.Handle("POST /o/{orgSlug}/admin/verify-otp", withTenant(http.HandlerFunc(adminAuth.VerifyOTPSubmit)))
	mux.Handle("GET /o/{orgSlug}/admin/logout", withTenant(http.HandlerFunc(adminAuth.Logout)))
	mux.Handle("POST /o/{orgSlug}/admin/logout", withTenant(http.HandlerFunc(adminAuth.Logout)))
	mux.Handle("GET /o/{orgSlug}/admin/forgot-password", withTenant(http.HandlerFunc(adminAuth.ForgotPasswordForm)))
	mux.Handle("POST /o/{orgSlug}/admin/forgot-password", withTenant(http.HandlerFunc(adminAuth.ForgotPasswordSubmit)))
	mux.Handle("GET /o/{orgSlug}/admin/reset-password", withTenant(http.HandlerFunc(adminAuth.ResetPasswordForm)))
	mux.Handle("POST /o/{orgSlug}/admin/reset-password", withTenant(http.HandlerFunc(adminAuth.ResetPasswordSubmit)))
	mux.Handle("GET /o/{orgSlug}/admin/accept-invite", withTenant(http.HandlerFunc(adminAuth.AcceptInviteForm)))
	mux.Handle("POST /o/{orgSlug}/admin/accept-invite", withTenant(http.HandlerFunc(adminAuth.AcceptInviteSubmit)))

	// Admin Dashboard, Ballot Builder, Voter Roll, Lifecycle, Audit & Team
	mux.Handle("GET /o/{orgSlug}/admin", withAnyAdmin(adminDash.Dashboard))
	mux.Handle("POST /o/{orgSlug}/admin/profile", withAnyAdmin(adminAuth.UpdateProfile))
	mux.Handle("GET /o/{orgSlug}/admin/team", withAnyAdmin(adminDash.TeamPage))
	mux.Handle("POST /o/{orgSlug}/admin/team/invite", withAnyAdmin(adminAuth.InviteMember))
	mux.Handle("POST /o/{orgSlug}/admin/team/{userID}/role", withAnyAdmin(adminAuth.UpdateMemberRole))

	mux.Handle("POST /o/{orgSlug}/admin/elections", withAnyAdmin(adminDash.CreateElection))
	mux.Handle("POST /o/{orgSlug}/admin/elections/{electionID}/settings", withAnyAdmin(adminDash.UpdateSettings))
	mux.Handle("GET /o/{orgSlug}/admin/elections/{electionID}/builder", withAnyAdmin(adminBallot.BuilderPage))
	mux.Handle("GET /o/{orgSlug}/admin/elections/{electionID}/candidates", withAnyAdmin(adminBallot.CandidatesPage))
	mux.Handle("GET /o/{orgSlug}/admin/elections/{electionID}/voters", withAnyAdmin(adminBallot.VotersPage))
	mux.Handle("POST /o/{orgSlug}/admin/elections/{electionID}/categories", withAnyAdmin(adminBallot.CreateCategory))
	mux.Handle("POST /o/{orgSlug}/admin/elections/{electionID}/categories/{categoryID}/edit", withAnyAdmin(adminBallot.EditCategory))
	mux.Handle("POST /o/{orgSlug}/admin/elections/{electionID}/categories/{categoryID}/delete", withAnyAdmin(adminBallot.DeleteCategory))
	mux.Handle("POST /o/{orgSlug}/admin/elections/{electionID}/positions", withAnyAdmin(adminBallot.CreatePosition))
	mux.Handle("POST /o/{orgSlug}/admin/elections/{electionID}/positions/{positionID}/delete", withAnyAdmin(adminBallot.DeletePosition))
	mux.Handle("POST /o/{orgSlug}/admin/elections/{electionID}/candidates", withAnyAdmin(adminBallot.CreateCandidate))
	mux.Handle("POST /o/{orgSlug}/admin/elections/{electionID}/candidates/{candidateID}/delete", withAnyAdmin(adminBallot.DeleteCandidate))
	mux.Handle("POST /o/{orgSlug}/admin/elections/{electionID}/voters/csv", withAnyAdmin(adminBallot.ImportVotersCSV))
	mux.Handle("POST /o/{orgSlug}/admin/elections/{electionID}/voters", withAnyAdmin(adminBallot.AddSingleVoter))
	mux.Handle("POST /o/{orgSlug}/admin/elections/{electionID}/voters/{voterID}/delete", withAnyAdmin(adminBallot.DeleteVoter))
	mux.Handle("POST /o/{orgSlug}/admin/elections/{electionID}/lock", withAnyAdmin(adminBallot.LockElection))
	mux.Handle("POST /o/{orgSlug}/admin/elections/{electionID}/open", withAnyAdmin(adminBallot.OpenElection))
	mux.Handle("POST /o/{orgSlug}/admin/elections/{electionID}/close", withAnyAdmin(adminBallot.CloseElection))
	mux.Handle("POST /o/{orgSlug}/admin/elections/{electionID}/certify", withAnyAdmin(auditH.CertifyElection))

	mux.Handle("GET /o/{orgSlug}/admin/reports", withAnyAdmin(adminReports.ReportsPage))
	mux.Handle("GET /o/{orgSlug}/admin/reports/chart/{kind}", withAnyAdmin(adminReports.ServeChart))
	mux.Handle("GET /o/{orgSlug}/admin/elections/{electionID}/reports/results.pdf", withAnyAdmin(adminReports.DownloadPDF))
	mux.Handle("GET /o/{orgSlug}/admin/elections/{electionID}/reports/turnout.csv", withAnyAdmin(adminReports.DownloadTurnoutCSV))
	mux.Handle("GET /o/{orgSlug}/admin/elections/{electionID}/reports/demographics.csv", withAnyAdmin(adminReports.DownloadDemographicsCSV))
	mux.Handle("GET /o/{orgSlug}/admin/audit", withAnyAdmin(auditH.ViewAuditLog))
	mux.Handle("POST /o/{orgSlug}/admin/purge-pii", withAnyAdmin(auditH.TriggerPIIPurge))

	// Voter Portal & Anonymous Ballot Casting
	mux.Handle("GET /o/{orgSlug}/e/{electionSlug}", withTenant(http.HandlerFunc(voter.Portal)))
	mux.Handle("POST /o/{orgSlug}/e/{electionSlug}/request-otp", withTenant(http.HandlerFunc(voter.RequestOTP)))
	mux.Handle("POST /o/{orgSlug}/e/{electionSlug}/verify-otp", withTenant(http.HandlerFunc(voter.VerifyOTP)))
	mux.Handle("GET /o/{orgSlug}/e/{electionSlug}/ballot", withVoter(voter.BallotBooth))
	mux.Handle("POST /o/{orgSlug}/e/{electionSlug}/ballot/issue-tokens", withVoter(voter.IssueTokens))
	mux.Handle("POST /o/{orgSlug}/e/{electionSlug}/ballot/confirm-participation", withVoter(voter.ConfirmParticipation))
	castLimitMW := middleware.IPRateLimit(limiter, "ballot_cast_ip", voterIPLimit, 5*time.Minute, cfg.TrustProxyHeaders, cfg.OTPPepper, true)
	mux.Handle("POST /o/{orgSlug}/e/{electionSlug}/ballot/cast", castLimitMW(middleware.AnonymousCastGuard(withTenant(http.HandlerFunc(voter.CastBallot)))))
	mux.Handle("GET /o/{orgSlug}/e/{electionSlug}/receipt", withTenant(http.HandlerFunc(voter.Receipt)))

	// Public Certified Results (view-only for voters; PDF/CSV exports strictly admin-only)
	mux.Handle("GET /o/{orgSlug}/e/{electionSlug}/results", withTenant(http.HandlerFunc(results.ViewResults)))
	mux.Handle("GET /o/{orgSlug}/e/{electionSlug}/results.pdf", withTenant(http.HandlerFunc(results.ExportsRestrictedToAdmin)))
	mux.Handle("GET /o/{orgSlug}/e/{electionSlug}/turnout.csv", withTenant(http.HandlerFunc(results.ExportsRestrictedToAdmin)))

	secMW := middleware.SecurityHeaders(cfg.MediaBaseURL, cfg.CookieSecure)
	maintMW := middleware.Maintenance(cfg.MaintenanceMode, renderError)
	csrfMW := middleware.CSRF(cfg.SessionSecret, cfg.CookieSecure, "/ballot/cast")
	bodyMW := middleware.MaxBodyBytes(2<<20, 12<<20)

	maxInFlight := cfg.MaxInFlightRequests
	if maxInFlight <= 0 {
		maxInFlight = 1024
	}
	return middleware.RequestID(
		middleware.ConcurrencyLimit(maxInFlight)(
			middleware.HostValidation(cfg.AllowedHosts)(
				middleware.StructuredLogger(
					middleware.RecovererWithRenderer(renderError)(
						middleware.Gzip(secMW(maintMW(bodyMW(csrfMW(mux))))),
					),
				),
			),
		),
	)
}
