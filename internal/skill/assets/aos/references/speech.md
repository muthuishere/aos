# Speech: `aos say`

Contents:

- Commands
- Speech and subtitle go together
- Queueing and acting
- aos listen: the microphone to text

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
aos listen --until=10s --partial=1500ms    # the words so far every 1.5 s (first after ~0.5 s of speech), then the final text
aos listen --file=memo.wav                 # transcribe a recording
aos listen --base-url=https://api.openai.com/v1 --model=whisper-1 --key-env=OPENAI_API_KEY
```

- Recording is ffmpeg's job (the same dependency as `capture video`; `--mic=<name>`
  picks a device from `aos capture video devices`). Turning audio into words is a
  server's job: anything that speaks the OpenAI transcription API
  (`POST <base-url>/audio/transcriptions`).
- Which speech recognition is used (`--engine=os|whisper|http`, or `AOS_LISTEN_ENGINE`;
  `aos listen engines --json` shows what this machine has and the default):
  - `os`: the recognition built into the computer; nothing to install. On macOS
    only when aos already has (or can ask for) the Speech Recognition and
    Microphone permissions. On Windows it is the desktop recogniser (SAPI
    dictation, offline, for the languages Windows has one installed for; written
    but not yet run on a real machine). Not on Linux. `--file` is not for it.
  - `whisper`: Whisper, downloaded and run by aos on this machine.
    `aos listen whisper install [--model=tiny.en|base.en|small]` once (about 150 MB
    for base.en; `--json` prints `{"event":"progress","pct":37,"note":"…"}` lines,
    then `{"event":"done"}` or `{"event":"error","text":"…"}`). aos starts it when
    needed, keeps it loaded, and stops it after 10 idle minutes.
    `aos listen whisper status|start|stop|remove`. On Windows the install is a
    download; on macOS it uses `whisper-server` from `brew install whisper-cpp`,
    and on Linux (or a Mac without it) it builds it, which needs git, cmake and a
    C++ compiler.
  - `http`: a speech server by URL: `--base-url` (which implies it), default
    `http://127.0.0.1:8178/v1`; `AOS_LISTEN_URL`, `AOS_LISTEN_MODEL` and
    `AOS_LISTEN_KEY_ENV` change the defaults.
  - Not given: `os` where available, else `whisper` when installed, else `http`.
    When the first cannot start, the next is used and stderr says which. With
    nothing usable it exits 2: `no speech engine: run "aos listen whisper install" (about 150 MB)`.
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
- `...` between words is a pause of 0.7 s (`"open slack ... and reply to priya"`): streaming speech asks for the words so far at the pause; the utterance stays one piece. `AOS_SIM_STT_DELAY=150ms` makes the simulated speech to text (in-process and `sim-server`) take that long for each answer, like a real server.
- `aos listen sim-server` answers sound from the simulated microphone with its words (for a piece of the sound: the words in that piece), and any other sound with `--text` (it does not understand speech). It prints its URL on stdout; `--port=0` picks a free port.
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
- An indicator at the bottom centre of the screen (the `subtitle` overlay; it never
  takes focus) follows along, each step with its own drawn icon: a red microphone
  and `Listening…`, then the words as they are heard; an amber ring and
  `Working: <words>` while the program runs; a green tick and the first of its
  output or `Done`; an amber `!` for `Heard nothing`, `Stopped` or `Did not work: <reason>`.
  `--indicator=text` shows the words without the icon; `--indicator=off`
  (or `--no-caption`) shows nothing. The icons are drawn, not font glyphs, so they
  look the same on macOS, Windows and Linux. Any caption can carry one:
  `aos subtitle show "Listening" --icon=mic|working|done|problem`.
- Hold the keys again while the program runs to stop it.
- Keys: `ctrl`, `alt`/`option`, `shift`, `cmd`/`win`, `fn` (macOS), plus at most one
  of `a-z`, `0-9`, `space`, `f1`-`f12`. aos only reads whether the keys are down:
  nothing is taken from other apps, so modifier keys alone are the safe choice.
  A tap shorter than ~0.2 s, or the keys as part of a bigger shortcut, records nothing.
- The heard words are one argument, never a shell line. aos does not decide what
  they mean: the program after `--` does.
- macOS and Windows. Not on Linux.

### Tap to talk: `aos listen --tap=<keys>`

```bash
aos listen --tap=ctrl+alt -- spot ask      # press Ctrl+Alt once (no holding) and speak; it stops when you stop
aos listen --tap=ctrl+alt --type --silence=2s --timeout=5s
aos listen simulate "open slack and reply to priya" --tap -- echo   # the whole flow with nothing set up
aos listen simulate "..." --tap --timeout=4s                        # nobody speaks: the countdown runs out
```

- One press and release starts listening. It ends by itself after a pause of
  `--silence` (default 1.5s) once you have spoken, and never runs longer than `--max` (120s).
- If nothing is said within `--timeout` (default 8s) it shows `Heard nothing` and
  goes back to waiting for the next press. The indicator counts this down, once a
  second: `Listening · 8s`, `Listening · 7s`, ... As soon as speech starts the
  countdown goes and the words show.
- Press the keys again while it listens: it ends at once and uses the words so far.
  Press them while the program runs: the program is stopped.
- Same keys, same actions (`--type`, `-- <command>`, print, `--json`) and same
  indicator as `--hold`. `--hold` and `--tap` do not go together.
- `--json` adds `{"event":"listening","timeout_s":8}`, a `countdown` event with
  `timeout_s` for each second that passes before speech, and `timeout` (instead of
  `result`) when nothing was heard.
- Scripted keys: `AOS_HOLD_SIM="wait 300ms, tap, wait 6s"` (`tap` is a quick press and release).
  With `--tap` the simulated microphone goes quiet after its words instead of ending, as a real one does.
  `--mic="sim:..."` (only pauses) is a microphone nobody speaks into.
- `--silence` also sets the pause for `aos listen --until=silence` (default there 1.2s).
- Streaming speech (on with `--partial`, and always with `--hold`): the final text is
  ONE request over the whole utterance (the quiet before and after cut away), so it is
  as good as the whole recording sent at once. Only an utterance longer than 28 s is
  split, at its longest pause; the pieces are joined with a space (what was said before
  goes along as the `prompt` field). Partials are for the eye: after a second of speech
  the sound so far is sent again at the `--partial` interval and once at each pause,
  one request at a time, a late answer dropped. When you stop after a pause, the last
  partial already is the final text: no more waiting. Sound with almost no speech is
  never sent, and a model's notes for sound that is not speech (`(upbeat music)`,
  `[BLANK_AUDIO]`, `♪`) are taken out. Cost: each partial carries the utterance so
  far (at most 28 s), so a long utterance uploads many times its length; raise
  `--partial` for a slow or paid server. `--json` adds `{"event":"segment","text":"…"}`
  when a piece is finished (once, for an utterance under 28 s).
  Checked against a real Whisper model (tiny.en) on a real recording (11 s): the
  streamed final text has the same words as the whole file sent at once.
- `--partial` minimum is 300ms; a slow server never gets a second request while one
  is running. `--no-stream`: the old way (the whole recording is sent again for every
  partial, and once more at the end). Without `--partial` it is one request at the end.
- `--max` (default 120s) ends any recording. Exit 2: no ffmpeg, no microphone, no server.