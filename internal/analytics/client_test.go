package analytics

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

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
