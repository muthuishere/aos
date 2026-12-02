# Deemwar Location (Android): AOS, GPS and location updates on one paired endpoint

App: `android/locationmcp/` · applicationId `com.deemwar.locationmcp` · v0.2.0 · minSdk 26 · targetSdk 35.
Branch/worktree: `feat/android-location-mcp` at `~/muthu/gitworkspace/aos-wt-android-location`. Design: ADR 0003.

One app, one pairing, one MCP endpoint (`POST /mcp`). It carries:

1. **Every existing AOS tool**, unchanged: the same `aos` binary as on macOS and Windows (built for android/arm64, bundled as
   `libaos.so`) runs as a child of the app and serves its own MCP on loopback; the app forwards AOS tool calls to it.
2. **GPS on demand**: `get_location`, `location_status` (the original tools, unchanged).
3. **Location updates to a webhook** (optional, off until the person starts it on the phone): `location_stream_configure`,
   `location_stream_status`, `location_stream_stop`.

## Inventory: what AOS can do on Android today, measured

Measured on an Android 15 emulator, 2026-12-02. Source of truth: `aos commands --json` and `aos doctor` run on the device ("208 of 232
commands available on android"), `aos serve mcp --gui=off` (124 tools), and calls through the APK.
`scripts/aos-tools-baseline.json` lists the 124 names; the e2e fails if the APK stops serving any of them.

| Area | Tools through the APK | State |
|---|---|---|
| **file** (read, write, list, append, copy, move, mkdir, delete, stat, search, recent) | 11 | **works** inside the app's storage; shared storage needs the person to grant it (not built) |
| **exec** (run, capture, shell) | 3 | **works** as the app user, sandboxed by SELinux. `exec_run` streams (MCP result "ok"), `exec_capture` returns stdout and exit code |
| **system** (info, load, memory, uptime) and **disk**, **service**, **obs**, **batch**, **code**, **doctor**, **skill**, **update**, **adapters**, **font**, **completion**, **debug**, **trash**, **ocr** | most of the 124 | **works**; `system_restart/shutdown/sleep` need privileges the app lacks (not verified) |
| **network** (status, ip, ports, wifi…) | 14 | partly: reads work, Wi-Fi control needs privileges the app user lacks (not verified) |
| **process** (list, find, kill) | 3 | **limited**: Android hides other users' processes from an app, so the app sees only its own (4 in the test) |
| **pkg**, **battery**, **power**, **media**, **bluetooth**, **audio**, **clipboard**, **focus**, **app** | 40 or so | **listed but not functional**: no package manager found, no battery source, and no Android backend for the rest (ADR 0002 proposes one). Not individually verified |
| **window, mouse, key, capture, find, draw, subtitle, display, launch, open, notify, permission, color, appearance, remote, webapp** | not served (`--gui=off`) | **gap**: they shell out to X11 tools (`wmctrl`, `xdotool`) or are unsupported on android (`capture screenshot`: "not supported on this platform"). Needs an Android backend: AccessibilityService in an app, or `input`/`screencap`/`uiautomator` as the adb shell user (ADR 0002) |
| **watch** (11 event streams) and **serve** | not served as MCP tools | by design they stream or block. Reachable only on the phone's own CLI |

Existing hook mechanism: AOS has none that delivers to a URL. `aos watch` prints one JSON line per event to stdout and
`aos service` autostarts a command. So there was nothing to reuse for webhook delivery and the stream is native to the app.

**Compatibility:** tool names, arguments and results of AOS tools pass through untouched (the caller's request id is kept). A
location-only pairing still sees exactly `get_location` and `location_status`.

## Use it

1. Install the APK (below). Open **Deemwar Location**, tap **Allow location** and choose **Precise**.
2. Tap **Share for 1 hour** (or 4 h / until I stop it). A notification shows while sharing.
3. Choose what this pairing may do, then tap **New pairing code**. Location is always included. Two boxes are opt-in:
   **Also allow AOS tools** (files, processes, run commands) and **Also allow setting up location updates**.
4. On the terminal, trade the code for a token (once; the code is spent after one use or 15 minutes):

```sh
adb forward tcp:17421 tcp:7421
curl -s localhost:17421/pair -d '{"code":"ABCD2345","client_name":"my-terminal"}'   # -> {"token":"dloc_...","scope":"aos,location.read,location.stream"}
```

5. Put the token in `sec` and register the MCP server:

```sh
claude mcp add --transport http phone http://127.0.0.1:17421/mcp --header "Authorization: Bearer $PHONE_LOC_TOKEN"
```

Phone on cellular: use WireGuard on both ends, tick **Allow other devices**, and use `http://<phone-wg-ip>:7421/mcp`. Never forward 7421 to the internet.

### Scopes

| scope | gives | how it is granted |
|---|---|---|
| `location.read` | `get_location`, `location_status` | always |
| `location.stream` | `location_stream_configure/status/stop` | box ticked on the phone when the code is made |
| `aos` | all 124 AOS tools | box ticked on the phone when the code is made |

A pairing without `aos` gets "unknown tool" for AOS names: it cannot even learn they exist.

### GPS on demand

`get_location {max_age_seconds=30, timeout_seconds=15}` returns `status`, `latitude`, `longitude`, `accuracy_m`, `timestamp`
(UTC) and `timestamp_ms`, `age_s`, `provider`, `precision`, `mock`, `simulated_device`, `permission.status`,
`location_services_enabled`, `network_online`. `status` is ok | approximate | stale | permission_denied | location_disabled | no_fix
(meaning and the agent's reaction are in the table below). `location_status` returns the state with no coordinates and does not wake the GPS.

| status | meaning | what the agent should do |
|---|---|---|
| ok | fresh, precise fix | use it |
| approximate | coarse permission or accuracy of 500 m or worse | use a wide radius, or ask the person to allow Precise |
| stale | newest fix older than max age (at least 10 s) and no new one arrived | say so; do not route from it blindly |
| permission_denied | no location permission | tell the person to open the app |
| location_disabled | Location is off in system settings | tell the person |
| no_fix | none arrived in time | retry |

### Location updates to a webhook (optional)

```text
location_stream_configure {url, bearer_token?, interval_seconds=30 (5..3600), min_distance_m=0}   saves the destination, starts NOTHING
(person, on the phone)    Start location updates -> dialog names the host and interval -> Start      the only way delivery begins
location_stream_status    state off|running|auth_failed, destination host, delivered/failed/dropped, queued, last_error (no token, no coordinates)
location_stream_stop      stops now and clears the queue (the phone's Stop button and notification action do the same)
```

- **Opt-in:** an agent cannot start delivery; there is no start tool. Before the person confirms, nothing is requested from the GPS and
  nothing is sent (tested). Changing the destination while running stops it, so the person confirms again.
- **Foreground service + visible notification** ("Sending my location to <host>", Stop action) for as long as it runs. Not restarted after
  a kill or reboot. No `ACCESS_BACKGROUND_LOCATION` is requested or needed: the service is started from the visible app (tested with the app in the background).
- **Delivery:** `POST <url>`, `Content-Type: application/json`, `Authorization: Bearer <bearer_token>`. Body:
  `{"event":"location","seq":n,"device_id":"<random, per install>","latitude":..,"longitude":..,"accuracy_m":..,"timestamp_ms":..,"provider":"gps","mock":false,"simulated_device":false,"permission":"precise","queued_ms":..}`.
- **Gate:** at least `interval_seconds` between events and, if set, at least `min_distance_m` moved since the last one. The first fix passes.
- **Retry:** network error, 5xx, 408 and 429: same event retried after 1, 2, 4, 8, 16, 32, then 60 s (plus up to 20 % jitter). Up to 100 events are
  held while the destination is down; the oldest is dropped (counted). Other 4xx: that event is dropped. **401 or 403: the stream stops** and
  status says `auth_failed`.
- **URL rule:** https anywhere; plain http only to localhost, private ranges (10/8, 172.16/12, 192.168/16), VPN addresses (100.64/10) and link-local.
  Credentials in the URL are refused. Enforced in code (`UrlPolicy`) because Android's network security config cannot express ranges.
- The bearer token is stored in the app's private preferences (not encrypted at rest); it is never returned by any tool.

## Tests (2026-12-02)

| What | Result | Real or simulated |
|---|---|---|
| 66 JVM unit tests: location decisions, pairing and scopes, MCP, HTTP over real loopback sockets, Origin/Host, stream gate, backoff, queue bound, 401 handling, URL policy, AOS proxy against a socket server | all pass | logic only |
| `scripts/e2e_full.py`, 46 checks on an Android 15 emulator, **release-signed APK v0.2.0**: scopes, all 124 AOS tool names present, AOS calls (system, process, file write/read/list/delete, exec, memory, uptime, network, disk), original location tools, stream opt-in, delivery in the background, interval, distance gate, bearer, retry with growing gaps, recovery without loss, stop from the agent, 401, notification | **ALL PASSED** | **SIMULATED** (`adb emu geo fix`; AOS ran as the app user) |
| `scripts/e2e_mcp.py`, 22 checks, same APK: denied permission, approximate-only, pairing, 401, Origin, background fix, offline, location off, revoke, stop | **ALL PASSED** | **SIMULATED** |
| Physical phone | **not run** | none: no real GPS accuracy, no real cellular, no real Android OEM background limits measured |

Not tested: other Android versions or OEMs (battery managers can kill a foreground service), the https delivery path against a real TLS
server (the e2e uses http on loopback), Windows host (adb is the same there), AOS tools that need privileges.

## Build, sign, install

```sh
cd android/locationmcp
scripts/build-aos.sh                                   # AOS for android/arm64 -> app/src/main/jniLibs (git-ignored)
JAVA_HOME=~/.jenv/versions/openjdk64-17.0.19 gradle testDebugUnitTest assembleDebug
scripts/release.sh                                     # builds AOS, tests, signs with the app's own key (via sec), stages the APK
adb install -r ~/upipay-release-local/apk/com.deemwar.locationmcp_2.apk
```

**Install artifact:** `~/upipay-release-local/apk/com.deemwar.locationmcp_2.apk` (8.1 MB, v0.2.0, versionCode 2, v2 signature), cert SHA-256
`055929f854e39b55ff8c25bbf99f541f818c974ea0b134b87fdfad3b8f8a10ad` (same key as v1: it updates in place). Key
`~/upipay-release-local/deemwar-locationmcp.jks`, password in `sec` as `LOCATIONMCP_APP_KS_PASS`. Back it up: losing it ends updates.
AOS tools exist only on arm64 devices (the bundled binary is arm64); other CPUs install the app with location and stream but no AOS tools.

## F-Droid

**Self-hosted (fdroid.deemwar.com), not done, needs owner approval.** Follows the `fdroid` skill ("Add a different app"):

1. Copy `fdroid/com.deemwar.locationmcp.yml` to `~/upipay-release-local/fdroid/metadata/` and to `~/muthu/deemwarworkspace/fdroid/metadata/`.
2. Copy the staged APK to `~/upipay-release-local/fdroid/repo/com.deemwar.locationmcp_2.apk`.
3. Add the cert hash above to `Policy.TRUSTED_CERT_SHA256` in fdroidadmin (`Repo.kt`) and publish a Device Admin version, or it shows the app but blocks the install.
4. Copy `publish-deviceadmin.sh` to `publish-locationmcp.sh` (build step replaced by `scripts/release.sh`), run it, then `scripts/verify.sh 2 com.deemwar.locationmcp`.
5. On the phone: F-Droid app, repo `https://fdroid.deemwar.com/repo`, refresh, install.

Step 4 deploys to a public site, so it was not run. No Google Play Services or tracker is in the APK. The bundled binary is built from this
repo's source (`scripts/build-aos.sh`), not downloaded.

**Official F-Droid, separate and not assumed.** Template: `fdroid/fdroiddata-submission.yml`. It needs a public source repo (owner decision per
deemwar-kernel ch. 27) and a `prebuild` that builds the Go binary (a Go toolchain in the F-Droid build server, to be agreed with the reviewers);
a 17 MB prebuilt-looking native binary in an APK draws scrutiny, so expect questions. Acceptance is up to F-Droid and takes weeks.

## Blockers and decisions (owner)

1. **Screen control on Android** (window, mouse, key, capture, find, draw, subtitle…): no Android backend exists in AOS. Building it is the next
   piece: `input`/`screencap`/`uiautomator` as the adb shell user (ADR 0002, 96 of 131 commands), or an AccessibilityService in this app
   (more, reboot-proof, harder to publish). Needs a decision and its own task.
2. **Driving on mobile data.** Works over USB `adb forward` and any network the terminal can reach (WireGuard, Wi-Fi). No phone-dials-out relay yet.
   (The webhook stream is outbound from the phone, so it does work on mobile data to an https endpoint.)
3. **Real-phone test**, with the owner's go-ahead and the screen unlocked: `scripts/e2e_mcp.py e8fe7c809665 <apk> --device` (safe subset). The
   full suite toggles settings and is emulator-only.
4. **applicationId** `com.deemwar.locationmcp` is permanent once published (aos brand is personal, the F-Droid repo is deemwar's): confirm.
5. **Publish** to fdroid.deemwar.com and the Device Admin cert pin: approve.
6. **Approximate fixes** need a network location provider on the phone (Google or microG).
7. AOS `process` sees only the app's own processes; `watch` and `serve` are not MCP tools; no QR pairing (typed code).
