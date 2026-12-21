package pdf

import (
	"bytes"
	"testing"
	"time"

	"github.com/ClayMichael2004/chaguzi/internal/domain"
	"github.com/google/uuid"
)

func TestRenderCertifiedReport(t *testing.T) {
	org := domain.Tenant{ID: uuid.New(), Slug: "kabarak", Name: "Kabarak University"}
	el := domain.Election{ID: uuid.New(), Slug: "guild-2026", Title: "2026 Student Guild", VoterRollHash: "abcdef123456"}
	manifest := domain.CertifiedManifest{
		EligibleCount:  120,
		TurnoutCount:   96,
		BallotsCounted: 96,
		ManifestHash:   "9999aaaa8888bbbb",
		CertifiedAt:    time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC),
	}
	positions := []PositionResult{
		{
			Title:         "Guild President",
			CategoryName:  "Executive",
			EligibleCount: 120,
			Abstentions:   4,
			AbsentCount:   24,
			TotalVotes:    92,
			Candidates: []CandidateResult{
				{Rank: 1, Name: "Sarah Wanjiku", Department: "Computing", Votes: 60, Percentage: 65.2},
				{Rank: 2, Name: "Kevin Omondi", Department: "Engineering", Votes: 32, Percentage: 34.8},
			},
		},
	}

	raw, err := RenderCertifiedReport(org, el, manifest, positions)
	if err != nil {
		t.Fatalf("RenderCertifiedReport failed: %v", err)
	}
	if !bytes.HasPrefix(raw, []byte("%PDF-")) || len(raw) < 500 {
		t.Fatalf("expected valid PDF output, got %d bytes", len(raw))
	}
}
