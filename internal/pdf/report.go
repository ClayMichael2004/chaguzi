package pdf

import (
	"bytes"
	"fmt"
	"math"
	"time"

	"codeberg.org/go-pdf/fpdf"
	"github.com/ClayMichael2004/chaguzi/internal/domain"
)

type CandidateResult struct {
	Name       string
	Department string
	Votes      int
	Percentage float64
	Rank       int
	Tied       bool
}

type PositionResult struct {
	Title         string
	CategoryName  string
	EligibleCount int
	Abstentions   int
	AbsentCount   int
	Discrepancy   int
	Reconciled    bool
	TotalVotes    int
	Candidates    []CandidateResult
}

func pdfHalfUp2(part, total int) float64 {
	if total <= 0 {
		return 0
	}
	return math.Floor(float64(part)*10000.0/float64(total)+0.5) / 100.0
}

// RenderCertifiedReport generates an official pure-Go PDF election results and audit report.
// Uses only structured in-memory data (zero HTML/URL rendering, zero SSRF risk).
func RenderCertifiedReport(
	org domain.Tenant,
	el domain.Election,
	manifest domain.CertifiedManifest,
	positions []PositionResult,
) ([]byte, error) {
	doc := fpdf.New("P", "mm", "A4", "")
	doc.SetMargins(16, 16, 16)
	doc.AddPage()

	// Header
	doc.SetFont("Helvetica", "B", 16)
	doc.CellFormat(0, 8, org.Name, "", 1, "L", false, 0, "")
	doc.SetFont("Helvetica", "B", 12)
	doc.CellFormat(0, 7, "OFFICIAL CERTIFIED ELECTION RESULTS", "", 1, "L", false, 0, "")
	doc.SetFont("Helvetica", "", 10)
	doc.SetTextColor(90, 90, 98)
	doc.CellFormat(0, 5, fmt.Sprintf("Election: %s (%s)", el.Title, el.Slug), "", 1, "L", false, 0, "")
	doc.CellFormat(0, 5, fmt.Sprintf("Certified At: %s UTC", manifest.CertifiedAt.UTC().Format(time.RFC3339)), "", 1, "L", false, 0, "")
	doc.Ln(4)

	// Integrity Summary Box
	doc.SetTextColor(9, 9, 11)
	doc.SetFillColor(244, 244, 245)
	doc.SetFont("Helvetica", "B", 9)
	turnoutPct := pdfHalfUp2(manifest.TurnoutCount, manifest.EligibleCount)
	absentCount := manifest.EligibleCount - manifest.TurnoutCount
	if absentCount < 0 {
		absentCount = 0
	}
	doc.CellFormat(32, 8, fmt.Sprintf("Eligible: %d", manifest.EligibleCount), "1", 0, "L", true, 0, "")
	doc.CellFormat(28, 8, fmt.Sprintf("Voted: %d", manifest.TurnoutCount), "1", 0, "L", true, 0, "")
	doc.CellFormat(38, 8, fmt.Sprintf("Did Not Vote: %d", absentCount), "1", 0, "L", true, 0, "")
	doc.CellFormat(36, 8, fmt.Sprintf("Turnout: %.2f%%", turnoutPct), "1", 0, "L", true, 0, "")
	doc.CellFormat(44, 8, fmt.Sprintf("Pos. Ballots: %d", manifest.BallotsCounted), "1", 1, "L", true, 0, "")

	doc.SetFont("Courier", "", 7.5)
	doc.CellFormat(0, 6, "Voter Roll SHA-256: "+el.VoterRollHash, "LR", 1, "L", false, 0, "")
	doc.CellFormat(0, 6, "Result Manifest SHA-256: "+manifest.ManifestHash, "LRB", 1, "L", false, 0, "")
	doc.Ln(6)

	// Per-position tally tables
	for _, pos := range positions {
		doc.SetFont("Helvetica", "B", 11)
		doc.SetTextColor(9, 9, 11)
		doc.CellFormat(0, 7, fmt.Sprintf("%s (%s)", pos.Title, pos.CategoryName), "", 1, "L", false, 0, "")

		doc.SetFont("Helvetica", "B", 8.5)
		doc.SetFillColor(244, 244, 245)
		doc.CellFormat(14, 7, "Rank", "1", 0, "C", true, 0, "")
		doc.CellFormat(76, 7, "Candidate", "1", 0, "L", true, 0, "")
		doc.CellFormat(48, 7, "Department", "1", 0, "L", true, 0, "")
		doc.CellFormat(20, 7, "Votes", "1", 0, "R", true, 0, "")
		doc.CellFormat(20, 7, "Valid %", "1", 1, "R", true, 0, "")

		doc.SetFont("Helvetica", "", 8.5)
		for _, c := range pos.Candidates {
			displayName := c.Name
			if c.Tied {
				displayName += " (TIED)"
			}
			doc.CellFormat(14, 6.5, fmt.Sprintf("%d", c.Rank), "1", 0, "C", false, 0, "")
			doc.CellFormat(76, 6.5, displayName, "1", 0, "L", false, 0, "")
			doc.CellFormat(48, 6.5, c.Department, "1", 0, "L", false, 0, "")
			doc.CellFormat(20, 6.5, fmt.Sprintf("%d", c.Votes), "1", 0, "R", false, 0, "")
			doc.CellFormat(20, 6.5, fmt.Sprintf("%.2f%%", c.Percentage), "1", 1, "R", false, 0, "")
		}
		abstPct := pdfHalfUp2(pos.Abstentions, pos.EligibleCount)
		absPct := pdfHalfUp2(pos.AbsentCount, pos.EligibleCount)
		doc.SetFont("Helvetica", "I", 8.5)
		doc.CellFormat(138, 6.5, "Explicit Abstentions (% of Eligible)", "1", 0, "L", false, 0, "")
		doc.CellFormat(20, 6.5, fmt.Sprintf("%d", pos.Abstentions), "1", 0, "R", false, 0, "")
		doc.CellFormat(20, 6.5, fmt.Sprintf("%.2f%%", abstPct), "1", 1, "R", false, 0, "")
		doc.CellFormat(138, 6.5, "Did Not Vote / Absent (% of Eligible)", "1", 0, "L", false, 0, "")
		doc.CellFormat(20, 6.5, fmt.Sprintf("%d", pos.AbsentCount), "1", 0, "R", false, 0, "")
		doc.CellFormat(20, 6.5, fmt.Sprintf("%.2f%%", absPct), "1", 1, "R", false, 0, "")
		totalAccounted := pos.TotalVotes + pos.Abstentions + pos.AbsentCount
		statusPct := "100.00%"
		if !pos.Reconciled && pos.Discrepancy > 0 {
			statusPct = fmt.Sprintf("DISC %+d", pos.Discrepancy)
		} else if pos.EligibleCount == 0 {
			statusPct = "0.00%"
		}
		doc.SetFont("Helvetica", "B", 8.5)
		doc.SetFillColor(242, 247, 244)
		doc.CellFormat(138, 6.5, "Total Eligible Accounted For", "1", 0, "L", true, 0, "")
		doc.CellFormat(20, 6.5, fmt.Sprintf("%d", totalAccounted), "1", 0, "R", true, 0, "")
		doc.CellFormat(20, 6.5, statusPct, "1", 1, "R", true, 0, "")
		doc.Ln(4)
	}

	var buf bytes.Buffer
	if err := doc.Output(&buf); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
