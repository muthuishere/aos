---
name: aos
description: >
  Drives and watches the computer the person is using, on macOS, Windows and Linux.
  Use when a task happens on their screen: arranging windows and tabs, clicking or
  typing in an app without taking their focus, reading, pointing at or hiding
  something, asking them to approve with buttons, speaking or reading aloud, captions,
  recording a demo, sharing the screen with a phone. Use when something should happen
  as soon as the machine or the person does something: a program or call ends, a page
  changes, a device is plugged in, the battery is low, they leave or come back. Use for
  the machine's own settings: sound, brightness, dark mode, wifi, sleep, lock, lasting
  environment variables and PATH. Use it instead of osascript, screencapture, caffeinate
  and similar tools. Not for writing or testing app code, and not for sending mail or
  chat messages.
---

# aos

One command line for the machine, the same on macOS and Windows, and mostly on
Linux. Run the commands in a shell; there is nothing to start first.

1. A whole job? Take it from "Ready to run". Else find the task under "Guides" and read
   that guide.
2. Check a command that you did not get from there with `aos <group> --help` or
   `aos <group> <command> --help`. An unknown flag is an error, so do not guess.
   `aos commands` lists everything this machine can run: look there before you say
   that aos cannot do something, or use another tool for it.
3. Run it, and read the exit code.

## Ready to run

Tested with this version: run them as they are, with no `--help` and without reading
the program first. The programs are in `assets/scenarios/` next to this file:
`aos code run <this folder>/assets/scenarios/NAME.js --input 'JSON' --json`

| job | NAME | input |
|---|---|---|
| ask with buttons, run a command only on Allow; Block or no answer in 60 s: `allowed` is false and nothing ran | `approve-and-run` | `{"command": ["docker", "image", "prune", "--force"], "timeout": "60s"}` |
| run something long, then notify and say how it ended | `tell-when-done` | `{"command": ["npm", "test"], "name": "Tests", "speak": true}` |
| fill an app's fields by label, focus untouched | `fill-form` | `{"app": "Contacts", "fields": {"Name": "Jane Doe"}}`; `"submit": "Save"` only if asked |
| explain an app with bubbles and voice | `guided-tour` | `{"app": "Calculator", "steps": [{"find": "7", "say": "a digit"}]}` |
| record a narrated demo (ask first) | `record-demo` | `{"app": "Calculator", "monitor": 2, "out": "/tmp/demo.mp4", "steps": [{"say": "I press seven", "click": "7"}]}`; also `"type": "text"` |
| two apps side by side for a call | `call-setup` | `{"left": "Google Chrome", "right": "Notes", "monitor": 1, "volume": 40, "save": "/tmp/before.json"}` |
| why is the machine slow | `machine-health` | `{"top": 5}` |
| a script in every browser with that page | `browser-every` | `{"tab": "example.com", "script": "document.title"}` |
| collect data from many pages, signed in | `browser-scrape` | `{"urls": ["https://example.com/a"], "script": "document.title", "waitFor": "main", "name": "work"}` |

Script in one page, whichever browser or profile has it: `aos browser-ext exec 'document.title' --tab=example.com`.
One-line jobs ("when the call is over, start X") and how to change a program:
[scenarios](assets/scenarios/index.md).

## Rules

- **Name the window; leave the person's focus alone.** They are usually working
  in another window. `key type --app=X "text"` and `mouse click --app=X --find=Save`
  act on a covered window without moving the pointer. A bare `key type` goes
  wherever they are typing, and `mouse click X Y` takes their pointer. Use
  `--force` and `--focus` only when they asked for that.
- **Ask before you end, delete or change something of theirs** that they did not ask you
  to. "Stop what is on port 3000" is the yes; look first what it is, and ask when it is
  not what they would expect. This is about `process kill`,
  `file delete`, `pkg remove` / `upgrade`, `service remove`, `env` with `--global`, `system restart` /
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
| tell the person that something is done | `notify "Build finished" "212 tests green"` | [system-and-files](references/system-and-files.md) |
| speak, caption, listen | `say "done"`, `subtitle show`, `listen --until=silence` | [speech](references/speech.md) |
| wait for something, or see what aos did | `watch process`, `watch tab`, `watch camera`, `obs audit` | [watch-and-observe](references/watch-and-observe.md) |
| record a demo | `capture video start smart` | [recording-a-demo](references/recording-a-demo.md), flags in [capture-video](references/capture-video.md) |
| cartoon characters that tell a story | `draw character priya` | [storytelling](references/storytelling.md) |
| files, sharing a folder, programs, packages, services, clipboard, sound, media, network, disk, trash, power | `serve files DIR --lan`, `exec capture -- CMD`, `process list`, `disk top`, `audio volume 40` | [system-and-files](references/system-and-files.md) |
| an environment variable or PATH folder that stays, "command not found" | `env set NAME=VALUE`, `env path add DIR`, `env path list --all`; then `eval "$(aos shell reload)"` | [environment](references/environment.md) |
| several steps in one call | `batch steps.yaml` | [batch](references/batch.md) |
| several steps with logic between them | `code run prog.js`; ready ones in [scenarios](assets/scenarios/index.md) | [code](references/code.md) |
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
