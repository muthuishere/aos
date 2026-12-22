#!/usr/bin/env python3
"""
Strictly READ-ONLY lab ADB verification harness for Agentic Mobile OS (com.deemwar.locationmcp).
- Never wakes or unlocks the phone, never changes settings/permissions, never sends SMS or places calls,
  never installs or force-stops the app.
- Used ONLY in lab validation to cross-check what an external MCP client (ChatGPT/Claude/dmcp) observes.
"""
import argparse
import json
import re
import subprocess
import sys
from datetime import datetime, timezone

PKG = "com.deemwar.locationmcp"


def adb_shell(serial: str, cmd: str) -> str:
    p = subprocess.run(
        ["adb", "-s", serial, "shell", cmd],
        capture_output=True,
        text=True,
        timeout=15,
    )
    return (p.stdout or "").strip()


def run_checks(serial: str) -> dict:
    model = adb_shell(serial, "getprop ro.product.model")
    android_ver = adb_shell(serial, "getprop ro.build.version.release")
    abi = adb_shell(serial, "getprop ro.product.cpu.abi")

    pkg_dump = adb_shell(serial, f"dumpsys package {PKG}")
    vc = re.search(r"versionCode=(\d+)", pkg_dump)
    vn = re.search(r"versionName=([^\s]+)", pkg_dump)
    granted = sorted(set(re.findall(r"(android\.permission\.[A-Z0-9_]+): granted=true", pkg_dump)))

    power = adb_shell(serial, "dumpsys power | grep -E 'mWakefulness=' | head -n 1")
    wake = power.split("=", 1)[1].strip() if "=" in power else "unknown"
    kg = adb_shell(serial, "dumpsys window policy | grep -E 'showing=' | head -n 1")
    keyguard_showing = "showing=true" in kg

    batt = adb_shell(serial, "dumpsys battery")
    lvl = re.search(r"level:\s*(\d+)", batt)
    st = re.search(r"status:\s*(\d+)", batt)
    usb = "USB powered: true" in batt
    ac = "AC powered: true" in batt

    bright = adb_shell(serial, "settings get system screen_brightness")
    bright_mode = adb_shell(serial, "settings get system screen_brightness_mode")
    bt = adb_shell(serial, "settings get global bluetooth_on")

    wl = adb_shell(serial, f"dumpsys deviceidle whitelist | grep {PKG} || true")
    miui_autostart = adb_shell(serial, f"cmd appops get {PKG} 10008 2>/dev/null || true")

    svc = adb_shell(serial, f"dumpsys activity services {PKG}")
    share_running = f"{PKG}/.ShareService" in svc
    share_fg = "isForeground=true" in svc
    acc_connected = f"{PKG}/.AutomationAccessibilityService" in svc
    notif_connected = f"{PKG}/.AppNotificationListener" in svc

    sms_lines = adb_shell(serial, "content query --uri content://sms/inbox --projection _id 2>/dev/null | wc -l")
    contact_pkgs = [l.replace("package:", "") for l in adb_shell(serial, "pm list packages | grep -i contact").splitlines() if l.strip()]

    checks = {
        "device_connected": bool(model),
        "apk_installed": bool(vc),
        "share_service_running": share_running,
        "share_service_foreground": share_fg,
        "accessibility_connected": acc_connected,
        "notification_listener_connected": notif_connected,
        "battery_whitelisted": bool(wl),
        "miui_autostart_allowed": "allow" in miui_autostart.lower(),
    }

    return {
        "timestamp_utc": datetime.now(timezone.utc).isoformat(),
        "serial": serial,
        "device": {"model": model, "android": android_ver, "abi": abi},
        "app": {
            "package": PKG,
            "version_code": int(vc.group(1)) if vc else None,
            "version_name": vn.group(1) if vn else None,
            "granted_permissions": granted,
        },
        "state": {
            "wakefulness": wake,
            "keyguard_locked": keyguard_showing,
            "battery_pct": int(lvl.group(1)) if lvl else None,
            "charging": (st.group(1) in ("2", "5")) if st else None,
            "usb_powered": usb,
            "ac_powered": ac,
            "screen_brightness_raw": int(bright) if bright.isdigit() else bright,
            "screen_brightness_auto": bright_mode == "1",
            "bluetooth_on": bt == "1",
            "sms_inbox_count": int(sms_lines) if sms_lines.isdigit() else None,
            "contact_packages": contact_pkgs,
        },
        "background_readiness": {
            "deviceidle_whitelisted": bool(wl),
            "miui_autostart_op10008": miui_autostart or "unavailable",
        },
        "checks": checks,
    }


def main():
    ap = argparse.ArgumentParser(description="Read-only lab ADB verification for Agentic Mobile OS")
    ap.add_argument("--serial", default="e8fe7c809665")
    args = ap.parse_args()
    data = run_checks(args.serial)
    print(json.dumps(data, indent=2))
    core_ok = all(data["checks"][k] for k in ("device_connected", "apk_installed", "share_service_running", "share_service_foreground", "accessibility_connected", "notification_listener_connected"))
    sys.exit(0 if core_ok else 1)


if __name__ == "__main__":
    main()
