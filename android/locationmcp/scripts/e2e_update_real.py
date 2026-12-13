#!/usr/bin/env python3
"""The headline demo, on the RELEASE APK against the REAL artifact repository (downloads.deemwar.com/locationmcp/):
the Go logic (WebAssembly) and the React UI update separately, and the APK is never touched.

  scripts/e2e_update_real.py <adb-serial> <release-apk> [--no-publish]

It publishes two real releases with the production key (needs sec + wrangler), applies each on the phone through the
native safe-mode screen (same Updates code the React UI calls), asserts through the host_status MCP tool, and compares
'dumpsys package' before and after. EMULATOR, SIMULATED GPS. The channel it leaves behind is real content.
"""
import json, os, re, subprocess, sys, tempfile, time, urllib.error, urllib.request

serial, apk = sys.argv[1], sys.argv[2]
CONVERGE = "--converge" in sys.argv   # fresh install of the published APK: one check + install brings it to the channel's latest
PUBLISH = "--no-publish" not in sys.argv and not CONVERGE
PKG = "com.deemwar.locationmcp"; PORT = 7421; LOCAL = 17421
here = os.path.dirname(os.path.abspath(__file__)); base = f"http://127.0.0.1:{LOCAL}"
fails = []

def adb(*a, check=True, text=True): return subprocess.run(["adb", "-s", serial, *a], capture_output=True, text=text, check=check).stdout
def check(name, ok, detail=""):
    print(("PASS " if ok else "FAIL ") + name + (f"  [{detail}]" if detail else "")); sys.stdout.flush()
    if not ok: fails.append(name)
def ui_dump():
    for _ in range(6):
        adb("shell", "rm", "-f", "/sdcard/ui.xml", check=False); adb("shell", "uiautomator", "dump", "/sdcard/ui.xml", check=False)
        x = adb("shell", "cat", "/sdcard/ui.xml", check=False)
        if "<hierarchy" in x: return x
        time.sleep(1)
    raise SystemExit("uiautomator kept failing")
def tap_text(text, exact=False):
    pat = ('text="%s"' if exact else 'text="%s') % re.escape(text)
    for _ in range(6):
        xml = ui_dump()
        if re.search(pat, xml, re.I): break
        adb("shell", "input", "swipe", "540", "1800", "540", "600", "300"); time.sleep(1)
    m = re.search(pat + r'[^>]*bounds="\[(\d+),(\d+)\]\[(\d+),(\d+)\]"', xml, re.I)
    if not m: raise SystemExit("not on screen: " + text)
    x1, y1, x2, y2 = map(int, m.groups()); adb("shell", "input", "tap", str((x1 + x2) // 2), str((y1 + y2) // 2)); time.sleep(1)
_id = [0]
def post(path, body, token=None):
    h = {"Content-Type": "application/json"}
    if token: h["Authorization"] = "Bearer " + token
    req = urllib.request.Request(base + path, json.dumps(body).encode(), h)
    try:
        with urllib.request.urlopen(req, timeout=60) as r: return r.status, json.loads(r.read() or b"null")
    except urllib.error.HTTPError as e: return e.code, None
def tool(tok, name, args=None):
    _id[0] += 1; s, b = post("/mcp", {"jsonrpc": "2.0", "id": _id[0], "method": "tools/call", "params": {"name": name, "arguments": args or {}}}, tok)
    if not b or "error" in b: return None
    r = b["result"]; return r.get("structuredContent") or (r["content"][0]["text"] if r.get("content") else None)
def names(tok):
    _id[0] += 1; s, b = post("/mcp", {"jsonrpc": "2.0", "id": _id[0], "method": "tools/list"}, tok); return {t["name"] for t in b["result"]["tools"]}
def facts():
    d = adb("shell", "dumpsys", "package", PKG); g = lambda k: (re.search(k + r"=(\S+)", d) or [None, ""])[1]
    return {"versionCode": g("versionCode"), "versionName": g("versionName"), "firstInstallTime": g("firstInstallTime"), "lastUpdateTime": g("lastUpdateTime"), "path": adb("shell", "pm", "path", PKG).strip()}
def publish(*a):
    r = subprocess.run([os.path.join(here, "publish-artifacts.sh"), "--upload", "--key", "primary", *a], capture_output=True, text=True)
    if r.returncode: raise SystemExit("publish failed: " + r.stdout[-400:] + r.stderr[-400:])
    print("   ", r.stdout.strip().splitlines()[0])
def safe_mode(button, wait=10):
    adb("shell", "am", "start", "-n", f"{PKG}/.MainActivity"); time.sleep(2); tap_text(button); time.sleep(wait)

print("== RELEASE APK vs the real channel https://downloads.deemwar.com/locationmcp/ | SIMULATED GPS emulator")
adb("uninstall", PKG, check=False); adb("install", "-r", apk)
for p in ("ACCESS_FINE_LOCATION", "ACCESS_COARSE_LOCATION", "POST_NOTIFICATIONS"): adb("shell", "pm", "grant", PKG, "android.permission." + p, check=False)
adb("shell", "cmd", "location", "set-location-enabled", "true", check=False); adb("forward", f"tcp:{LOCAL}", f"tcp:{PORT}")
f0 = facts(); print("APK facts before:", f0)
adb("shell", "am", "start", "-n", f"{PKG}/.MainActivity"); time.sleep(2); tap_text("Share for 1 hour"); time.sleep(3)
tap_text("Also allow updatable logic tools"); tap_text("New pairing code")
code = re.search(r"Pairing code: ([A-Z0-9]{8})", ui_dump()).group(1)
s, b = post("/pair", {"code": code, "client_name": "e2e-real"}); tok = b["token"]
adb("emu", "geo", "fix", "77.5946", "12.9716"); time.sleep(2)

hs = tool(tok, "host_status")
check("release build starts on the built-in UI and logic (codes 1 and 1)", hs["ui"]["code"] == 1 and hs["logic"]["code"] == 1 and hs["logic"]["source"] == "built-in" and hs["ui"]["source"] == "built-in")
check("release build points at the real channel", hs["updater"]["channel"] == "https://downloads.deemwar.com/locationmcp/", hs["updater"]["channel"])
check("logic 1.0.0 before the update: no distance tool", "logic_distance_m" not in names(tok) and hs["logic"]["version"] == "1.0.0")

if CONVERGE:
    safe_mode("Check for updates", 6); safe_mode("Install update", 15)
    hs = tool(tok, "host_status")
    check("fresh install of the published APK converges to the latest signed UI and logic by itself", hs["ui"]["code"] == 2 and hs["logic"]["code"] == 2 and hs["ui"]["source"] == "downloaded" and hs["logic"]["source"] == "downloaded", json.dumps({"ui": hs["ui"], "logic": hs["logic"], "err": hs["updater"]["last_error"]}))
    check("APK identical after converging", facts() == f0)
    adb("forward", "--remove", f"tcp:{LOCAL}", check=False)
    print("RESULT:", "FAILED " + str(fails) if fails else "ALL PASSED", "| published APK from the live F-Droid repo, real channel, SIMULATED GPS"); sys.exit(1 if fails else 0)

if PUBLISH:
    print("-- publish release A (logic 1.1.0 only) to the real channel")
    publish("--logic", "2:1.1.0", "--notes", "Logic 1.1.0: location digest adds geohash, search radius and confidence; new tool logic_distance_m")
safe_mode("Check for updates", 6); safe_mode("Install update", 12)
hs = tool(tok, "host_status")
check("REAL channel: logic updated 1.0.0 -> 1.1.0 (downloaded, signed, verified), UI untouched", hs["logic"]["code"] == 2 and hs["logic"]["version"] == "1.1.0" and hs["logic"]["source"] == "downloaded" and hs["ui"]["source"] == "built-in", json.dumps({"logic": hs["logic"], "ui": hs["ui"]["code"], "err": hs["updater"]["last_error"]}))
d = tool(tok, "logic_location_digest", {"max_age_seconds": 0}); check("updated logic behaviour is live (geohash)", d and len(d.get("geohash", "")) == 7 and d["logic_version"] == "1.1.0", d and d.get("text", "")[:60])
check("new logic tool appeared without a reinstall", "logic_distance_m" in names(tok))
fa = facts(); check("APK identical after the logic update (versionCode, install time, path)", fa == f0, f"versionCode {fa['versionCode']}, lastUpdate same={fa['lastUpdateTime'] == f0['lastUpdateTime']}")

if PUBLISH:
    print("-- publish release B (UI 1.1.0 added) to the real channel")
    publish("--ui", "2:1.1.0:2", "--logic", "2:1.1.0", "--notes", "UI 1.1.0: logic tools panel")
safe_mode("Check for updates", 6); safe_mode("Install update", 12)
hs = tool(tok, "host_status")
check("REAL channel: UI updated 1.0.0 -> 1.1.0, logic unchanged", hs["ui"]["code"] == 2 and hs["ui"]["version"] == "1.1.0" and hs["ui"]["source"] == "downloaded" and hs["logic"]["code"] == 2, json.dumps({"ui": hs["ui"], "err": hs["updater"]["last_error"]}))
adb("shell", "am", "start", "-n", f"{PKG}/.host.UiActivity"); time.sleep(5)
shot = os.path.join(tempfile.gettempdir(), "e2e-real-ui.png"); open(shot, "wb").write(adb("exec-out", "screencap", "-p", text=False))
fb = facts(); check("APK identical after BOTH updates (no reinstall, no APK change)", fb == f0, f"versionCode {fb['versionCode']}, firstInstall==lastUpdate: {fb['firstInstallTime'] == fb['lastUpdateTime']}")
print("shot:", shot, "| APK facts after:", fb)
adb("forward", "--remove", f"tcp:{LOCAL}", check=False)
print("RESULT:", "FAILED " + str(fails) if fails else "ALL PASSED", "| release APK, real channel, SIMULATED GPS")
sys.exit(1 if fails else 0)
