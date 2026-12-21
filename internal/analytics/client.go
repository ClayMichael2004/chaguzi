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
	httpClient *http.Client
}

func NewClient(baseURL, apiSecret string) *Client {
	tr := &http.Transport{
		MaxIdleConns:        32,
		MaxIdleConnsPerHost: 16,
		IdleConnTimeout:     60 * time.Second,
	}
	return &Client{
		baseURL:   strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		apiSecret: strings.TrimSpace(apiSecret),
		httpClient: &http.Client{
			Timeout:   4 * time.Second,
			Transport: tr,
		},
	}
}

func (c *Client) AnalyzeCached(ctx context.Context, cacheStore cache.Store, cacheKey string, req AnalyzeRequest) (AnalyzeResponse, error) {
	if cacheStore != nil && cacheKey != "" {
		if raw, err := cacheStore.Get(ctx, cacheKey); err == nil && raw != "" {
			var cached AnalyzeResponse
			if json.Unmarshal([]byte(raw), &cached) == nil && cached.Engine != "" {
				return cached, nil
			}
		}
	}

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
		if raw, err := json.Marshal(res); err == nil {
			_ = cacheStore.Set(ctx, cacheKey, string(raw), defaultCacheTTL)
		}
	}
	return res, nil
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
