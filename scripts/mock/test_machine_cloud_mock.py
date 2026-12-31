"""The fake hub's cloud computer (machine_cloud_mock.py): each scenario's states, without a server."""
import json
import os
import sys
import unittest

os.environ["MOCK_MACHINE_CLOUD"] = "1"
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import machine_cloud_mock as mock  # noqa: E402


class Handler:
    headers = {"Accept-Language": "zh-Hans"}

    def __init__(self, path, body=None):
        self.path, self.last_body, self.answer = path, json.dumps(body or {}).encode(), None

    def send_json(self, body, status=200):
        self.answer = (status, body)


class CloudMockTest(unittest.TestCase):
    def setUp(self):
        self.machines = [{"id": "nas", "online": False}]
        mock.install(self.machines)

    def ask(self, method, path, body=None):
        h = Handler(path, body)
        self.assertTrue(mock.route(h, method, self.machines, lambda: None))
        return h.answer

    def cloud(self):
        return self.ask("GET", "/api/v1/machines/nas/cloud")[1]

    def start(self):
        return self.ask("POST", "/api/v1/machines/nas/cloud/actions", {"action": "start", "confirm": True, "reconnect": True})

    def test_start_runs_through_to_online(self):
        self.ask("GET", "/mock/machine_cloud?scenario=ok&speed=0")
        self.assertEqual(self.cloud()["host"]["instance"]["state"], "stopped")
        self.assertEqual(self.start()[0], 202)
        self.assertEqual(self.cloud()["recovery"]["phase"], "done")
        self.assertTrue(self.machines[0]["online"])

    def test_no_capacity_refuses_once(self):
        self.ask("GET", "/mock/machine_cloud?scenario=no_capacity&speed=9")
        self.assertEqual((self.start()[0], self.start()[0]), (503, 202))

    def test_a_second_window_is_refused_in_the_readers_language(self):
        self.ask("GET", "/mock/machine_cloud?scenario=ok&speed=9")
        self.assertEqual(self.start()[0], 202)
        status, body = self.start()
        self.assertEqual((status, body["code"]), (422, "unsupported"))
        self.assertEqual(body["error"], "这台服务器现在不能这样操作")
        self.assertEqual(self.cloud()["recovery"]["phase"], "starting")

    def test_starts_that_go_another_way(self):
        seen = {}
        for scenario in ("lost", "slow", "falls_back"):
            self.ask("GET", "/mock/machine_cloud?scenario=%s&speed=9" % scenario)
            status = self.start()[0]
            mock._state["started"] -= 10
            got = self.cloud()
            seen[scenario] = (status, got["host"]["instance"]["state"], got.get("recovery", {}).get("phase"))
        self.assertEqual(seen, {"lost": (504, "running", None), "slow": (202, "starting", "failed"), "falls_back": (202, "stopped", "starting")})
        self.assertTrue(self.cloud()["host"]["instance"]["state_detail"].startswith("Lightning 报告：" + mock.ALERT))
        self.ask("GET", "/mock/machine_cloud?scenario=gone")
        self.assertEqual(self.cloud()["host"]["instance"]["state"], "terminated")

    def test_missing_and_not_installed_are_told_apart(self):
        got = []
        for scenario in ("missing", "not_installed"):
            self.ask("GET", "/mock/machine_cloud?scenario=" + scenario)
            problem = self.cloud()["problem"]
            got.append((problem["code"], problem["error"], len(self.ask("GET", "/api/v1/extensions/-/cloud")[1]["providers"])))
        self.assertEqual(got, [("not_found", "Lightning AI 找不到这台服务器", 1), ("not_installed", "Lightning AI 的扩展已经卸载，Persona 不会对这台服务器做任何操作。请安装这家厂商的扩展，然后重新连接。", 0)])

    def test_never_connects_and_unknown(self):
        self.ask("GET", "/mock/machine_cloud?scenario=never_connects&speed=0")
        self.start()
        got = self.cloud()
        self.assertEqual((got["host"]["instance"]["state"], got["recovery"]["phase"]), ("running", "failed"))
        self.assertFalse(self.machines[0]["online"])
        self.ask("GET", "/mock/machine_cloud?scenario=unknown")
        self.assertEqual(self.cloud()["host"]["instance"]["state"], "unknown")
        self.ask("GET", "/mock/machine_cloud?scenario=provider_off")
        self.assertEqual(self.cloud()["problem"]["code"], "provider_off")


if __name__ == "__main__":
    unittest.main()
