package analytics

import (
	"bytes"
	"fmt"
	"html"
	"math"
	"sort"
	"strings"
)

// ComputeFallback calculates identical analytics metrics and crisp vector SVG charts in pure Go
// whenever the Python analytics service is unconfigured or temporarily unreachable.
func ComputeFallback(req AnalyzeRequest) AnalyzeResponse {
	res := AnalyzeResponse{
		Engine: "go-fallback-svg",
		Charts: make(map[string]ChartAsset),
	}

	if sel := req.SelectedElection; sel != nil {
		voted := max(0, sel.Voted)
		absent := max(0, sel.Eligible-voted)
		turnoutPct, absentPct := complementaryPct(voted, sel.Eligible)
		res.Insights = append(res.Insights, fmt.Sprintf(
			"Overall participation in %s reached %.2f%% (%d voted, %d absent — %.2f%%).",
			sel.Title, turnoutPct, voted, absent, absentPct,
		))

		var closeRaces []string
		var discrepancies []string
		totalValidAll := 0
		totalAbstAll := 0
		for _, p := range sel.Positions {
			pi := classifyRace(p)
			res.PositionAnalytics = append(res.PositionAnalytics, pi)
			totalValidAll += pi.VotesCast
			totalAbstAll += pi.Abstentions
			if pi.Competitiveness == "Close Race" || pi.Competitiveness == "Tie" {
				closeRaces = append(closeRaces, pi.Title)
			}
			if !pi.Reconciled {
				discrepancies = append(discrepancies, fmt.Sprintf("%s (%+d)", pi.Title, pi.Discrepancy))
			}
		}
		if len(discrepancies) > 0 {
			res.Insights = append(res.Insights, "AUDIT DISCREPANCY detected in position count(s): "+strings.Join(discrepancies, ", ")+".")
		}
		if len(closeRaces) > 0 {
			res.Insights = append(res.Insights, "Close or tied race(s) detected: "+strings.Join(closeRaces, ", ")+".")
		}
		if totalValidAll+totalAbstAll > 0 {
			res.Insights = append(res.Insights, fmt.Sprintf(
				"Explicit abstention rate across all ballot positions was %.2f%%.",
				exactPct(totalAbstAll, totalValidAll+totalAbstAll),
			))
		}

		for _, d := range sel.Demographics {
			abs := max(0, d.Eligible-d.Voted)
			res.DemographicSummary = append(res.DemographicSummary, DemographicSummary{
				Dimension:  d.Dimension,
				Label:      d.Label,
				Tag:        d.Tag,
				Eligible:   d.Eligible,
				Voted:      d.Voted,
				Absent:     abs,
				TurnoutPct: exactPct(d.Voted, d.Eligible),
			})
		}
		sort.Slice(res.DemographicSummary, func(i, j int) bool {
			a, b := res.DemographicSummary[i], res.DemographicSummary[j]
			if a.Dimension != b.Dimension {
				return a.Dimension < b.Dimension
			}
			if a.TurnoutPct != b.TurnoutPct {
				return a.TurnoutPct > b.TurnoutPct
			}
			return a.Label < b.Label
		})

		if len(res.DemographicSummary) >= 2 {
			var valid []DemographicSummary
			for _, d := range res.DemographicSummary {
				if d.Eligible > 0 {
					valid = append(valid, d)
				}
			}
			if len(valid) >= 2 {
				hi, lo := valid[0], valid[0]
				for _, d := range valid[1:] {
					if d.TurnoutPct > hi.TurnoutPct {
						hi = d
					}
					if d.TurnoutPct < lo.TurnoutPct {
						lo = d
					}
				}
				res.Insights = append(res.Insights, fmt.Sprintf(
					"Highest demographic turnout: %s (%.2f%%); lowest: %s (%.2f%%) — a %.2f pp gap.",
					hi.Label, hi.TurnoutPct, lo.Label, lo.TurnoutPct, roundHalfUp2(hi.TurnoutPct-lo.TurnoutPct),
				))
			}
		}

		res.Charts["participation_pie"] = svgAsset(renderParticipationPieSVG(*sel))
		res.Charts["position_distribution"] = svgAsset(renderPositionDistributionSVG(res.PositionAnalytics))
		res.Charts["demographic_turnout"] = svgAsset(renderDemographicTurnoutSVG(res.DemographicSummary))
	}

	// Exclude sandbox/practice elections from official historical aggregates whenever real elections exist
	official := make([]ElectionAnalyticsInput, 0, len(req.Elections))
	for _, e := range req.Elections {
		if !e.IsSandbox {
			official = append(official, e)
		}
	}
	if len(official) == 0 {
		official = req.Elections
	}

	if len(official) > 0 {
		totalElig := 0
		totalVoted := 0
		totalAbsent := 0
		sumRawRates := 0.0
		eligibleElections := 0
		bestIdx := 0
		bestRate := -1.0
		rates := make([]float64, len(official))

		for i, e := range official {
			v := max(0, e.Voted)
			ab := max(0, e.Eligible-v)
			totalElig += e.Eligible
			totalVoted += v
			totalAbsent += ab
			rRounded := exactPct(v, e.Eligible)
			rates[i] = rRounded
			if e.Eligible > 0 {
				sumRawRates += float64(v) * 100.0 / float64(e.Eligible)
				eligibleElections++
			}
			if rRounded > bestRate {
				bestRate = rRounded
				bestIdx = i
			}
		}
		avgUnweighted := 0.0
		if eligibleElections > 0 {
			avgUnweighted = roundHalfUp2(sumRawRates / float64(eligibleElections))
		}
		summary := InterElectionSummary{
			ElectionCount:      len(official),
			TotalEligible:      totalElig,
			TotalVoted:         totalVoted,
			TotalAbsent:        totalAbsent,
			WeightedTurnoutPct: exactPct(totalVoted, totalElig),
			AvgTurnoutPct:      avgUnweighted,
			BestElection:       official[bestIdx].Title,
			BestTurnoutPct:     bestRate,
		}
		if len(official) >= 2 {
			summary.LatestDeltaPP = roundHalfUp2(rates[len(rates)-1] - rates[len(rates)-2])
		}

		// Selected-election delta vs its true immediate predecessor in chronological official history
		if sel := req.SelectedElection; sel != nil {
			for idx, e := range official {
				if e.ID == sel.ID && idx > 0 {
					delta := roundHalfUp2(rates[idx] - rates[idx-1])
					summary.SelectedDeltaPP = delta
					summary.HasSelectedDelta = true
					summary.PreviousElection = official[idx-1].Title
					dir := "up"
					if delta < 0 {
						dir = "down"
					}
					res.Insights = append(res.Insights, fmt.Sprintf(
						"Turnout in %s moved %s %.2f pp compared to the previous election (%s).",
						sel.Title, dir, math.Abs(delta), official[idx-1].Title,
					))
					break
				}
			}
		}
		res.InterElectionSummary = summary
		res.Charts["inter_election_trend"] = svgAsset(renderInterElectionTrendSVG(official))
		if cohortSVG := renderInterElectionCohortSVG(official); cohortSVG != "" {
			res.Charts["inter_election_cohort"] = svgAsset(cohortSVG)
		}
	}

	return res
}

// exactPct computes exact ROUND_HALF_UP percentage to 2 decimal places (matches Python Decimal ROUND_HALF_UP).
func exactPct(part, total int) float64 {
	if total <= 0 {
		return 0
	}
	return math.Floor(float64(part)*10000.0/float64(total)+0.5) / 100.0
}

func roundHalfUp2(v float64) float64 {
	if v < 0 {
		return -math.Floor(-v*100.0+0.5+1e-9) / 100.0
	}
	return math.Floor(v*100.0+0.5+1e-9) / 100.0
}

// complementaryPct guarantees partPct + restPct == 100.00 when total > 0.
func complementaryPct(part, total int) (float64, float64) {
	if total <= 0 {
		return 0, 0
	}
	p := exactPct(part, total)
	r := roundHalfUp2(100.0 - p)
	if r < 0 {
		r = 0
	}
	return p, r
}

func classifyRace(pos PositionInput) PositionInsight {
	sorted := append([]CandidateInput(nil), pos.Candidates...)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].Votes != sorted[j].Votes {
			return sorted[i].Votes > sorted[j].Votes
		}
		return sorted[i].Name < sorted[j].Name
	})

	totalValid := 0
	for _, c := range sorted {
		if c.Votes > 0 {
			totalValid += c.Votes
		}
	}
	abst := max(0, pos.Abstentions)
	totalPart := totalValid + abst
	discrepancy := 0
	if totalPart > pos.Eligible {
		discrepancy = totalPart - pos.Eligible
	}
	absent := max(0, pos.Eligible-totalPart)
	reconciled := discrepancy == 0 && (totalValid+abst+absent == pos.Eligible)

	winner := "—"
	marginVotes := 0
	marginPct := 0.0
	comp := "No Votes"

	switch {
	case len(sorted) == 0:
		comp = "No Candidates"
	case totalValid == 0 && len(sorted) == 1:
		comp = "Uncontested"
	case totalValid == 0:
		comp = "No Votes"
	case len(sorted) == 1:
		winner = sorted[0].Name
		marginVotes = sorted[0].Votes
		marginPct = 100.00
		comp = "Uncontested"
	default:
		first, second := sorted[0], sorted[1]
		marginVotes = first.Votes - second.Votes
		marginPct = exactPct(marginVotes, totalValid)
		if marginVotes == 0 {
			var tied []string
			for _, c := range sorted {
				if c.Votes == first.Votes {
					tied = append(tied, c.Name)
				}
			}
			winner = "Tie (" + strings.Join(tied, " / ") + ")"
			comp = "Tie"
		} else {
			winner = first.Name
			switch {
			case marginPct < 5:
				comp = "Close Race"
			case marginPct < 20:
				comp = "Clear Win"
			default:
				comp = "Landslide"
			}
		}
	}

	return PositionInsight{
		Title:           pos.Title,
		Category:        pos.Category,
		RequiredLabels:  pos.RequiredLabels,
		Eligible:        pos.Eligible,
		VotesCast:       totalValid,
		Abstentions:     abst,
		Absent:          absent,
		TurnoutPct:      exactPct(totalPart, pos.Eligible),
		AbstentionPct:   exactPct(abst, totalPart),
		Winner:          winner,
		MarginVotes:     marginVotes,
		MarginPct:       marginPct,
		Competitiveness: comp,
		Discrepancy:     discrepancy,
		Reconciled:      reconciled,
	}
}

func svgAsset(svg string) ChartAsset {
	return ChartAsset{ContentType: "image/svg+xml", Data: []byte(svg)}
}

func svgCohortColor(tag string, idx int) string {
	switch strings.ToLower(strings.TrimSpace(tag)) {
	case "gender:female":
		return "#e11d48"
	case "gender:male":
		return "#2563eb"
	case "gender:nonbinary":
		return "#7c3aed"
	case "group:pwd":
		return "#f97316"
	default:
		cycle := []string{"#0891b2", "#f59e0b", "#7c3aed", "#f97316", "#2563eb", "#e11d48", "#4f46e5"}
		return cycle[idx%len(cycle)]
	}
}

func renderParticipationPieSVG(el ElectionAnalyticsInput) string {
	voted := max(0, el.Voted)
	absent := max(0, el.Eligible-voted)
	eligible := max(el.Eligible, voted)
	pct, absPct := complementaryPct(voted, eligible)
	circumference := 2 * math.Pi * 72
	votedLen := circumference * pct / 100.0

	return fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 520 320" width="520" height="320">`+
		`<rect width="520" height="320" fill="#ffffff"/>`+
		`<text x="260" y="34" text-anchor="middle" font-family="system-ui,sans-serif" font-size="16" font-weight="700" fill="#0f172a">Participation Breakdown (Eligible: %d)</text>`+
		`<circle cx="260" cy="148" r="72" fill="none" stroke="#ef4444" stroke-width="32"/>`+
		`<circle cx="260" cy="148" r="72" fill="none" stroke="#2563eb" stroke-width="32" stroke-dasharray="%.2f %.2f" transform="rotate(-90 260 148)"/>`+
		`<text x="260" y="144" text-anchor="middle" font-family="system-ui,sans-serif" font-size="26" font-weight="700" fill="#0f172a">%.2f%%</text>`+
		`<text x="260" y="168" text-anchor="middle" font-family="system-ui,sans-serif" font-size="12" fill="#475569">Turnout</text>`+
		`<rect x="108" y="256" width="12" height="12" rx="2" fill="#2563eb"/>`+
		`<text x="126" y="267" font-family="system-ui,sans-serif" font-size="13" fill="#0f172a">Voted: %d (%.2f%%)</text>`+
		`<rect x="108" y="280" width="12" height="12" rx="2" fill="#ef4444"/>`+
		`<text x="126" y="291" font-family="system-ui,sans-serif" font-size="13" fill="#0f172a">Absent (Did Not Vote): %d (%.2f%%)</text>`+
		`</svg>`,
		eligible, votedLen, circumference, pct, voted, pct, absent, absPct,
	)
}

func renderPositionDistributionSVG(positions []PositionInsight) string {
	var b bytes.Buffer
	h := max(220, 76+len(positions)*54+48)
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 760 %d" width="760" height="%d">`, h, h)
	b.WriteString(`<rect width="760" height="100%" fill="#ffffff"/>`)
	b.WriteString(`<text x="380" y="32" text-anchor="middle" font-family="system-ui,sans-serif" font-size="16" font-weight="700" fill="#0f172a">Per-Position Ballot Distribution (Votes, Abstentions &amp; Absent)</text>`)
	maxTotal := 1
	for _, p := range positions {
		if t := p.VotesCast + p.Abstentions + p.Absent; t > maxTotal {
			maxTotal = t
		}
	}
	barX := 210.0
	barMaxW := 490.0
	for i, p := range positions {
		y := 64 + i*54
		title := p.Title
		if len(title) > 26 {
			title = title[:26]
		}
		vw := float64(p.VotesCast) / float64(maxTotal) * barMaxW
		aw := float64(p.Abstentions) / float64(maxTotal) * barMaxW
		abw := float64(p.Absent) / float64(maxTotal) * barMaxW
		fmt.Fprintf(&b, `<text x="200" y="%d" text-anchor="end" font-family="system-ui,sans-serif" font-size="12.5" fill="#0f172a">%s</text>`, y+19, html.EscapeString(title))
		fmt.Fprintf(&b, `<rect x="%.1f" y="%d" width="%.1f" height="28" fill="#2563eb"/>`, barX, y, vw)
		fmt.Fprintf(&b, `<rect x="%.1f" y="%d" width="%.1f" height="28" fill="#f59e0b"/>`, barX+vw, y, aw)
		fmt.Fprintf(&b, `<rect x="%.1f" y="%d" width="%.1f" height="28" fill="#ef4444"/>`, barX+vw+aw, y, abw)
		fmt.Fprintf(&b, `<text x="%.1f" y="%d" font-family="system-ui,sans-serif" font-size="11.5" font-weight="700" fill="#0f172a">%d</text>`, barX+vw+aw+abw+8, y+19, p.VotesCast+p.Abstentions+p.Absent)
	}
	ly := h - 24
	fmt.Fprintf(&b, `<rect x="210" y="%d" width="12" height="12" rx="2" fill="#2563eb"/><text x="228" y="%d" font-family="system-ui,sans-serif" font-size="12" fill="#0f172a">Candidate Votes</text>`, ly, ly+10)
	fmt.Fprintf(&b, `<rect x="355" y="%d" width="12" height="12" rx="2" fill="#f59e0b"/><text x="373" y="%d" font-family="system-ui,sans-serif" font-size="12" fill="#0f172a">Explicit Abstentions</text>`, ly, ly+10)
	fmt.Fprintf(&b, `<rect x="515" y="%d" width="12" height="12" rx="2" fill="#ef4444"/><text x="533" y="%d" font-family="system-ui,sans-serif" font-size="12" fill="#0f172a">Absent</text>`, ly, ly+10)
	b.WriteString(`</svg>`)
	return b.String()
}

func renderDemographicTurnoutSVG(demos []DemographicSummary) string {
	var b bytes.Buffer
	h := max(220, 74+len(demos)*48+24)
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 640 %d" width="640" height="%d">`, h, h)
	b.WriteString(`<rect width="640" height="100%" fill="#ffffff"/>`)
	b.WriteString(`<text x="320" y="32" text-anchor="middle" font-family="system-ui,sans-serif" font-size="16" font-weight="700" fill="#0f172a">Turnout by Gender, PWD &amp; Group</text>`)
	if len(demos) == 0 {
		b.WriteString(`<text x="320" y="120" text-anchor="middle" font-family="system-ui,sans-serif" font-size="13" fill="#475569">No demographic tags recorded on this voter roll.</text></svg>`)
		return b.String()
	}
	for i, d := range demos {
		y := 60 + i*48
		fill := svgCohortColor(d.Tag, i)
		w := d.TurnoutPct / 100.0 * 320.0
		fmt.Fprintf(&b, `<text x="190" y="%d" text-anchor="end" font-family="system-ui,sans-serif" font-size="12.5" fill="#0f172a">%s</text>`, y+18, html.EscapeString(d.Label))
		fmt.Fprintf(&b, `<rect x="200" y="%d" width="320" height="24" rx="4" fill="#f1f5f9"/>`, y)
		fmt.Fprintf(&b, `<rect x="200" y="%d" width="%.1f" height="24" rx="4" fill="%s"/>`, y, w, fill)
		fmt.Fprintf(&b, `<text x="530" y="%d" font-family="system-ui,sans-serif" font-size="12" font-weight="700" fill="#0f172a">%.2f%% (%d/%d)</text>`, y+17, d.TurnoutPct, d.Voted, d.Eligible)
	}
	b.WriteString(`</svg>`)
	return b.String()
}

func renderInterElectionTrendSVG(elections []ElectionAnalyticsInput) string {
	var b bytes.Buffer
	b.WriteString(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 760 330" width="760" height="330">`)
	b.WriteString(`<rect width="760" height="330" fill="#ffffff"/>`)
	b.WriteString(`<text x="380" y="32" text-anchor="middle" font-family="system-ui,sans-serif" font-size="16" font-weight="700" fill="#0f172a">Inter-Election Turnout &amp; Absentee Comparison</text>`)
	n := len(elections)
	maxCount := 1
	for _, e := range elections {
		if e.Voted > maxCount {
			maxCount = e.Voted
		}
		if e.Absent > maxCount {
			maxCount = e.Absent
		}
	}
	slot := 620.0 / float64(max(1, n))
	for i, e := range elections {
		pct := exactPct(e.Voted, e.Eligible)
		cx := 70.0 + slot*float64(i) + slot/2.0
		vh := float64(e.Voted) / float64(maxCount) * 165.0
		ah := float64(e.Absent) / float64(maxCount) * 165.0
		title := e.Title
		if len(title) > 16 {
			title = title[:16]
		}
		fmt.Fprintf(&b, `<rect x="%.1f" y="%.1f" width="24" height="%.1f" rx="3" fill="#2563eb"/>`, cx-26, 248.0-vh, vh)
		fmt.Fprintf(&b, `<rect x="%.1f" y="%.1f" width="24" height="%.1f" rx="3" fill="#ef4444"/>`, cx+2, 248.0-ah, ah)
		fmt.Fprintf(&b, `<text x="%.1f" y="%.1f" text-anchor="middle" font-family="system-ui,sans-serif" font-size="12" font-weight="700" fill="#f97316">%.2f%%</text>`, cx, 240.0-max(vh, ah), pct)
		fmt.Fprintf(&b, `<text x="%.1f" y="274" text-anchor="middle" font-family="system-ui,sans-serif" font-size="12" fill="#475569">%s</text>`, cx, html.EscapeString(title))
	}
	b.WriteString(`<line x1="60" y1="248" x2="700" y2="248" stroke="#cbd5e1" stroke-width="1"/>`)
	b.WriteString(`<rect x="230" y="296" width="12" height="12" rx="2" fill="#2563eb"/><text x="248" y="307" font-family="system-ui,sans-serif" font-size="12" fill="#0f172a">Voted</text>`)
	b.WriteString(`<rect x="320" y="296" width="12" height="12" rx="2" fill="#ef4444"/><text x="338" y="307" font-family="system-ui,sans-serif" font-size="12" fill="#0f172a">Absent</text>`)
	b.WriteString(`<circle cx="422" cy="302" r="5" fill="#f97316"/><text x="434" y="307" font-family="system-ui,sans-serif" font-size="12" fill="#0f172a">Turnout %</text>`)
	b.WriteString(`</svg>`)
	return b.String()
}

func renderInterElectionCohortSVG(elections []ElectionAnalyticsInput) string {
	if len(elections) < 2 {
		return ""
	}
	counts := map[string]int{}
	labels := map[string]string{}
	for _, e := range elections {
		for _, d := range e.Demographics {
			if d.Eligible > 0 {
				counts[d.Tag]++
				labels[d.Tag] = d.Label
			}
		}
	}
	var tags []string
	for tag, c := range counts {
		if c >= 2 {
			tags = append(tags, tag)
		}
	}
	sort.Strings(tags)
	if len(tags) == 0 {
		return ""
	}
	if len(tags) > 4 {
		tags = tags[:4]
	}
	var b bytes.Buffer
	b.WriteString(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 760 320" width="760" height="320">`)
	b.WriteString(`<rect width="760" height="320" fill="#ffffff"/>`)
	b.WriteString(`<text x="380" y="32" text-anchor="middle" font-family="system-ui,sans-serif" font-size="16" font-weight="700" fill="#0f172a">Inter-Election Cohort Turnout Comparison</text>`)
	slot := 620.0 / float64(len(elections))
	bw := 44.0 / float64(len(tags))
	if bw > 22 {
		bw = 22
	}
	for i, e := range elections {
		cx := 70.0 + slot*float64(i) + slot/2.0
		totalW := bw * float64(len(tags))
		for ti, tag := range tags {
			pct := 0.0
			for _, d := range e.Demographics {
				if d.Tag == tag {
					pct = exactPct(d.Voted, d.Eligible)
					break
				}
			}
			bh := pct / 100.0 * 180.0
			bx := cx - totalW/2 + float64(ti)*bw
			fmt.Fprintf(&b, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="2" fill="%s"/>`, bx, 240.0-bh, bw-2, bh, svgCohortColor(tag, ti))
			if pct > 0 {
				fmt.Fprintf(&b, `<text x="%.1f" y="%.1f" text-anchor="middle" font-family="system-ui,sans-serif" font-size="9" font-weight="700" fill="#0f172a">%.2f%%</text>`, bx+(bw-2)/2, 235.0-bh, pct)
			}
		}
		fmt.Fprintf(&b, `<text x="%.1f" y="266" text-anchor="middle" font-family="system-ui,sans-serif" font-size="12" fill="#475569">%s</text>`, cx, html.EscapeString(e.Title))
	}
	for ti, tag := range tags {
		lx := 120 + ti*145
		fmt.Fprintf(&b, `<rect x="%d" y="288" width="12" height="12" rx="2" fill="%s"/><text x="%d" y="299" font-family="system-ui,sans-serif" font-size="12" fill="#0f172a">%s</text>`, lx, svgCohortColor(tag, ti), lx+18, html.EscapeString(labels[tag]))
	}
	b.WriteString(`</svg>`)
	return b.String()
}
