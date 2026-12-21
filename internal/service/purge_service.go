package service

import (
	"context"
	"log"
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
			log.Printf("[purge] expired session cleanup error: %v", sErr)
		} else if n > 0 {
			log.Printf("[purge] removed %d expired admin session(s)", n)
		}
	}
	return purged, nil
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
			if n, err := s.RunOnce(ctx); err != nil {
				log.Printf("[purge] retention sweep error: %v", err)
			} else if n > 0 {
				log.Printf("[purge] erased voter PII for %d certified election(s)", n)
			}
		}
	}
}
