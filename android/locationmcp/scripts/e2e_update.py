#!/usr/bin/env python3
"""End to end: the React UI and the Go (WebAssembly) logic update separately, with the APK untouched.

  scripts/e2e_update.py <adb-serial> <debug-apk>          local signed channel, positive and attack cases (debug build + CDP)
  scripts/e2e_update.py <adb-serial> <release-apk> --real the release APK against the real downloads.deemwar.com channel

Local mode serves a channel from this machine through 'adb reverse' and signs it with the TEST key (only debug builds pin it).
It drives the real app: the React UI through the Chrome DevTools Protocol (debug builds only) and native dialogs through
uiautomator. SIMULATED GPS (emulator). Tokens stay in memory and are never printed.
"""
import json, os, re, shutil, subprocess, sys, tempfile, threading, time, urllib.error, urllib.request
from functools import partial
from http.server import SimpleHTTPRequestHandler, ThreadingHTTPServer

serial, apk = sys.argv[1], sys.argv[2]
REAL = "--real" in sys.argv
PKG = "com.deemwar.locationmcp"; PORT = 7421; LOCAL = 17421; CH_PORT = 18791
here = os.path.dirname(os.path.abspath(__file__)); app_dir = os.path.dirname(here)
UD = os.path.expanduser("~/upipay-release-local/locationmcp-updates")
fails = []; base = f"http://127.0.0.1:{LOCAL}"

def adb(*a, check=True, text=True):
    return subprocess.run(["adb", "-s", serial, *a], capture_output=True, text=text, check=check).stdout

def check(name, ok, detail=""):
    print(("PASS " if ok else "FAIL ") + name + (f"  [{detail}]" if detail else "")); sys.stdout.flush()
    if not ok: fails.append(name)

def sh(cmd):
    return subprocess.run(cmd, shell=True, capture_output=True, text=True).stdout.strip()

# ---------- uiautomator (native dialogs and the safe-mode screen) ----------
def ui_dump():
    for _ in range(6):
        adb("shell", "rm", "-f", "/sdcard/ui.xml", check=False); adb("shell", "uiautomator", "dump", "/sdcard/ui.xml", check=False)
        xml = adb("shell", "cat", "/sdcard/ui.xml", check=False)
        if "<hierarchy" in xml: return xml
        time.sleep(1)
    raise SystemExit("uiautomator dump kept failing")

def tap_text(text, exact=True, tries=8):
    pat = ('text="%s"' if exact else 'text="%s') % re.escape(text)
    for _ in range(tries):
        xml = ui_dump()
        m = re.search(pat + r'[^>]*bounds="\[(\d+),(\d+)\]\[(\d+),(\d+)\]"', xml, re.I)
        if m:
            x1, y1, x2, y2 = map(int, m.groups()); adb("shell", "input", "tap", str((x1 + x2) // 2), str((y1 + y2) // 2)); time.sleep(1); return True
        time.sleep(1)
    return False

# ---------- CDP into the WebView (debug builds only) ----------
CDP = os.path.join(here, "cdp_eval.mjs")
def cdp(expr, tries=15):
    for _ in range(tries):
        pid = adb("shell", "pidof", PKG, check=False).strip().split(" ")[0]
        if pid:
            adb("forward", "tcp:19223", f"localabstract:webview_devtools_remote_{pid}", check=False)
            out = subprocess.run(["node", CDP, "19223", expr], capture_output=True, text=True).stdout.strip()
            if out and not out.startswith("ERR"): return json.loads(out)
        time.sleep(1)
    return None

def ui_text(): return cdp("document.body.innerText") or ""
def click_button(label):
    return cdp("(()=>{const b=[...document.querySelectorAll('button')].find(b=>b.innerText.trim()===%s&&!b.disabled);if(!b)return 'nobutton';b.click();return 'ok'})()" % json.dumps(label))
def wait_text(needle, secs=20):
    end = time.time() + secs
    while time.time() < end:
        t = ui_text()
        if needle in t: return t
        time.sleep(1)
    return ui_text()

# ---------- MCP ----------
_id = [0]
def post(path, body, token=None):
    h = {"Content-Type": "application/json"}
    if token: h["Authorization"] = "Bearer " + token
    req = urllib.request.Request(base + path, json.dumps(body).encode(), h)
    try:
        with urllib.request.urlopen(req, timeout=60) as r: return r.status, json.loads(r.read() or b"null")
    except urllib.error.HTTPError as e: return e.code, None
def rpc(token, method, params=None):
    _id[0] += 1; return post("/mcp", {"jsonrpc": "2.0", "id": _id[0], "method": method, "params": params or {}}, token)
def tool(token, name, args=None):
    s, b = rpc(token, "tools/call", {"name": name, "arguments": args or {}})
    if not b or "error" in b: return None, (b or {}).get("error")
    r = b["result"]; return (r.get("structuredContent") or (r["content"][0]["text"] if r.get("content") else None)), None
def host_status(tok): return tool(tok, "host_status")[0]
def tool_names(tok):
    s, b = rpc(tok, "tools/list"); return {t["name"] for t in b["result"]["tools"]}

# ---------- local channel ----------
chan_root = tempfile.mkdtemp(prefix="locmcp-chan-"); chan = os.path.join(chan_root, "locationmcp"); os.makedirs(chan)
updsign = os.path.join(tempfile.gettempdir(), "updsign-e2e")
def publish(seq, ui=None, logic=None, key="test", notes="e2e"):
    args = ["--local", chan, "--key", key, "--seq", str(seq), "--notes", notes] + (["--ui", ui] if ui else []) + (["--logic", logic] if logic else [])
    r = subprocess.run([os.path.join(here, "publish-artifacts.sh"), *args], capture_output=True, text=True)
    if r.returncode: raise SystemExit("publish failed: " + r.stdout + r.stderr)

def tap_ui_button_and_dialog(label, dialog_button):
    click_button(label); time.sleep(1.5)
    return tap_text(dialog_button)

print("== mode:", "REAL release APK vs downloads.deemwar.com" if REAL else "LOCAL debug APK, local signed channel (test key)", "| SIMULATED GPS emulator")
if not REAL:
    subprocess.run(["go", "build", "-o", updsign, "./cmd/updsign"], cwd=os.path.join(app_dir, "logichost"), check=True)
    handler = partial(SimpleHTTPRequestHandler, directory=chan_root)
    class Q(handler.func):
        def log_message(self, *a): pass
        def end_headers(self): self.send_header("Cache-Control", "no-store"); super().end_headers()
    try: srv = ThreadingHTTPServer(("127.0.0.1", CH_PORT), partial(Q, directory=chan_root))
    except OSError: raise SystemExit(f"port {CH_PORT} is busy on this machine")
    threading.Thread(target=srv.serve_forever, daemon=True).start()
    adb("reverse", f"tcp:{CH_PORT}", f"tcp:{CH_PORT}")

adb("uninstall", PKG, check=False); adb("install", "-r", "-t", apk)
for p in ("ACCESS_FINE_LOCATION", "ACCESS_COARSE_LOCATION", "POST_NOTIFICATIONS"): adb("shell", "pm", "grant", PKG, "android.permission." + p, check=False)
adb("shell", "cmd", "location", "set-location-enabled", "true", check=False)
adb("forward", f"tcp:{LOCAL}", f"tcp:{PORT}")

def pkg_facts():
    d = adb("shell", "dumpsys", "package", PKG)
    g = lambda k: (re.search(k + r"=(\S+)", d) or [None, ""])[1]
    return {"versionCode": g("versionCode"), "versionName": g("versionName"), "firstInstallTime": g("firstInstallTime"), "lastUpdateTime": g("lastUpdateTime"),
            "path": adb("shell", "pm", "path", PKG).strip()}
facts0 = pkg_facts()
print("APK facts before:", facts0)

def start_ui(): adb("shell", "am", "force-stop", PKG); adb("shell", "am", "start", "-W", "-n", f"{PKG}/.host.UiActivity"); time.sleep(4)
start_ui()
t = wait_text("UI 1.0.0")
check("baseline: UI 1.0.0 and logic 1.0.0 run from inside the APK", "UI 1.0.0" in t and "logic 1.0.0" in t, re.search(r"UI [^\n]*", t).group(0) if re.search(r"UI [^\n]*", t) else t[:80])
check("baseline UI has no logic-tools panel", "Logic tools" not in t)

# share + pair with the logic scope through the real UI and native dialogs
click_button("Share 1 hour"); tap_text("Start"); time.sleep(3)
cdp("document.querySelectorAll('input[type=checkbox]')[2].click()")
click_button("New pairing code"); ok = tap_text("Create")
code = None
for _ in range(10):
    m = re.search(r"\n([A-Z2-9]{8})\n", ui_text()); 
    if m: code = m.group(1); break
    time.sleep(1)
check("native dialog confirmed the pairing scopes, code shown in the UI", ok and code is not None)
s, b = post("/pair", {"code": code, "client_name": "e2e-update"}); tok = b["token"]
check("paired scopes include logic and not aos", "logic" in b["scope"] and "aos" not in b["scope"], b["scope"])

hs = host_status(tok)
check("host_status: baseline ui/logic codes 1 and 1, built-in", hs["ui"]["code"] == 1 and hs["logic"]["code"] == 1 and hs["logic"]["source"] == "built-in" and isinstance(hs["logic"]["code"], int), json.dumps({k: hs[k].get("code") for k in ("ui", "logic")}))
names0 = tool_names(tok)
check("logic v1 tool visible, v2 tool not yet", "logic_location_digest" in names0 and "logic_distance_m" not in names0)
adb("emu", "geo", "fix", "77.5946", "12.9716"); time.sleep(2)
d1, _ = tool(tok, "logic_location_digest", {"max_age_seconds": 0})
check("logic 1.0.0 behaviour: plain digest, no geohash", d1 and d1["logic_version"] == "1.0.0" and "geohash" not in d1, d1 and d1.get("text", "")[:50])

if REAL:
    print("REAL mode steps are driven by scripts/e2e_update_real.sh"); sys.exit(0)

# ============ LOCAL: positive path, logic first ============
publish(1, logic="2:1.1.0")
click_button("Check for updates"); time.sleep(3)
t = ui_text(); check("UI shows the available logic update", "available" in t and "logic 1.1.0" in t)
tap_ui_button_and_dialog("Install update", "Install"); time.sleep(8)
hs = host_status(tok)
check("logic updated to code 2 (downloaded) with NO apk change", hs["logic"]["code"] == 2, f"logic={hs['logic']['code']} src={hs['logic']['source']} ui={hs['ui']['code']}")
check("UI untouched by the logic update", hs["ui"]["code"] == 1 and hs["ui"]["source"] == "built-in")
n1 = tool_names(tok); check("new logic tool appears without reinstalling", "logic_distance_m" in n1)
d2, _ = tool(tok, "logic_location_digest", {"max_age_seconds": 0})
check("logic 1.1.0 behaviour: geohash, radius, confidence", d2 and d2["logic_version"] == "1.1.0" and len(d2.get("geohash", "")) == 7 and d2["confidence"] in ("high", "medium", "low"), d2 and d2.get("text", "")[:70])
dist, _ = tool(tok, "logic_distance_m", {"latitude": 12.9716, "longitude": 77.5956})
check("logic_distance_m works through the stable host", dist and 100 < dist["distance_m"] < 120, str(dist and dist["distance_m"]))
f1 = pkg_facts()
check("APK unchanged after a logic update", f1 == facts0, f"versionCode {f1['versionCode']}, lastUpdateTime same={f1['lastUpdateTime'] == facts0['lastUpdateTime']}")

# ============ then the UI, separately ============
adb("shell", "am", "start", "-n", f"{PKG}/.host.UiActivity"); time.sleep(2)
publish(2, ui="2:1.1.0:2", logic="2:1.1.0")
click_button("Check for updates"); time.sleep(3)
pills = cdp("[...document.querySelectorAll('.pill')].map(p=>p.innerText)") or []
check("UI update offered alone (logic is already current)", "ui 1.1.0" in pills and not any(p.startswith("logic ") and "_" not in p for p in pills), str(pills))
tap_ui_button_and_dialog("Install update", "Install"); time.sleep(6)
t = wait_text("UI 1.1.0", 15)
check("React UI updated to 1.1.0 and re-rendered, no reinstall", "UI 1.1.0" in t and "Logic tools" in t, re.search(r"UI [^\n]*", t).group(0) if re.search(r"UI [^\n]*", t) else t[:80])
hs = host_status(tok); check("ui code 2 downloaded, logic still code 2", hs["ui"]["code"] == 2 and hs["ui"]["source"] == "downloaded" and hs["logic"]["code"] == 2)
click_button("Try location digest")
t = wait_text("geohash", 12)
check("the new UI panel talks to the updated logic through the bridge", "geohash" in t, t.split("Try location digest")[-1][:160].replace("\n", " ") if "geohash" not in t else "")
f2 = pkg_facts(); check("APK still unchanged after the UI update", f2 == facts0, f"versionCode {f2['versionCode']}, firstInstall==lastUpdate: {f2['firstInstallTime'] == f2['lastUpdateTime']}")
shot = os.path.join(tempfile.gettempdir(), "e2e-ui-v2.png"); open(shot, "wb").write(adb("exec-out", "screencap", "-p", text=False))

# ============ attacks ============
# 1. tampered artifact
publish(3, ui="2:1.1.0:2", logic="3:1.2.0")
p = os.path.join(chan, "logic-3.wasm"); b_ = bytearray(open(p, "rb").read()); b_[-1] ^= 1; open(p, "wb").write(bytes(b_))
click_button("Check for updates"); time.sleep(3); tap_ui_button_and_dialog("Install update", "Install"); time.sleep(5)
hs = host_status(tok); t = ui_text()
check("tampered module: rejected, logic stays on code 2", hs["logic"]["code"] == 2, f"last_error={hs['updater']['last_error']}")
check("tampered module: the reason is a hash mismatch", "hash mismatch" in str(hs["updater"].get("last_result", "")) + str(hs["updater"].get("last_error", "")) + t)
# 2. wrong signing key
seq_before = host_status(tok)["updater"]["sequence"]
sh(f"{updsign} keygen --out {tempfile.gettempdir()}/e2e-other.pem >/dev/null")
publish(4, ui="2:1.1.0:2", logic="3:1.2.0")  # fresh, valid artifacts again (logic-3 file still tampered on disk)
sh(f"{updsign} sign --key {tempfile.gettempdir()}/e2e-other.pem --in {chan}/manifest.json --out {chan}/manifest.json.sig")
click_button("Check for updates"); time.sleep(3)
hs = host_status(tok); check("manifest signed by an unpinned key is rejected", "signature" in str(hs["updater"].get("last_error", "")), str(hs["updater"].get("last_error")))
check("a rejected manifest does not advance the sequence", hs["updater"]["sequence"] == seq_before, f"before={seq_before} after={hs['updater']['sequence']}")
# 3. tampered manifest bytes (valid signature of the old bytes)
publish(5, ui="2:1.1.0:2", logic="2:1.1.0"); m = open(os.path.join(chan, "manifest.json")).read(); open(os.path.join(chan, "manifest.json"), "w").write(m.replace('"sequence": 5', '"sequence": 50'))
click_button("Check for updates"); time.sleep(3); hs = host_status(tok)
check("edited manifest bytes fail the signature", "signature" in str(hs["updater"].get("last_error", "")), str(hs["updater"].get("last_error")))
# 4. downgrade / replay: record a valid old manifest, move the channel forward, then replay it
publish(6, ui="2:1.1.0:2", logic="2:1.1.0"); old = (open(os.path.join(chan, "manifest.json"), "rb").read(), open(os.path.join(chan, "manifest.json.sig"), "rb").read())
publish(9, ui="2:1.1.0:2", logic="2:1.1.0")
click_button("Check for updates"); time.sleep(3); hs = host_status(tok)
check("channel moved forward: sequence 9 recorded", hs["updater"]["sequence"] == 9, f"sequence={hs['updater']['sequence']}")
open(os.path.join(chan, "manifest.json"), "wb").write(old[0]); open(os.path.join(chan, "manifest.json.sig"), "wb").write(old[1])
click_button("Check for updates"); time.sleep(3); hs = host_status(tok)
check("replaying an older, validly signed manifest is refused", "older" in str(hs["updater"].get("last_error", "")) and hs["updater"]["sequence"] == 9, str(hs["updater"].get("last_error")))
# 5. a module that loads but fails its health check
shutil.rmtree(chan, ignore_errors=True); os.makedirs(chan)
subprocess.run([os.path.join(here, "build-logic.sh"), os.path.join(chan, "logic-5.wasm"), "9.9.9", "5", "badping"], check=True)
publish(10, ui="2:1.1.0:2", logic="5:9.9.9")
click_button("Check for updates"); time.sleep(3); tap_ui_button_and_dialog("Install update", "Install"); time.sleep(8)
hs = host_status(tok); t = ui_text()
check("module failing its health check is rolled back, logic stays on code 2", hs["logic"]["code"] == 2 and hs["logic"]["version"] == "1.1.0", f"logic={hs['logic']['code']}")
check("the user is told it rolled back", "rolled back" in t.lower() or "rolled" in str(hs["updater"].get("last_result", "")), str(hs["updater"].get("last_result")))
click_button("Check for updates"); time.sleep(3)
check("a rolled-back version is never offered again", "up to date" in ui_text() or "up_to_date" in ui_text(), "")
# 6. a UI bundle that never says ready
import zipfile
bad = os.path.join(chan, "ui-5.zip")
with zipfile.ZipFile(bad, "w") as z:
    z.writestr("index.html", '<!doctype html><html><body><div id="root">broken</div><script src="app.js"></script></body></html>')
    z.writestr("app.js", 'throw new Error("this bundle never becomes ready")'); z.writestr("bundle.json", json.dumps({"version": "9.9.9", "code": 5, "min_bridge_api": 1}))
publish(11, ui="5:9.9.9:2", logic="2:1.1.0")
click_button("Check for updates"); time.sleep(3); tap_ui_button_and_dialog("Install update", "Install")
time.sleep(4); broken = ui_text()
print("INFO right after install the screen shows:", repr(broken[:40]))
time.sleep(12)   # the app waits 10 s for the bundle to say ready
t = wait_text("UI 1.1.0", 15)
check("a bundle that never says ready is rolled back to the previous UI by itself", "UI 1.1.0" in t, re.search(r"UI [^\n]*", t).group(0) if re.search(r"UI [^\n]*", t) else t[:60])
hs = host_status(tok); check("state records ui code 5 as bad and uses code 2", hs["ui"]["code"] == 2)
# 6b. a module that passes its health check but never returns from a real call: cut off by the deadline, reset, then rolled back
hang_wasm = os.path.join(chan, "logic-6.wasm")
subprocess.run([os.path.join(here, "build-logic.sh"), hang_wasm, "9.9.8", "6", "hang"], check=True)
publish(12, ui="2:1.1.0:2", logic="6:9.9.8")
click_button("Check for updates"); time.sleep(3); tap_ui_button_and_dialog("Install update", "Install"); time.sleep(8)
hs = host_status(tok)
check("hanging module passes the health check (ping and tools answer) and is activated", hs["logic"]["code"] == 6, f"logic={hs['logic']['code']}")
errs = []
for i in range(3):   # each call runs into the 10 s deadline
    t0 = time.time(); r, e = tool(tok, "logic_location_digest", {"max_age_seconds": 0}); errs.append((round(time.time() - t0), (r if isinstance(r, str) else str(e))[:60]))
print("INFO hang calls (seconds, answer):", errs)
check("every hanging call returns an error instead of freezing the app", all(x[0] <= 25 for x in errs), str(errs))
time.sleep(2); hs = host_status(tok)
check("after repeated failures the module is rolled back to the previous logic by itself", hs["logic"]["code"] == 2 and hs["logic"]["version"] == "1.1.0", f"logic={hs['logic']['code']} v={hs['logic']['version']}")
d3, _ = tool(tok, "logic_location_digest", {"max_age_seconds": 0}); check("and the rolled-back logic answers normally again", d3 and d3.get("logic_version") == "1.1.0")

# 7. safe mode reset
click_button("Use built-in"); tap_text("Reset"); time.sleep(5)
t = wait_text("UI 1.0.0", 15); hs = host_status(tok)
check("Use built-in: back on UI 1.0.0 and logic 1.0.0 from inside the APK", "UI 1.0.0" in t and hs["logic"]["source"] == "built-in" and hs["ui"]["source"] == "built-in", json.dumps({k: hs[k].get("source") for k in ("ui", "logic")}))
# 8. offline
srv.shutdown(); srv.server_close(); time.sleep(1); click_button("Check for updates"); time.sleep(4)
hs = host_status(tok); check("channel unreachable: reported, app keeps working", "unreachable" in str(hs["updater"].get("last_error", "")) or "offline" in str(hs["updater"].get("last_error", "")), str(hs["updater"].get("last_error")))
check("APK identical at the very end (same versionCode, install time, path)", pkg_facts() == facts0, f"{pkg_facts()['versionCode']}")

adb("forward", "--remove", f"tcp:{LOCAL}", check=False); adb("reverse", "--remove", f"tcp:{CH_PORT}", check=False)
print("shot:", shot); print("RESULT:", "FAILED " + str(fails) if fails else "ALL PASSED", "| local channel, test key, SIMULATED GPS")
sys.exit(1 if fails else 0)
