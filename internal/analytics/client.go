package analytics

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/ClayMichael2004/chaguzi/internal/cache"
)

const defaultCacheTTL = 15 * time.Minute

type CandidateInput struct {
	Name  string `json:"name"`
	Votes int    `json:"votes"`
}

type PositionInput struct {
	Title          string           `json:"title"`
	Category       string           `json:"category"`
	RequiredLabels []string         `json:"required_labels,omitempty"`
	Eligible       int              `json:"eligible"`
	VotesCast      int              `json:"votes_cast"`
	Abstentions    int              `json:"abstentions"`
	Absent         int              `json:"absent"`
	Candidates     []CandidateInput `json:"candidates"`
}

type DemographicInput struct {
	Dimension string `json:"dimension"`
	Label     string `json:"label"`
	Tag       string `json:"tag"`
	Eligible  int    `json:"eligible"`
	Voted     int    `json:"voted"`
	Absent    int    `json:"absent"`
}

type ElectionAnalyticsInput struct {
	ID             string             `json:"id"`
	Title          string             `json:"title"`
	Status         string             `json:"status"`
	IsSandbox      bool               `json:"is_sandbox"`
	CreatedAt      string             `json:"created_at,omitempty"`
	Eligible       int                `json:"eligible"`
	Voted          int                `json:"voted"`
	Absent         int                `json:"absent"`
	BallotsCounted int                `json:"ballots_counted"`
	Positions      []PositionInput    `json:"positions,omitempty"`
	Demographics   []DemographicInput `json:"demographics,omitempty"`
}

type AnalyzeRequest struct {
	OrgName          string                   `json:"org_name"`
	SelectedElection *ElectionAnalyticsInput  `json:"selected_election,omitempty"`
	Elections        []ElectionAnalyticsInput `json:"elections,omitempty"`
}

type PositionInsight struct {
	Title           string   `json:"title"`
	Category        string   `json:"category"`
	RequiredLabels  []string `json:"required_labels,omitempty"`
	Eligible        int      `json:"eligible"`
	VotesCast       int      `json:"votes_cast"`
	Abstentions     int      `json:"abstentions"`
	Absent          int      `json:"absent"`
	TurnoutPct      float64  `json:"turnout_pct"`
	AbstentionPct   float64  `json:"abstention_pct"`
	Winner          string   `json:"winner"`
	MarginVotes     int      `json:"margin_votes"`
	MarginPct       float64  `json:"margin_pct"`
	Competitiveness string   `json:"competitiveness"`
	Discrepancy     int      `json:"discrepancy"`
	Reconciled      bool     `json:"reconciled"`
}

type DemographicSummary struct {
	Dimension  string  `json:"dimension"`
	Label      string  `json:"label"`
	Tag        string  `json:"tag"`
	Eligible   int     `json:"eligible"`
	Voted      int     `json:"voted"`
	Absent     int     `json:"absent"`
	TurnoutPct float64 `json:"turnout_pct"`
}

type InterElectionSummary struct {
	ElectionCount      int     `json:"election_count"`
	TotalEligible      int     `json:"total_eligible"`
	TotalVoted         int     `json:"total_voted"`
	TotalAbsent        int     `json:"total_absent"`
	WeightedTurnoutPct float64 `json:"weighted_turnout_pct"`
	AvgTurnoutPct      float64 `json:"avg_turnout_pct"`
	BestElection       string  `json:"best_election"`
	BestTurnoutPct     float64 `json:"best_turnout_pct"`
	SelectedDeltaPP    float64 `json:"selected_delta_pp"`
	HasSelectedDelta   bool    `json:"has_selected_delta"`
	PreviousElection   string  `json:"previous_election"`
	LatestDeltaPP      float64 `json:"latest_delta_pp"`
}

type ChartAsset struct {
	ContentType string `json:"content_type"`
	Data        []byte `json:"data"`
}

type AnalyzeResponse struct {
	Engine               string                `json:"engine"`
	Insights             []string              `json:"insights"`
	PositionAnalytics    []PositionInsight     `json:"position_analytics"`
	DemographicSummary   []DemographicSummary  `json:"demographic_summary"`
	InterElectionSummary InterElectionSummary  `json:"inter_election_summary"`
	Charts               map[string]ChartAsset `json:"charts"`
}

// Client communicates with the isolated Python analytics API with pooled keep-alive HTTP
// and seamlessly falls back to pure-Go analytics + SVG charts if unavailable.
type Client struct {
	baseURL    string
	apiSecret  string
	cacheTTL   time.Duration
	httpClient *http.Client

	inflightMu sync.Mutex
	inflight   map[string]*inflightCall
}

type inflightCall struct {
	done chan struct{}
	res  AnalyzeResponse
	err  error
}

func NewClient(baseURL, apiSecret string) *Client {
	return NewClientWithOptions(baseURL, apiSecret, 4*time.Second, defaultCacheTTL)
}

func NewClientWithOptions(baseURL, apiSecret string, timeout, cacheTTL time.Duration) *Client {
	if timeout <= 0 {
		timeout = 4 * time.Second
	}
	if cacheTTL <= 0 {
		cacheTTL = defaultCacheTTL
	}
	tr := &http.Transport{
		MaxIdleConns:        32,
		MaxIdleConnsPerHost: 16,
		IdleConnTimeout:     60 * time.Second,
	}
	return &Client{
		baseURL:   strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		apiSecret: strings.TrimSpace(apiSecret),
		cacheTTL:  cacheTTL,
		httpClient: &http.Client{
			Timeout:   timeout,
			Transport: tr,
		},
	}
}

// GetCached returns a cached AnalyzeResponse in O(1) without constructing an AnalyzeRequest.
func (c *Client) GetCached(ctx context.Context, cacheStore cache.Store, cacheKey string) (AnalyzeResponse, bool) {
	if cacheStore == nil || cacheKey == "" {
		return AnalyzeResponse{}, false
	}
	raw, err := cacheStore.Get(ctx, cacheKey)
	if err != nil || raw == "" {
		return AnalyzeResponse{}, false
	}
	var cached AnalyzeResponse
	if json.Unmarshal([]byte(raw), &cached) != nil || cached.Engine == "" {
		return AnalyzeResponse{}, false
	}
	return cached, true
}

func (c *Client) AnalyzeCached(ctx context.Context, cacheStore cache.Store, cacheKey string, req AnalyzeRequest) (AnalyzeResponse, error) {
	if cached, ok := c.GetCached(ctx, cacheStore, cacheKey); ok {
		return cached, nil
	}

	if c != nil && cacheKey != "" {
		c.inflightMu.Lock()
		if c.inflight == nil {
			c.inflight = make(map[string]*inflightCall)
		}
		if call, ok := c.inflight[cacheKey]; ok {
			c.inflightMu.Unlock()
			select {
			case <-call.done:
				return call.res, call.err
			case <-ctx.Done():
				return AnalyzeResponse{}, ctx.Err()
			}
		}
		call := &inflightCall{done: make(chan struct{})}
		c.inflight[cacheKey] = call
		c.inflightMu.Unlock()

		res := c.computeAndCache(ctx, cacheStore, cacheKey, req)
		call.res = res
		c.inflightMu.Lock()
		delete(c.inflight, cacheKey)
		c.inflightMu.Unlock()
		close(call.done)
		return res, nil
	}

	return c.computeAndCache(ctx, cacheStore, cacheKey, req), nil
}

func (c *Client) computeAndCache(ctx context.Context, cacheStore cache.Store, cacheKey string, req AnalyzeRequest) AnalyzeResponse {
	var res AnalyzeResponse
	if c != nil && c.baseURL != "" {
		pyRes, err := c.callPython(ctx, req)
		if err != nil {
			slog.Warn("analytics_python_unavailable_using_fallback", "err", err)
			res = ComputeFallback(req)
		} else {
			res = pyRes
		}
	} else {
		res = ComputeFallback(req)
	}

	if cacheStore != nil && cacheKey != "" {
		ttl := defaultCacheTTL
		if c != nil && c.cacheTTL > 0 {
			ttl = c.cacheTTL
		}
		if raw, err := json.Marshal(res); err == nil {
			_ = cacheStore.Set(ctx, cacheKey, string(raw), ttl)
		}
	}
	return res
}

func (c *Client) callPython(ctx context.Context, req AnalyzeRequest) (AnalyzeResponse, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return AnalyzeResponse{}, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/v1/analyze", bytes.NewReader(body))
	if err != nil {
		return AnalyzeResponse{}, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if c.apiSecret != "" {
		httpReq.Header.Set("X-Analytics-Key", c.apiSecret)
	}

	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return AnalyzeResponse{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return AnalyzeResponse{}, fmt.Errorf("analytics api returned %d: %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}

	var wire struct {
		Engine               string               `json:"engine"`
		Insights             []string             `json:"insights"`
		PositionAnalytics    []PositionInsight    `json:"position_analytics"`
		DemographicSummary   []DemographicSummary `json:"demographic_summary"`
		InterElectionSummary InterElectionSummary `json:"inter_election_summary"`
		Charts               map[string]string    `json:"charts"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&wire); err != nil {
		return AnalyzeResponse{}, err
	}

	charts := make(map[string]ChartAsset, len(wire.Charts))
	for k, b64 := range wire.Charts {
		decoded, err := base64.StdEncoding.DecodeString(b64)
		if err != nil || len(decoded) == 0 {
			continue
		}
		charts[k] = ChartAsset{
			ContentType: "image/png",
			Data:        decoded,
		}
	}

	return AnalyzeResponse{
		Engine:               wire.Engine,
		Insights:             wire.Insights,
		PositionAnalytics:    wire.PositionAnalytics,
		DemographicSummary:   wire.DemographicSummary,
		InterElectionSummary: wire.InterElectionSummary,
		Charts:               charts,
	}, nil
}
