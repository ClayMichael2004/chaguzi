package service

import (
	"context"
	"log"
	"time"
)

type PIIPurger interface {
	PurgeDueElections(ctx context.Context, now time.Time) (int, error)
}

type PurgeService struct {
	purger   PIIPurger
	interval time.Duration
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

func (s *PurgeService) RunOnce(ctx context.Context) (int, error) {
	return s.purger.PurgeDueElections(ctx, time.Now().UTC())
}

// Start runs periodic PII retention purges until ctx is canceled.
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
