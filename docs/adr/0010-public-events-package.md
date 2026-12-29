# ADR 0010: A public `events` Go package, and `aos watch memory`

- Status: **Accepted** (owner, through Askx, 2026-12-29; issue #163)
- Date: 2026-12-29

## Context

A program that reacts to what happens on a machine had to run one
`aos watch ...` process per condition, about 20 MB each, because the watch
code was under `internal/`. Askx wants many conditions in one process, and
builds with `CGO_ENABLED=0`. Nothing in aos watched memory.

## Decision

1. A public package, `github.com/muthuishere/aos/events`, without cgo:

   ```go
   func Parse(s string) (Condition, error) // "memory below 10GB"
   var Forms []string                      // the conditions Parse takes
   func Check(c Condition) error           // why this machine cannot report it
   func Watch(ctx context.Context, conds []Condition, every time.Duration, fn func(Event))
   type Event struct { Index int; Condition Condition; At time.Time; Detail string }
   func Notify(title, body string, sound bool) error
   ```

   The single readings are public too: `ReadMemory`, `ReadPower`, `Online`,
   `Locked`, `Idle`. The CLI uses the package for power, idle, notifications
   and (except on macOS) the lock, so there is one reader for each.
2. A command, `aos watch memory --below=<size|pct%> [--interval] [--timeout]
   [--json]`, with the exit codes of the other watches.
3. In the library a level fires once and again only after it has recovered; a
   state (network, screen) fires when it changes. The CLI's `--until` and
   `--below` return at once when the condition already holds.

## Platforms and host (required)

1. **macOS:** `vm_stat` and `hw.memsize`, `pmset`, `ioreg` (idle, lock),
   `osascript` (notification). **Windows:** `GlobalMemoryStatusEx`,
   `GetSystemPowerStatus`, `GetLastInputInfo`, WTS session info,
   `Shell_NotifyIcon`; no PowerShell. **Linux:** `/proc/meminfo`,
   `/sys/class/power_supply`, `xprintidle`, `loginctl`, `notify-send` or
   `gdbus`; `Check` says what is missing. The network is a route lookup on
   all three, nothing is sent.
2. **Host side:** the library acts on the machine its process runs on.
   `watch memory` is `local`: what matters is the memory the agent's own
   programs run out of. It needs no screen, unlike the rest of `watch`.
3. **From WSL:** `aos watch memory --below=2GB` reports the memory of the WSL
   machine. For Windows' own memory run `aos.exe watch memory --below=2GB`.

## Consequences

- A public API: changes to it follow semver from this release on.
- Polling: memory, battery and idle time are read at most every 15 seconds,
  because on macOS each reading starts a small system program.
- On macOS the lock is read in two ways: CoreGraphics in `aos watch lock`
  (cgo), the I/O registry in the library.

## Alternatives considered

- **One `aos watch` process per condition:** what there was; the cost grows
  with each condition.
- **`aos watch --json` with many conditions in one process:** still a second
  program to install and keep running next to a Go program.
- **OS notifications instead of polling:** need a run loop or a window on
  macOS and Windows, inside somebody else's process.
