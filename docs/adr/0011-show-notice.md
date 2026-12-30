# ADR 0011: `aos show`, windows that answer back, and a public `show` package

- Status: **Accepted** for steps 1 to 3 (owner, issue #165, 2026-12-30)
- Date: 2026-12-30

## Context

A program or script needs to ask the person at the screen something and get
the answer: "an agent wants to run this: Chat, Block, Allow once". `aos
notify` posts and forgets. `aos draw` shows pictures that ignore clicks.
Askx is the first caller; it is a Go program built with `CGO_ENABLED=0`.

## Decision

A command group, `aos show`, and a public package,
`github.com/muthuishere/aos/show`. aos shows and reports what was pressed; it
never decides. This ADR covers the first kind, `notice`: a drawn card
with a title, a text, code in a box of its own, and up to four pill buttons. Popups, HTML pages, buttons on the
system's own notifications, `--on`, `--detach`, the queue and `list` /
`close` follow (issue #165).

```go
a, err := show.Ask(ctx, show.Notice{Title: t, Code: c, Buttons: b, NeedsAll: "allow"})
h, err := show.Open(ctx, show.Notice{..., On: func(a show.Answer) { }})
a = h.Close()
```

### One process per window

The window lives in a second copy of the calling program, on macOS and
Windows alike. AppKit only works on a process's main thread, which a library
cannot get; on Windows the copy keeps the caller's DPI setting and a crash
out of the way.

- `Open` starts `os.Executable()` with `AOS_SHOW_CHILD=<version>:<parent pid>`.
  The package's `init` runs on the main thread before `main`; when the
  variable names its real parent it shows the window and exits. `main` never
  runs in the copy. A variable that does not match is ignored.
- The request goes down the copy's stdin as JSON, answers come back on its
  stdout as marked lines, so what other packages print at start-up does no
  harm. Neither is ever on the command line, where other users could read it.
- The copy ends when its stdin closes: a caller that dies takes its window along.

### Exactly one result

The first of a press, Esc, the timeout, `Close` and the end of the context
wins, under one lock in the caller. `On` is called once with it, `Close` and
`Wait` return the same one. A press that loses is dropped.

### `NeedsAll`

For a button that must not be pressed on a half-read text.

- Title, text and code are drawn whole or the button is not there, and the
  notice says why. The card grows up to a limit first.
- Code is shown as it is: spaces and line breaks kept, long words broken, and
  a character that cannot be seen or drawn (control characters, text direction
  marks, missing glyphs) is written out as `\u{202E}`.
- The button is off for the first second on screen.
- No key presses it, and nothing about an open notice can be changed.
- Timeout and Esc are never a yes.

This guards against mistakes and surprise, not against another program of the
same user: that one can move the mouse too.

### Handlers

`--handler FILE` names a program to start with the result, so that a widget can
be a script in any language:

```
aos show notice "Deploy is ready" --button go=Deploy --button later=Later --handler=./deploy.py -- --env staging
./deploy.py --env staging go n-81c2ab04        # what aos starts
```

- Its arguments are everything after `--`, then the answer (a button's ID,
  `timeout` or `closed`) and the notice's ID. The answer comes last so that
  `--handler=python -- deploy.py` works, which Windows needs for scripts. The
  same is in `AOS_ANSWER` and `AOS_ID`, and the whole answer is JSON on stdin.
- It is looked up before the notice is shown.
- It is started directly, not through a shell, so no text can turn into a command.
- It runs where `aos` was called, also when the window shows on another machine.
- `aos` waits for it and passes on its output. Its exit code becomes `aos`'s.

`--on ID=COMMAND` for a different command per button follows in step 4.

### Drawing

`internal/engine` needs cgo on macOS. Its general drawing code (polygons,
text, fonts, colours, shadow) moves to `internal/paint`, without cgo, used by
both. `aos draw` output stays the same to the byte.

## Platforms and host (required)

1. **macOS:** a borderless, non-activating `NSPanel` through purego, with the
   picture as its layer and a real `NSButton` over each pill, so VoiceOver sees
   buttons. No permission needed.
   **Windows:** the picture is a layered, click-through window with per-pixel
   transparency. Over it lies a window of opacity 1/255, cut to the outline,
   with real `BUTTON` controls: they take the click and are what a screen reader
   sees, without writing a UI Automation provider. Per-monitor DPI.
   **Linux:** refused with a reason in this step; X11 follows.
   On both, clicks outside the outline go to what is behind, and focus stays
   where it was.
2. **Host side:** `windows-host`: it is for the person at the screen. `--on`
   (later) runs where the caller is.
3. **From WSL:** `aos show notice "Hello" --button ok=OK` shows on the Windows
   desktop through `aos.exe` and prints the answer. Over SSH the forwarded
   socket refuses blocking commands today; that comes with `--detach`.

## Consequences

- A public API: semver from its release on.
- Package `init` functions of the caller that run before `show`'s run in the
  copy as well, so they should not do real work.
- A caller that replaces its own binary while running starts the new one for
  the next window. The version in the variable catches a different protocol.
- Text is drawn without shaping: Latin, Greek, Cyrillic and the like are fine;
  Tamil, Hindi, Arabic and colour emoji are not yet, and come out as
  `\u{...}`.

## Alternatives considered

- **Round shapes (pebble, moon, cloud) with ball buttons:** the first plan. On
  screen the owner found them bad: the text is cramped and centred, and the
  command is the thing to read.
- **Call the `aos` binary from the library:** the caller would need aos
  installed, at a matching version.
- **Ask the caller to run `show.Main()` first in `main`:** forgetting it would
  start the whole program again, and again.
- **Make the overlays of `aos draw` clickable:** they are cgo, and being
  click-through is what `draw` promises.
- **A UI Automation provider for painted buttons:** several hundred lines of COM
  for what a real control gives.
- **HTML for everything:** about ten times the memory.