package analytics

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ClayMichael2004/chaguzi/internal/cache"
)

func TestClientCallsPythonCachesAndFallsBack(t *testing.T) {
	var hits atomic.Int32
	fakePNG := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 1, 2, 3}
	var gotKey string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		gotKey = r.Header.Get("X-Analytics-Key")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"engine":   "python-matplotlib",
			"insights": []string{"Turnout was 80.0%."},
			"charts": map[string]string{
				"participation_pie": base64.StdEncoding.EncodeToString(fakePNG),
			},
		})
	}))
	defer srv.Close()

	mem := cache.NewMemoryStore()
	defer mem.Close()

	client := NewClient(srv.URL, "secret-123")
	req := AnalyzeRequest{
		OrgName: "Kabarak",
		SelectedElection: &ElectionAnalyticsInput{
			ID: "e1", Title: "Guild 2026", Status: "CERTIFIED",
			Eligible: 10, Voted: 8, Absent: 2,
		},
	}

	res1, err := client.AnalyzeCached(context.Background(), mem, "analytics:test:1", req)
	if err != nil {
		t.Fatalf("AnalyzeCached failed: %v", err)
	}
	if res1.Engine != "python-matplotlib" || gotKey != "secret-123" {
		t.Fatalf("unexpected python result: engine=%s key=%s", res1.Engine, gotKey)
	}
	if !bytes.Equal(res1.Charts["participation_pie"].Data, fakePNG) {
		t.Fatal("expected decoded PNG chart bytes from Python API")
	}

	// Second call MUST hit cache and NOT call Python HTTP again
	res2, err := client.AnalyzeCached(context.Background(), mem, "analytics:test:1", req)
	if err != nil || res2.Engine != "python-matplotlib" || hits.Load() != 1 {
		t.Fatalf("expected O(1) cache hit with hits=1, got hits=%d engine=%s err=%v", hits.Load(), res2.Engine, err)
	}

	// Fallback when Python API returns 500
	errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer errSrv.Close()

	fbClient := NewClient(errSrv.URL, "")
	resFB, err := fbClient.AnalyzeCached(context.Background(), mem, "analytics:test:fallback", req)
	if err != nil {
		t.Fatalf("expected graceful fallback, got err=%v", err)
	}
	if resFB.Engine != "go-fallback-svg" || resFB.Charts["participation_pie"].ContentType != "image/svg+xml" {
		t.Fatalf("expected go-fallback-svg chart, got engine=%s ct=%s", resFB.Engine, resFB.Charts["participation_pie"].ContentType)
	}
	if !bytes.Contains(resFB.Charts["participation_pie"].Data, []byte("<svg")) {
		t.Fatal("expected valid SVG payload from fallback engine")
	}
}

func TestFallbackMathIntegrityParityWithPython(t *testing.T) {
	// 1/11 = 9.09%, complement = 90.91%, sum = 100.00%; 1/16 = 6.25% exact (HALF_UP)
	vp, ap := complementaryPct(1, 11)
	if vp != 9.09 || ap != 90.91 {
		t.Fatalf("expected 9.09 / 90.91, got %.2f / %.2f", vp, ap)
	}
	if got := exactPct(1, 16); got != 6.25 {
		t.Fatalf("expected 6.25 for 1/16, got %.2f", got)
	}

	// Exact same fixture as Python test_ties_simpsons_paradox_predecessor_delta_sandbox_and_discrepancy
	req := AnalyzeRequest{
		OrgName: "Audit Test Org",
		SelectedElection: &ElectionAnalyticsInput{
			ID: "e2", Title: "Main Election", Status: "CERTIFIED",
			Eligible: 1000, Voted: 500, Absent: 500, BallotsCounted: 500,
			Positions: []PositionInput{
				{
					Title: "Three-Way Tie Seat", Eligible: 9, VotesCast: 9,
					Candidates: []CandidateInput{{Name: "A", Votes: 3}, {Name: "B", Votes: 3}, {Name: "C", Votes: 3}},
				},
				{
					Title: "Overcount Seat", Eligible: 5, VotesCast: 6, Abstentions: 1,
					Candidates: []CandidateInput{{Name: "X", Votes: 4}, {Name: "Y", Votes: 2}},
				},
			},
		},
		Elections: []ElectionAnalyticsInput{
			{ID: "e1", Title: "Small 2024", Status: "ARCHIVED", Eligible: 2, Voted: 2},
			{ID: "e2", Title: "Main Election", Status: "CERTIFIED", Eligible: 1000, Voted: 500},
			{ID: "e3", Title: "Later 2026", Status: "CERTIFIED", Eligible: 100, Voted: 90},
			{ID: "sbx", Title: "Sandbox Drill", Status: "CERTIFIED", IsSandbox: true, Eligible: 4, Voted: 4},
		},
	}

	res := ComputeFallback(req)
	if res.PositionAnalytics[0].Winner != "Tie (A / B / C)" || !res.PositionAnalytics[0].Reconciled {
		t.Fatalf("unexpected 3-way tie insight: %+v", res.PositionAnalytics[0])
	}
	if res.PositionAnalytics[1].Reconciled || res.PositionAnalytics[1].Discrepancy != 2 {
		t.Fatalf("expected discrepancy=2 on overcount seat: %+v", res.PositionAnalytics[1])
	}
	inter := res.InterElectionSummary
	if inter.ElectionCount != 3 || inter.TotalEligible != 1102 || inter.TotalVoted != 592 {
		t.Fatalf("unexpected official election totals: %+v", inter)
	}
	if inter.WeightedTurnoutPct != 53.72 || inter.AvgTurnoutPct != 80.00 {
		t.Fatalf("expected weighted=53.72 avg=80.00, got %+v", inter)
	}
	if !inter.HasSelectedDelta || inter.PreviousElection != "Small 2024" || inter.SelectedDeltaPP != -50.00 {
		t.Fatalf("expected selected delta -50.00 vs Small 2024, got %+v", inter)
	}
}

func TestClientCoalescesConcurrentColdRequests(t *testing.T) {
	var hits atomic.Int32
	fakePNG := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 9, 8, 7}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		time.Sleep(40 * time.Millisecond)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"engine":   "python-matplotlib",
			"insights": []string{"ok"},
			"charts": map[string]string{
				"participation_pie": base64.StdEncoding.EncodeToString(fakePNG),
			},
		})
	}))
	defer srv.Close()

	mem := cache.NewMemoryStore()
	defer mem.Close()

	client := NewClient(srv.URL, "")
	req := AnalyzeRequest{
		OrgName: "Coalesce Org",
		SelectedElection: &ElectionAnalyticsInput{
			ID: "e1", Title: "Guild", Status: "CERTIFIED", Eligible: 10, Voted: 5, Absent: 5,
		},
	}

	const parallel = 6
	var wg sync.WaitGroup
	errs := make(chan error, parallel)
	for i := 0; i < parallel; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := client.AnalyzeCached(context.Background(), mem, "analytics:coalesce:1", req)
			if err != nil {
				errs <- err
				return
			}
			if res.Engine != "python-matplotlib" || !bytes.Equal(res.Charts["participation_pie"].Data, fakePNG) {
				errs <- context.DeadlineExceeded
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent AnalyzeCached error: %v", err)
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("expected singleflight coalescing to issue exactly 1 HTTP call, got %d", got)
	}
	if cached, ok := client.GetCached(context.Background(), mem, "analytics:coalesce:1"); !ok || cached.Engine != "python-matplotlib" {
		t.Fatalf("expected warm GetCached hit after coalescing, ok=%v engine=%s", ok, cached.Engine)
	}
}
