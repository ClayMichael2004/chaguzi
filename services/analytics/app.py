"""Chaguzi Analytics & Charting Microservice (FastAPI + NumPy + Matplotlib).

Processes strictly ZERO-PII aggregated election counts and returns:
- Statistical insights (margins, competitiveness, roll-off, demographic turnout gaps, inter-election trends)
- Crisp 160 DPI PNG charts styled in the Chaguzi jungle-green & emerald palette
"""

from __future__ import annotations

import base64
from decimal import Decimal, ROUND_HALF_UP
import hmac
import io
import os
import threading
from typing import Any, Dict, List, Optional, Tuple

import matplotlib

matplotlib.use("Agg")
import matplotlib.pyplot as plt
import numpy as np
from fastapi import FastAPI, Header, HTTPException
from pydantic import BaseModel, Field

# High-contrast, colorblind-aware distinct data-visualization palette
BLUE = "#2563eb"       # Voted / Candidate Votes / Male
RED = "#ef4444"        # Did Not Vote (Absent)
ROSE = "#e11d48"       # Female cohort
ORANGE = "#f97316"     # Turnout % trend line / PWD cohort
YELLOW = "#f59e0b"     # Explicit Abstentions / Highlight
PURPLE = "#7c3aed"     # Non-binary / categorical cohort
CYAN = "#0891b2"       # Categorical cohort
INDIGO = "#4f46e5"     # Categorical cohort
GRID_COLOR = "#e2e8f0"
TEXT_DARK = "#0f172a"
TEXT_MUTED = "#475569"
BG_WHITE = "#ffffff"
AXIS_EDGE = "#cbd5e1"
COHORT_CYCLE = [CYAN, YELLOW, PURPLE, ORANGE, BLUE, ROSE, INDIGO]

_PLOT_LOCK = threading.Lock()


def _env_int(name: str, default: int, min_val: int, max_val: int) -> int:
    raw = os.environ.get(name, "").strip()
    if not raw:
        return default
    try:
        v = int(raw)
    except ValueError:
        return default
    return max(min_val, min(max_val, v))


MAX_ELECTIONS = _env_int("ANALYTICS_MAX_ELECTIONS", 100, 1, 1000)
MAX_POSITIONS = _env_int("ANALYTICS_MAX_POSITIONS", 100, 1, 500)
CHART_DPI = _env_int("ANALYTICS_CHART_DPI", 160, 72, 300)

plt.rcParams.update(
    {
        "font.family": "DejaVu Sans",
        "axes.edgecolor": AXIS_EDGE,
        "axes.linewidth": 0.9,
        "text.color": TEXT_DARK,
        "axes.labelcolor": TEXT_MUTED,
        "xtick.color": TEXT_MUTED,
        "ytick.color": TEXT_DARK,
        "figure.facecolor": BG_WHITE,
        "axes.facecolor": BG_WHITE,
    }
)


def _cohort_color(tag: str, dimension: str, idx: int) -> str:
    t = (tag or "").strip().lower()
    if t == "gender:female":
        return ROSE
    if t == "gender:male":
        return BLUE
    if t == "gender:nonbinary":
        return PURPLE
    if t == "group:pwd":
        return ORANGE
    return COHORT_CYCLE[idx % len(COHORT_CYCLE)]


class CandidateInput(BaseModel):
    name: str = Field(..., max_length=200)
    votes: int = 0


class PositionInput(BaseModel):
    title: str = Field(..., max_length=200)
    category: str = Field(default="", max_length=200)
    required_labels: List[str] = Field(default_factory=list, max_length=50)
    eligible: int = 0
    votes_cast: int = 0
    abstentions: int = 0
    absent: int = 0
    candidates: List[CandidateInput] = Field(default_factory=list, max_length=250)


class DemographicInput(BaseModel):
    dimension: str = Field(..., max_length=200)
    label: str = Field(..., max_length=200)
    tag: str = Field(..., max_length=200)
    eligible: int = 0
    voted: int = 0
    absent: int = 0


class ElectionAnalyticsInput(BaseModel):
    id: str = Field(..., max_length=200)
    title: str = Field(..., max_length=200)
    status: str = Field(..., max_length=64)
    is_sandbox: bool = False
    created_at: str = Field(default="", max_length=64)
    eligible: int = 0
    voted: int = 0
    absent: int = 0
    ballots_counted: int = 0
    positions: List[PositionInput] = Field(default_factory=list, max_length=MAX_POSITIONS)
    demographics: List[DemographicInput] = Field(default_factory=list, max_length=250)


class AnalyzeRequest(BaseModel):
    org_name: str = Field(default="Organization", max_length=200)
    selected_election: Optional[ElectionAnalyticsInput] = None
    elections: List[ElectionAnalyticsInput] = Field(default_factory=list, max_length=MAX_ELECTIONS)


app = FastAPI(title="Chaguzi Analytics API", version="1.0.0")


_Q2 = Decimal("0.01")


def _round_half_up_2(val: Decimal) -> Decimal:
    return val.quantize(_Q2, rounding=ROUND_HALF_UP)


def _exact_pct(part: int, total: int) -> float:
    if total <= 0:
        return 0.0
    d = (Decimal(part) * Decimal(100)) / Decimal(total)
    return float(_round_half_up_2(d))


def _complementary_pct(part: int, total: int) -> Tuple[float, float]:
    """Return (part_pct, rest_pct) rounded ROUND_HALF_UP to 2 decimals summing strictly to 100.00."""
    if total <= 0:
        return 0.0, 0.0
    p = _round_half_up_2((Decimal(part) * Decimal(100)) / Decimal(total))
    r = Decimal("100.00") - p
    if r < Decimal("0"):
        r = Decimal("0.00")
    return float(p), float(r)


def _sub_dec(a: float, b: float) -> float:
    return float(_round_half_up_2(Decimal(str(a)) - Decimal(str(b))))


def _fig_to_b64(fig: plt.Figure) -> str:
    buf = io.BytesIO()
    try:
        fig.savefig(buf, format="png", dpi=CHART_DPI, bbox_inches="tight", facecolor=BG_WHITE)
        return base64.b64encode(buf.getvalue()).decode("ascii")
    finally:
        plt.close(fig)


def _classify_race(pos: PositionInput) -> Dict[str, Any]:
    sorted_cands = sorted(pos.candidates, key=lambda c: (-c.votes, c.name))
    total_valid = sum(max(0, c.votes) for c in sorted_cands)
    abst = max(0, pos.abstentions)
    total_participated = total_valid + abst
    discrepancy = max(0, total_participated - pos.eligible)
    absent = max(0, pos.eligible - total_participated)
    reconciled = discrepancy == 0 and (total_valid + abst + absent == pos.eligible)

    winner = ""
    margin_votes = 0
    margin_pct = 0.0
    competitiveness = "No Votes"

    if not sorted_cands:
        winner = "—"
        competitiveness = "No Candidates"
    elif total_valid == 0:
        winner = "—"
        competitiveness = "Uncontested" if len(sorted_cands) == 1 else "No Votes"
    elif len(sorted_cands) == 1:
        winner = sorted_cands[0].name
        margin_votes = sorted_cands[0].votes
        margin_pct = 100.00
        competitiveness = "Uncontested"
    else:
        first, second = sorted_cands[0], sorted_cands[1]
        margin_votes = first.votes - second.votes
        margin_pct = _exact_pct(margin_votes, total_valid)
        if margin_votes == 0:
            tied_names = [c.name for c in sorted_cands if c.votes == first.votes]
            winner = f"Tie ({' / '.join(tied_names)})"
            competitiveness = "Tie"
        else:
            winner = first.name
            if margin_pct < 5.0:
                competitiveness = "Close Race"
            elif margin_pct < 20.0:
                competitiveness = "Clear Win"
            else:
                competitiveness = "Landslide"

    return {
        "title": pos.title,
        "category": pos.category,
        "required_labels": pos.required_labels,
        "eligible": pos.eligible,
        "votes_cast": total_valid,
        "abstentions": abst,
        "absent": absent,
        "turnout_pct": _exact_pct(total_participated, pos.eligible),
        "abstention_pct": _exact_pct(abst, total_participated),
        "winner": winner,
        "margin_votes": margin_votes,
        "margin_pct": margin_pct,
        "competitiveness": competitiveness,
        "discrepancy": discrepancy,
        "reconciled": reconciled,
    }


def _render_participation_pie(el: ElectionAnalyticsInput) -> str:
    voted = max(0, el.voted)
    absent = max(0, el.eligible - voted)
    eligible = max(el.eligible, voted)
    turnout_pct, absent_pct = _complementary_pct(voted, eligible)

    fig, ax = plt.subplots(figsize=(5.6, 3.8))
    if eligible <= 0:
        ax.text(0.5, 0.5, "No eligible voters recorded", ha="center", va="center", fontsize=11, color=TEXT_MUTED)
        ax.axis("off")
        ax.set_title("Voter Participation", fontsize=12, fontweight="bold", color=TEXT_DARK, pad=12)
        return _fig_to_b64(fig)

    values = np.array([voted, absent], dtype=float)
    colors = [BLUE, RED]
    wedges, _ = ax.pie(
        values,
        colors=colors,
        startangle=90,
        counterclock=False,
        wedgeprops={"width": 0.42, "edgecolor": BG_WHITE, "linewidth": 2.5},
    )
    ax.text(0, 0.08, f"{turnout_pct:.2f}%", ha="center", va="center", fontsize=21, fontweight="bold", color=TEXT_DARK)
    ax.text(0, -0.16, "Turnout", ha="center", va="center", fontsize=10, color=TEXT_MUTED)
    legend_labels = [
        f"Voted: {voted:,} ({turnout_pct:.2f}%)",
        f"Absent (Did Not Vote): {absent:,} ({absent_pct:.2f}%)",
    ]
    ax.legend(
        wedges,
        legend_labels,
        loc="upper center",
        bbox_to_anchor=(0.5, -0.02),
        frameon=False,
        fontsize=9.5,
        ncol=1,
    )
    ax.set_title(f"Participation Breakdown (Eligible: {eligible:,})", fontsize=11.5, fontweight="bold", color=TEXT_DARK, pad=10)
    return _fig_to_b64(fig)


def _render_position_distribution(el: ElectionAnalyticsInput) -> str:
    positions = el.positions
    if not positions:
        fig, ax = plt.subplots(figsize=(7.2, 2.8))
        ax.text(0.5, 0.5, "No ballot positions recorded", ha="center", va="center", fontsize=11, color=TEXT_MUTED)
        ax.axis("off")
        return _fig_to_b64(fig)

    # Reverse so the first position appears at the top
    labels = [p.title[:28] for p in reversed(positions)]
    votes_arr = np.array([max(0, p.votes_cast) for p in reversed(positions)], dtype=float)
    abst_arr = np.array([max(0, p.abstentions) for p in reversed(positions)], dtype=float)
    abs_arr = np.array([max(0, p.absent) for p in reversed(positions)], dtype=float)

    fig_h = max(3.2, 0.62 * len(labels) + 1.5)
    fig, ax = plt.subplots(figsize=(8.0, fig_h))
    y = np.arange(len(labels))

    ax.barh(y, votes_arr, height=0.58, color=BLUE, label="Candidate Votes")
    ax.barh(y, abst_arr, height=0.58, left=votes_arr, color=YELLOW, label="Explicit Abstentions")
    ax.barh(y, abs_arr, height=0.58, left=votes_arr + abst_arr, color=RED, label="Did Not Vote (Absent)")

    totals = votes_arr + abst_arr + abs_arr
    max_total = float(np.max(totals)) if len(totals) > 0 and np.max(totals) > 0 else 1.0
    for i, total in enumerate(totals):
        if total > 0:
            ax.text(total + max_total * 0.015, y[i], f"{int(total):,}", va="center", fontsize=8.5, fontweight="bold", color=TEXT_DARK)

    ax.set_yticks(y)
    ax.set_yticklabels(labels, fontsize=9.2)
    ax.set_xlim(0, max_total * 1.14)
    ax.set_xlabel("Eligible Voters Accounted For", fontsize=9.2)
    ax.set_title("Per-Position Ballot Distribution (Votes, Abstentions & Absent)", fontsize=11.5, fontweight="bold", color=TEXT_DARK, pad=12)
    ax.grid(axis="x", color=GRID_COLOR, linestyle="-", linewidth=0.7)
    ax.set_axisbelow(True)
    ax.spines["top"].set_visible(False)
    ax.spines["right"].set_visible(False)
    ax.legend(loc="upper center", bbox_to_anchor=(0.5, -0.18), ncol=3, frameon=False, fontsize=8.8)
    return _fig_to_b64(fig)


def _render_demographic_turnout(el: ElectionAnalyticsInput) -> str:
    demos = [d for d in el.demographics if d.eligible > 0]
    if not demos:
        fig, ax = plt.subplots(figsize=(6.4, 3.0))
        ax.text(
            0.5,
            0.5,
            "No demographic tags (Gender / PWD / Faculty)\nwere recorded on this voter roll.",
            ha="center",
            va="center",
            fontsize=10,
            color=TEXT_MUTED,
        )
        ax.axis("off")
        ax.set_title("Demographic & Inclusion Turnout", fontsize=11.5, fontweight="bold", color=TEXT_DARK, pad=10)
        return _fig_to_b64(fig)

    demos_sorted = sorted(demos, key=lambda d: (_exact_pct(d.voted, d.eligible), d.eligible))
    labels = [f"{d.label} ({d.dimension})" if d.dimension in ("Gender", "Inclusion & Accessibility") else d.label for d in demos_sorted]
    labels = [lbl[:34] for lbl in labels]
    pcts = np.array([_exact_pct(d.voted, d.eligible) for d in demos_sorted], dtype=float)
    bar_colors = [_cohort_color(d.tag, d.dimension, idx) for idx, d in enumerate(demos_sorted)]

    fig_h = max(3.2, 0.56 * len(labels) + 1.4)
    fig, ax = plt.subplots(figsize=(6.8, fig_h))
    y = np.arange(len(labels))
    ax.barh(y, pcts, height=0.58, color=bar_colors)
    for i, d in enumerate(demos_sorted):
        ax.text(min(100.0, pcts[i]) + 1.8, y[i], f"{pcts[i]:.2f}% ({d.voted}/{d.eligible})", va="center", fontsize=8.4, fontweight="bold", color=TEXT_DARK)

    ax.set_yticks(y)
    ax.set_yticklabels(labels, fontsize=9)
    ax.set_xlim(0, 128)
    ax.set_xticks([0, 20, 40, 60, 80, 100])
    ax.set_xlabel("Turnout Rate (%)", fontsize=9.2)
    ax.set_title("Turnout by Gender, PWD & Group", fontsize=11.5, fontweight="bold", color=TEXT_DARK, pad=12)
    ax.grid(axis="x", color=GRID_COLOR, linestyle="-", linewidth=0.7)
    ax.set_axisbelow(True)
    ax.spines["top"].set_visible(False)
    ax.spines["right"].set_visible(False)
    return _fig_to_b64(fig)


def _render_inter_election_trend(elections: List[ElectionAnalyticsInput]) -> str:
    if not elections:
        fig, ax = plt.subplots(figsize=(7.2, 3.0))
        ax.text(0.5, 0.5, "No completed elections available for comparison.", ha="center", va="center", fontsize=10, color=TEXT_MUTED)
        ax.axis("off")
        return _fig_to_b64(fig)

    labels = [e.title[:18] for e in elections]
    voted = np.array([max(0, e.voted) for e in elections], dtype=float)
    absent = np.array([max(0, e.eligible - e.voted) for e in elections], dtype=float)
    turnout_pcts = np.array([_exact_pct(e.voted, e.eligible) for e in elections], dtype=float)

    x = np.arange(len(labels))
    width = 0.36
    fig, ax1 = plt.subplots(figsize=(8.0, 4.0))
    ax1.bar(x - width / 2, voted, width, label="Voted", color=BLUE)
    ax1.bar(x + width / 2, absent, width, label="Absent (Did Not Vote)", color=RED)
    ax1.set_ylim(bottom=0)
    ax1.set_ylabel("Number of Voters", fontsize=9.2, color=TEXT_MUTED)
    ax1.set_xticks(x)
    ax1.set_xticklabels(labels, fontsize=9, rotation=12 if len(labels) > 4 else 0, ha="right" if len(labels) > 4 else "center")
    ax1.grid(axis="y", color=GRID_COLOR, linestyle="-", linewidth=0.7)
    ax1.set_axisbelow(True)
    ax1.spines["top"].set_visible(False)

    ax2 = ax1.twinx()
    ax2.plot(x, turnout_pcts, color=ORANGE, marker="o", linewidth=2.4, markersize=7, label="Turnout %")
    ax2.set_ylim(0, 114)
    ax2.set_ylabel("Turnout Rate (%)", fontsize=9.2, color=ORANGE)
    ax2.spines["top"].set_visible(False)
    for i, pct in enumerate(turnout_pcts):
        ax2.text(x[i], pct + 3.8, f"{pct:.2f}%", ha="center", fontsize=8.4, fontweight="bold", color=ORANGE)

    h1, l1 = ax1.get_legend_handles_labels()
    h2, l2 = ax2.get_legend_handles_labels()
    ax1.legend(h1 + h2, l1 + l2, loc="upper center", bbox_to_anchor=(0.5, -0.22), ncol=3, frameon=False, fontsize=8.8)
    ax1.set_title("Inter-Election Turnout & Absentee Comparison", fontsize=11.5, fontweight="bold", color=TEXT_DARK, pad=12)
    return _fig_to_b64(fig)


def _render_inter_election_cohort(elections: List[ElectionAnalyticsInput]) -> Optional[str]:
    # Track up to 4 most frequently appearing demographic tags across elections
    tag_counts: Dict[str, int] = {}
    tag_labels: Dict[str, str] = {}
    for el in elections:
        for d in el.demographics:
            if d.eligible > 0 and d.dimension in ("Gender", "Inclusion & Accessibility", "Faculty / School"):
                tag_counts[d.tag] = tag_counts.get(d.tag, 0) + 1
                tag_labels[d.tag] = d.label

    top_tags = [t for t, c in sorted(tag_counts.items(), key=lambda kv: (-kv[1], kv[0])) if c >= 2][:4]
    if len(elections) < 2 or not top_tags:
        return None

    x = np.arange(len(elections))
    width = 0.78 / max(1, len(top_tags))
    fig, ax = plt.subplots(figsize=(8.0, 3.8))

    for idx, tag in enumerate(top_tags):
        vals = []
        for el in elections:
            match = next((d for d in el.demographics if d.tag == tag), None)
            vals.append(_exact_pct(match.voted, match.eligible) if match else 0.0)
        offset = (idx - (len(top_tags) - 1) / 2.0) * width
        bars = ax.bar(x + offset, vals, width * 0.92, label=tag_labels[tag], color=_cohort_color(tag, "", idx))
        for bar, val in zip(bars, vals):
            if val > 0:
                ax.text(bar.get_x() + bar.get_width() / 2.0, val + 2.0, f"{val:.2f}%", ha="center", va="bottom", fontsize=7.2, fontweight="bold", color=TEXT_DARK)

    ax.set_xticks(x)
    ax.set_xticklabels([e.title[:18] for e in elections], fontsize=9)
    ax.set_ylim(0, 114)
    ax.set_ylabel("Turnout Rate (%)", fontsize=9.2)
    ax.set_title("Inter-Election Cohort Turnout Comparison", fontsize=11.5, fontweight="bold", color=TEXT_DARK, pad=12)
    ax.grid(axis="y", color=GRID_COLOR, linestyle="-", linewidth=0.7)
    ax.set_axisbelow(True)
    ax.spines["top"].set_visible(False)
    ax.spines["right"].set_visible(False)
    ax.legend(loc="upper center", bbox_to_anchor=(0.5, -0.2), ncol=min(4, len(top_tags)), frameon=False, fontsize=8.8)
    return _fig_to_b64(fig)


@app.get("/healthz")
def healthz() -> Dict[str, str]:
    return {"status": "ok", "engine": "python-matplotlib"}


@app.post("/v1/analyze")
def analyze(req: AnalyzeRequest, x_analytics_key: Optional[str] = Header(default=None)) -> Dict[str, Any]:
    env = os.environ.get("CHAGUZI_ENV", "development").strip().lower()
    expected = os.environ.get("ANALYTICS_API_SECRET", "").strip()
    if env == "production" and not expected:
        raise HTTPException(status_code=503, detail="ANALYTICS_API_SECRET must be configured in production")
    if expected:
        if not x_analytics_key or not hmac.compare_digest(x_analytics_key, expected):
            raise HTTPException(status_code=401, detail="invalid analytics API key")

    sel = req.selected_election
    insights: List[str] = []
    pos_analytics: List[Dict[str, Any]] = []
    demo_summary: List[Dict[str, Any]] = []
    charts: Dict[str, str] = {}

    if sel is not None:
        voted = max(0, sel.voted)
        absent = max(0, sel.eligible - voted)
        turnout_pct, absent_pct = _complementary_pct(voted, sel.eligible)
        insights.append(
            f"Overall participation in {sel.title} reached {turnout_pct:.2f}% ({voted:,} voted, {absent:,} absent — {absent_pct:.2f}%)."
        )

        pos_analytics = [_classify_race(p) for p in sel.positions]
        discrepancies = [f"{p['title']} ({p['discrepancy']:+d})" for p in pos_analytics if not p["reconciled"]]
        if discrepancies:
            insights.append(f"AUDIT DISCREPANCY detected in position count(s): {', '.join(discrepancies)}.")

        close_races = [p["title"] for p in pos_analytics if p["competitiveness"] in ("Close Race", "Tie")]
        if close_races:
            insights.append(f"Close or tied race(s) detected: {', '.join(close_races)}.")

        total_votes_all = sum(p["votes_cast"] for p in pos_analytics)
        total_abst_all = sum(p["abstentions"] for p in pos_analytics)
        if total_votes_all + total_abst_all > 0:
            overall_abst_rate = _exact_pct(total_abst_all, total_votes_all + total_abst_all)
            insights.append(f"Explicit abstention rate across all ballot positions was {overall_abst_rate:.2f}%.")

        for d in sel.demographics:
            pct = _exact_pct(d.voted, d.eligible)
            demo_summary.append(
                {
                    "dimension": d.dimension,
                    "label": d.label,
                    "tag": d.tag,
                    "eligible": d.eligible,
                    "voted": d.voted,
                    "absent": max(0, d.eligible - d.voted),
                    "turnout_pct": pct,
                }
            )
        demo_summary.sort(key=lambda x: (x["dimension"], -x["turnout_pct"], x["label"]))

        valid_demos = [d for d in demo_summary if d["eligible"] > 0]
        if len(valid_demos) >= 2:
            highest = max(valid_demos, key=lambda d: d["turnout_pct"])
            lowest = min(valid_demos, key=lambda d: d["turnout_pct"])
            gap = _sub_dec(highest["turnout_pct"], lowest["turnout_pct"])
            insights.append(
                f"Highest demographic turnout: {highest['label']} ({highest['turnout_pct']:.2f}%); lowest: {lowest['label']} ({lowest['turnout_pct']:.2f}%) — a {gap:.2f} pp gap."
            )

        with _PLOT_LOCK:
            charts["participation_pie"] = _render_participation_pie(sel)
            charts["position_distribution"] = _render_position_distribution(sel)
            charts["demographic_turnout"] = _render_demographic_turnout(sel)

    # Exclude sandbox/practice elections from official historical aggregates whenever real elections exist
    official = [e for e in req.elections if not e.is_sandbox]
    if not official:
        official = list(req.elections)

    inter_summary: Dict[str, Any] = {
        "election_count": len(official),
        "total_eligible": 0,
        "total_voted": 0,
        "total_absent": 0,
        "weighted_turnout_pct": 0.0,
        "avg_turnout_pct": 0.0,
        "best_election": "",
        "best_turnout_pct": 0.0,
        "selected_delta_pp": 0.0,
        "has_selected_delta": False,
        "previous_election": "",
        "latest_delta_pp": 0.0,
    }
    if official:
        total_elig = sum(max(0, e.eligible) for e in official)
        total_voted = sum(max(0, e.voted) for e in official)
        total_absent = sum(max(0, e.eligible - max(0, e.voted)) for e in official)
        rates = [_exact_pct(max(0, e.voted), max(0, e.eligible)) for e in official]

        # Exact unrounded rational mean to avoid double-rounding drift
        raw_rates = [
            (Decimal(max(0, e.voted)) * Decimal(100)) / Decimal(e.eligible)
            for e in official
            if e.eligible > 0
        ]
        avg_unweighted = float(_round_half_up_2(sum(raw_rates) / Decimal(len(raw_rates)))) if raw_rates else 0.0

        inter_summary["total_eligible"] = total_elig
        inter_summary["total_voted"] = total_voted
        inter_summary["total_absent"] = total_absent
        inter_summary["weighted_turnout_pct"] = _exact_pct(total_voted, total_elig)
        inter_summary["avg_turnout_pct"] = avg_unweighted

        best_idx = max(range(len(official)), key=lambda i: rates[i])
        inter_summary["best_election"] = official[best_idx].title
        inter_summary["best_turnout_pct"] = rates[best_idx]

        if len(official) >= 2:
            inter_summary["latest_delta_pp"] = _sub_dec(rates[-1], rates[-2])

        # Selected-election delta vs its true immediate predecessor in chronological official history
        if sel is not None:
            for idx, e in enumerate(official):
                if e.id == sel.id and idx > 0:
                    delta = _sub_dec(rates[idx], rates[idx - 1])
                    inter_summary["selected_delta_pp"] = delta
                    inter_summary["has_selected_delta"] = True
                    inter_summary["previous_election"] = official[idx - 1].title
                    direction = "up" if delta >= 0 else "down"
                    insights.append(
                        f"Turnout in {sel.title} moved {direction} {abs(delta):.2f} pp compared to the previous election ({official[idx - 1].title})."
                    )
                    break

        with _PLOT_LOCK:
            charts["inter_election_trend"] = _render_inter_election_trend(official)
            cohort_b64 = _render_inter_election_cohort(official)
            if cohort_b64:
                charts["inter_election_cohort"] = cohort_b64

    return {
        "engine": "python-matplotlib",
        "insights": insights,
        "position_analytics": pos_analytics,
        "demographic_summary": demo_summary,
        "inter_election_summary": inter_summary,
        "charts": charts,
    }
