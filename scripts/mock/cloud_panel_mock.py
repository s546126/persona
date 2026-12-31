"""Every state the cloud panel at /cloud shows, for the fake hub (docs/design/machine-cloud-ops.md "The panel").

MOCK_CLOUD_PANEL=1 adds four rented computers to the fleet and answers the cloud routes with made-up servers of six
providers: one that works, one that is off, one whose sign-in ran out, one that isn't running and one whose extension
was uninstalled while a computer is still linked to it. No provider is ever asked. GET /mock/cloud_panel answers the
requests received; `scenario` starts over with one of

  full        all of the above (the default)
  empty       no provider at all
  no_servers  one provider that lists nothing
  old_hub     a hub that knows neither `known` nor keeping a computer online

What the hub words is read from its own localization in the request's language.
"""
import copy
import json
import os
import re
import threading
from datetime import datetime, timedelta, timezone
from pathlib import Path
from urllib.parse import parse_qs, urlparse

ON = os.environ.get("MOCK_CLOUD_PANEL") == "1"
SCENARIOS = ("full", "empty", "no_servers", "old_hub")
LOCALES = Path(__file__).resolve().parents[2] / "server/internal/i18n/locales"
POINT = "/api/v1/extensions/-/cloud"

LIGHTNING = {"extension": "cloud-lightning", "id": "lightning", "name": "Lightning AI", "vendor": "lightning"}
AWS = {"extension": "cloud-aws", "id": "aws-ec2", "name": "AWS EC2", "vendor": "aws"}
HETZNER = {"extension": "cloud-hetzner", "id": "hetzner", "name": "Hetzner Cloud", "vendor": "hetzner"}
VULTR = {"extension": "cloud-vultr", "id": "vultr", "name": "Vultr", "vendor": "vultr"}
FLY = {"extension": "cloud-fly", "id": "fly", "name": "Fly.io", "vendor": "fly"}
OCEAN = {"extension": "cloud-digitalocean", "id": "digitalocean", "name": "DigitalOcean", "vendor": "digitalocean"}

COMPUTERS = {
    "rent-studio": ("Notebook studio", False), "rent-build": ("Build runner", True), "rent-gpu": ("GPU box", False),
    "rent-web": ("Web preview", False), "rent-old": ("Old sandbox", False),
}

_lock = threading.Lock()
_state = {}


def _at(**ago):
    return (datetime.now(timezone.utc) - timedelta(**ago)).isoformat().replace("+00:00", "Z")


def _server(provider, instance, name, state, mid=None, detail="", **more):
    return {"provider": provider, "mid": mid, "instance": dict({"account": "team", "id": instance, "display_name": name, "state": state,
                                                               **({"state_detail": detail} if detail else {})}, **more)}


def _fresh(scenario="full"):
    servers = [] if scenario in ("empty", "no_servers") else [
        _server(LIGHTNING, "studio-01", "notebook-studio", "stopped", "rent-studio",
                "Went to sleep after being idle · Balance reported: 11.5 · next free credits 2027-01-01", spec={"cpu": 4, "memory_mb": 16384}),
        _server(LIGHTNING, "studio-02", "demo-space", "running", None, "Balance reported: 11.5 · next free credits 2027-01-01", spec={"cpu": 4, "memory_mb": 16384}),
        _server(AWS, "i-0abc", "build-runner", "running", "rent-build", region="us-east-1", zone="us-east-1a", public_ips=["203.0.113.10"],
                spec={"cpu": 8, "memory_mb": 32768, "disk_gb": 200}, lifecycle={"spot": True}),
        _server(AWS, "i-0def", "gpu-box", "running", "rent-gpu", region="us-east-1", zone="us-east-1b", spec={"cpu": 16, "memory_mb": 65536, "disk_gb": 500}),
        _server(AWS, "i-0123", "nightly-batch", "stopped", None, region="us-west-2", spec={"cpu": 2, "memory_mb": 4096, "disk_gb": 40}),
    ]
    links = {} if scenario in ("empty", "no_servers") else {
        "rent-web": (VULTR, "vps-7", "web-preview"), "rent-old": (OCEAN, "droplet-9", "old-sandbox")}
    keeps = {} if scenario != "full" else {
        "rent-studio": {"phase": "stopped", "reason": "turned_off", "tries_hour": 1, "tries_day": 2},
        "rent-build": {"phase": "watching"},
        "rent-gpu": {"phase": "waiting", "tries_hour": 1, "tries_day": 1, "next_at": _at(minutes=-5)},
    }
    _state.clear()
    _state.update(scenario=scenario, servers=copy.deepcopy(servers), links=links, requests=[],
                  keeps={mid: dict({"on": True, "per_hour": 3, "per_day": 8, "tries_hour": 0, "tries_day": 0}, **k) for mid, k in keeps.items()})


_fresh()


def install(machines, systems):
    for mid, (name, online) in COMPUTERS.items():
        machines.append({"id": mid, "name": name, "kind": "link", "icon": "server", "online": online, "hostname": mid, "os": "linux", "arch": "amd64",
                         "home": "/home/me", "claude_version": "2.1.320", "last_seen": _at(minutes=0 if online else 42),
                         **({} if online else {"error_code": "link_offline", "error": "waiting for this computer's Persona Link to connect"})})
        systems[mid] = {"name": "Ubuntu 24.04", "model": "", "cpu": "", "cores": 8, "memory": 32 * 1024 ** 3}


def _lang(h):
    want = (h.headers.get("Accept-Language") or "en").lower()
    return "zh-Hans" if want.startswith("zh") else "ja" if want.startswith("ja") else "en"


def _hub(lang, key, provider="", machine=""):
    words = json.loads((LOCALES / lang / "hub-extension_cloud.json").read_text(encoding="utf-8"))
    return words[key].format(name=provider, machine=machine)


def _known():
    if _state["scenario"] == "empty":
        return []
    rows = [dict(LIGHTNING, status="ready")]
    if _state["scenario"] == "no_servers":
        return rows
    return rows + [dict(AWS, status="ready"), dict(VULTR, status="ready", computers=1), dict(HETZNER, status="off"), dict(FLY, status="not_running")] + (
        [dict(OCEAN, status="not_installed", computers=1)] if "rent-old" in _state["links"] else [])


def _ref(p):
    return {"extension": p["extension"], "provider": p["id"], "provider_name": p["name"], "vendor": p["vendor"]}


def _host(s):
    actions = {"stopped": ["start"], "running": ["stop", "reboot"]}.get(s["instance"]["state"], [])
    if s["provider"] is AWS and s["instance"]["state"] == "running":
        actions += ["force_stop"]
    gate = {"force_stop": "destructive"}
    return dict(_ref(s["provider"]), instance=dict(s["instance"], observed_at=_at()), **({"machine_id": s["mid"]} if s["mid"] else {}),
                actions=[{"action": a, "safety": gate.get(a, "confirm")} for a in actions] + [{"action": "sync_ip", "safety": "read"}])


def _bindings():
    out = [dict(_ref(s["provider"]), machine_id=s["mid"], account="team", instance=s["instance"]["id"], display_name=s["instance"]["display_name"],
                state=s["instance"]["state"], bound_at=_at(days=20)) for s in _state["servers"] if s["mid"]]
    return out + [dict(_ref(p), machine_id=mid, account="team", instance=i, display_name=name, state="running", bound_at=_at(days=40))
                  for mid, (p, i, name) in _state["links"].items()]


def _keep(mid, lang):
    k = _state["keeps"][mid]
    b = next((b for b in _bindings() if b["machine_id"] == mid), {})
    word = "keep_off" if not k["on"] else "keep_stopped_" + k["reason"] if k["phase"] == "stopped" else "keep_" + k["phase"]
    return dict(k, machine_id=mid, text=_hub(lang, word, b.get("provider_name", ""), COMPUTERS[mid][0]))


def _act(s, action):
    s["instance"]["state"] = {"start": "starting", "stop": "stopping", "reboot": "rebooting", "force_stop": "stopping"}.get(action, s["instance"]["state"])


def route(h, method):
    """Answers the cloud routes; True when it did."""
    if not ON:
        return False
    url = urlparse(h.path)
    p, lang = url.path, _lang(h)
    body = json.loads(h.last_body or b"{}") if method in ("POST", "PUT") else {}
    with _lock:
        if p == "/mock/cloud_panel":
            want = parse_qs(url.query).get("scenario", [None])[0]
            if want is not None:
                if want not in SCENARIOS:
                    h.send_json({"error": "unknown scenario"}, 400)
                    return True
                _fresh(want)
            h.send_json({"scenario": _state["scenario"], "requests": _state["requests"]})
            return True
        old = _state["scenario"] == "old_hub"
        if method == "GET" and p == POINT:
            known = _known()
            ready = [{k: x[k] for k in ("extension", "id", "name", "vendor")} for x in known if x["status"] == "ready"]
            h.send_json({"providers": ready} if old else {"providers": ready, "known": known})
            return True
        if method == "GET" and p == POINT + "/bindings":
            h.send_json({"bindings": _bindings()})
            return True
        if method == "GET" and p == POINT + "/keep" and not old:
            h.send_json({"keeps": [_keep(mid, lang) for mid in _state["keeps"]]})
            return True
        if method == "GET" and p == POINT + "/instances":
            problems = [] if _state["scenario"] in ("empty", "no_servers") else [
                {"extension": VULTR["extension"], "provider": VULTR["id"], "provider_name": VULTR["name"], "code": "not_signed_in", "error": _hub(lang, "not_signed_in", "Vultr")}]
            h.send_json({"hosts": [_host(s) for s in _state["servers"]], "problems": problems})
            return True
        if method == "POST" and p == POINT + "/actions" and not old:
            _state["requests"].append({"path": p, "body": body})
            s = next((s for s in _state["servers"] if s["instance"]["id"] == body.get("instance")), None)
            if not s or not body.get("request", {}).get("confirm"):
                h.send_json({"error": _hub(lang, "confirmation_required"), "code": "confirmation_required"}, 400)
                return True
            _act(s, body["request"]["action"])
            h.send_json({"status": "accepted", "host": _host(s)}, 202)
            return True
        m = re.fullmatch(r"/api/v1/machines/([^/]+)/cloud(/actions|/keep)?", p)
        if not m or m[1] not in COMPUTERS:
            return False
        mid, part = m[1], m[2] or ""
        s = next((s for s in _state["servers"] if s["mid"] == mid), None)
        if method != "GET":
            _state["requests"].append({"path": p, "method": method, "body": body})
        if part == "/keep" and method == "PUT" and not old:
            if body.get("on") and not body.get("confirm"):
                h.send_json({"error": _hub(lang, "confirmation_required"), "code": "confirmation_required", "safety": "confirm"}, 400)
                return True
            before = _state["keeps"].get(mid, {"per_hour": 3, "per_day": 8})
            _state["keeps"][mid] = {"on": bool(body.get("on")), "phase": "watching", "tries_hour": 0, "tries_day": 0,
                                    "per_hour": body.get("per_hour") or before["per_hour"], "per_day": body.get("per_day") or before["per_day"]}
            h.send_json(_keep(mid, lang))
            return True
        if part == "/actions" and method == "POST" and s:
            _act(s, body.get("action"))
            h.send_json({"status": "accepted", "host": _host(s)}, 202)
            return True
        if part == "" and method == "DELETE":
            _state["links"].pop(mid, None)
            _state["keeps"].pop(mid, None)
            if s:
                s["mid"] = None
            h.send_json({"bound": False})
            return True
        if part == "" and method == "PUT":
            free = next(x for x in _state["servers"] if x["instance"]["id"] == body.get("instance"))
            free["mid"] = mid
            h.send_json({"bound": True, "binding": next(b for b in _bindings() if b["machine_id"] == mid), "host": _host(free)})
            return True
        if part == "" and method == "GET":
            b = next((b for b in _bindings() if b["machine_id"] == mid), None)
            out = {"bound": bool(b)}
            if b:
                out["binding"] = b
                if s:
                    out["host"] = _host(s)
                else:
                    code = "not_installed" if mid == "rent-old" else "not_signed_in"
                    out["problem"] = {"extension": b["extension"], "provider": b["provider"], "provider_name": b["provider_name"], "code": code, "error": _hub(lang, code, b["provider_name"])}
                if mid in _state["keeps"] and not old:
                    out["keep"] = _keep(mid, lang)
            h.send_json(out)
            return True
    return False
