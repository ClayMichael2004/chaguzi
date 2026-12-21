import base64
import os
import unittest

from fastapi.testclient import TestClient

from app import app


class AnalyticsServiceTest(unittest.TestCase):
    def setUp(self):
        os.environ.pop("ANALYTICS_API_SECRET", None)
        self.client = TestClient(app)

    def test_healthz(self):
        resp = self.client.get("/healthz")
        self.assertEqual(resp.status_code, 200)
        self.assertEqual(resp.json()["engine"], "python-matplotlib")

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


if __name__ == "__main__":
    unittest.main()
