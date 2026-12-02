# Deemwar Location (Android): GPS over MCP

App: `android/locationmcp/` · applicationId `com.deemwar.locationmcp` · minSdk 26 · targetSdk 35 · Apache-2.0 intent.
Branch/worktree: `feat/android-location-mcp` at `~/muthu/gitworkspace/aos-wt-android-location`. Design: ADR 0003.

## Use it

1. Install the APK (below). Open **Deemwar Location**, tap **Allow location** and choose **Precise**.
2. Tap **Share for 1 hour** (or 4 h / until I stop it). A notification shows while sharing.
3. Tap **New pairing code**. On the terminal, trade it for a token (once; the code is spent):

```sh
# USB / emulator: reach the phone's loopback
adb forward tcp:17421 tcp:7421
curl -s localhost:17421/pair -d '{"code":"ABCD2345","client_name":"my-terminal"}'   # -> {"token":"dloc_...","scope":"location.read"}
```

4. Put the token in `sec` (never in a prompt or a file in a repo) and register the MCP server with the agent:

```sh
claude mcp add --transport http phone-location http://127.0.0.1:17421/mcp --header "Authorization: Bearer $PHONE_LOC_TOKEN"
```

For a phone on cellular: join the phone and the terminal to the same WireGuard network, tick **Allow other devices**,
start sharing, and use `http://<phone-wg-ip>:7421/mcp`. Inside the tunnel the traffic is encrypted. Never port-forward 7421 to the internet.

## What an agent gets

`get_location {max_age_seconds=30, timeout_seconds=15}` returns `status`, `latitude`, `longitude`, `accuracy_m`,
`timestamp` (UTC) and `timestamp_ms`, `age_s`, `provider`, `precision`, `mock`, `simulated_device`,
`permission.status` (precise | approximate | denied), `location_services_enabled`, `network_online`.
`location_status` returns the same state with no coordinates and does not wake the GPS.

| status | meaning | what the agent should do |
|---|---|---|
| ok | fresh, precise fix | use it |
| approximate | coarse permission or accuracy of 500 m or worse | use with a wide radius, or ask the person to allow Precise |
| stale | newest fix older than max age (at least 10 s) and no new one arrived | say so; do not route from it blindly |
| permission_denied | no location permission | tell the person to open the app |
| location_disabled | Location is off in system settings | tell the person |
| no_fix | none arrived in time (indoors, no sky) | retry |

`network_online:false` means the phone has no data: the fix still works (GPS needs none) but the request could only
arrive over a local link.

## Tests

- `cd android/locationmcp && gradle testDebugUnitTest` : 39 JVM tests (location decisions, pairing, MCP, HTTP over real
  loopback sockets incl. Origin/Host, 401, 413, single-use code, revoke).
- `scripts/e2e_mcp.py <adb-serial> <apk>` : drives the real app on an emulator through its UI and talks real MCP over HTTP.
  Labelled **SIMULATED** (`adb emu geo fix`). `--device` runs the safe subset on a physical phone and hides coordinates.
- Result 2026-12-02, emulator Android 15 (arm64), **SIMULATED**, release-signed APK: ALL PASSED (permission denied, approximate-only,
  pairing, single-use code, 401, Origin, precise fix with the app in the background, offline, location off, revoke, stop).
- **Not yet run on a physical phone** (real GPS): see Blockers.

## Build, sign, install

```sh
cd android/locationmcp
JAVA_HOME=~/.jenv/versions/openjdk64-17.0.19 gradle testDebugUnitTest assembleDebug   # debug APK: app/build/outputs/apk/debug/
scripts/release.sh                                                                    # signed APK (own key via sec, outside the repo)
adb install -r ~/upipay-release-local/apk/com.deemwar.locationmcp_1.apk               # sideload
```

Signed APK (v2): `~/upipay-release-local/apk/com.deemwar.locationmcp_1.apk`, cert SHA-256
`055929f854e39b55ff8c25bbf99f541f818c974ea0b134b87fdfad3b8f8a10ad`. Key `~/upipay-release-local/deemwar-locationmcp.jks`
(alias `deemwar-locationmcp`), password in `sec` as `LOCATIONMCP_APP_KS_PASS`. Back it up: losing it ends updates.

## F-Droid

**Self-hosted (fdroid.deemwar.com), not done, needs owner approval.** Follows the `fdroid` skill ("Add a different app"):

1. Copy `fdroid/com.deemwar.locationmcp.yml` to `~/upipay-release-local/fdroid/metadata/` and to `~/muthu/deemwarworkspace/fdroid/metadata/`.
2. Copy the staged APK to `~/upipay-release-local/fdroid/repo/com.deemwar.locationmcp_1.apk`.
3. Add the cert hash above to `Policy.TRUSTED_CERT_SHA256` in fdroidadmin (`Repo.kt`) and publish a Device Admin version, or Device Admin shows the app but blocks the install.
4. Copy `publish-deviceadmin.sh` to `publish-locationmcp.sh` (build line replaced by `scripts/release.sh`), run it, then `scripts/verify.sh 1 com.deemwar.locationmcp`.
5. On the phone: F-Droid app, repo `https://fdroid.deemwar.com/repo`, refresh, install.

Step 4 deploys to a public site, so it was not run.

**Official F-Droid, separate and not assumed.** Template: `fdroid/fdroiddata-submission.yml`. F-Droid builds from public source
(needs a public repo, an owner decision per deemwar-kernel ch. 27), signs with its own key unless reproducible builds match, and
reviewers can refuse. Our points in favour: no Play Services or trackers, Apache-2.0, no network calls. Open a merge request
on gitlab.com/fdroid/fdroiddata, expect weeks.

## Blockers and decisions (owner)

1. **Cellular reachability.** Today it works over USB/`adb forward` and any network the terminal can reach (WireGuard, Wi-Fi). A
   phone-dials-out relay (so a remote terminal reaches a phone on mobile data without a VPN) is not built; it needs a relay
   endpoint decision (dmcp/MCP Store or app-relay style).
2. **Real-phone test.** `emulator` is simulated. Run `scripts/e2e_mcp.py e8fe7c809665 <apk> --device` with the owner's go-ahead and
   the screen unlocked (it taps the app's own buttons and clears the app's data). Needs the Intune work profile not to block the install.
3. **applicationId.** `com.deemwar.locationmcp` is permanent once published. The aos brand is personal, the F-Droid repo is deemwar's: confirm.
4. **Publish** to fdroid.deemwar.com and the Device Admin cert pin: approve.
5. **Approximate mode** needs a network location provider on the phone (Google or microG).
6. **No QR yet**: the pairing code is typed. The code, token and port are the whole pairing; a QR is a later nicety.
