# ADR 0005: aos gives agents ears and precise hands; the agent loop stays outside

- Status: **Proposed**. Built so far, tested without a real Mac or Windows machine: §1 `aos listen` in a simpler form than written below (ffmpeg records; one engine, any server with the OpenAI transcription API, default a local one; no helper download, no `--engine=os`), and §2 in part (`window elements` with refs and `--since`, `mouse click --ref`). Also built: `aos listen --hold=<keys>` (a talk shortcut: keys read by polling on macOS and Windows, a caption for each stage, the words typed or handed to a program; `local` on Linux is refused; from WSL it runs on the Windows side like the rest of `listen`). Also built: `aos listen --engine=os|whisper|http` with managed Whisper (`aos listen whisper install`, started on demand, run on Linux) and a built-in macOS engine written but never compiled or run; no built-in engine on Windows yet. The rest is not built.
- Date: 2026-12-19

## Context

Assistants now take a spoken request and operate the desktop (OpenAI Skydive, 2026-12-14; Claude
computer use with voice). Spot (deemwar-spotlight) will do the same on top of aos; its side is in
that repo at `openspec/changes/add-voice-and-control/proposal.md`.

aos 0.22.0 already has most of the hands: `mouse click --find` presses a control by name with no
pointer and no focus change, `key type/press --app` reach a background window, `menu run`, `tab
read/click/type`, `window text --json` (roles and bounds), `window shot`, `ocr`, `say`, `subtitle`,
`draw`, `batch`, `serve mcp --socket`.

What an agent still cannot do with aos:

1. Hear the person. There is no speech-to-text and no microphone capture.
2. Scroll or drag.
3. Refer back to a control. `--find` searches by text on every call, so two "Send" buttons are
   ambiguous and each step re-walks the window.
4. See only what changed after an action. `window text` returns the whole window every time.
5. Know that the person touched the keyboard or mouse, as opposed to aos's own input.
6. Call aos many times a second cheaply. Callers start a process per command.

Constraints: aos stays small and agentless, no PowerShell on Windows, pure Go on Windows and Linux
(`CGO_ENABLED=0`), macOS and Windows both required.

## Decision

aos adds senses and hands. It does not plan, loop, decide permission or remember tasks: the caller
does.

### 1. `aos listen` (new group)

```
aos listen [--engine=whisper|os|http] [--model=<name|path>] [--language=<code>|auto]
           [--mic=<device>] [--until=signal|silence|<duration>] [--json]
aos listen models [list | get <name> | remove <name> | path]
aos listen devices
```

- Prints text as it is heard. `--json` gives one line per event:
  `{"event":"partial|final|end","text":"…","at":…,"lang":"…"}`. Stops on SIGINT / stdin close
  (`--until=signal`, the push-to-talk case), on silence, or after a duration.
- `--engine=whisper` (default): Whisper on the device. It runs in a separate helper executable that
  aos starts once and keeps warm, because linking it would force cgo on Windows and grow every
  install. `aos listen models get` downloads helper and model, verified against published checksums
  the way `aos update` verifies a release. Nothing is downloaded until asked. A custom model is a
  file path.
- `--engine=os`: the system recogniser, no download.
- `--engine=http`: any server with the OpenAI transcription API (`--base-url`, key from a named
  environment variable). Audio leaves the machine only with this engine, and the command says so.
- The microphone is open only while `listen` runs. `watch mic` already reports it to other tools.

### 2. `window elements` and refs

```
aos window elements (<app>|--app|--title|--id|--focused) [--roles=…] [--since=<token>] [--json]
```

- One call returns the window's controls: `ref`, `label`, `role`, `value`, `enabled`, `focused`,
  `bounds`, plus a `token`. `--since=<token>` returns only added, removed and changed controls.
- A `ref` is short and stays valid while the control exists; a stale ref is an error naming the
  control, never a click on something else.
- `mouse click`, `key type`, `key press`, and a new `window set --ref=<r> --value=<v>` (fields,
  checkboxes, pop-ups) accept `--ref`. `--find` stays.
- `window wait --changed [--since=<token>] [--timeout]` returns when the window's controls change,
  so a caller checks an action without polling.

### 3. `mouse scroll`, `mouse drag`

`mouse scroll <dx> <dy>` and `mouse drag <x1> <y1> <x2> <y2>`, both with `--app/--title/--ref`
targeting. With a target they use the accessibility scroll action and leave pointer and focus alone
where the app allows it; otherwise they move the pointer and say so in `--json`.

### 4. `watch input`

Fires when the person uses the keyboard or mouse, with the window it went to. Input sent by aos
itself is not reported. It reports that input happened, never which keys.

### 5. Fast serve

`aos serve` on a local socket is the supported way to call aos repeatedly: one process, catalogue
loaded once, accessibility connections kept. A target is set and tested (a `window elements
--since` call returns in a few milliseconds on an unchanged window).

### 6. Smaller items

- `menu run` and `menu list` on Windows (UI Automation menu bar), or a clear refusal per app.
- `say --json` reports the start and end of each sentence, so a caller can caption and cut off exactly.

## Platforms and host (required)

1. **macOS:** microphone through AVFoundation in the existing cgo adapter; needs Microphone
   permission, added to `permission check/request`. `os` engine: the Speech framework. Elements,
   refs, scroll and set through the AX API already in use. `watch input` through an event tap that
   skips events aos posted.
   **Windows:** microphone through WASAPI over COM with `syscall`, no PowerShell. `os` engine:
   Windows speech recognition over COM. Elements and refs through UI Automation runtime ids; scroll
   and set through the Scroll, Value and Toggle patterns; `watch input` through low-level hooks that
   skip injected events.
   **Linux:** `listen --engine=http` and `whisper` where a microphone exists; elements and
   `watch input` are refused with a reason until an AT-SPI backend exists.
2. **Host side:** `windows-host` for all of it: microphone, windows and input follow the person's
   screen. Under WSL the commands go to `aos.exe`; over SSH to the laptop's forwarded socket. Model
   files live on the host. New `listen` group gets a `hostTable` entry.
3. **From WSL:** `aos listen --json` prints what is said at the Windows machine; `aos window elements
   --focused --json` lists the front Windows window's controls.

## Consequences

- Any agent, not only Spot, can drive a desktop from text with stable handles, and can hear.
- aos gains its first optional download (helper and model, hundreds of MB for larger models). The
  base binary stays small.
- Refs and diffs add state to `serve`; one-shot CLI calls get a ref that is valid only while the
  control lives, with no cache.
- Event taps and hooks need care: Accessibility permission on macOS, and antivirus attention on
  Windows (the PowerShell lesson applies).

## Alternatives considered

- **Link Whisper into aos.** Lost: forces cgo on Windows and Linux and adds size for everyone.
- **Speech in Spot only.** Lost: other aos users get nothing, and the microphone code would be
  written twice (Swift and C#).
- **System recogniser only.** Lost as the default: quality and languages differ by OS version;
  kept as `--engine=os`.
- **Put the task loop in aos (`aos do "…"`).** Lost: aos is agentless; model choice, permission and
  memory belong to the caller.
- **Screenshots and coordinates as the main path.** Lost: slower, costlier, and moves the pointer;
  kept as the fallback through `window shot`, `ocr` and coordinate clicks.

## Open questions (owner)

1. Helper: build our own small one, or fetch an existing Whisper server build?
2. Default model size; decide by measuring on a Mac and a mid-range Windows laptop.
3. Is `serve mcp` fast enough as the socket protocol, or does it need a lighter one?
4. Order: `window elements` + refs + scroll first (unblocks control), then `listen`?
