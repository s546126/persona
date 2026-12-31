"""The fake hub's cloud panel (cloud_panel_mock.py): its answers agree with one another, without a server."""
import json
import os
import sys
import unittest

os.environ["MOCK_CLOUD_PANEL"] = "1"
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import cloud_panel_mock as mock  # noqa: E402

POINT = mock.POINT


class Handler:
    headers = {"Accept-Language": "en"}

    def __init__(self, path, body=None):
        self.path, self.last_body, self.answer = path, json.dumps(body or {}).encode(), None

    def send_json(self, body, status=200):
        self.answer = (status, body)


class CloudPanelMockTest(unittest.TestCase):
    def setUp(self):
        self.ask("GET", "/mock/cloud_panel?scenario=full")

    def ask(self, method, path, body=None):
        h = Handler(path, body)
        self.assertTrue(mock.route(h, method), path)
        return h.answer

    def test_every_link_is_a_computer_and_every_provider_is_known(self):
        machines = []
        mock.install(machines, {})
        known = {(p["extension"], p["id"]): p["status"] for p in self.ask("GET", POINT)[1]["known"]}
        self.assertEqual(set(known.values()), {"ready", "off", "not_running", "not_installed"})
        for b in self.ask("GET", POINT + "/bindings")[1]["bindings"]:
            self.assertIn(b["machine_id"], [m["id"] for m in machines])
            self.assertIn((b["extension"], b["provider"]), known)

    def test_keeping_online_needs_a_yes(self):
        path = "/api/v1/machines/rent-gpu/cloud/keep"
        self.assertEqual(self.ask("PUT", path, {"on": True})[0], 400)
        status, keep = self.ask("PUT", path, {"on": True, "confirm": True, "per_hour": 2, "per_day": 4})
        self.assertEqual((status, keep["on"], keep["per_hour"], keep["phase"]), (200, True, 2, "watching"))
        self.assertFalse(self.ask("PUT", path, {"on": False})[1]["on"])

    def test_an_old_hub_answers_without_the_new_parts(self):
        self.ask("GET", "/mock/cloud_panel?scenario=old_hub")
        self.assertNotIn("known", self.ask("GET", POINT)[1])
        self.assertFalse(mock.route(Handler(POINT + "/keep"), "GET"))

    def test_unlinking_the_last_computer_forgets_the_uninstalled_provider(self):
        self.ask("DELETE", "/api/v1/machines/rent-old/cloud")
        self.assertNotIn("not_installed", [p["status"] for p in self.ask("GET", POINT)[1]["known"]])


if __name__ == "__main__":
    unittest.main()
