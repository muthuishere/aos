# Changelog

Releases before v0.11.0 are described in their tag messages (`git show v0.10.0`).

## v0.27.0 - 2027-01-01

- `aos env`: environment variables that stay set, for you or with `--global` for everyone on the machine (needs sudo or an administrator). `set`, `get`, `list`, `remove`, and for PATH `path add`, `path list` (`--all` for the whole PATH in search order), `path remove`, one folder at a time so that PATH cannot be wiped. macOS (terminals and apps), Windows (the registry, no length cut as with `setx`) and Linux. Nothing is left behind after the last `remove`. See docs/adr/0012-persistent-environment-variables.md.
- `aos shell reload`: use changed variables and PATH in a terminal that is already open. On its own it starts a fresh shell in the same window; `eval "$(aos shell reload)"` changes the shell you are in and takes out what was removed (sh, bash, zsh; Git Bash on Windows). PowerShell: open a new tab.
- aos run with `sudo` no longer leaves files owned by root in your home (the agent skill, the activity log).
- Not done for `env`: on macOS a PATH folder is for terminals, not for apps opened from the Dock; fish; on Linux, cron jobs, systemd units and a plain `bash -c`; a restart or new login was not tried on any system, nor Linux desktop apps.

## v0.26.0 - 2026-12-30

- `aos show notice`: a card with up to four buttons that waits and prints the ID of the pressed one, `timeout` or `closed` (exit 3), for a script or agent that has to ask the person at the screen. It takes no focus, follows light and dark mode, and shows `--code` as it is, with hidden characters written out. `--needs-all=<id>` leaves that button out when the text cannot be shown whole and keeps it off for the first second. `--handler=<program> [-- <args>]` starts a program with the answer, where aos was called. macOS and Windows; from WSL it shows on the Windows desktop.
- The same as a Go library without cgo: `github.com/muthuishere/aos/show` (`Ask`, `Open`, `Close`, `On`). See docs/adr/0011-show-notice.md.
- `aos draw bubble`: pressing Esc closes every bubble on screen, on macOS, Windows and Linux (X11). The key is only read, so the app in front gets it too. An Esc that was already down when the bubble opened does not count.
- The agent skill is much smaller: a description of about 700 characters instead of 2,758 (the format allows 1,024, and Claude Code cut the rest off), a short `SKILL.md` that names one guide per task, and no copy of the command list, since `aos <group> --help` has it. A test keeps it small, and `test/skill` checks it with real models.
- The skill has scenarios (`assets/scenarios/index.md`): finished command lines for common jobs, and nine small programs for `aos code run`, among them approve-and-run, fill-form, record-demo, and a script in every browser.
- `aos browser-ext`: one extension folder for every browser and profile, and each goes by a **name** you give it in the popup: `--name=work`. **Changed:** `install` takes no browser or profile, and `--browser`, `--profile` and the `profiles` command are gone (`status` lists the names; `--instance=<id>` still works, with 8 characters or more). `open` no longer starts a closed browser.
- With several browsers connected, `exec` and `listen` find the one that has the `--tab` by themselves. `tabs` lists the tabs of all of them; its JSON has `instance`, `browser` and `name`. Two browsers with a matching tab are still exit 4.
- The browser extension has a popup on its toolbar icon: whether this browser is connected, Connect now, **Connect only when I click**, and its name. The same page opens once when the extension was loaded.
- Without a server the extension looks for it less and less often (3 s up to once a minute), so the browser can free its memory in between. The first `browser-ext` command after a long pause can wait up to a minute; it says so.
- `aos code run --help` shows the usage instead of looking for a file with that name, and the usage names `--input`.
- `aos <group> --help` puts the summary under each command instead of in a far column.
- Not done for `show`: Linux; over SSH; Tamil, Hindi, Arabic and colour emoji come out as `\u{...}`; VoiceOver and Narrator were not tried; from WSL it was tested with a stand-in only.

## v0.25.0 - 2026-12-29

- A Go library: `github.com/muthuishere/aos/events` follows memory, battery, network, screen lock, idle and wake in one process (`Parse`, `Forms`, `Check`, `Watch`), and posts native notifications (`Notify`). No cgo, on macOS, Windows and Linux. The `battery`, `power`, `notify` and idle commands now use it. See docs/adr/0010-public-events-package.md.
- `aos watch memory --below=10GB` (or `--below=15%`) waits until available memory falls below that: exit 0 when it is, 3 on `--timeout`; `--json` for one JSON line. It needs no screen and reads the machine aos runs on (inside WSL that is WSL, over SSH the server).
- `aos notify`: a title or body with emoji is cut to what Windows shows without leaving half a character.
- MIT licence file (the npm package already said MIT).
- Not done: on Windows the notification was not looked at on a real desktop from the library, and the locked screen was never tried; the locked screen on macOS was tested with sample text only, not a really locked screen (`aos watch lock` still reads it through CoreGraphics, the library through `ioreg`); going offline and a real sleep and wake were not tried on macOS or Windows.

## v0.24.0 - 2026-12-20

- `aos browser-ext`: run JavaScript in the pages of the browser you already use (Chrome, Edge, Brave, Vivaldi, Chromium 135+), through an extension that ships inside aos. `install` guides you through loading it once per profile (Developer mode, Load unpacked, Allow user scripts); aos changes no browser setting itself. `tabs`, `open`, `exec` (inline, `--file`, stdin, `--recipe`, `--input`), `listen` / `unlisten` for events from a page, `status`, `profiles`, `recipes`, `uninstall`. Several browsers and profiles at once.
- The local server behind it needs no care: the first command starts it, it answers only to aos and the extension (127.0.0.1, a token both sides prove), and it stops after 300 s without a request or a listener (`browser-ext-idle`). `aos tab` is unchanged. See docs/adr/0009-browser-bridge.md.

## v0.23.0 - 2026-12-20

- Windows: `process kill --port` (and stopping a program by its port) now stops a console program too. Windows refuses a plain stop for those, so aos asks once more with force. WSL paths (`/mnt/c/...`, `/home/...`) handed to aos.exe stay as they are instead of turning into `D:\...` paths. The test suite now passes on macOS, Windows and Linux in the new CI check.
- Tap to talk: `aos listen --tap=<keys>`. Press the shortcut once (no holding) and speak; it stops by itself when you stop (a pause of `--silence`, default 1.5s). If nothing is said within `--timeout` (default 8s) it shows `Heard nothing` and waits for the next press. Press again while it listens to end at once with the words so far; press while the program works to stop it. Same keys and actions as `--hold` (`--type`, `-- <command>`, print, `--json`). The on-screen caption of `--hold` and `--tap` is now an indicator with a drawn icon: a red microphone with `Listening` (with `--tap`: the seconds left to start speaking, counted down), your words as you say them, an amber ring while it works, a green tick with the result. `--indicator=icon|text|off` (`--no-caption` = off). `aos subtitle show --icon=mic|working|done|problem` puts the same icons on any caption. Try it with nothing set up: `aos listen simulate "open slack" --tap -- echo`, and `aos listen simulate "..." --tap` for nobody speaking; scripted keys have a `tap` step. Not done: tried with a real microphone or real keys (only the simulator, on Linux with a virtual display); the icons are still pictures, not animated; on macOS and Windows a caption is removed before the next one is drawn, so the countdown may blink once a second there (on Linux the new one is drawn first, and the two overlap for a moment); with the built-in speech engine the countdown stops at the first recognised word, not at the first sound.
- Built-in speech on Windows: `aos listen --engine=os` (and plain `aos listen` when nothing else is chosen) now uses the speech recognition that ships with Windows (SAPI dictation), called from Go with no PowerShell and no helper program. Nothing to install, no network; the words show while you speak. `--language=en-US` picks the installed recogniser for that language, otherwise the Windows default one is used; `aos listen engines` names the recognisers found. When it cannot start (no recogniser installed, no microphone) aos moves on to Whisper as before. To check it on a Windows machine: build `test/windows/listen`, run `listen.cmd` and speak for 5 seconds; it prints the recognisers, each partial result, the final text, and on failure the name of the call and its error code. Not done: written without a Windows machine, so it was compiled for Windows but never run; this is the older desktop recogniser, not the online voice typing one, so it exists only for some languages (English, German, French, Spanish, Japanese, Chinese) and usually hears less well than Whisper; how long it takes to start at each press of the talk shortcut is not measured; the microphone is always the Windows default one (`--mic` is not used by it).
- Streaming speech for `aos listen`: the words show while you speak, and the final text is as good as the whole recording sent at once. With `--partial` (and always with the talk shortcut `--hold`) the final text is one request over the whole utterance, with the quiet before and after cut away; only an utterance longer than 28 seconds is split, at its longest pause. While you speak, the sound so far is sent again at the `--partial` interval (first after one second of speech, and once at each pause), one request at a time; when you stop after a pause the last of these already is the final text. Sound with almost no speech is never sent, and a model's notes for sound that is not speech (`(upbeat music)`, `[BLANK_AUDIO]`, `♪`) are taken out. Checked against a real Whisper model (tiny.en) on a real 11 second recording played through the simulated microphone: the final text has the same words as the whole file sent at once, and the full text was on screen about a second after the last word. An earlier version cut the sound into pieces of 1.5 to 6 seconds; with the real model that lost words at the cuts (`American. "S NOT" What your country`) and made words up for a quiet tail (`(upbeat`); that is fixed. A 46 second recording (the same speech four times) came back whole in two pieces, 47 requests, none over 27 seconds. `--no-stream` is the old way; `--json` adds a `segment` event when a piece is finished; `AOS_TEST_STT_URL` and `AOS_TEST_STT_WAV` run the real-server test again. Simulator: `...` in the words is a pause, `AOS_SIM_STT_DELAY=150ms` makes the simulated speech to text answer slowly like a real server, and `aos listen sim-server` answers a piece of sound with just that piece's words. Not done: each partial uploads the utterance so far (up to 28 seconds), so a long utterance sends many times its length (46 seconds of speech sent 630 seconds of sound to a local server), which is too much for a paid or slow server unless `--partial` is raised; the wait after letting go mid-sentence is one request over the whole utterance (about half a second for 11 seconds on the tested model, more on a slow one); a small model writes a comma or a capital differently as the quiet at the end changes, and its partials flicker (`Americans.` then `Americans ask not`); only one model, one recording and one voice were tried; an utterance over 28 seconds is cut at its longest pause, which is not always the end of a sentence; one-shot listening without `--partial` does not take the notes out; the pause lengths are fixed, not flags.
- `aos listen` no longer needs you to run a speech server. `--engine=os|whisper|http` (or `AOS_LISTEN_ENGINE`) chooses how speech becomes words; without it aos uses the speech recognition built into the computer where it can, else Whisper if aos has installed it, else a speech server as before (`--base-url` still chooses a server). `aos listen whisper install [--model=tiny.en|base.en|small]` downloads Whisper and a model once (about 150 MB), with progress; after that aos starts it by itself when needed, keeps it loaded between sentences, and stops it after 10 idle minutes (`aos listen whisper status|start|stop|remove`). `aos listen engines` shows what this machine can use. When nothing is usable the command says the one thing to do: `no speech engine: run "aos listen whisper install" (about 150 MB)`. Not done: built-in speech is written for macOS only and was never compiled or run (no Mac here), and it only works when aos already has, or is allowed to ask for, the Speech Recognition and Microphone permissions (a bare `aos` in a terminal usually cannot ask, and then moves on to Whisper); built-in speech on Windows is not built, so Windows uses Whisper; the Whisper download for Windows (the official whisper.cpp 64-bit build) was checked to exist but never run on Windows; on macOS, Whisper needs `brew install whisper-cpp` or build tools, and on Linux it is built on your machine (git, cmake and a C++ compiler, about a minute) because the Whisper project ships no ready program for them; the model download itself could not be tried here against the real site (it was tried against a local stand-in, and a real Whisper server was built, started and called with a test model that knows no words).
- Captions on Linux: `aos subtitle show` now puts the same caption on screen as on macOS and Windows (bottom centre, a new one replaces the last without a gap, `--seconds`, `subtitle stop`), on X11 or XWayland, including the virtual display from `aos headless start`. It is built into aos (no yad or zenity needed) and clicks pass through it. `aos draw` (arrow, box, sign) shows on Linux the same way, and the monitor is found without `xrandr`. So `aos listen simulate` and `aos listen --hold` show Listening, your words, Working and the result on a Linux screen. With no X display it says "captions on Linux need X11 or XWayland". Not done: tried only on Xvfb with no window manager and no compositor (there the caption is a solid dark pill, cut to its rounded shape); the see-through version for desktops with a compositor is written but was never run; native Wayland without XWayland is not supported; one X screen only, no HiDPI scaling; drawings are not animated on Linux and `draw cover` is not built there; a full-screen window that keeps raising itself may cover the caption for up to a second.
- `aos listen simulate` and scripted `AOS_HOLD_SIM` runs are now usable as a check: when the program fails, typing fails, listening fails, or nothing was heard, the command exits 1 and says why. A normal `--hold` session still shows the failure and keeps going. `--json` on `listen simulate` and `listen --hold` prints one event per stage (`listening`, `partial`, `final`, `working`, `result` or `error`, `end`) and keeps the program's own output out of stdout. `--type` on Linux without `xdotool` or a display exits 2 and says what to install. A simulated run leaves its last caption up for a few seconds instead of removing it at once, and says only once that it is a simulation. Not done: typing was not run on Linux here (no `xdotool` on this machine).
- `aos window elements`: list a window's controls (buttons, links, tabs, checkboxes, radios, text fields, menu items) with a short ref each, from the accessibility tree only (the window is not raised, no pixels are read). `--json` gives `{window, app, token, elements[{ref, role, label, value, bounds}]}`; `--all` adds plain text and images.
- `aos window elements --since=<token>`: only what was added, removed or changed since an earlier listing, so a caller can check an action without reading the whole window again. Listings are kept for this in the user cache folder (the newest 24, private to the user).
- `aos mouse click --app=<name> --ref=<ref>`: press a control by its ref, the same way `--find` presses one by its text (accessibility action, no pointer, no focus change). A ref that is no longer in the window is exit 3 and nothing is pressed.
- Voice simulator: try and test `aos listen` with no microphone, no speech server and no keyboard, the same on macOS, Windows and Linux. `aos listen simulate "what time is it" [--type | -- <command>]` runs the whole talk-shortcut flow in one line (the caption steps are also printed, so it shows on a machine with no display). The pieces: `--mic="sim:<words>"` or `AOS_LISTEN_SIM=<words>` is a simulated microphone that says the words (`sim:a | b` one phrase per recording, `sim:<file.wav>` plays a 16-bit WAV file); its words are heard without any server; `AOS_HOLD_SIM="wait 300ms, hold 2s"` presses the `--hold` keys on a script and the command ends with it; `aos listen sim-server` is a stand-in speech server on 127.0.0.1 for other programs and for `--base-url`; `AOS_SIM_SPEED=20` runs it faster. Everything says SIMULATED when it runs. Not done: the simulated sound is tones, not a voice, so a real Whisper server hears nothing in it; `sim-server` does not understand speech (it answers the simulated words, or `--text`); a WAV file that is not 16-bit PCM is refused, not converted; run on Linux only so far, never on a real Mac or Windows machine; `--type` still needs a real desktop (or `xdotool` on a virtual display).
- `aos listen --hold=<keys>`: a talk shortcut. It keeps running; hold the keys (for example Ctrl+Alt), speak, let go. The words are typed where the cursor is (`--type`), handed to a program as its last argument (`-- spot ask`), or printed. A caption on screen shows `Listening…`, your words as they are heard, `Working: …` while the program runs, and then its answer; hold the keys again to stop the program. The keys are only read, never taken from other apps. macOS and Windows. Not done: never run on a real Mac or Windows machine (the loop is tested with a stand-in keyboard, microphone and screen; the macOS key reading could not even be compiled here); the first word can be lost while the recorder starts (about a third of a second); on macOS, reading a non-modifier key may need the Input Monitoring permission; it is not started at login for you.
- `aos listen`: the microphone to text. ffmpeg records (as for `capture video`), and a speech-to-text server that speaks the OpenAI transcription API turns it into words. The default server is one on this machine (`http://127.0.0.1:8178/v1`, a local Whisper server), so nothing leaves it; `--base-url`, `--model`, `--key-env` name another, over https only, and the command prints where the audio goes. `--until=signal|stdin|silence|<duration>`, `--partial=<duration>` for the words so far, `--file` to transcribe a recording, `--json` for events. When nobody spoke nothing is sent.
- Not done: tried on real Mac and Windows apps and microphones (the file path was run for real against a stand-in server; the microphone only as far as ffmpeg, on a machine without one); refs for `key type`; scroll and drag; `watch input`. See docs/adr/0005-hearing-and-control-for-agents.md.

## v0.22.0 - 2026-12-13

Windows: driving Edge or Chrome no longer takes focus. Still accessibility only: no browser flags, extension or debugging port.

- `tab click`, `tab type`, `--enter`, `watch tab --reload` and `key type --app=<browser>` leave the window in front alone. Before, the browser came forward for a moment and keys the person typed went into the web page. aos turns off UI Automation's "focus the element before acting" (`IUIAutomation2::put_AutoSetFocus`), so pressing a button in a classic Windows app no longer brings it forward either.
- `tab open` opens in a window that is already behind others. If there is none (browser not running, all windows minimised), and with `--new-window`, it opens a window below all others. It needs `--focus` only when the browser itself is in front.
- `tab close` presses the tab's own close button: the window is not raised and keeps showing the tab it showed.
- `tab read`, `tab click`, `tab type` and `watch tab` work when other windows cover the browser completely, and use the page of the tab the window shows (Chromium can keep the previous tab's page in the accessibility tree).
- Text typed into a rich editor (chat boxes) arrives as real key presses. Before, the text appeared but the page was not told about it.
- `tab list` and `tab close` no longer read the whole web page to find the browser's tabs. On a long page (a Wikipedia article) they ran out of time, and tabs drawn by the page itself were listed as browser tabs.
- `tab` commands ask again when a browser was too busy to list its tabs, instead of saying the tab does not exist. `tab list` names an app it had to leave out.
- Refused, with the reason: Enter or a rich editor while another window of the same browser is in front, page commands on a minimised window, and opening or closing a tab while a dialog blocks the browser ("Set Google Chrome as your default browser"). `tab list` and `tab close` work on a minimised Chrome window; Edge hides its tabs then, and `tab list` says so.
- `test/windows/edge.cmd [chrome]` checks this live: a step fails if the foreground changes for a moment or a key press is lost.

## v0.21.0 - 2026-11-28

- `aos draw character`: cartoon people for explainer videos and stories, drawn by aos in one original flat style. 25 presets (`--list`) and 21 role templates: casual, customer, developer (programmer), founder, office, lawyer, doctor, nurse, scientist, chef, shopkeeper, teacher, student, police, firefighter, pilot, mechanic, builder, farmer, artist, singer. Looks: `--gender`, `--skin`, `--hair`, `--hair-style`, `--beard`, `--moustache`, `--glasses`, `--outfit`. `--frame=blink|talk`, `--save` for the rigged SVG, and every `draw image` placement flag.
- `aos draw image --show / --hide / --recolor`: drive a rigged SVG's frame groups (opacity-0 groups are cut unless shown) and recolour `<part>-<tone>` groups.
- Skill: references/storytelling.md (cast, placement, talking, a four-beat story). Docs: a Characters and stories page with the cast gallery.

## v0.20.0 - 2026-11-28

- `aos ocr <image|->`: read the text in a PNG, JPEG or GIF file (or stdin) with the OS's own OCR. Text output, or `--json` with lines, boxes, words and confidence. `--lang` and `--fast` on macOS.
- The `ocr` Go package now works inside WSL: a Linux build hands the image to the Windows `aos.exe` (`aos ocr --json`) and returns its result. `Options.NoWSLHop` turns that off; without a usable `aos.exe` the error wraps `ErrUnsupported` and says how to fix it. `Line` and `Word` gained JSON tags. See docs/adr/0004-ocr-command-and-wsl-hop.md.

## v0.19.0 - 2026-11-28

- New public Go package `github.com/muthuishere/aos/ocr`: OCR an image file or `image.Image` with the OS's own engine, no cgo (builds with `CGO_ENABLED=0`). macOS uses Apple Vision through purego, Windows uses WinRT `Windows.Media.Ocr`, Linux returns `ErrUnsupported`. Lines in reading order with pixel boxes, words and confidence (macOS). See docs/adr/0003-public-ocr-package.md.

## v0.18.0 - 2026-11-28

- `aos update`: update aos itself. Downloads the latest release for this OS and CPU (or `--version`), verifies it against `checksums.txt`, swaps the binary and keeps the previous one as `aos.old` / `aos.exe.old`. Works on Windows while `aos.exe` is running; inside WSL it updates the Windows `aos.exe` too. `--check` only reports. Install docs and README now cover update and uninstall.

## v0.17.0 - 2026-11-27

- `aos draw bubble <text>`: a speech bubble with a tail that points at a window, text found in it (`--find`), a point or a rect. It sits on the side with room, or the side you ask for.
- `aos draw image <file | ->`: show a PNG, JPEG, GIF, WebP or SVG anywhere on screen, click-through, sized with `--width` / `--height`, with `--opacity`, placed like `draw text`. SVG is rendered from shapes, paths, gradients and strokes; an SVG with text, filters, masks, patterns or rounded `<rect rx>` is refused with a message instead of being drawn half. Under WSL the path is translated for the Windows host.
- Both are recorded by `capture video` and appear in `capture screenshot` like every drawing.
- Agent skill: speech bubbles and pictures documented, an explainer-video recipe added to `references/recording-a-demo.md`, and trigger words for bubble / callout / annotate / overlay an image.

## v0.16.0 - 2026-11-25

- `aos code` ships its own JavaScript modules, baked into the binary, so an agent imports a tested recipe instead of composing raw operations: `aos:layout` (`tile`, `sideBySide`), `aos:ui` (`openApp`, `waitForText`, `clickThenExpect`), `aos:snapshot` (`snapshot`, `shotEach`). `aos code modules` lists them and `aos code describe aos:layout` shows the exports and docs; the agent skill lists them first. Modules can only call aos operations, so they add no privilege. clicodemode v0.8.0.

## v0.15.2 - 2026-11-23

- `aos code`: clicodemode v0.6.2. Security fix: a symlink inside the module root could make an import read files outside it. New hard limits on string size and array length; `code check` now rejects literal arguments that break an operation's input schema.

## v0.15.1 - 2026-11-23

- `aos code` results are JSON-first: `--json` is added when a command documents it, a call returns the parsed JSON value (or the trimmed stdout text), and a non-zero exit rejects with `<op>: exit N: <stderr tail>` so programs use try/catch. `code run` and `code eval` take `--input JSON` (the program's global `input`). `code check` flags unknown operations written as `ops["x"]`. Skill reference rewritten for this. clicodemode v0.5.2.

## v0.15.0 - 2026-11-22

- `aos code`: opt-in Code Mode. One small JavaScript program calls many aos commands in parallel in a single process, and only the final result comes back. Operations are the `aos batch verbs` names (`window-list`, `capture-screenshot`, `click`, ...), run through the same path as a batch step. System groups (power, system, pkg, service, network) and `do` are not exposed; programs cannot exec or shell out. `aos batch` is unchanged. Backed by github.com/muthuishere/clicodemode v0.4.0.

## v0.14.0 - 2026-11-14

New: hide private things on screen before an agent screenshots, records or shares it.

### Covers (#118, macOS)

- `aos draw cover` blacks out a rect, a window, part of a window (`--rect` in
  points or `N%`) or text found in it (`--find`). Any colour, text that
  shrinks to fit, border, presets (`private`, `redacted`, `brb`, or your own
  under `presets` in the draw config). A window cover follows the window
  (move, resize, other monitor), hides while it is minimised and leaves out
  windows in front of it. Click-through unless `--block-input`. `--detach
  --id` keeps it up until `draw cover stop` / `draw stop`; `cover update`
  changes colour or text in one frame; `cover list` groups them by window.
- `aos screenshot --cover=x,y,w,h | --cover-app | --cover-find` paints the
  covers into the file's pixels and reads them back; live covers are painted
  in too. Fail closed: if a cover cannot be placed, is a tint (alpha < 1) or
  the capture fails, no file is written (exit 3 for not found, else 1).
- Windows and Linux: `draw cover` reports not implemented yet.

## v0.13.1 - 2026-11-09

Fix: aos could bring Chrome to the front and change the tab you were looking at.

- `tab read`, `tab type`, `tab click` and `watch tab` no longer switch tabs.
  They used to select a background tab first, which in practice made the
  browser come forward. Now a tab its window is not showing is refused (exit 3)
  and the message says to run `aos tab focus` first. Add `--focus` to let that
  one command switch to the tab.
- `tab open` is background by default: no window raise, no app activation, your
  current tab stays selected. `--focus` gives the old behaviour; `--background`
  is still accepted and does nothing extra. On Windows a tab cannot be opened
  in the background, so `tab open` there needs `--focus`.
- Only `tab focus` brings a tab forward. `window text` and `find` already stay
  put unless you pass `--raise`. `tab list` is read-only.

## v0.13.0 - 2026-11-09

aos now waits for things as well as doing them: the `watch` set, plus a
handful of small primitives. Principles: aos is primitives. A watch exits 0
when its condition is met and 3 on timeout; the agent does the alerting and the
next step. A command ships only if it works on macOS and Windows. Watching mail,
Teams, WhatsApp or calendar events is `apl`'s job, not aos's.

### New: `watch` (all exit 0 when met, 3 on `--timeout`)

- **`watch tab`** gains `--reload=<dur>` (reload the page between reads),
  `--gone=<text>` (wait for text to disappear) and `--near=<anchor>` (watch only
  the lines around an anchor) (#103).
- **`watch window --app/--title --match/--gone`** waits for text to appear in,
  or vanish from, a native app window without raising it (#106).
- **`watch url <url>`** polls a URL over plain HTTP and reports when its text
  changes, appears or goes away (#111).
- **`watch network`**: online, offline and Wi-Fi changes, `--until=online|offline` (#113).
- **`watch idle`**: exit once the person has been idle for a while, or is active again (#108).
- **`watch lock`**: lock, unlock, sleep and wake events, `--until=` (#114).
- **`watch process`**: wait for a process to exit or appear (#107).
- **`watch battery`**: wait for a charge level or charging state (#109).
- **`watch display`**: wait for a monitor to be plugged in or removed (#112).
- **`watch device`**: USB volumes, audio and Bluetooth devices connected or removed (#110).
- **`watch camera`, `watch mic`**: is the person in a meeting? (#105)

### New: other commands

- **`disk top`**: the biggest folders and files under a path, tagging caches,
  trash and other known space hogs (#94).
- **`display brightness`** works on any monitor, and **`display of`** says which
  monitor a window is on (#95).
- **`launch --or-focus`** raises the app's open window, else launches it (#98).
- **`network captive-portal`** detects a Wi-Fi login portal (#99).
- **`network wifi-qr`** shows a QR code a phone can scan to join the current
  Wi-Fi; the password is opt-in (#101).
- **`capture qr`** decodes QR codes from an image file, a screen region or a
  monitor (#100).
- **`serve files <dir>`** is a read-only static file server: loopback by
  default, `--lan` adds a token in the path, `--for` stops it after a while (#102).

### Changed

- Every command states its host side under WSL and SSH (`windows-host` or
  `local`) in `commands --json`, and the WSL/SSH page carries the full table (#96).
- The agent skill has `references/extending.md`, a guide for adding commands
  through adapters and plugins (#97).

### Fixed

- `window list` no longer marks any window Focused while the Windows desktop
  itself has focus (#104).

### Docs

- Research and ADR 0002 for aos on Android and iOS (#89).
- README, site and skill brought up to date with all of the above.

### Not shipped, on purpose

Per-app volume (#92) was dropped, and `notify wait` and display rotate/scaling
were skipped: neither macOS nor Windows has a public API for them.

## v0.12.0 - 2026-11-08

The machine-facts release: new commands that read or set things a person
would otherwise open Settings for. `menu` and `shortcuts` are macOS only.

### New

- **System:** `system memory`, `system load`, `system uptime`, `system thermal`
  and battery health in `battery status` (#61, #62, #75).
- **Processes and ports:** `process list --sort --top`, `network ports`,
  `process kill --port` (#63, #66).
- **Power and focus:** `power awake` keeps the machine from sleeping (#64);
  `focus` reads and sets Do Not Disturb (#74).
- **Disks:** `disk list`, `disk usage`, `disk eject` (#65); `trash size` and
  `trash empty`, which asks first unless `--yes` (#72).
- **Display:** `display brightness` (#68); `display modes`, `display mode` and
  `display mirror` (#85).
- **Audio and media:** `audio devices`, `audio output`, `audio input` (#70);
  `media now` and play, pause, toggle, next, prev (#76).
- **Network:** `network wifi on|off|join` (#71); `network public-ip` and `vpn` (#78);
  `network speed`, with ping, jitter and download and upload Mbps against
  Cloudflare on a 5 MB budget (#86).
- **Appearance:** dark mode and night light, get and set (#73).
- **Apps and windows:** `app list` (#69); `app hide-others`, `app quit-all` and
  `window desktop` (#77).
- **Bluetooth:** status, paired devices, connect, on and off (#79).
- **Screen and clipboard:** `color at` and `color pick` read a pixel (#80);
  `capture text` does OCR of a region or a monitor (#82); an opt-in
  `clipboard history` recorder with list, get, restore and clear (#87).
- **Files:** `file recent` from the OS's own recents (#81); `file search`
  through the OS index, with a parallel walk as fallback (#88).
- **Other:** `notify` posts a native desktop notification (#67); `shortcuts`
  lists and runs macOS Shortcuts (#83); `menu list` and `menu run` search and
  run an app's menu bar commands on macOS (#84).

### Changed

- The local folder and ctx-optimize store were renamed from `os-cli` to `aos` (#60).

## v0.11.0 — speech with subtitles, batch scripts

### New

- **`aos say`** speaks text with the machine's own free voices: `say` on
  macOS, SAPI over COM on Windows (the OneCore voices first, then the desktop
  ones). `--voice`, `--rate` (words per minute), `--out=.mp3|.wav|.aiff|.m4a`
  (a file only; mp3/m4a through ffmpeg), `--async`, `--json`. `say voices`,
  `say wait`, `say stop`. Lines queue, so they never talk over each other.
- **Speech and subtitle go together:** `aos say` shows the same text as an
  aos subtitle while it speaks and clears it when it ends (`--no-subtitle`
  for voice only). It takes every `subtitle show` style flag (`--position`,
  `--size`, `--color`, `--app`/`--title`, ...). Long text is captioned a
  sentence or clause at a time (about two lines), each chunk shown while its
  own audio plays. `subtitle show` stays silent; `subtitle show --say` also
  speaks it.
- **Speak while acting:** `aos say "Now I type the note" -- aos key type
  --app=Notepad "hello"` speaks and runs the command together and waits for
  both; the exit code is the command's. The action starts when the voice is
  heard (not while the speech is still rendering), and `key type` next to a
  voice types word by word over the spoken line.
- An unknown `--voice` is an error (exit 2, with did-you-mean) instead of a
  silent fall back to the default voice.
- **`aos batch`** runs many steps from YAML (a file, `-`, or the YAML inline).
  Steps run in order; `parallel:` runs its list together: say steps first,
  the others once the voice is heard, with typing paced to it. Every aos command is
  a verb (`<group>-<command>`), plus `click`, `type`, `key`, `screenshot`,
  `say`, `wait` and `do:`. A top-level `subtitle:` map sets the caption style
  for every `say:` step. The whole script is checked before step 1 (line:col,
  did-you-mean for verbs and flags); `batch --check` validates only,
  `batch verbs` lists every verb; `--json` gives one result per step with
  its start time (`at_ms`). Spec: `docs/batch-spec.md`; examples in
  `docs/examples/`.

### Fixed

- `launch --wait` waits for the window it launched, not any window of the
  app: with another Notepad already open it used to return at once. A file
  opened as a tab of an existing window (Windows 11 Notepad) counts by title.

### Changed (Windows: no PowerShell)

aos no longer starts PowerShell anywhere; Defender had quarantined aos.exe for
launching a hidden PowerShell. Native Win32/COM code replaces it for speech,
audio volume and mute, clipboard read, full-screen screenshots, `system info`,
process list, power, network and fonts.

- `power status` now reports `charging`, `charged`, `not charging` or
  `discharging`.
- On Windows arm64, `audio volume set` lands on the device's nearest volume
  step (Go cannot pass float arguments to system calls on arm64).
- `subtitle show` on Windows has no WinForms fallback: if the native overlay
  fails, the command fails.
- `.ps1` files are no longer run as plugins.
- `install.cmd` is plain cmd (curl.exe, tar.exe, certutil; SHA-256 still
  verified). On WSL, `install.sh` unpacks the Windows build with `tar.exe`.
- Windows live checks (`test/windows/`, `scripts/live-test.cmd`) are Go
  programs with `.cmd` runners.

### Verified on Windows 11 (x64)

Voices (OneCore and SAPI), `say --out` wav/mp3, `say` with subtitle,
`--voice`/`--rate`, an unknown voice failing, `batch` with `parallel`
say + type (words typed through each spoken line, checked on a recording of
the test's own Notepad window), `system info`, `power status`,
`audio volume`/`mute` (read), `process find`, `font list`, `network status`.

### Known gaps

- Not yet run on Windows: clipboard read, full-screen screenshot,
  `audio volume` set on arm64, the rewritten `install.cmd`, and
  `scripts/live-test.cmd`.
