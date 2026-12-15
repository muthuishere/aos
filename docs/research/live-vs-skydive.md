# aos live and OpenAI Skydive: capability gap matrix

Source for Skydive: OpenAI, "Meet Skydive", 2026-12-14
(https://openai.com/index/meet-skydive/). Parts of that page came back cut
off when read; those cells say **not read**. Skydive's post gives ratios
only (17x / 26x faster response, ~2 min instead of 11 per OSWorld 2.1 task),
no milliseconds, frame rates or sample sizes. **Nothing here claims parity
or a speed-up against Skydive**: no equivalent measurement exists.

aos v0.22.0 is `main` before this work; "this branch" is `feat/live-session`
(ADR 0008).

| capability | Skydive (announced) | aos v0.22.0 | this branch | next |
|---|---|---|---|---|
| Continuous screen view | live video of the whole desktop, also while acting | PNG stills; LAN MJPEG share for people, temp PNG per frame, no change detection | `live start --observe`: in-memory capture (macOS, Windows), changed rectangles from 32 px tiles, 1-30 fps adaptive, drop counts, timestamps | ScreenCaptureKit on macOS (OS dirty rects, lower memory); DXGI duplication on Windows |
| Sense of time | "understanding of the passage of time" | none | every event has capture / ready / emit times | |
| Accessibility tree | not mentioned | read on demand (AX, UIA, AT-SPI) | `--ax`: polled diff of the focused window (added / removed / changed) | native AX / UIA / AT-SPI notifications |
| Semantic actions | click, type, navigate apps | click, type, keys, accessibility press, focus-free routes | `live act click-text` (accessibility press first), type / key to an app without focus | scroll / drag (pending computer-use branch) |
| Acting while watching | yes | no (one command at a time) | actions queue in the session; the screen is watched while they run; feedback = first changed frame | |
| Async, cancellable actions | change direction mid-task | no | `live act` returns an id; `live cancel`; typing checks between chunks | |
| Control lease | implicit | no | explicit lease token; holder agent / human / paused; lease expiry | |
| Person takes over | "user inputs over agent inputs"; moving the mouse takes control | polite mode waits *before* an action only | the person's mouse or keyboard input cancels the action and queue and moves control to them; resume refused for 2 s. macOS: real hand measured (6.3 ms from the OS event to control moving) | macOS typing takeover with a real hand; Windows real hand |
| Stop | stop button, Escape twice, start shortcut | Ctrl-C on watch commands | `live stop`, `live estop` (kills without cooperation), Escape twice (macOS, Windows), TTL | an on-screen stop button |
| Telling the person's input from the agent's | not stated | idle time only (aos's own input masked for 750 ms) | macOS: event source pid 0 = hardware (measured); Windows: injected flags in low-level hooks; Linux: pointer only | XInput2 device ids on Linux |
| Overlays (highlight, arrow, text) | graphics, circling where to click, on-screen text (details **not read**) | `aos draw`: arrows, rings, boxes, text, bubbles (macOS, Windows); captured by screenshots | unchanged; session notice uses it | `live mark`, excluded from capture (WDA_EXCLUDEFROMCAPTURE, NSWindowSharingNone) |
| Voice / microphone | continuous audio stream, voice commands (details **not read**) | mic only inside ffmpeg recordings; no mic permission check | none yet | `live listen --consent` → PCM to an external command; no bundled model |
| Review gates | pauses before sending messages or deleting files (full list **not read**) | `--yes` on trash empty, app quit-all | unchanged | gate in `live act` for named consequential actions |
| Safety check of each action | real-time safeguard model | no | no (aos has no model) | out of scope; the agent's harness |
| Privacy | screen and mic not saved; flagged transcripts kept | nothing uploaded; screenshots on disk | frames in memory only; `live frame --out` is the only write; notice on screen, and a session refuses to start without one unless `--no-notice` (headless) | |
| Transports | ChatGPT desktop app | CLI, `serve mcp`, SSH socket, WSL | all of them: every `live` command but `watch` is bounded, so it works through MCP | |
| Agents / providers | ChatGPT only | any | any: driven by Claude Code and Codex over MCP | |
| Platforms | macOS (Windows "soon") | macOS, Windows, Linux | macOS (measured), Windows (compiled), Linux X11 (measured, headless) | Wayland, Android |

## Measured (2026-12-15)

| where | capture → observation p50 / p95 | action start → first changed frame p50 / p95 | takeover | CPU | memory |
|---|---|---|---|---|---|
| macOS, monitor 1920x1080 | 30.6 / 47.3 ms | one own move: 15 ms | real hand: control moved 6.3 ms after the OS event; aos's own move ignored (own pid) | ~10% of a core | 310 MB RSS flat |
| Linux, Docker arm64, Xvfb 1280x800 | p50 28-29 / p95 32-39 ms (3 runs) | p50 30-31 / p95 34-39 ms (40/40, 3 runs) | cancelled after 36-44 of 840 chars; lease event 2-29 ms after the pointer move (6 runs, 25 ms poll) | ~4% | 36 MB |

Feedback is the first changed frame of the watched area after an action
starts, not attributed to the action: its floor is one capture (~30 ms).

Events cost 0.7-1.9 KB/s. Windows: compiled and vetted, not run. Reproduce: `test/live/linux/run-docker.sh`,
`go run ./test/live/bench -aos <aos> -n 30 -type x`.
