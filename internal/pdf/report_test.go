package pdf

import (
	"bytes"
	"compress/zlib"
	"io"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/ClayMichael2004/chaguzi/internal/domain"
	"github.com/google/uuid"
)

func extractPDFStreamText(t *testing.T, raw []byte) string {
	t.Helper()
	re := regexp.MustCompile(`(?s)stream\r?\n(.*?)\r?\nendstream`)
	matches := re.FindAllSubmatch(raw, -1)
	var out strings.Builder
	out.Write(raw)
	for _, m := range matches {
		zr, err := zlib.NewReader(bytes.NewReader(m[1]))
		if err != nil {
			continue
		}
		decompressed, err := io.ReadAll(zr)
		_ = zr.Close()
		if err == nil {
			out.Write(decompressed)
			out.WriteByte('\n')
		}
	}
	return out.String()
}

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

	text := extractPDFStreamText(t, raw)
	for _, want := range []string{
		"Kabarak University",
		"OFFICIAL CERTIFIED ELECTION RESULTS",
		"Official Certified Election Record",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("expected PDF content to contain %q", want)
		}
	}
	for _, forbidden := range []string{
		"SHA-256",
		el.VoterRollHash,
		manifest.ManifestHash,
	} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("PDF must NOT expose cryptographic hash string %q", forbidden)
		}
	}
}
