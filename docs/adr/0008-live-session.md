# ADR 0008: `aos live`: an opt-in session that watches the screen, runs cancellable actions and yields to the person

- Status: **Proposed**
- Date: 2026-12-15

## Context

Agents drive aos today one command at a time: take a screenshot (a PNG file),
decide, run `click` / `type`, take another screenshot. Each step pays a
process start, a full-screen PNG encode and a file round trip, and nothing
watches the screen between steps. OpenAI's Skydive (announced 2026-12-14)
streams the desktop continuously, acts while it watches, lets the person take
over by moving the mouse, and stops on Esc pressed twice. Its post gives only
ratios (17x / 26x faster response, ~2 min instead of 11 per OSWorld task),
no milliseconds, so there is nothing to claim parity against.

What aos already has and this builds on:

- Capture: `engine.Screenshot` / adapter `CaptureRect` (PNG file), and
  `engine.Remote` (MJPEG at up to 30 fps, a token per run, but a temp PNG per
  frame and no change detection).
- Input: `MouseMove`, `MouseClick`, `TypeText`, `PressKey`, focus-free
  `TypeTo` / `PressTo`, `ClickFound` (accessibility press first).
- Accessibility: `AccessibleTexts(window)` (flat list: text, role, bounds) on
  macOS (AX), Windows (UIA) and Linux (AT-SPI). No change notifications.
- People: `userIdle()` (macOS spawns `ioreg` per call, Windows
  `GetLastInputInfo`, Linux `xprintidle`), polite mode (wait before an action
  only), `watch idle`.
- Overlays: `aos draw` (macOS NSPanel, Windows layered window), detached
  draw children with a pid registry and `draw stop`.
- Transports: CLI, `serve mcp` (streamable HTTP; `Blocking` commands are left
  out), the SSH socket (one request, one reply), WSL through `aos.exe`.

Constraints: CLI first, provider neutral, local first, no hidden monitoring,
no capture without explicit consent, nothing uploaded or saved by default,
backwards compatible, no PowerShell.

## Decision

A new group, `live`. A session is a background aos process owned by the
person who started it. All other commands talk to it, so the same surface works
from a terminal, from `serve mcp`, over the SSH socket and from WSL: every
command except `live watch` returns at once or within a bounded wait.

### Commands

| command | does |
|---|---|
| `live start --observe [--ax] [--fps=1..30] [--monitor=N\|--region=x,y,w,h] [--ttl=30m] [--lease-ttl=10m] [--no-lease] [--no-notice]` | Starts a session (explicit opt-in: without `--observe` it refuses). Prints `{id, lease, pid, capture, human_watch}`. Shows an on-screen "aos live: watching this screen" notice for the whole session, and refuses when no notice can be shown unless `--no-notice` (headless machines only; it never hides a notice that works). |
| `live events [--since=N] [--wait=2s] [--max=200]` | Events after sequence N, waiting up to `--wait` for the first one. Returns `{events, next, dropped}`. Bounded, so it works through MCP. |
| `live watch` | The same events as NDJSON until Ctrl-C (`Blocking`, CLI only). |
| `live frame [--region=...] --out=file.png\|.jpg` | Writes the latest frame, or part of it, to a file the caller names. The only way frames reach disk. |
| `live act <click x y \| click-text "label" \| type "text" \| key chord \| move x y \| wait ms> [--lease=L] [--wait]` | Queues an action and returns its id at once (`--wait` waits for it to finish and for the first changed frame after it). |
| `live cancel [action-id]` | Cancels the running action (and the queue with no id). |
| `live pause`, `live resume` | Pause hands control to the person. Resume takes it back (refused while the person is active). |
| `live status` | Lease holder, queue, fps, counters, latency percentiles. |
| `live stop` | Ends the session, removes the indicator, forgets every frame. |
| `live estop` | Emergency stop: kills every live session and every aos drawing without asking them, exits 0 when nothing runs. |

### Events

One JSON object per event, always `{seq, kind, t}` (`t` = Unix ms when the
event was emitted) plus:

- `frame`: `capture_ms` (when capture began), `ready_ms`, `w`, `h`,
  `regions` (changed rectangles in screen points, merged from 32-px tiles),
  `changed` (fraction), `fps` (current target).
- `ax` (with `--ax`): `window`, `added`, `removed`, `changed` items
  (`text, role, bounds`), from a polled diff of `AccessibleTexts` of the
  focused window. It says `"source":"poll"`; native AX / UIA notifications are
  later work.
- `action`: `id`, `state` (`queued`, `running`, `done`, `failed`,
  `cancelled`), `accepted_ms`, `started_ms`, `ended_ms`, `feedback_ms`
  (ready time of the first changed frame that finished after the action
  started: a capture already running can catch the change, and the screen
  can answer before the call that sent the input returns).
- `lease`: `holder` (`agent`, `human`, `paused`), `reason`
  (`human-input`, `pause`, `resume`, `expired`).
- `stopped`: `reason`.

### Observation loop

- Capture into memory (optional adapter method `CaptureImageInto(Rect,
  *image.RGBA)`, reusing two buffers; macOS CoreGraphics, Windows BitBlt;
  an adapter with the computer-use work's `CaptureImage(Rect)` is used too). Where an adapter lacks it (Linux today) the loop falls back to
  `CaptureRect` into a private temp file deleted at once, and `status` says
  `"capture":"file"`.
- Change detection: compare 32x32 tiles row by row (memcmp), compare with the previous frame, merge
  changed tiles into rectangles. A frame with no change emits nothing.
- Adaptive rate: after a change, run at `--fps` (default 10); with no change,
  halve towards 1 fps; an action or human input bumps it back up.
- Backpressure: the loop never waits for readers. Events go into a fixed ring
  (4096); a reader that falls behind gets `dropped` and resumes from the oldest
  kept event. Only the newest few frames are kept, in memory.

### Control lease and the person

- `live start` returns a lease token. Actions need it (unless the session was
  started with `--no-lease` for a single caller). The lease holder is
  `agent`, `human` or `paused`.
- **Human input wins.** A monitor samples about every 50 ms. Input that is not
  aos's own moves the lease to `human`, cancels the running action and the
  queue, and emits a `lease` event. Signals, per platform:
  - macOS: a listen-only event tap that counts only events whose source
    process is 0 (hardware). Measured 2026-12-15: real mouse moves arrive
    with pid 0 and state 1, a move aos posts arrives with aos's pid and
    state 0, so aos's own input never looks like the person.
  - Windows: low-level mouse and keyboard hooks, which flag injected input
    (`LLMHF_INJECTED` / `LLKHF_INJECTED`), so real input is told apart from aos's.
  - Linux: pointer divergence only, with aos's own pointer moves masked for
    300 ms; the person's typing does not take control. Weaker.
  Which signals actually work is measured (see Verification), not assumed.
- Actions are cancellable: typing goes in short chunks and checks for
  cancellation between them; pointer actions check before each step.
- `live resume` takes the lease back only after the person has been idle
  for 2 s (or with `--force`).
- **Emergency stop** never needs the session's help: `live estop` reads the
  session registry and kills each pid (Windows: stop marker, then kill, as
  `draw stop` does), then runs `draw stop`. A session also stops at `--ttl`.
  A global "Esc twice" hotkey is later work.

### Privacy and consent

- Nothing starts without `live start --observe`. While a session runs, an
  indicator is on screen (a detached `draw` child, tagged with the session).
- Frames stay in the session's memory. Nothing is uploaded; nothing is written
  unless the caller runs `live frame --out`. `live stop` drops them.
- The session listens on 127.0.0.1 only, on a random port, with a random token
  kept in a 0600 file in the per-user state directory. Remote use goes through
  the existing authenticated transports (`serve mcp` with its token, the SSH
  socket), not a new listener.
- Consequential actions are not this ADR's gate: `live act` runs input only
  (click, type, key, scroll). Commands that already gate (`trash empty`,
  `app quit-all`) keep their `--yes`.

### Later slices (separate commits, same ADR)

- Overlays for the agent: `live mark` (highlight a region or found element,
  arrow, text, clear) on top of `aos draw`, excluded from capture where the OS
  allows (Windows `SetWindowDisplayAffinity(WDA_EXCLUDEFROMCAPTURE)`, macOS
  `NSWindowSharingNone`, which CoreGraphics capture honours).
- Microphone: `live listen --consent` streams 16 kHz mono PCM only after
  explicit consent, with an indicator, to an external command the person names
  (`--to "<cmd>"`, PCM on its stdin, transcripts or JSON on its stdout as
  events). No model is bundled and no provider is assumed.

## Platforms and host (required)

1. **macOS:** CoreGraphics capture (Screen Recording permission), AX for the
   accessibility diff and press (Accessibility permission), CGEvent input,
   `CGEventSourceSecondsSinceLastEventType` for the person's input, the
   NSPanel overlay for the indicator.
   **Windows:** GDI BitBlt capture, UIA, SendInput / focus-free routes,
   low-level hooks for real vs injected input, layered-window indicator. No
   PowerShell.
   **Linux (X11):** capture through `import` / `scrot` (file fallback, slow),
   AT-SPI, xdotool, pointer-only takeover. No notice overlay yet (aos draw
   has no Linux overlay), so `live start` on Linux refuses unless
   `--no-notice` (meant for headless machines such as CI or Xvfb). Wayland: refused for capture as `aos screenshot` is.
2. **Host side:** `windows-host` (`"live": true`). The session watches the
   screen the person sees. Under WSL it runs in `aos.exe` on Windows; over
   SSH it runs on the person's laptop. `live watch` is `Blocking`, so the
   SSH socket and `serve mcp` refuse it; `live events` covers them.
3. **From WSL:** `aos live start --observe` starts the session in
   `aos.exe`; `aos live events --wait=2s` and `aos live act ...` go through
   `aos.exe` each time; `aos live frame --out=./f.png` gets its path
   translated with `wslpath`, as other screen commands do.

## Verification

Measured on the platforms actually available, from the event timestamps:

- capture to observation: `ready_ms - capture_ms` (p50, p95) per frame;
- action to feedback: `feedback_ms - ended_ms` and `feedback_ms - accepted_ms`;
- bandwidth (event bytes per second), CPU and RSS of the session;
- takeover: time from a real mouse move during a long `type` to the
  `lease` event and the action's `cancelled`;
- a real task driven end to end by two agent harnesses.

Platforms not tested are named in the PR.

## Measured (2026-12-15, commit on feat/live-session)

| where | capture → observation p50 / p95 | action start → first changed frame p50 / p95 | takeover | CPU (one core) | memory |
|---|---|---|---|---|---|
| macOS 26, Apple silicon, monitor 2 at 1920x1080 | 30.6 / 47.3 ms (55 frames) | one own pointer move: 15 ms; typing not run (needs the owner's OK) | the owner's real mouse/keyboard input moved control to the person 6.3 ms after the tap saw it (79 inputs counted in the background session); the session's own move carried its own pid and was ignored | ~10% | 310 MB RSS, flat (51 MB for a 640x480 region) |
| Linux, Docker arm64, Xvfb 1280x800 + xterm, file capture | p50 28-29, p95 32-39 ms (3 runs, ~46 frames each) | p50 30-31, p95 34-39 ms (40/40 typing actions, 3 runs) | a pointer move by xdotool cancelled a typing action after 36-44 of 840 chars; lease event 2-29 ms after the move command over six runs (25 ms poll) | ~4% | 36 MB |

Feedback is unattributed: it is the first changed frame of the whole
watched area that finished after the action started, so a clock or a
blinking cursor can stand in for the app's answer, and its floor is one
capture (about 30 ms here). The agent judges with the frame's `regions`.

Real tasks: two agent harnesses drove a session through `serve mcp` in the
Linux container and made the terminal run a command (file checked): Codex
(`codex exec`, only MCP tools) and Claude Code (`claude -p` with an MCP
config), plus a raw MCP client.
Windows: compiled and vetted only.

## Consequences

- One new long-lived process type, with its own registry and stop path.
- An agent can watch without polling screenshots and can be interrupted.
- The adapter gains an optional in-memory capture interface (shared with the
  pending computer-use work, same name and signature).
- Polled accessibility diffs cost CPU on large windows; `--ax` is off by default.

## Alternatives considered

- **Extend `serve mcp` with streaming (SSE / notifications).** Ties the
  feature to one transport, and `serve.go` is under active change (PR #148).
  The long-poll `live events` works on every transport today.
- **Extend `remote share`.** It is a LAN viewer for people (MJPEG, all
  interfaces). Agents need change regions, timestamps, actions and a lease.
  The capture code is shared instead.
- **Video encoding (H.264) of the stream.** Needs ffmpeg or a codec
  dependency; agents read stills and regions, not video. Possible later.
- **A bundled voice model.** Rejected by the brief: provider-neutral adapter only.
