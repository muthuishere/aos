#!/usr/bin/env python3
"""Full-capability end to end on an EMULATOR (simulated GPS): AOS tools through the phone's paired MCP endpoint,
the original location tools, scope enforcement, and the location webhook stream (opt-in, gating, retry/backoff,
auth failure, stop, delivery from the background).

  scripts/e2e_full.py <adb-serial> <apk>

The webhook receiver runs on this machine and is reached from the phone through 'adb reverse'. Tokens are held in
memory and never printed. SIMULATED: positions come from 'adb emu geo fix'.
"""
import json, os, re, subprocess, sys, threading, time, urllib.request, urllib.error
from http.server import BaseHTTPRequestHandler, HTTPServer

serial, apk = sys.argv[1], sys.argv[2]
PKG = "com.deemwar.locationmcp"; PORT = 7421; LOCAL = 17421; HOOK = 0   # HOOK: ephemeral, filled in below
base = f"http://127.0.0.1:{LOCAL}"
fails = []
here = os.path.dirname(os.path.abspath(__file__))

def adb(*a, check=True):
    return subprocess.run(["adb", "-s", serial, *a], capture_output=True, text=True, check=check).stdout

def check(name, ok, detail=""):
    print(("PASS " if ok else "FAIL ") + name + (f"  [{detail}]" if detail else "")); sys.stdout.flush()
    if not ok: fails.append(name)

def ui_dump():
    for _ in range(6):
        adb("shell", "rm", "-f", "/sdcard/ui.xml", check=False)
        adb("shell", "uiautomator", "dump", "/sdcard/ui.xml", check=False)
        xml = adb("shell", "cat", "/sdcard/ui.xml", check=False)
        if "<hierarchy" in xml: return xml
        time.sleep(1)
    raise SystemExit("uiautomator dump kept failing")

def tap_text(text, exact=False):
    pat = ('text="%s"' if exact else 'text="%s') % re.escape(text)
    for _ in range(6):
        xml = ui_dump()
        if re.search(pat, xml, re.I): break
        adb("shell", "input", "swipe", "540", "1800", "540", "700", "300"); time.sleep(1)
    m = re.search(pat + r'[^>]*bounds="\[(\d+),(\d+)\]\[(\d+),(\d+)\]"', xml, re.I)
    if not m: raise SystemExit(f"not found on screen: {text}")
    x1, y1, x2, y2 = map(int, m.groups())
    adb("shell", "input", "tap", str((x1 + x2) // 2), str((y1 + y2) // 2)); time.sleep(1)

def post(path, body, token=None):
    h = {"Content-Type": "application/json"}
    if token: h["Authorization"] = "Bearer " + token
    req = urllib.request.Request(base + path, json.dumps(body).encode(), h)
    try:
        with urllib.request.urlopen(req, timeout=60) as r: return r.status, json.loads(r.read() or b"null")
    except urllib.error.HTTPError as e: return e.code, None

_id = [0]
def rpc(token, method, params=None):
    _id[0] += 1
    return post("/mcp", {"jsonrpc": "2.0", "id": _id[0], "method": method, "params": params or {}}, token)

def tool(token, name, args=None):
    s, b = rpc(token, "tools/call", {"name": name, "arguments": args or {}})
    if b is None: return s, None, None
    if "error" in b: return s, None, b["error"]
    r = b["result"]
    return s, r.get("structuredContent") or (r["content"][0]["text"] if r.get("content") else None), None

def geo(lat, lon): adb("emu", "geo", "fix", str(lon), str(lat))

# ---------- webhook receiver on this machine ----------
events = []; mode = {"status": 200}; lock = threading.Lock()
class H(BaseHTTPRequestHandler):
    def do_POST(self):
        body = self.rfile.read(int(self.headers.get("Content-Length", 0))).decode()
        with lock: events.append({"t": time.time(), "auth": self.headers.get("Authorization"), "body": json.loads(body), "status": mode["status"]})
        self.send_response(mode["status"]); self.send_header("Content-Length", "0"); self.end_headers()
    def log_message(self, *a): pass
srv = HTTPServer(("127.0.0.1", 0), H); HOOK = srv.server_address[1]; threading.Thread(target=srv.serve_forever, daemon=True).start()
def delivered(): 
    with lock: return [e for e in events if e["status"] == 200]

print("== mode: SIMULATED emulator; AOS binary runs as the app user (not the adb shell user)")
adb("install", "-r", apk)
adb("shell", "pm", "clear", PKG)
for p in ("ACCESS_FINE_LOCATION", "ACCESS_COARSE_LOCATION", "POST_NOTIFICATIONS"):
    adb("shell", "pm", "grant", PKG, "android.permission." + p, check=False)
adb("shell", "cmd", "location", "set-location-enabled", "true", check=False)
adb("forward", f"tcp:{LOCAL}", f"tcp:{PORT}"); adb("reverse", f"tcp:{HOOK}", f"tcp:{HOOK}")
adb("shell", "am", "start", "-n", f"{PKG}/.MainActivity"); time.sleep(2)
tap_text("Share for 1 hour"); time.sleep(4)
check("sharing session up", urllib.request.urlopen(base + "/health", timeout=5).status == 200)

def pair(extra_ui, name):
    for t in extra_ui: tap_text(t)
    tap_text("New pairing code")
    code = re.search(r"Pairing code: ([A-Z0-9]{8})", ui_dump()).group(1)
    s, b = post("/pair", {"code": code, "client_name": name})
    for t in extra_ui: tap_text(t)   # untick again
    return b["token"], b["scope"]

tok_full, scope_full = pair(["Also allow AOS tools", "Also allow setting up location"], "e2e-full")
tok_loc, scope_loc = pair([], "e2e-location-only")
check("pairing scopes chosen on the phone", set(scope_full.split(",")) == {"location.read", "location.stream", "aos"} and scope_loc == "location.read", f"{scope_full} | {scope_loc}")

# ---------- compatibility: the original location-only surface ----------
s, b = rpc(tok_loc, "tools/list"); loc_names = [t["name"] for t in b["result"]["tools"]]
check("location-only pairing sees exactly the original 2 tools", loc_names == ["get_location", "location_status"], str(loc_names))
geo(12.9716, 77.5946); time.sleep(2)
# A cold GPS (fresh boot, nothing listening yet) can miss the first request: the app then returns the old cached fix flagged
# 'stale' with its age instead of pretending. So: the first answer must be ok or an honest stale, and a retry must be ok.
s, sc, err = tool(tok_loc, "get_location", {"max_age_seconds": 0, "timeout_seconds": 20})
first = sc["status"]
check("first get_location after a cold start is ok or honestly stale", first in ("ok", "stale") and (first == "ok" or sc["age_s"] > 10), f"first={first}")
if first != "ok": geo(12.9716, 77.5946); time.sleep(2); s, sc, err = tool(tok_loc, "get_location", {"max_age_seconds": 0, "timeout_seconds": 20})
check("get_location still works (precise, fresh, simulated)", sc and sc["status"] == "ok" and sc["simulated_device"] is True and sc["precision"] == "precise" and sc["age_s"] <= 15, f"status={sc['status']} (first call was {first})")
s, sc, err = tool(tok_loc, "location_status"); check("location_status still works and returns no coordinates", sc and "latitude" not in sc)

# ---------- AOS capability set through the same endpoint ----------
base_names = set(json.load(open(os.path.join(here, "aos-tools-baseline.json")))["tools"])
s, b = rpc(tok_full, "tools/list"); full_names = {t["name"] for t in b["result"]["tools"]}
native = {"get_location", "location_status", "location_stream_configure", "location_stream_status", "location_stream_stop"}
check("every AOS tool served by the standalone android binary is present, unchanged (%d)" % len(base_names), base_names <= full_names, f"missing {sorted(base_names - full_names)[:5]}")
check("native location tools sit beside them", native <= full_names)
check("location-only pairing cannot see AOS tools", not (base_names & set(loc_names)))
s, out, err = tool(tok_loc, "system_info"); check("AOS call without the aos scope is refused as unknown", err and err["code"] == -32602)

s, out, err = tool(tok_full, "system_info"); check("AOS system_info through the phone endpoint", out and "aarch64" in out, (out or str(err))[:40].replace("\n", " "))
# Android hides other users' processes from an app, so inside the app AOS sees only the app's own (a known platform limit;
# the adb-shell-user path in ADR 0002 sees all). The tool must still work and show AOS itself.
s, out, err = tool(tok_full, "process_list"); check("AOS process_list (app's own processes only on Android)", out and "libaos" in out, f"{len((out or '').splitlines())} processes visible")
d = f"/data/user/0/{PKG}/files/aos"
s, out, err = tool(tok_full, "file_write", {"args": [d + "/e2e.txt", "hello phone"]}); check("AOS file_write", err is None, str(err))
s, out, err = tool(tok_full, "file_read", {"args": [d + "/e2e.txt"]}); check("AOS file_read returns what was written", out and "hello phone" in out)
s, out, err = tool(tok_full, "file_list", {"args": [d]}); check("AOS file_list", out and "e2e.txt" in out)
s, out, err = tool(tok_full, "file_delete", {"args": [d + "/e2e.txt"]}); check("AOS file_delete", err is None)
s, out, err = tool(tok_full, "exec_capture", {"args": ["--", "echo", "from-aos"]}); check("AOS exec_capture returns stdout and exit code", out and "from-aos" in out and '"exit": 0' in out)
s, out, err = tool(tok_full, "exec_run", {"args": ["--", "echo", "x"]}); check("AOS exec_run runs (streams; MCP result is ok)", err is None)
s, out, err = tool(tok_full, "system_memory"); check("AOS system_memory", out and len(out) > 5)
s, out, err = tool(tok_full, "system_uptime"); check("AOS system_uptime", out and len(out) > 2)
s, out, err = tool(tok_full, "network_status"); check("AOS network_status", err is None)
s, out, err = tool(tok_full, "disk_usage"); check("AOS disk_usage", err is None)

# ---------- location stream ----------
HOOKURL = f"http://127.0.0.1:{HOOK}/hook"
s, st, err = tool(tok_loc, "location_stream_configure", {"url": HOOKURL}); check("stream tools need the stream scope", err and err["code"] == -32602 or err and err["code"] == -32001)
s, st, err = tool(tok_full, "location_stream_configure", {"url": "http://example.com/x"}); check("plain http to the public internet refused", err and err["code"] == -32602)
s, st, err = tool(tok_full, "location_stream_configure", {"url": HOOKURL, "bearer_token": "stream-secret-xyz", "interval_seconds": 5, "min_distance_m": 0})
check("configure saves but delivery stays off", st and st["delivery"] == "off", str(err))
s, st, err = tool(tok_full, "location_stream_status")
check("status: off, waiting for the person, no token in it", st["state"] == "off" and st["waiting_for_person"] is True and "stream-secret" not in json.dumps(st))
n0 = len(events)
for i in range(3): geo(12.97 + i * 0.001, 77.59); time.sleep(3)
check("NOTHING is delivered before the person opts in", len(events) == n0, f"{len(events) - n0} events")

adb("shell", "am", "start", "-n", f"{PKG}/.MainActivity"); time.sleep(2)
tap_text("Start location updates"); time.sleep(1)
dlg = ui_dump(); check("confirm dialog names the destination and interval", "127.0.0.1" in dlg and "5 s" in dlg)
tap_text("Start", exact=True); time.sleep(3)
notif = adb("shell", "dumpsys", "notification", "--noredact")
check("visible notification while running", "Sending my location to 127.0.0.1" in notif)
adb("shell", "input", "keyevent", "KEYCODE_HOME"); time.sleep(1)    # app in the background from here on

n0 = len(delivered()); t0 = time.time()
pts = [(13.0000, 77.6000), (13.0010, 77.6010), (13.0020, 77.6020)]
for lat, lon in pts: geo(lat, lon); time.sleep(6.5)
time.sleep(3)
got = delivered()[n0:]
check("events delivered while the app is in the background", len(got) >= 3, f"{len(got)} events")
if got:
    b = got[0]["body"]
    check("event has lat, lon, accuracy, timestamp, device id, seq", all(k in b for k in ("latitude", "longitude", "accuracy_m", "timestamp_ms", "device_id", "seq", "event")) and b["event"] == "location")
    check("event is labelled simulated and carries the permission state", b["simulated_device"] is True and b["permission"] == "precise")
    check("bearer token sent to the webhook", all(e["auth"] == "Bearer stream-secret-xyz" for e in got))
    seqs = [e["body"]["seq"] for e in got]; check("seq increases", seqs == sorted(seqs) and len(set(seqs)) == len(seqs))
    ts = [e["t"] for e in got]; check("interval respected (>= 5 s apart)", all(b - a >= 4.5 for a, b in zip(ts, ts[1:])), str([round(b - a, 1) for a, b in zip(ts, ts[1:])]))
    check("positions are the injected ones", abs(got[-1]["body"]["latitude"] - pts[-1][0]) < 5e-4, f"{got[-1]['body']['latitude']:.4f}")

# status via MCP while running
s, st, err = tool(tok_full, "location_stream_status")
check("status while running: running, delivered count, queue empty", st["state"] == "running" and st["delivered"] >= 3 and st["queued"] == 0, f"delivered={st['delivered']}")

# retry with backoff, then recovery, same event delivered once the destination is back
mode["status"] = 503; n_ev = len(events)
geo(13.5, 77.7); time.sleep(16)
tries = [e for e in events[n_ev:] if e["status"] == 503]
gaps = [round(b["t"] - a["t"], 1) for a, b in zip(tries, tries[1:])]
check("retries with growing gaps while the destination is down", len(tries) >= 3 and all(g2 > g1 * 1.4 for g1, g2 in zip(gaps, gaps[1:])) and gaps[0] >= 0.9, f"{len(tries)} tries, gaps {gaps}")
s, st, err = tool(tok_full, "location_stream_status"); check("status shows the failure and the queued event", st["queued"] >= 1 and st["failed_attempts"] >= 3 and st["last_error"] is not None, str(st["last_error"]))
mode["status"] = 200; seq_failed = tries[0]["body"]["seq"]
deadline = time.time() + 40
while time.time() < deadline and not any(e["status"] == 200 and e["body"]["seq"] == seq_failed for e in events): time.sleep(1)
check("the held event is delivered after recovery (no loss)", any(e["status"] == 200 and e["body"]["seq"] == seq_failed for e in events))

# stop from the agent
s, st, err = tool(tok_full, "location_stream_stop"); time.sleep(2)
n_ev = len(events); geo(14.0, 77.8); time.sleep(8)
check("stop from the agent halts delivery", len(events) == n_ev and st["state"] == "off")
check("notification gone after stop", "Sending my location to" not in adb("shell", "dumpsys", "notification", "--noredact"))

# distance gate
tool(tok_full, "location_stream_configure", {"url": HOOKURL, "bearer_token": "stream-secret-xyz", "interval_seconds": 5, "min_distance_m": 5000})
adb("shell", "am", "start", "-n", f"{PKG}/.MainActivity"); time.sleep(2)
tap_text("Start location updates"); tap_text("Start", exact=True); time.sleep(3)
adb("shell", "input", "keyevent", "KEYCODE_HOME"); time.sleep(1)
n_ev = len(delivered())
geo(20.0, 78.0); time.sleep(7)     # first fix always passes
geo(20.001, 78.001); time.sleep(7) # ~150 m: under the 5 km gate
geo(21.0, 79.0); time.sleep(7)     # ~150 km
got = delivered()[n_ev:]
check("distance gate: first fix and the far one delivered, the near one not", [round(e["body"]["latitude"]) for e in got] == [20, 21], str([round(e["body"]["latitude"], 3) for e in got]))

# refused token -> auth_failed, service ends, says why
mode["status"] = 401; geo(22.0, 80.0); time.sleep(8)
s, st, err = tool(tok_full, "location_stream_status")
check("401 from the destination stops the stream and reports auth_failed", st["state"] == "auth_failed" and "401" in (st["last_error"] or ""), str(st["state"]))
mode["status"] = 200
check("service is gone after auth failure", "StreamService" not in adb("shell", "dumpsys", "activity", "services", PKG))

# ---------- revoke + stop ----------
adb("shell", "am", "start", "-n", f"{PKG}/.MainActivity"); time.sleep(2)
tap_text("Revoke e2e-full"); st_, _ = rpc(tok_full, "ping"); check("revoked token refused", st_ == 401)
tap_text("Stop sharing"); time.sleep(2)
try: urllib.request.urlopen(base + "/health", timeout=3); up = True
except Exception: up = False
check("stop sharing closes the server (and the AOS child with it)", not up and "libaos" not in adb("shell", "ps", "-A", check=False))

adb("forward", "--remove", f"tcp:{LOCAL}", check=False); adb("reverse", "--remove", f"tcp:{HOOK}", check=False)
print("RESULT:", "FAILED " + str(fails) if fails else "ALL PASSED", "| mode: SIMULATED emulator")
sys.exit(1 if fails else 0)
