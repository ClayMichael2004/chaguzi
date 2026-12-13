package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os/signal"
	"syscall"
	"time"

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
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("configuration error: %v", err)
	}
	if cfg.DatabaseURL == "" {
		log.Fatal("DATABASE_URL must be set (PostgreSQL is required for RLS and migrations)")
	}

	pool, err := db.Connect(ctx, cfg.DatabaseURL)
	if err != nil {
		log.Fatalf("database connection failed: %v", err)
	}
	defer pool.Close()

	if err := pool.Migrate(ctx); err != nil {
		log.Fatalf("database migrations failed: %v", err)
	}
	log.Println("chaguzi: database connected and migrations verified")

	var cacheStore cache.Store
	if cfg.RedisURL != "" {
		rs, err := cache.NewRedisStore(ctx, cfg.RedisURL)
		if err != nil {
			log.Fatalf("redis connection failed: %v", err)
		}
		cacheStore = rs
		log.Println("chaguzi: redis cache connected")
	} else {
		cacheStore = cache.NewMemoryStore()
		log.Println("chaguzi: using in-memory cache (set REDIS_URL for multi-instance production)")
	}
	defer cacheStore.Close()

	var mailSender mailer.Sender
	switch cfg.EmailProvider {
	case "resend":
		mailSender = mailer.NewResendSender(cfg.ResendAPIKey, cfg.EmailFrom, cfg.EmailFromName)
	case "brevo":
		mailSender = mailer.NewBrevoSender(cfg.BrevoAPIKey, cfg.EmailFrom, cfg.EmailFromName)
	default:
		mailSender = mailer.NewConsoleSender()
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

	voterStore := store.NewVoterStore(pool)
	purgeSvc := service.NewPurgeService(voterStore, cfg.PIIPurgeInterval)
	go purgeSvc.Start(ctx)

	router := handler.NewRouter(handler.RouterDeps{
		Config:        cfg,
		Cache:         cacheStore,
		Mailer:        mailSender,
		Storage:       objStore,
		TenantStore:   store.NewTenantStore(pool),
		ElectionStore: store.NewElectionStore(pool),
		BallotStore:   store.NewBallotConfigStore(pool),
		VoterStore:    voterStore,
		TokenStore:    store.NewTokenStore(pool),
		BoxStore:      store.NewBallotStore(pool),
		TallyStore:    store.NewTallyStore(pool),
		AuditStore:    store.NewAuditStore(pool),
		PurgeService:  purgeSvc,
	})

	srv := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           router,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       20 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	go func() {
		log.Printf("chaguzi: listening on :%s (%s)", cfg.Port, cfg.Env)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("http server error: %v", err)
		}
	}()

	<-ctx.Done()
	log.Println("chaguzi: shutting down gracefully")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Printf("chaguzi: shutdown error: %v", err)
	}
}
