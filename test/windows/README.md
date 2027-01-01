# Live Windows checks

Desktop-session checks for aos on a real Windows machine. They are Go programs
(native Win32, no PowerShell anywhere) with a `.cmd` runner each.

Build on any OS (arm64 shown; use amd64 for x64 boxes):

```bash
GOOS=windows GOARCH=arm64 go build -o out/ ./cmd/aos ./test/windows/...
```

Copy `out/*.exe` and `test/windows/*.cmd` to one folder on the Windows box and
run a `.cmd` there:

| runner | checks |
|---|---|
| `focusfree.cmd` | focus-free input into terminals, a Win32 form, Notepad, Calculator, Settings, Explorer, Edge; foreground and pointer never move |
| `edge.cmd [chrome]` | `tab read/type/click/open/close` and `watch tab` on a local page in Edge (or Chrome) with a throwaway profile, partly and completely covered, in front and minimised; also starting the browser and opening windows behind. Runs while real key presses stream into the window in front, and once with nobody typing. A step fails if the foreground changes even for a moment or one key press is lost. Takes over the keyboard and mouse for about four minutes |
| `wt-tabs.cmd [old-tag ...]` | Windows Terminal tabs in the background, Calculator's first press, a Paint drag spike |
| `show.cmd` | the window of the `show` package: opens notices as a caller does, reads their buttons through UI Automation, presses with the real mouse and with Invoke, clicks beside the outline into a window of its own, sends Esc to a window of its own, and checks timeout, arming, idle CPU, two corners of every monitor, and that the front window never changes. Needs only `show.exe`. Starts when nobody has touched the PC for a minute, stops when somebody does; about 30 seconds. Saves `shot-show-*.png` |
| `env.cmd [-global] [-path]` | `aos env`: a throwaway variable in the real user scope is seen by a new program and gone again, with both registry keys identical afterwards. No window. Build `env.exe` from `./test/env` (it runs on macOS and Linux too). `-global` needs an administrator; `-path` changes the real PATH and back, so only on a throwaway machine |
| `hidden-desktop-spike.cmd` | running apps and aos on a hidden secondary desktop |
| `browserext.cmd` | the `aos browser-ext` server: lock, detached start, idle stop, uninstall. No window, no browser, no focus. Build its two extra programs with `GOOS=windows GOARCH=amd64 go test -c -o out/appbridge.test.exe ./internal/appbridge` and `... -o out/browserext.test.exe ./test/browserext`. **Not run yet** |

Each saves `shot-*.png` before/after every step and `shot-*results.json`
next to itself, and closes only what it opened. `testform.exe <title>` is the
classic Win32 window (an EDIT and a ClickMe button) the checks drive.
