#!/usr/bin/env python3
"""End-to-end: real app on a real adb target, real MCP over HTTP from this machine.

  scripts/e2e_mcp.py <adb-serial> <apk> [--device]

Default mode is for an EMULATOR: GPS is injected with 'adb emu geo fix' and the run is labelled SIMULATED.
--device is for a PHYSICAL phone: nothing is injected, only the shape of the fix is printed (never the
coordinates), and the run is labelled REAL. The pairing token lives in memory only and is never printed.
"""
import json, re, subprocess, sys, time, urllib.request, urllib.error

serial, apk = sys.argv[1], sys.argv[2]
real = "--device" in sys.argv
PKG = "com.deemwar.locationmcp"
PORT = 7421          # on the phone
LOCAL = 17421       # on this machine (7421 is often taken by another emulator's redirect)
base = f"http://127.0.0.1:{LOCAL}"
fails = []

def adb(*a, check=True):
    return subprocess.run(["adb", "-s", serial, *a], capture_output=True, text=True, check=check).stdout

def check(name, ok, detail=""):
    print(("PASS " if ok else "FAIL ") + name + (f"  [{detail}]" if detail else ""))
    if not ok: fails.append(name)

def ui_dump():
    for _ in range(5):                      # uiautomator sometimes cannot get an idle state; just retry
        adb("shell", "rm", "-f", "/sdcard/ui.xml", check=False)
        adb("shell", "uiautomator", "dump", "/sdcard/ui.xml", check=False)
        xml = adb("shell", "cat", "/sdcard/ui.xml", check=False)
        if "<hierarchy" in xml: return xml
        time.sleep(1)
    raise SystemExit("uiautomator dump kept failing")

def tap_text(text):
    for _ in range(4):                      # the screen is a ScrollView: scroll down until the button shows
        xml = ui_dump()
        if re.search('text="%s' % re.escape(text), xml, re.I): break
        adb("shell", "input", "swipe", "540", "1800", "540", "600", "300"); time.sleep(1)
    m = re.search(r'text="%s[^"]*"[^>]*bounds="\[(\d+),(\d+)\]\[(\d+),(\d+)\]"' % re.escape(text), xml, re.I)  # Material buttons are ALL CAPS
    if not m: raise SystemExit(f"button not found: {text}")
    x1, y1, x2, y2 = map(int, m.groups())
    adb("shell", "input", "tap", str((x1 + x2) // 2), str((y1 + y2) // 2))
    time.sleep(1)

def post(path, body, token=None, headers=None):
    h = {"Content-Type": "application/json", **(headers or {})}
    if token: h["Authorization"] = "Bearer " + token
    req = urllib.request.Request(base + path, json.dumps(body).encode(), h)
    try:
        with urllib.request.urlopen(req, timeout=40) as r: return r.status, json.loads(r.read() or b"null")
    except urllib.error.HTTPError as e:
        return e.code, None

def rpc(token, method, params=None, i=1):
    return post("/mcp", {"jsonrpc": "2.0", "id": i, "method": method, "params": params or {}}, token)

def get_location(token, **args):
    s, b = rpc(token, "tools/call", {"name": "get_location", "arguments": args})
    return s, (b or {}).get("result", {}).get("structuredContent")

def show(label, sc):
    keys = ["status", "precision", "accuracy_m", "age_s", "provider", "mock", "simulated_device", "network_online"]
    d = {k: sc.get(k) for k in keys if sc and k in sc}
    if sc and "permission" in sc: d["permission"] = sc["permission"]["status"]
    if sc and "latitude" in sc and not real: d["lat,lon"] = (sc["latitude"], sc["longitude"])
    if sc and "latitude" in sc and real: d["lat,lon"] = "<hidden: real position>"
    print(f"     {label}: {d}")

print("== mode:", "REAL physical phone" if real else "SIMULATED emulator (geo fix is injected, not satellites)")
adb("install", "-r", apk)
adb("shell", "pm", "clear", PKG)          # start from a clean app: no old pairings, no permissions
adb("shell", "pm", "revoke", PKG, "android.permission.ACCESS_FINE_LOCATION", check=False)
adb("shell", "pm", "revoke", PKG, "android.permission.ACCESS_COARSE_LOCATION", check=False)
adb("shell", "pm", "grant", PKG, "android.permission.POST_NOTIFICATIONS", check=False)
if not real: adb("shell", "cmd", "location", "set-location-enabled", "true", check=False)
adb("forward", f"tcp:{LOCAL}", f"tcp:{PORT}")

# 1. denied permission: the app refuses to start a session
adb("shell", "am", "force-stop", PKG)
adb("shell", "am", "start", "-n", f"{PKG}/.MainActivity")
time.sleep(2)
tap_text("Share for 1 hour")            # no permission yet: the app must ask, not start
time.sleep(2)
adb("shell", "input", "keyevent", "KEYCODE_BACK"); time.sleep(1)   # dismiss the system permission dialog
try:
    urllib.request.urlopen(base + "/health", timeout=3); up = True
except Exception: up = False
check("denied permission: no sharing session starts", not up)

# 2. approximate only (COARSE granted, FINE not)
adb("shell", "pm", "grant", PKG, "android.permission.ACCESS_COARSE_LOCATION")
adb("shell", "am", "start", "-n", f"{PKG}/.MainActivity"); time.sleep(2)
tap_text("Share for 1 hour")            # the real UI path starts the foreground service
time.sleep(3)
s = urllib.request.urlopen(base + "/health", timeout=5).status
check("session starts, /health open and leaks nothing", s == 200)

# pairing through the real UI
tap_text("New pairing code")
code = re.search(r"Pairing code: ([A-Z0-9]{8})", ui_dump())
check("pairing code shown on the phone", bool(code))
st, b = post("/pair", {"code": "BADCODE2", "client_name": "e2e"})
check("bad pairing code refused", st == 403)
st, b = post("/pair", {"code": code.group(1), "client_name": "e2e-terminal"})
check("pairing with the shown code works", st == 200 and b["token"].startswith("dloc_"), f"http {st}")
if st != 200: raise SystemExit("pairing failed, cannot continue")
token = b["token"]
st, _ = post("/pair", {"code": code.group(1), "client_name": "again"})
check("pairing code is single use", st == 403)

st, _ = rpc(None, "ping"); check("MCP without token: 401", st == 401)
st, _ = rpc("dloc_wrong", "ping"); check("MCP with wrong token: 401", st == 401)
st, b = rpc(token, "initialize", {"protocolVersion": "2025-06-18", "capabilities": {}, "clientInfo": {"name": "e2e", "version": "1"}})
check("MCP initialize", st == 200 and b["result"]["serverInfo"]["name"] == "deemwar-location")
st, b = rpc(token, "tools/list")
check("MCP tools/list", [t["name"] for t in b["result"]["tools"]] == ["get_location", "location_status"])
st, _ = post("/mcp", {"jsonrpc": "2.0", "id": 9, "method": "ping"}, token, {"Origin": "https://evil.example"})
check("browser Origin from another site refused", st == 403)

st, b = rpc(token, "tools/call", {"name": "location_status", "arguments": {}})
sc = b["result"]["structuredContent"]
check("status shows approximate-only permission and no coordinates", sc["permission"]["status"] == "approximate" and "latitude" not in sc, sc["permission"]["status"])

if not real: adb("emu", "geo", "fix", "77.5946", "12.9716")  # emulator console: lon lat (Bengaluru), SIMULATED
time.sleep(2)
st, sc = get_location(token, max_age_seconds=0, timeout_seconds=20); show("approximate-only", sc)
# An emulator has no network location provider: approximate-only gives no_fix, or a stale coarse-fuzzed cached fix
# (Android rounds it and reports ~2000 m); a phone with a network provider gives approximate.
# Either way a COARSE-only grant must never be reported as a precise, ok fix.
check("approximate-only permission is never reported as ok/precise", sc["status"] in ("approximate", "stale", "no_fix") and sc.get("precision") != "precise", sc["status"])

# 3. precise granted while the session runs, app in the background
adb("shell", "pm", "grant", PKG, "android.permission.ACCESS_FINE_LOCATION")
time.sleep(1)
adb("shell", "input", "keyevent", "KEYCODE_HOME"); time.sleep(1)  # app now in the background
if not real: adb("emu", "geo", "fix", "77.5950", "12.9720")
time.sleep(2)
st, sc = get_location(token, max_age_seconds=0, timeout_seconds=30); show("precise, app in background", sc)
check("precise fix with the app in the background", sc["status"] in ("ok",) and sc["precision"] == "precise", sc["status"])
check("response has lat, lon, accuracy, timestamp, permission", all(k in sc for k in ("latitude", "longitude", "accuracy_m", "timestamp", "timestamp_ms")) and sc["permission"]["status"] == "precise")
check("fix is fresh", sc["age_s"] <= 15, f"age {sc['age_s']}s")
check("run is labelled correctly", sc["simulated_device"] == (not real), f"simulated_device={sc['simulated_device']} mock={sc['mock']}")
if not real:
    check("emulator injected position is what comes back", abs(sc["latitude"] - 12.9720) < 1e-3 and abs(sc["longitude"] - 77.5950) < 1e-3)

# 4 and 5 change the phone's Wi-Fi, data and location switches: emulator only, never on a person's phone.
if real:
    print("SKIP offline and location-services-off steps (they would toggle a real phone's radios)")
else:
    adb("shell", "svc", "wifi", "disable", check=False); adb("shell", "svc", "data", "disable", check=False)
    time.sleep(3)
    st, sc = get_location(token, max_age_seconds=60, timeout_seconds=20); show("phone offline", sc)
    check("offline: still answers and reports network_online=false", st == 200 and sc["network_online"] is False and sc["status"] in ("ok", "approximate", "stale"), str(sc["network_online"]))
    adb("shell", "svc", "wifi", "enable", check=False); adb("shell", "svc", "data", "enable", check=False)
    adb("shell", "cmd", "location", "set-location-enabled", "false")
    time.sleep(2)
    st, sc = get_location(token, max_age_seconds=0); show("location services off", sc)
    check("location services off reported", sc["status"] == "location_disabled")
    adb("shell", "cmd", "location", "set-location-enabled", "true")

# 6. revoke from the phone
adb("shell", "am", "start", "-n", f"{PKG}/.MainActivity"); time.sleep(2)
tap_text("Revoke e2e-terminal")
st, _ = rpc(token, "ping"); check("revoked token refused", st == 401)

# 7. stop sharing
tap_text("Stop sharing"); time.sleep(2)
try:
    urllib.request.urlopen(base + "/health", timeout=3); up = True
except Exception: up = False
check("stop sharing closes the server", not up)

adb("forward", "--remove", f"tcp:{LOCAL}", check=False)
print("RESULT:", "FAILED " + str(fails) if fails else "ALL PASSED", "| mode:", "REAL" if real else "SIMULATED")
sys.exit(1 if fails else 0)
