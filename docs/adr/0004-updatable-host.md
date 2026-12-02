# ADR 0004: install the APK once, update the Go logic and the React UI without reinstalling

- Status: **Accepted**, built and tested on Android 15, 16 and **17** emulators and against the real update channel. Not tested on a physical phone.
- Date: 2026-12-02. Task: dmcp 681f6541. Branch `feat/android-location-mcp`. Builds on ADR 0003.

## Context

The owner wants to install the app once and then update the Go logic/server and the React UI on their own, not through F-Droid or
package reinstalls. Android 10+ at targetSdk 29+ does not let an app run a native binary it wrote itself, so replacing the Go ELF is
not an option, and the owner ruled out lowering targetSdk, disabling SELinux and rooting.

## Measured (not assumed)

From **inside the app process** (`untrusted_app` SELinux domain, targetSdk 35; a debug-only probe, not `run-as`, which can use a different domain):

| Probe | Android 15 (API 35) | Android 16 (API 36.1) | **Android 17 (API 37.0)** |
|---|---|---|---|
| exec an ELF the APK shipped, from the native library dir | works | works | works |
| exec the same bytes after the app wrote them to its own `filesDir` | **error=13 Permission denied** | **error=13 Permission denied** | **error=13 Permission denied** |
| `System.load` of a shared library the app wrote to `filesDir` (writable, and read-only) | works | works | works |

All three are Google APIs arm64 emulator images (Android 17 is `system-images;android-37.0;google_apis;arm64-v8a`). The probe app targets SDK 35 and ran in the
`untrusted_app` domain (`untrusted_app_34` on Android 17). These are emulators, not a physical Android 17 phone.

The ownshop app documents the same `System.load` result on API 35 and ships its Go engine that way (`docs/android.md` in its worktree).
Other measurements:

| Check | Result |
|---|---|
| Go to WebAssembly (`GOOS=wasip1`, `-buildmode=c-shared`, Go 1.27) | builds, 4.4 MB module |
| wazero (pure Go, **interpreter mode**) running it inside a stable `android/arm64` Go binary | cold load 71 ms and 2 ms per call on the Mac; on a real arm64 phone (Redmi 23076RN4BI, Android 15, shell user in `/data/local/tmp`, nothing installed) **cold load about 510 ms, first call 11 to 20 ms, then about 2 ms per call** |
| The whole `aos` CLI to WebAssembly | **does not build** (platform adapters, `syscall.SysProcAttr`) |

## Options

| Option | Verdict |
|---|---|
| A. Download a new Go ELF and run it from app storage | **Impossible** (error=13, measured). No bypass was tried: not `linker64`, not a lower targetSdk, not SELinux, not root |
| B. Ship Go compiled to **WebAssembly** as data; a stable Go host in the native library dir runs it with wazero | **Chosen for logic.** Nothing downloaded is native code, so it does not depend on an OS loophole |
| C. Download a Go `c-shared` `.so` and `System.load` it (ownshop's way) | Works today on 15 and 16, but it loads downloaded native code with no supported guarantee, Play would refuse it, and one OS release can close it. Not chosen; kept as a fallback if WASM proves too slow for something |
| D. A remote Go service | Right for heavy or secret logic, needs the network. Not built; the logic module can be replaced by a thin proxy later |
| E. JS logic in the WebView | Possible for UI-side logic; the React bundle already covers it |

## Decision

Three layers with different release speeds:

1. **Stable host (the APK).** Kotlin: permissions and the native bridge, GPS on demand, the opt-in location stream, the paired MCP endpoint,
   the updater, and a WebView. Native binaries it carries: `libaos.so` (the AOS CLI, 124 tools) and `liblogichost.so` (the WASM host,
   own Go module under `android/locationmcp/logichost/`, so the aos CLI is untouched). **These change only with an APK update.**
2. **Logic module (signed WebAssembly).** Go source in `logic/locationkit/`. It may import only: `location`, `log`, `now_ms`. No files, no
   sockets (nothing mounted, no network host functions), 128 MiB memory cap, 10 s deadline per call. Its tools must be named `logic_*` and
   never shadow a native or AOS tool; they are visible only to a pairing with the new opt-in **`logic`** scope, so an update can never widen an
   existing pairing's reach. The module talks to the host over stdin/stdout pipes (no port, no token).
3. **UI bundle (signed zip: React build).** Served from a virtual https origin by `WebViewAssetLoader` with a CSP of `default-src 'none'; script-src
   'self'; connect-src 'none'`: the page cannot reach any network, only the bridge.

**Bridge.** `addWebMessageListener` restricted to the one origin. Read-only commands answer directly. Everything that grants access or
changes what runs (sharing, pairing scopes, stream start, installing an update, reset) shows a **native** AlertDialog the page cannot draw
or click, and does nothing on Cancel. Location permission is the Android system dialog.

**Updater** (`update/Updater.kt`, pure Kotlin, 26 tests):
- A signed `manifest.json` plus detached `manifest.json.sig` (ECDSA P-256 over the exact bytes). Two public keys are pinned (primary and
  backup); debug builds also pin a test key, release builds never do. Private keys: `~/upipay-release-local/locationmcp-updates/` and `sec`.
- A monotonic **sequence**: an older, validly signed manifest is refused (replay). A per-kind **code** that only moves forward.
- Per-file **sha256 and size**, checked before anything is placed. Strict manifest parsing (plain file names, known kinds, size caps).
- UI zips are unzipped zip-slip-safe, capped (500 files, 40 MB) and must contain `index.html` and a `bundle.json` whose code matches.
- **Atomic activation:** stage, move, write intent, health check (a throwaway host process loads and pings the candidate module; a UI bundle
  must exist), then commit by rename of `state.json`. A crash between intent and result is rolled back on next start.
- **Rollback:** failed health check reverts at once and remembers the version as bad (never offered again); a module that will not start or a UI
  that never says `ready` within 10 s reverts one step; the APK's built-in copy is the floor. "Use built-in" does the same on demand.
- **Least privilege:** no MCP tool applies updates; a person confirms natively. The channel URL is compiled in (release: https only,
  `https://downloads.deemwar.com/locationmcp/`); no redirects. Only the people holding the signing keys can make the app run new logic or UI.
- Host API compatibility: `min_host_api` per artifact. A release needing a newer bridge is reported as "APK update needed" and not applied.

**Distribution.** First install: the APK from the Deemwar F-Droid repo (0.3.1; 0.3.0 had the hang flaw above and stays in the repo only for history). After that: the artifact repository
(`downloads.deemwar.com/locationmcp/`, R2 bucket `deemwar-downloads`): immutable `ui-<code>.zip` and `logic-<code>.wasm`, then the
signature and `manifest.json` last, both `no-cache`. APK updates only for native bridge, permission or security changes, a new bundled
binary, or an unavoidable OS change.

## Where does it run? (checklist)

1. **macOS and Windows.** The app runs on Android. The release tooling (`go`, `node`, `zip`, `updsign`, wazero) is cross-platform; the e2e
   scripts use `adb`, the same on macOS and Windows. Linux optional. No aos CLI behaviour changed.
2. **Host side.** `local`: everything runs on the phone; nothing runs under `windows-host`.
3. **From WSL.** The publish and test scripts run unchanged (`adb` must reach the device).

## Limits (read these)

- **Android 17 was tested on an emulator only** (API 37.0 Google APIs, arm64), not on a physical phone: the probe, all 38 update checks and the fresh-install
  convergence run there and pass. I first said no API 37 image existed; that was wrong, my package listing had been cut short. Whether a later release restricts
  any of this is unknown. The WASM route is chosen precisely because it does not rely on executing or loading downloaded native code.
- **The 124 AOS tools are native.** They cannot be updated over the air (the CLI does not compile to WASM); they change with an APK.
- **A module that hangs is cut off, not waited for.** Each call has a 10 s deadline. Passing it closes the wazero instance for good (found in testing: without a fix the
  host kept a dead module and nothing recovered it). The host now builds a fresh instance on the next call; three failed tool calls in a row (a successful *tool call* resets
  the count, a successful `ping` or `tools` does not, because a hanging module still answers those) make the host report the module as failing, and the app rolls it back to the
  previous logic by itself (tested end to end with a module that passes its health check and then hangs). The fix lives in the native host, so it shipped in the APK, 0.3.1.
- **Logic modules are interpreted:** about 0.5 s to start and about 2 ms per call on a mid-range phone. Fine for decisions and formatting,
  wrong for heavy compute.
- **Not tested on a physical phone** or with a real TLS webhook. Emulator GPS is simulated. The release build's update buttons were driven from the native safe-mode screen
  (same `Updates` code); the React update buttons were exercised on debug builds only (Chrome DevTools Protocol is debug-only).
- **Reproducibility:** the published logic code 2 was built from commit `2b1a10b`; later commits added a test-only `hang` mode to the module source, so rebuilding code 2 from HEAD gives different bytes.
  Published codes are immutable; do not republish a code.
- **Keys:** the primary and backup update keys both live in `~/upipay-release-local/locationmcp-updates/` (and `sec`) on one machine, and both public keys are pinned in the APK. Moving the backup
  somewhere else is the owner's call; replacing either public key needs an APK update.
- The logic host and the UI need the `logic` / UI features of a recent System WebView (`WEB_MESSAGE_LISTENER`); without it the app opens the native safe screen.
- **Official F-Droid inclusion is uncertain.** An app that loads signed logic and UI from outside its repository may meet reviewer objections. I could not
  retrieve F-Droid's inclusion policy text to confirm either way; [Anti-Features](https://f-droid.org/en/docs/Anti-Features/) lists nothing about it.
  The self-hosted repository is the path that is in use; official inclusion is not assumed.
- The downloaded bundle and module are **public** files on a public bucket. Signing protects integrity, not secrecy: never put a secret in them.
- A manifest and its signature are two objects: during the few seconds of an upload a phone can see a new manifest with the old signature and refuses it, then succeeds on the next check.
