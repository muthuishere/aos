# Speech: `aos say`

Free, built-in voices only (macOS and Windows):

- **macOS** — the system `say` (all installed voices, e.g. Samantha).
- **Windows** — SAPI 5 over COM, called from Go (no PowerShell): the OneCore
  voices first (e.g. Microsoft David, Zira, Mark), then the desktop SAPI ones
  ("... Desktop"). Native Windows only; not under WSL.

## Commands

```bash
aos say "build finished"                              # speak AND show it as a subtitle, return when done
aos say "build finished" --no-subtitle                # speak only
aos say "Hello" --voice=Samantha --rate=190           # voice name (or part), words per minute
aos say "Saving now" --position=top-center --size=L --app=Notepad   # caption style: any subtitle show flag
aos say "Welcome" --out=~/Desktop/welcome.mp3         # file only: .mp3 .wav .aiff .m4a (mp3/m4a via ffmpeg)
aos say voices [--json]                               # Name, Language, Gender, Engine (say|onecore|sapi)
aos say "Now I open Notepad" -- aos key type --app=Notepad "hello"   # speak AND act, wait for both
aos say "..." --then-wait=false -- aos launch calc    # return when the command ends; speech keeps going
aos say "step one" --async                            # return at once, keep talking
aos say wait [--timeout=30]                           # block until every queued line has finished
aos say stop                                          # silence now, drop the queue
aos subtitle show "Saving the report" --say           # a caption that speaks (plain `subtitle show` stays silent)
```

## Speech and subtitle go together

- `say` shows the same text as an aos subtitle while it is heard, and clears
  it when the speech ends. `--no-subtitle` turns that off; a file-only
  `--out` shows nothing.
- **Style:** `say` takes every `subtitle show` style flag (`--position`,
  `--size`, `--color`, `--bg`, `--font`, `--weight`, `--align`, `--max-width`,
  `--margin`, `--offset`, `--app`/`--title` to caption over one window, ...),
  passed through unchanged. The default look is the subtitle default: white
  on a translucent dark pill, bottom-center.
- **Long text** is captioned in chunks: a sentence at a time; a sentence
  longer than about two lines at its clauses; a clause still too long at word
  boundaries. Very short pieces join the caption before them. Each chunk is
  rendered as its own clip, so its caption goes up as its audio starts and is
  replaced when the next chunk starts.
- `subtitle show` stays a silent caption; `subtitle show --say` also speaks it
  (with no second caption).

## Queueing and acting

- Lines **queue**: a second `say` (async or not) waits for the one speaking,
  so lines never talk over each other.
- With `-- <command>`, the exit code is the command's; a speech failure only
  warns on stderr. `aos ...` after `--` runs in the same process (no new
  startup, no shell quoting); anything else runs as a program.
- In `aos batch`, a `say:` step speaks and captions the same way; put it in
  `parallel:` with an action to talk while acting (`references/batch.md`).

## aos listen: the microphone to text

```bash
aos listen --until=silence                 # speak; it stops when you pause for ~1.2 s, then prints the words
aos listen                                 # until Ctrl+C: push to talk, the caller ends it
aos listen --until=stdin --json            # ends when stdin closes; {"event":"partial|final|end","text":"…"} per line
aos listen --until=10s --partial=1500ms    # the words so far every 1.5 s, then the final text
aos listen --file=memo.wav                 # transcribe a recording
aos listen --base-url=https://api.openai.com/v1 --model=whisper-1 --key-env=OPENAI_API_KEY
```

- Recording is ffmpeg's job (the same dependency as `capture video`; `--mic=<name>`
  picks a device from `aos capture video devices`). Turning audio into words is a
  server's job: anything that speaks the OpenAI transcription API
  (`POST <base-url>/audio/transcriptions`).
- Default server: `http://127.0.0.1:8178/v1`, meant for a Whisper server on this
  machine, so nothing leaves it. `AOS_LISTEN_URL`, `AOS_LISTEN_MODEL` and
  `AOS_LISTEN_KEY_ENV` change the defaults. aos does not start or download that
  server; with none running the command exits 2 and says so.
- Another server is allowed over https only (plain http only to this machine),
  and the command prints where the audio is sent. The key is read from the
  environment variable you name; a key is never a flag.
- When nobody spoke, nothing is sent anywhere and the final text is empty.

### Try or test it with nothing set up: the voice simulator

No microphone, no speech server, no keys, the same on macOS, Windows and Linux. Everything it prints says SIMULATED.

```bash
aos listen simulate "what time is it"              # the whole talk-shortcut flow in one line: Listening, the words, done
aos listen simulate "what time is it" -- spot ask  # ...and the words go to a program; --type types them instead
aos listen --mic="sim:open slack" --until=silence  # a simulated microphone says the words; --mic=sim:memo.wav plays a file
AOS_LISTEN_SIM="open slack" aos listen --until=silence   # the same, switched on from outside (a parent program)
AOS_HOLD_SIM="wait 300ms, hold 2s, wait 1s, hold 2s" aos listen --hold=ctrl+alt --mic="sim:first | second" -- echo
aos listen sim-server --port=8178                  # a stand-in speech server (OpenAI transcription API) on 127.0.0.1
```

- Words from the simulated microphone are turned back into text in-process; no server is contacted unless `--base-url` is given. Let go early (a short `hold`) and only the words said so far are heard, as with a real voice.
- `sim:a | b` says one phrase per recording. `AOS_HOLD_SIM` scripts the `--hold` keys with `hold <duration>` and `wait <duration>`; the command ends when the script does.
- `AOS_SIM_SPEED=20` runs the simulation 20 times faster (tests).
- `aos listen sim-server` answers sound from the simulated microphone with its words, and any other sound with `--text` (it does not understand speech). It prints its URL on stdout; `--port=0` picks a free port.
- `listen simulate` prints each caption on stderr too, so the flow shows on a machine with no display.
- `listen simulate --json`: stdout is one event per line and nothing else: `listening`, `partial`, `final`, `working`, `result` (text = the program's output) or `error`, then `end`. `listen --hold --json` gives the same events (plus `stopped`).
- A simulated or scripted run (`listen simulate`, `AOS_HOLD_SIM`) is a check: if the program exits non-zero, typing fails, listening fails, or (`simulate`) nothing was heard, it exits 1 with the reason on stderr. A normal `--hold` session shows the failure and keeps running.
- `--type` on Linux needs `xdotool` and `DISPLAY`; without them `listen simulate --type` and `listen --hold --type` exit 2 and say what to install.
- Captions (`subtitle show`) work on Linux under X11 or XWayland, also on `aos headless start` (`DISPLAY=:99`), so the stages can be screenshotted there. With no X display the caption is skipped and the run goes on.

### A talk shortcut: `aos listen --hold=<keys>`

```bash
aos listen --hold=ctrl+alt --type          # hold Ctrl+Alt, speak, let go: the words are typed where the cursor is
aos listen --hold=ctrl+alt -- spot ask     # ...or handed to a program as its last argument
aos listen --hold=ctrl+win                 # ...or just printed, one line each time (--json: events)
```

- It keeps running until Ctrl+C. The microphone is open only while the keys are held.
- A caption on screen (the `subtitle` overlay) follows along: `Listening…`, the
  words as they are heard, `Working: <words>` while the program runs, then the
  first of its output, `Done`, `Heard nothing` or `Did not work: <reason>`.
  `--no-caption` turns it off.
- Hold the keys again while the program runs to stop it.
- Keys: `ctrl`, `alt`/`option`, `shift`, `cmd`/`win`, `fn` (macOS), plus at most one
  of `a-z`, `0-9`, `space`, `f1`-`f12`. aos only reads whether the keys are down:
  nothing is taken from other apps, so modifier keys alone are the safe choice.
  A tap shorter than ~0.2 s, or the keys as part of a bigger shortcut, records nothing.
- The heard words are one argument, never a shell line. aos does not decide what
  they mean: the program after `--` does.
- macOS and Windows. Not on Linux.
- `--partial` costs one request each time; the minimum is 500ms and a slow
  server never gets a second request while one is running.
- `--max` (default 120s) ends any recording. Exit 2: no ffmpeg, no microphone, no server.

