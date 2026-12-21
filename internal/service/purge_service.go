package service

import (
	"context"
	"log/slog"
	"runtime/debug"
	"time"
)

type PIIPurger interface {
	PurgeDueElections(ctx context.Context, now time.Time) (int, error)
}

type SessionCleaner interface {
	CleanupExpiredSessions(ctx context.Context, now time.Time) (int64, error)
}

type PurgeService struct {
	purger         PIIPurger
	sessionCleaner SessionCleaner
	interval       time.Duration
}

func NewPurgeService(purger PIIPurger, interval time.Duration) *PurgeService {
	if interval <= 0 {
		interval = time.Hour
	}
	return &PurgeService{
		purger:   purger,
		interval: interval,
	}
}

// SetSessionCleaner registers periodic cleanup of expired admin_sessions rows.
func (s *PurgeService) SetSessionCleaner(sc SessionCleaner) {
	s.sessionCleaner = sc
}

func (s *PurgeService) RunOnce(ctx context.Context) (int, error) {
	now := time.Now().UTC()
	purged, err := s.purger.PurgeDueElections(ctx, now)
	if err != nil {
		return purged, err
	}
	if s.sessionCleaner != nil {
		if n, sErr := s.sessionCleaner.CleanupExpiredSessions(ctx, now); sErr != nil {
			slog.Error("expired_session_cleanup_failed", "err", sErr)
		} else if n > 0 {
			slog.Info("expired_sessions_cleaned", "count", n)
		}
	}
	return purged, nil
}

func (s *PurgeService) runSafe(ctx context.Context) {
	defer func() {
		if rec := recover(); rec != nil {
			slog.Error("purge_worker_panic_recovered", "panic", rec, "stack", string(debug.Stack()))
		}
	}()
	if n, err := s.RunOnce(ctx); err != nil {
		slog.Error("pii_retention_sweep_failed", "err", err)
	} else if n > 0 {
		slog.Info("pii_retention_sweep_completed", "elections_purged", n)
	}
}

// Start runs periodic PII retention purges and session cleanup until ctx is canceled.
func (s *PurgeService) Start(ctx context.Context) {
	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.runSafe(ctx)
		}
	}
}
