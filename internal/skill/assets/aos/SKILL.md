---
name: aos
description: >
  Drives the computer the person is using, on macOS, Windows and Linux: windows,
  browser and terminal tabs, mouse and keyboard, screenshots, sound, power and
  installed apps. Use when a task happens on the person's screen or depends on the
  state of their machine: arranging windows, clicking or typing in an app without
  taking their focus, reading, pointing at or hiding something on screen, asking
  them to approve with buttons, speaking aloud, showing captions, recording a demo,
  letting them watch from a phone, or waiting until a program ends, a call is over,
  a page changes or the battery is low. Not for writing or testing app code, and not
  for sending mail or chat messages.
---

# aos

One command line for the machine, the same on macOS and Windows, and mostly on
Linux. Run the commands in a shell; there is nothing to start first.

1. Find the task in the table below and read its guide.
2. Check a command you have not used yet with `aos <group> --help` or
   `aos <group> <command> --help`. An unknown flag is an error, so do not guess.
   `aos commands` lists what this machine can run.
3. Run it, and read the exit code.

## Rules

- **Name the window; leave the person's focus alone.** They are usually working
  in another window. `key type --app=X "text"` and `mouse click --app=X --find=Save`
  act on a covered window without moving the pointer. A bare `key type` goes
  wherever they are typing, and `mouse click X Y` takes their pointer. Use
  `--force` and `--focus` only when they asked for that.
- **Ask before you end, delete or change something of theirs:** `process kill`,
  `file delete`, `pkg remove` / `upgrade`, `service remove`, `system restart` /
  `shutdown` / `logout`, and before you record the screen or the microphone.
- **Their answer is theirs.** Never press a button of `show notice` yourself, and name
  the button that means yes in `--needs-all`, so that nobody approves a text they
  cannot see whole.
- **Never put the screen on a public address** without a yes each time;
  `remote share` stays on the local network.
- **aos waits, you act.** `watch` ends when its condition is met; chain the next
  step: `aos watch battery --below=20 && ./save.sh`. Give it a `--timeout`.

## Exit codes

| code | meaning | do |
|---|---|---|
| 0 | it worked, or the condition was met | |
| 1 | it failed, or the answer is no (`battery present` on a desktop) | read the message |
| 2 | not possible here: no screen, or not on this system | on a Linux server: `aos headless start --wm` |
| 3 | not found, or a `watch` or `show notice` ran out of time | retry with a name from the message |
| 4 | several match | pick one from the list, for example with `--id` |
| 5 | it needed the focus or the pointer and the person was busy | use the form with `--app`, or try again later |
| 6 | the person has to do something first | tell them what; do not retry |

## Guides

| task | starts with | read |
|---|---|---|
| place windows, layouts, monitors, brightness, dark mode | `window move Chrome --zone=1A`, `window list` | [windows-and-layout](references/windows-and-layout.md) |
| click, type, screenshot, open an app | `key type`, `mouse click`, `capture screenshot --app=X`, `launch X --or-focus` | [automation](references/automation.md) |
| find a button, read a window or an image | `find --app=X --text=Allow`, `window text X`, `ocr shot.png` | [find](references/find.md) |
| browser and terminal tabs, and the page in one | `tab list --json`, `tab read`, `tab send` | [tabs](references/tabs.md) |
| JavaScript in a page of their own browser | `browser-ext exec`; try `tab` first, this needs a setup by the person | [browser-ext](references/browser-ext.md) |
| point at, label or hide something on screen | `draw --app=X --find=Allow`, `draw bubble`, `draw cover` | [draw](references/draw.md) |
| ask the person with buttons | `show notice "Run this?" --code=CMD --button=no=Block --button=yes="Allow once" --needs-all=yes --timeout=60`; only `yes` means yes | [show](references/show.md) |
| speak, caption, listen | `say "done"`, `subtitle show`, `listen --until=silence` | [speech](references/speech.md) |
| wait for something, or see what aos did | `watch process`, `watch tab`, `watch camera`, `obs audit` | [watch-and-observe](references/watch-and-observe.md) |
| record a demo | `capture video start smart` | [recording-a-demo](references/recording-a-demo.md), flags in [capture-video](references/capture-video.md) |
| cartoon characters that tell a story | `draw character priya` | [storytelling](references/storytelling.md) |
| files, programs, packages, services, clipboard, sound, network, disk, power | `exec capture -- CMD`, `process list`, `disk top`, `audio volume 40` | [system-and-files](references/system-and-files.md) |
| several steps in one call | `batch steps.yaml` | [batch](references/batch.md) |
| several steps with logic between them | `code run prog.js` | [code](references/code.md) |
| screen on a phone, Linux without a screen, MCP | `remote share`, `headless start --wm`, `serve mcp` | [remote-headless-mcp](references/remote-headless-mcp.md) |
| inside WSL, or over SSH | the same commands; they act on the person's screen | [host-wsl-ssh](references/host-wsl-ssh.md) |
| blank screenshots, "permission denied" on a Mac | `doctor`, `permission check` | [permissions](references/permissions.md) |
| add a command of your own | `adapters example --write` | [extending](references/extending.md) |

## Easy to get wrong

- `exec capture` runs a program, not a shell: use `exec shell "a | b"` for pipes,
  and put `--` before the program.
- `draw` blocks for its `--duration` (8 s) unless you add `--detach`; then
  `draw stop` removes it.
- `watch`, `remote share`, `serve` and `show notice` block, so they are not MCP tools.
- `launch` passes flags it does not know on to the app.
- If `window-ctl-skill` is installed too, use aos instead.
