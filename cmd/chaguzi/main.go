package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/ClayMichael2004/chaguzi/internal/analytics"
	"github.com/ClayMichael2004/chaguzi/internal/cache"
	"github.com/ClayMichael2004/chaguzi/internal/config"
	"github.com/ClayMichael2004/chaguzi/internal/db"
	"github.com/ClayMichael2004/chaguzi/internal/handler"
	"github.com/ClayMichael2004/chaguzi/internal/mailer"
	"github.com/ClayMichael2004/chaguzi/internal/service"
	"github.com/ClayMichael2004/chaguzi/internal/storage"
	"github.com/ClayMichael2004/chaguzi/internal/store"
)

func main() {
	migrateOnly := flag.Bool("migrate-only", false, "run database migrations and exit")
	healthcheck := flag.Bool("healthcheck", false, "probe local /healthz endpoint and exit")
	flag.Parse()

	if *healthcheck {
		os.Exit(runHealthcheck())
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("configuration error: %v", err)
	}
	if cfg.Env == "production" {
		slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})))
	} else {
		slog.SetDefault(slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})))
	}
	if cfg.DatabaseURL == "" {
		log.Fatal("DATABASE_URL must be set (PostgreSQL is required for RLS and migrations)")
	}

	pool, err := db.ConnectWithMaxConns(ctx, cfg.DatabaseURL, int32(cfg.DBMaxConns))
	if err != nil {
		log.Fatalf("database connection failed: %v", err)
	}
	defer pool.Close()

	if err := pool.Migrate(ctx); err != nil {
		log.Fatalf("database migrations failed: %v", err)
	}
	log.Println("chaguzi: database connected and migrations verified")
	if *migrateOnly {
		log.Println("chaguzi: migrations complete, exiting")
		return
	}

	var cacheStore cache.Store
	if cfg.RedisURL != "" {
		rs, err := cache.NewRedisStore(ctx, cfg.RedisURL)
		if err != nil {
			if cfg.Env == "production" {
				log.Fatalf("redis connection failed: %v", err)
			}
			slog.Warn("chaguzi: redis unreachable in dev; falling back to in-memory cache", "error", err)
			cacheStore = cache.NewMemoryStore()
		} else {
			cacheStore = rs
			log.Println("chaguzi: redis cache connected")
		}
	} else {
		if cfg.Env == "production" {
			slog.Warn("chaguzi: REDIS_URL is not set in production; using in-memory cache (single-instance only)")
		} else {
			log.Println("chaguzi: using in-memory cache (set REDIS_URL for multi-instance production)")
		}
		cacheStore = cache.NewMemoryStore()
	}
	defer cacheStore.Close()

	mailer.SetDefaultPhoneCountryCode(cfg.DefaultPhoneCountryCode)

	var mailSender mailer.Sender
	var smsSender mailer.SMSSender
	switch cfg.EmailProvider {
	case "resend":
		rs := mailer.NewResendSender(cfg.ResendAPIKey, cfg.EmailFrom, cfg.EmailFromName)
		rs.SetEndpoint(cfg.ResendAPIURL)
		mailSender = rs
	case "brevo":
		bs := mailer.NewBrevoSender(cfg.BrevoAPIKey, cfg.EmailFrom, cfg.EmailFromName)
		bs.SetEndpoint(cfg.BrevoAPIURL)
		mailSender = bs
		bsms := mailer.NewBrevoSMSSender(cfg.BrevoAPIKey, cfg.BrevoSMSSender)
		bsms.SetEndpoint(cfg.BrevoSMSAPIURL)
		smsSender = bsms
	default:
		cs := mailer.NewConsoleSender()
		cs.PrintCode = cfg.Env != "production"
		mailSender = cs
	}
	if smsSender == nil && cfg.BrevoAPIKey != "" {
		bsms := mailer.NewBrevoSMSSender(cfg.BrevoAPIKey, cfg.BrevoSMSSender)
		bsms.SetEndpoint(cfg.BrevoSMSAPIURL)
		smsSender = bsms
	}
	if smsSender == nil && cfg.Env != "production" {
		css := mailer.NewConsoleSMSSender()
		css.PrintCode = true
		smsSender = css
	}

	var objStore storage.ObjectStore
	if cfg.StorageProvider == "s3" {
		st, err := storage.NewS3Store(ctx, cfg.S3Bucket, cfg.S3Region, cfg.S3Endpoint, cfg.S3AccessKey, cfg.S3SecretKey, cfg.MediaBaseURL)
		if err != nil {
			log.Fatalf("s3 object storage setup failed: %v", err)
		}
		objStore = st
	} else {
		st, err := storage.NewLocalStore(cfg.LocalStorageDir, cfg.MediaBaseURL)
		if err != nil {
			log.Fatalf("local storage setup failed: %v", err)
		}
		objStore = st
	}

	tenantStore := store.NewTenantStore(pool)
	voterStore := store.NewVoterStore(pool)
	purgeSvc := service.NewPurgeService(voterStore, cfg.PIIPurgeInterval)
	purgeSvc.SetSessionCleaner(tenantStore)
	go purgeSvc.Start(ctx)

	router := handler.NewRouter(handler.RouterDeps{
		Config:        cfg,
		DB:            pool,
		Cache:         cacheStore,
		Mailer:        mailSender,
		SMSSender:     smsSender,
		Storage:       objStore,
		TenantStore:   tenantStore,
		ElectionStore: store.NewElectionStore(pool),
		BallotStore:   store.NewBallotConfigStore(pool),
		VoterStore:    voterStore,
		TokenStore:    store.NewTokenStore(pool),
		BoxStore:      store.NewBallotStore(pool),
		TallyStore:    store.NewTallyStore(pool),
		AuditStore:    store.NewAuditStore(pool),
		PurgeService:  purgeSvc,
		Analytics:     analytics.NewClientWithOptions(cfg.AnalyticsURL, cfg.AnalyticsAPISecret, cfg.AnalyticsTimeout, cfg.AnalyticsCacheTTL),
	})

	addr := cfg.Host + ":" + cfg.Port
	srv := &http.Server{
		Addr:              addr,
		Handler:           router,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       cfg.HTTPReadTimeout,
		WriteTimeout:      cfg.HTTPWriteTimeout,
		IdleTimeout:       cfg.HTTPIdleTimeout,
		MaxHeaderBytes:    64 << 10,
	}

	go func() {
		log.Printf("chaguzi: listening on %s (%s)", addr, cfg.Env)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("http server error: %v", err)
		}
	}()

	<-ctx.Done()
	log.Println("chaguzi: shutting down gracefully")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Printf("chaguzi: shutdown error: %v", err)
	}
}

func runHealthcheck() int {
	host := os.Getenv("HEALTHCHECK_HOST")
	if host == "" {
		host = "127.0.0.1"
	}
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get("http://" + host + ":" + port + "/healthz")
	if err != nil {
		fmt.Fprintf(os.Stderr, "healthcheck failed: %v\n", err)
		return 1
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		fmt.Fprintf(os.Stderr, "healthcheck unexpected status: %d\n", resp.StatusCode)
		return 1
	}
	return 0
}
