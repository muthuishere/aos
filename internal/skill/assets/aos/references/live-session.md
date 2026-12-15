# Live sessions (`aos live`)

An opt-in session that watches the screen continuously, runs actions you can
cancel, and hands control to the person the moment they use the mouse or
keyboard. Design: `docs/adr/0008-live-session.md`.

Use it instead of a screenshot → decide → click loop when you need to see
what happens *while* you act, or when the person may want to step in.

## Rules

- **Ask the person first.** `live start --observe` watches their screen; an
  on-screen notice shows the whole time. Never start it without their OK.
- Nothing is uploaded or saved. Frames stay in the session's memory; only
  `live frame --out=<file>` writes one, to the path you name.
- **The person wins.** Their mouse or keyboard input cancels your running
  action and queue and moves control to them (`lease` event, holder
  `human`). New actions exit 5 until you run `live resume` (refused for 2 s
  after their last input). Do not `--force` resume over an active person.
- Escape pressed twice by the person ends the session (macOS, Windows).
- `live estop` ends every session and every aos drawing, even a stuck one.

## Commands

| command | use |
|---|---|
| `aos live start --observe [--ax] [--fps=10] [--monitor=N\|--region=x,y,w,h] [--ttl=30m] [--lease-ttl=10m] [--no-lease] [--no-notice]` | start; prints `{id, lease, pid, capture, human_watch, rect, warnings}` |
| `aos live events --since=<next> --wait=2s` | new events since a sequence number (bounded wait; works through `serve mcp`) |
| `aos live watch` | the same as JSON lines until Ctrl-C (CLI only, blocking) |
| `aos live frame --out=f.png [--region=x,y,w,h]` | save the latest frame (or part) to look at it |
| `aos live act click X Y \| move X Y \| type TEXT \| key CHORD \| click-text TEXT --app=A \| wait MS [--app=A] --lease=L [--wait]` | queue an action; `--wait` returns after it ran and the screen changed |
| `aos live cancel [id]` | cancel one action, or the running one and the queue |
| `aos live pause` / `aos live resume --lease=L` | hand control to the person / take it back |
| `aos live status` | holder, fps, counters, latency p50/p95, CPU, memory |
| `aos live stop` | end the session |
| `aos live estop` | emergency stop for everything |

Pass the lease as `--lease` or in `AOS_LIVE_LEASE`.

## Events

Every event has `seq`, `kind`, `t` (Unix ms). Ask again with
`--since=<next>`; `dropped` counts events you were too slow to read.

- `frame`: `capture_ms`, `ready_ms`, `regions` (changed rectangles in screen
  coordinates), `changed` (fraction), `fps`. Nothing is sent while the
  screen is still; the rate falls to `--min-fps` and jumps back on change.
- `ax` (with `--ax`): accessibility diff of the focused window, `added`,
  `removed`, `changed` items with role, text and bounds. Polled (`"source":"poll"`).
- `action`: `id`, `state` queued → running → done / failed / cancelled
  (`reason`: human-input, pause, cancel, expired, stop), `typed` so far.
- `feedback`: the first changed frame after an action ended, `latency_ms`.
- `lease`: `holder` agent / human / paused and `reason`.
- `warning`, `started`, `stopped`.

## A typical loop

```sh
L=$(aos live start --observe --ax | jq -r .lease)
aos live events --wait=2s                      # baseline frame, ax
aos live act click-text "Save" --app=TextEdit --lease=$L --wait
aos live events --since=<next> --wait=2s       # what changed
aos live stop
```

Exit codes: 5 the person has control, 2 bad input or wrong lease, 3 no session.

## Platforms

- macOS: in-memory capture; the person's input is told from synthetic input
  by the event's source process (hardware events carry pid 0).
- Windows: in-memory capture; low-level hooks tell injected input apart.
- Linux (X11): capture through ImageMagick `import` (`"capture":"file"`);
  only pointer movement takes control; no on-screen notice yet, so
  `live start` refuses unless `--no-notice` — use that only on a headless
  machine nobody sits at (CI, Xvfb), never to watch a person unseen.
- From WSL and over SSH it runs on the machine whose screen the person sees.
