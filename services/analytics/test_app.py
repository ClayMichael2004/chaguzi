import base64
import os
import unittest

from fastapi.testclient import TestClient

from app import app, _complementary_pct, _exact_pct


class AnalyticsServiceTest(unittest.TestCase):
    def setUp(self):
        os.environ.pop("ANALYTICS_API_SECRET", None)
        self.client = TestClient(app)

    def test_healthz(self):
        resp = self.client.get("/healthz")
        self.assertEqual(resp.status_code, 200)
        self.assertEqual(resp.json()["engine"], "python-matplotlib")

    def test_exact_decimal_rounding_and_complement(self):
        # 1/11 = 9.09%, complement = 90.91%, strict sum == 100.00%
        voted_pct, absent_pct = _complementary_pct(1, 11)
        self.assertEqual(voted_pct, 9.09)
        self.assertEqual(absent_pct, 90.91)
        self.assertEqual(round(voted_pct + absent_pct, 2), 100.00)
        # 1/16 = 6.25% exact (not banker's rounded 6.2%)
        self.assertEqual(_exact_pct(1, 16), 6.25)

    def test_analyze_metrics_and_png_charts(self):
        payload = {
            "org_name": "Kabarak University",
            "selected_election": {
                "id": "e2",
                "title": "Guild 2026",
                "status": "CERTIFIED",
                "eligible": 100,
                "voted": 80,
                "absent": 20,
                "ballots_counted": 80,
                "positions": [
                    {
                        "title": "President",
                        "category": "Exec",
                        "eligible": 100,
                        "votes_cast": 76,
                        "abstentions": 4,
                        "absent": 20,
                        "candidates": [
                            {"name": "Alice", "votes": 39},
                            {"name": "Bob", "votes": 37},
                        ],
                    },
                    {
                        "title": "Ladies Representative",
                        "category": "Special",
                        "required_labels": ["Female Voters Only"],
                        "eligible": 50,
                        "votes_cast": 45,
                        "abstentions": 0,
                        "absent": 5,
                        "candidates": [
                            {"name": "Sarah", "votes": 35},
                            {"name": "Grace", "votes": 10},
                        ],
                    },
                ],
                "demographics": [
                    {"dimension": "Gender", "label": "Female", "tag": "gender:female", "eligible": 50, "voted": 45, "absent": 5},
                    {"dimension": "Gender", "label": "Male", "tag": "gender:male", "eligible": 50, "voted": 35, "absent": 15},
                    {"dimension": "Inclusion & Accessibility", "label": "PWD", "tag": "group:pwd", "eligible": 10, "voted": 9, "absent": 1},
                ],
            },
            "elections": [
                {
                    "id": "e1",
                    "title": "Guild 2025",
                    "status": "ARCHIVED",
                    "eligible": 100,
                    "voted": 70,
                    "absent": 30,
                    "demographics": [
                        {"dimension": "Gender", "label": "Female", "tag": "gender:female", "eligible": 50, "voted": 38, "absent": 12},
                        {"dimension": "Gender", "label": "Male", "tag": "gender:male", "eligible": 50, "voted": 32, "absent": 18},
                    ],
                },
                {
                    "id": "e2",
                    "title": "Guild 2026",
                    "status": "CERTIFIED",
                    "eligible": 100,
                    "voted": 80,
                    "absent": 20,
                    "demographics": [
                        {"dimension": "Gender", "label": "Female", "tag": "gender:female", "eligible": 50, "voted": 45, "absent": 5},
                        {"dimension": "Gender", "label": "Male", "tag": "gender:male", "eligible": 50, "voted": 35, "absent": 15},
                    ],
                },
            ],
        }
        resp = self.client.post("/v1/analyze", json=payload)
        self.assertEqual(resp.status_code, 200)
        data = resp.json()
        self.assertEqual(data["engine"], "python-matplotlib")
        self.assertEqual(data["position_analytics"][0]["competitiveness"], "Close Race")
        self.assertEqual(data["position_analytics"][1]["competitiveness"], "Landslide")
        self.assertEqual(data["inter_election_summary"]["latest_delta_pp"], 10.0)
        self.assertTrue(data["inter_election_summary"]["has_selected_delta"])
        self.assertEqual(data["inter_election_summary"]["selected_delta_pp"], 10.0)
        self.assertEqual(data["inter_election_summary"]["weighted_turnout_pct"], 75.0)
        for chart_key in (
            "participation_pie",
            "position_distribution",
            "demographic_turnout",
            "inter_election_trend",
            "inter_election_cohort",
        ):
            self.assertIn(chart_key, data["charts"])
            raw_png = base64.b64decode(data["charts"][chart_key])
            self.assertTrue(raw_png.startswith(b"\x89PNG"), f"{chart_key} must be valid PNG")

    def test_ties_simpsons_paradox_predecessor_delta_sandbox_and_discrepancy(self):
        payload = {
            "org_name": "Audit Test Org",
            "selected_election": {
                "id": "e2",
                "title": "Main Election",
                "status": "CERTIFIED",
                "eligible": 1000,
                "voted": 500,
                "absent": 500,
                "ballots_counted": 500,
                "positions": [
                    {
                        "title": "Three-Way Tie Seat",
                        "eligible": 9,
                        "votes_cast": 9,
                        "abstentions": 0,
                        "absent": 0,
                        "candidates": [
                            {"name": "A", "votes": 3},
                            {"name": "B", "votes": 3},
                            {"name": "C", "votes": 3},
                        ],
                    },
                    {
                        "title": "Overcount Seat",
                        "eligible": 5,
                        "votes_cast": 6,
                        "abstentions": 1,
                        "absent": 0,
                        "candidates": [
                            {"name": "X", "votes": 4},
                            {"name": "Y", "votes": 2},
                        ],
                    },
                ],
            },
            "elections": [
                {"id": "e1", "title": "Small 2024", "status": "ARCHIVED", "eligible": 2, "voted": 2, "absent": 0},
                {"id": "e2", "title": "Main Election", "status": "CERTIFIED", "eligible": 1000, "voted": 500, "absent": 500},
                {"id": "e3", "title": "Later 2026", "status": "CERTIFIED", "eligible": 100, "voted": 90, "absent": 10},
                {"id": "sbx", "title": "Sandbox Drill", "status": "CERTIFIED", "is_sandbox": True, "eligible": 4, "voted": 4, "absent": 0},
            ],
        }
        resp = self.client.post("/v1/analyze", json=payload)
        self.assertEqual(resp.status_code, 200)
        data = resp.json()

        # 3-way tie lists ALL tied names
        tie_pos = data["position_analytics"][0]
        self.assertEqual(tie_pos["competitiveness"], "Tie")
        self.assertEqual(tie_pos["winner"], "Tie (A / B / C)")
        self.assertTrue(tie_pos["reconciled"])

        # Overcount discrepancy is explicitly flagged (never silently hidden)
        disc_pos = data["position_analytics"][1]
        self.assertFalse(disc_pos["reconciled"])
        self.assertEqual(disc_pos["discrepancy"], 2)

        # Sandbox excluded: 3 official elections (2/2, 500/1000, 90/100)
        inter = data["inter_election_summary"]
        self.assertEqual(inter["election_count"], 3)
        self.assertEqual(inter["total_eligible"], 1102)
        self.assertEqual(inter["total_voted"], 592)
        # Weighted turnout: 592 / 1102 = 53.72% (NOT unweighted 80.00%!)
        self.assertEqual(inter["weighted_turnout_pct"], 53.72)
        # Unweighted mean of (100, 50, 90) = 80.00%
        self.assertEqual(inter["avg_turnout_pct"], 80.00)
        # Selected election (e2 = 50%) compared to TRUE predecessor (e1 = 100%), NOT e3-e2
        self.assertTrue(inter["has_selected_delta"])
        self.assertEqual(inter["previous_election"], "Small 2024")
        self.assertEqual(inter["selected_delta_pp"], -50.00)

    def test_zero_division_and_secret_enforcement(self):
        os.environ["ANALYTICS_API_SECRET"] = "top-secret-key"
        try:
            denied = self.client.post("/v1/analyze", json={"org_name": "Empty"})
            self.assertEqual(denied.status_code, 401)
            ok = self.client.post(
                "/v1/analyze",
                headers={"X-Analytics-Key": "top-secret-key"},
                json={"org_name": "Empty", "selected_election": {"id": "e0", "title": "Empty", "status": "CLOSED"}},
            )
            self.assertEqual(ok.status_code, 200)
            self.assertIn("participation_pie", ok.json()["charts"])
        finally:
            os.environ.pop("ANALYTICS_API_SECRET", None)

    def test_oversized_payload_rejected(self):
        too_many_elections = [
            {"id": f"e{i}", "title": f"Election {i}", "status": "CERTIFIED", "eligible": 10, "voted": 5, "absent": 5}
            for i in range(101)
        ]
        resp = self.client.post("/v1/analyze", json={"org_name": "Bounds Test", "elections": too_many_elections})
        self.assertEqual(resp.status_code, 422)

    def test_production_requires_secret_fail_closed(self):
        os.environ["CHAGUZI_ENV"] = "production"
        os.environ.pop("ANALYTICS_API_SECRET", None)
        try:
            resp = self.client.post("/v1/analyze", json={"org_name": "Prod Org"})
            self.assertEqual(resp.status_code, 503)
        finally:
            os.environ.pop("CHAGUZI_ENV", None)


if __name__ == "__main__":
    unittest.main()
