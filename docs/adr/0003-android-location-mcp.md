# ADR 0003: Android location over MCP (Deemwar Location APK)

- Status: **Proposed** (built and tested on an emulator; real-phone and remote steps pending)
- Date: 2026-12-02
- Task: dmcp 3fd8c765 (owner request, urgent). Branch `feat/android-location-mcp`.
- Supersedes nothing. ADR 0002 parked "a helper APK"; this is a separate, small app, not the aos CLI.

## Context

The owner is driving and asks a voice assistant or a remote Deemwar terminal for a petrol bunk nearby or on the
route. The agent needs the phone's fresh, precise position. Nothing on the machine returned a location before
(checked: aos, deemwarmobileos, fdroidadmin, upipay, washop; `aos-android` confirmed no Android MCP or relay code exists).

## Decision

A new Android app, `com.deemwar.locationmcp`, in `android/locationmcp/`:

1. **On demand, never tracking.** A foreground service the person starts (1 h, 4 h or until stopped) hosts an MCP
   server. The GPS is asked only when `get_location` is called. No history, no logs of coordinates, no
   `ACCESS_BACKGROUND_LOCATION`. A visible notification with a Stop action runs while sharing. A killed session is
   not revived (`START_NOT_STICKY`).
2. **Platform `LocationManager` only.** No Play Services, no Firebase, no tracker: F-Droid compatible, works on
   de-Googled phones. Precise = GPS then network; approximate permission = network only.
3. **MCP over HTTP (JSON-RPC, POST `/mcp`)**, tools `get_location` and `location_status`. Same pairing model as
   deemwarmobileos ADR 0005: one-time 8-character code on the phone (single use, 15 min, 5 wrong tries burn it),
   then a scoped bearer token (`location.read`). Only the SHA-256 of a token is stored. Tokens are revocable from the
   phone. Bad browser `Origin` and, on loopback, a foreign `Host` are refused (DNS rebinding).
4. **Reachability.** Default bind is loopback (USB `adb forward`). A switch binds all interfaces for WireGuard or
   Wi-Fi. The MCP port is never to be opened to the internet. Not done: a phone-dials-out relay (see Blockers).
5. **Honest results.** `status` is one of `ok | approximate | stale | permission_denied | location_disabled |
   no_fix`; every answer carries permission state, `network_online`, `mock` (provider flagged as mock) and
   `simulated_device` (emulator), so a test can never be mistaken for real GPS.

## Where does it run? (checklist)

1. **macOS and Windows.** The app runs on Android. The agent side is any MCP client on macOS or Windows (a URL plus
   a bearer header); nothing in the aos Go CLI changes, so no feature is unsupported on either. Tests drive adb from
   macOS; adb works the same on Windows. Linux optional.
2. **Host side.** `local`: the app serves from the phone; nothing runs under `windows-host`.
3. **From WSL.** Same MCP URL; `adb` from WSL must reach the phone (USB needs usbipd), or use the network mode.

## Consequences

- Needs the phone reachable from the terminal. On cellular that means WireGuard (or a relay, not built).
- Approximate fixes need a network location provider (Google or microG/UnifiedNlp). A phone without one returns
  `no_fix` in approximate mode.
- Android 14+ lets a foreground service of type location read the GPS in the background only if the session was
  started from the app while visible. The UI does that; adb cannot start the (unexported) service.
