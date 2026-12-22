#!/usr/bin/env python3
"""In-place upgrade: install an OLDER published APK, pair, then 'adb install -r' the new one over it (what an F-Droid update or
an owner who already has 0.2.0 does). Pairings and settings must survive and the old token must keep working.

  scripts/e2e_upgrade.py <adb-serial> <old.apk> <new.apk>
"""
import json, re, subprocess, sys, time, urllib.error, urllib.request
serial, old, new = sys.argv[1], sys.argv[2], sys.argv[3]
PKG = "com.deemwar.locationmcp"; PORT = 7421; LOCAL = 17421; base = f"http://127.0.0.1:{LOCAL}"; fails = []
def adb(*a, check=True): return subprocess.run(["adb", "-s", serial, *a], capture_output=True, text=True, check=check).stdout
def check(n, ok, d=""):
    print(("PASS " if ok else "FAIL ") + n + (f"  [{d}]" if d else "")); sys.stdout.flush()
    if not ok: fails.append(n)
def ui_dump():
    for _ in range(6):
        adb("shell", "rm", "-f", "/sdcard/ui.xml", check=False); adb("shell", "uiautomator", "dump", "/sdcard/ui.xml", check=False)
        x = adb("shell", "cat", "/sdcard/ui.xml", check=False)
        if "<hierarchy" in x: return x
        time.sleep(1)
    raise SystemExit("uiautomator kept failing")
def tap(text):
    for _ in range(6):
        x = ui_dump(); m = re.search(r'text="%s[^"]*"[^>]*bounds="\[(\d+),(\d+)\]\[(\d+),(\d+)\]"' % re.escape(text), x, re.I)
        if m: a, b, c, d = map(int, m.groups()); adb("shell", "input", "tap", str((a + c) // 2), str((b + d) // 2)); time.sleep(1); return
        adb("shell", "input", "swipe", "540", "1800", "540", "600", "300"); time.sleep(1)
    raise SystemExit("not on screen: " + text)
def post(path, body, tok=None):
    h = {"Content-Type": "application/json"}; h.update({"Authorization": "Bearer " + tok} if tok else {})
    try:
        with urllib.request.urlopen(urllib.request.Request(base + path, json.dumps(body).encode(), h), timeout=60) as r: return r.status, json.loads(r.read() or b"null")
    except urllib.error.HTTPError as e: return e.code, None
def rpc(tok, m, p=None): return post("/mcp", {"jsonrpc": "2.0", "id": 1, "method": m, "params": p or {}}, tok)
def facts():
    d = adb("shell", "dumpsys", "package", PKG); g = lambda k: (re.search(k + r"=(\S+)", d) or [None, ""])[1]
    return {k: g(k) for k in ("versionCode", "versionName", "firstInstallTime")}

adb("uninstall", PKG, check=False); adb("install", "-r", old)
for p in ("ACCESS_FINE_LOCATION", "ACCESS_COARSE_LOCATION", "POST_NOTIFICATIONS"): adb("shell", "pm", "grant", PKG, "android.permission." + p, check=False)
adb("shell", "cmd", "location", "set-location-enabled", "true", check=False); adb("forward", f"tcp:{LOCAL}", f"tcp:{PORT}")
f_old = facts(); print("old:", f_old)
adb("shell", "am", "start", "-n", f"{PKG}/.MainActivity"); time.sleep(2); tap("Share for 1 hour"); time.sleep(3); tap("New pairing code")
code = re.search(r"Pairing code: ([A-Z0-9]{8})", ui_dump()).group(1)
s, b = post("/pair", {"code": code, "client_name": "pre-upgrade"}); tok = b["token"]
adb("emu", "geo", "fix", "77.5946", "12.9716"); time.sleep(2)
s, r = rpc(tok, "tools/call", {"name": "get_location", "arguments": {"max_age_seconds": 0}})
check("old build works and the pairing is made", s == 200 and r["result"]["structuredContent"]["status"] in ("ok", "stale"), f_old["versionName"])
out = adb("install", "-r", new); f_new = facts()
check("adb install -r upgrades in place", "Success" in out and int(f_new["versionCode"]) > int(f_old["versionCode"]), f"{f_old['versionName']} -> {f_new['versionName']}")
check("same install (firstInstallTime unchanged: data kept)", f_new["firstInstallTime"] == f_old["firstInstallTime"])
for p in ("ACCESS_FINE_LOCATION", "ACCESS_COARSE_LOCATION"): adb("shell", "pm", "grant", PKG, "android.permission." + p, check=False)
adb("shell", "am", "start", "-n", f"{PKG}/.MainActivity"); time.sleep(2); tap("Share for 1 hour"); time.sleep(3)
adb("emu", "geo", "fix", "77.5946", "12.9716"); time.sleep(2)
s, r = rpc(tok, "tools/call", {"name": "get_location", "arguments": {"max_age_seconds": 0}})
check("the pairing made before the upgrade still works after it", s == 200 and r["result"]["structuredContent"]["status"] in ("ok", "stale"))
s, r = rpc(tok, "tools/list"); n = [t["name"] for t in r["result"]["tools"]]
check("the old pairing's reach did not widen: still only the two location tools", n == ["get_location", "location_status"], str(n))
adb("shell", "am", "start", "-n", f"{PKG}/.host.UiActivity"); time.sleep(4)
adb("forward", "--remove", f"tcp:{LOCAL}", check=False)
print("RESULT:", "FAILED " + str(fails) if fails else "ALL PASSED"); sys.exit(1 if fails else 0)
