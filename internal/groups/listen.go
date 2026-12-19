package groups

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/muthuishere/aos/internal/cli"
)

// aos listen: the microphone to text (ADR 0005 §1).
//
// The microphone is read through ffmpeg, which aos already uses for
// `capture video`, so there is no new native code and it works the same on
// macOS, Windows and Linux. The audio goes to a speech-to-text server that
// speaks the OpenAI transcription API. The default is one on this machine
// (a local Whisper server); any other server is the person's choice and the
// command says where the audio goes.
//
// Everything but starting ffmpeg and the HTTP call is pure and tested on
// every OS.

const (
	listenRate       = 16000 // samples per second, mono, 16-bit: what Whisper expects
	listenDefaultURL = "http://127.0.0.1:8178/v1"
	listenDefaultMax = 120 * time.Second
	tapSilence       = 1500 * time.Millisecond // --tap: this long a pause after speech ends the listening
	tapTimeout       = 8 * time.Second         // --tap: nothing said for this long ends it too
)

func init() {
	register(func(r *cli.Registry) {
		r.Describe("listen", "Hear the microphone and print what was said")
		r.Add(&cli.Command{
			Group: "listen", Name: "",
			Summary: "Listen to the microphone and print the words (speech to text)",
			Args: "[--engine=os|whisper|http] [--until=signal|stdin|silence|<duration>] [--max=<duration>] [--partial=<duration>] [--no-stream] [--mic=<name>|sim:<words or file.wav>] [--language=<code>] " +
				"[--base-url=<url>] [--model=<name>] [--key-env=<VAR>] [--file=<audio file>] [--json] | --hold=<keys> | --tap=<keys> [--silence=<duration>] [--timeout=<duration>] [--type] [--indicator=icon|text|off] [-- <command...>]",
			Examples: []string{
				"aos listen --until=silence                 # speak; it stops when you stop",
				"aos listen                                 # until Ctrl+C (push to talk: the caller ends it)",
				"aos listen --until=stdin --json            # ends when stdin closes; one JSON event per line",
				"aos listen --until=10s --partial=1500ms    # words so far every 1.5 s (the first after half a second of speech), then the final text",
				"# With --partial (and with --hold) speech is streamed: it is cut at short pauses, each finished piece is sent once,",
				"# and only the piece still being spoken is sent again. So the words come fast and the wait at the end is one short request.",
				"# --partial can be as low as 300ms. --no-stream: the old way, the whole recording is sent again for every partial.",
				"aos listen --file=memo.wav                 # transcribe a recording instead of the microphone",
				"aos listen --hold=ctrl+alt --type          # a talk shortcut: hold Ctrl+Alt, speak, let go; the words are typed where the cursor is",
				"aos listen --hold=ctrl+alt -- spot ask     # ...or handed to a program as its last argument; its answer shows on screen",
				"aos listen --tap=ctrl+alt -- spot ask      # tap to talk: press Ctrl+Alt once and speak; it stops when you stop",
				"# --tap ends after a pause of --silence (1.5s) once you have spoken, or when nothing is said for --timeout (8s): it shows",
				"# `Heard nothing` and waits for the next press. Press the keys again while it listens to end at once with the words so far.",
				"# --hold and --tap keep running until Ctrl+C. An indicator at the bottom of the screen shows a microphone and Listening",
				"# (with --tap: the seconds left to start speaking), your words as you say them, Working and the result.",
				"# --indicator=text: the words without the drawn icon; --indicator=off (or --no-caption): nothing on screen.",
				"# Press the same keys again to stop the program. Keys: ctrl alt/option shift cmd/win fn, plus at most one of a-z 0-9 space f1-f12.",
				"# The keys are not taken from other apps: modifier keys alone (ctrl+alt, ctrl+win, ctrl+option) are the safe choice.",
				"aos listen --base-url=https://api.openai.com/v1 --model=whisper-1 --key-env=OPENAI_API_KEY",
				"# no --engine: the speech recognition built into the computer, else Whisper run by aos (`aos listen whisper install`), else a speech server; see `aos listen engines`",
				"# speech server (--engine=http): " + listenDefaultURL + " unless --base-url / AOS_LISTEN_URL names another; AOS_LISTEN_MODEL / AOS_LISTEN_KEY_ENV go with it",
				"# the key is read from the environment variable you name, never from a flag",
				"aos listen --mic=\"sim:what time is it\" --until=silence   # no microphone or server needed: a simulated one says the words (see `aos listen simulate`)",
				"# --json events: {\"event\":\"partial|final|end\",\"text\":\"…\"}; nothing is sent when nobody spoke",
				"# streaming adds {\"event\":\"segment\",\"text\":\"…\"} when a piece is finished (the same words are in the next partial and in final)",
			},
			Run: runListen,
		})
	})
}

// listenOpts is one `aos listen` call after flag parsing.
type listenOpts struct {
	Until    string // signal | stdin | silence | duration
	For      time.Duration
	Max      time.Duration
	Partial  time.Duration
	Mic      string
	Language string
	BaseURL  string
	Model    string
	Key      string
	File     string
	JSON     bool
	Hold     holdKeys // --hold: the shortcut to hold while speaking
	Type     bool     // type what was heard where the cursor is
	Caption  bool     // show what is happening on screen (hold mode)
	// --tap: the shortcut is pressed once, not held (Hold has the keys);
	// listening ends by itself.
	Tap       bool
	Timeout   time.Duration // tap: give up when nothing is said for this long
	Silence   time.Duration // a pause this long after speech ends the listening (0: silenceToStop)
	Indicator string        // icon | text | off: what shows on screen in hold and tap mode
	onSpeech  func()        // told once when speech starts (the countdown stops)
	Command   []string      // after `--`: run this with the heard text as its last argument

	Sim      *simMic     // a simulated microphone (--mic=sim:… or AOS_LISTEN_SIM)
	SimLocal bool        // its words are read back in-process: no speech server
	HoldSim  *holdScript // simulated keys for --hold (AOS_HOLD_SIM)
	Echo     bool        // also print each caption on stderr (listen simulate)
	// ExpectNothing: the simulated phrase is only pauses, so hearing nothing is the right result.
	ExpectNothing bool

	Engine string // os | whisper | http; "" picks (listen_engine.go)
	URLSet bool   // the person named a speech server (--base-url, AOS_LISTEN_URL)
	noOS   bool   // the built-in engine could not start in this run

	NoStream bool          // partials re-send the whole recording (the old way), not segments
	SimDelay time.Duration // how long the in-process simulated speech to text takes (AOS_SIM_STT_DELAY)
}

func parseListen(c *cli.Ctx, args []string) (listenOpts, error) {
	valued := []string{"until", "max", "partial", "mic", "language", "base-url", "model", "key-env", "file", "hold", "engine", "tap", "silence", "timeout", "indicator"}
	set, err := parseArgs(args, valued...)
	if err != nil {
		return listenOpts{}, err
	}
	if err := set.Reject(append(valued, "json", "type", "no-caption", "no-stream")...); err != nil {
		return listenOpts{}, err
	}
	if len(set.Rest) > 0 {
		return listenOpts{}, fmt.Errorf("`listen` takes flags only, got %q", set.Rest[0])
	}
	env := func(k, def string) string {
		if c.Env != nil {
			if v := strings.TrimSpace(c.Env(k)); v != "" {
				return v
			}
		}
		return def
	}
	o := listenOpts{Until: strings.ToLower(set.String("until", "signal")), Max: listenDefaultMax, Mic: set.String("mic", ""),
		Language: set.String("language", ""), BaseURL: set.String("base-url", env("AOS_LISTEN_URL", listenDefaultURL)),
		Model: set.String("model", env("AOS_LISTEN_MODEL", "whisper-1")), File: set.String("file", ""), JSON: set.Has("json")}
	if o.Engine, err = parseEngine(strings.ToLower(set.String("engine", env("AOS_LISTEN_ENGINE", "")))); err != nil {
		return o, err
	}
	o.URLSet = set.Has("base-url") || env("AOS_LISTEN_URL", "") != ""
	if o.Engine == "" && o.URLSet {
		o.Engine = engineHTTP // naming a server chooses it
	}
	sim, isSim := strings.CutPrefix(o.Mic, "sim:")
	if !isSim && !set.Has("mic") {
		sim = env("AOS_LISTEN_SIM", "")
		isSim = sim != ""
	}
	if isSim {
		speed, err := simSpeed(c.Env)
		if err != nil {
			return o, err
		}
		if o.Sim, err = parseSimMic(sim, speed); err != nil {
			return o, err
		}
		o.SimLocal = o.Sim.words() && !set.Has("base-url")
		if o.SimDelay, err = simDelay(c.Env); err != nil {
			return o, err
		}
	}
	switch o.Until {
	case "signal", "stdin", "silence":
	default:
		d, err := time.ParseDuration(o.Until)
		if err != nil || d <= 0 {
			return o, fmt.Errorf("--until must be signal, stdin, silence or a duration like 10s, got %q", o.Until)
		}
		o.Until, o.For = "duration", d
	}
	for flag, dst := range map[string]*time.Duration{"max": &o.Max, "partial": &o.Partial, "silence": &o.Silence, "timeout": &o.Timeout} {
		if v := set.String(flag, ""); v != "" {
			d, err := time.ParseDuration(v)
			if err != nil || d <= 0 {
				return o, fmt.Errorf("--%s must be a duration like 30s, got %q", flag, v)
			}
			*dst = d
		}
	}
	if o.Partial > 0 && o.Partial < 300*time.Millisecond {
		return o, errors.New("--partial must be at least 300ms: each one is a request to the speech server")
	}
	o.NoStream = set.Has("no-stream")
	hold, tap := set.String("hold", ""), set.String("tap", "")
	if hold != "" && tap != "" {
		return o, errors.New("choose one: --hold=<keys> (speak while the keys are held) or --tap=<keys> (press once, it stops when you stop)")
	}
	if set.Has("timeout") && tap == "" {
		return o, errors.New("--timeout goes with --tap=<keys>: how long it waits for you to start speaking")
	}
	if set.Has("silence") && tap == "" && o.Until != "silence" {
		return o, errors.New("--silence goes with --tap=<keys> or --until=silence: the pause that ends the listening")
	}
	if o.Silence > 0 && o.Silence < 300*time.Millisecond {
		return o, errors.New("--silence must be at least 300ms, or the gaps between words end the listening")
	}
	if v := firstNonEmpty(hold, tap); v != "" {
		flag := "--hold"
		if o.Tap = tap != ""; o.Tap {
			flag = "--tap"
		}
		if o.Hold, err = parseHoldKeys(v, c.GOOS); err != nil {
			if o.Tap {
				err = errors.New(strings.Replace(err.Error(), "--hold", "--tap", 1))
			}
			return o, err
		}
		if o.File != "" || set.Has("until") {
			return o, errors.New(flag + " listens on the shortcut; it does not go with --until or --file")
		}
		o.Until = "signal"
		if o.Tap { // it ends by itself: a pause after speech, or nothing said in time
			o.Until = "silence"
			if o.Silence == 0 {
				o.Silence = tapSilence
			}
			if o.Timeout == 0 {
				o.Timeout = tapTimeout
			}
			if o.Sim != nil {
				o.Sim.Endless = true // a microphone never runs out: quiet follows the words
			}
		}
		o.Indicator = strings.ToLower(set.String("indicator", indicatorIcon))
		switch o.Indicator {
		case indicatorIcon, indicatorText, indicatorOff:
		default:
			return o, fmt.Errorf("--indicator must be icon, text or off, got %q", o.Indicator)
		}
		if set.Has("no-caption") {
			if set.Has("indicator") && o.Indicator != indicatorOff {
				return o, errors.New("--no-caption is --indicator=off; give one of them")
			}
			o.Indicator = indicatorOff
		}
		o.Caption = o.Indicator != indicatorOff
		if v := env("AOS_HOLD_SIM", ""); v != "" {
			speed, err := simSpeed(c.Env)
			if err != nil {
				return o, err
			}
			if o.HoldSim, err = parseHoldScript(v, speed); err != nil {
				return o, err
			}
		}
		if o.Partial == 0 {
			o.Partial = 1500 * time.Millisecond // the words show on screen while you speak
		}
	} else if set.Has("type") || set.Has("no-caption") || set.Has("indicator") {
		return o, errors.New("--type, --indicator and --no-caption go with --hold=<keys> or --tap=<keys>")
	}
	o.Type = set.Has("type")
	if err := checkListenURL(o.BaseURL); err != nil {
		return o, err
	}
	if name := set.String("key-env", env("AOS_LISTEN_KEY_ENV", "")); name != "" {
		if !envNameOK(name) {
			return o, errors.New("--key-env takes the NAME of an environment variable (like OPENAI_API_KEY), never the key itself")
		}
		if o.Key = env(name, ""); o.Key == "" {
			return o, &cli.ExitError{Code: 2, Message: "the environment variable " + name + " is empty"}
		}
	}
	return o, nil
}

func envNameOK(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for i, c := range s {
		if !(c == '_' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || i > 0 && c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}

// localHost reports whether a URL's host is this machine.
func localHost(u *url.URL) bool {
	h := u.Hostname()
	return h == "localhost" || h == "127.0.0.1" || h == "::1"
}

// checkListenURL: audio only travels encrypted, or not at all (this machine).
func checkListenURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return fmt.Errorf("--base-url %q is not a URL", raw)
	}
	if u.Scheme == "https" || u.Scheme == "http" && localHost(u) {
		return nil
	}
	return errors.New("--base-url must be https, or http on this machine (127.0.0.1 / localhost)")
}

type listenEvent struct {
	Event    string `json:"event"`
	Text     string `json:"text,omitempty"`
	TimeoutS int    `json:"timeout_s,omitempty"` // listening, countdown: seconds left to start speaking
}

func runListen(c *cli.Ctx, args []string) error {
	var command []string
	if own, cmd, ok := splitDashDash(args); ok {
		args, command = own, cmd
	}
	o, err := parseListen(c, args)
	if err != nil {
		return err
	}
	if len(command) > 0 {
		if o.Hold.empty() {
			return errors.New("a command after `--` goes with --hold=<keys> or --tap=<keys>")
		}
		if o.Type {
			return errors.New("choose one: --type, or a command after `--`")
		}
		o.Command = command
	}
	if !o.Hold.empty() {
		return runListenHold(c, o)
	}
	if u, _ := url.Parse(o.BaseURL); u != nil && !localHost(u) && !o.SimLocal {
		fmt.Fprintf(c.Stderr, "aos listen: the audio is sent to %s\n", u.Host)
	}
	if o.Sim != nil && o.File == "" {
		fmt.Fprintln(c.Stderr, "aos listen: SIMULATED microphone; nothing is recorded.")
	}
	var mu sync.Mutex
	emit := func(e listenEvent) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case o.JSON:
			_ = json.NewEncoder(c.Stdout).Encode(e)
		case e.Event == "final" && e.Text != "":
			c.Println(e.Text)
		}
	}
	say := sayWith(o)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if o.File != "" {
		b, err := os.ReadFile(o.File)
		if err != nil {
			return err
		}
		if _, err := listenEngine(ctx, c, &o); err != nil {
			return err
		}
		text, err := transcribeFile(ctx, http.DefaultClient, o, b, o.File)
		if err != nil {
			return err
		}
		emit(listenEvent{Event: "final", Text: text})
		emit(listenEvent{Event: "end"})
		return nil
	}

	if o.Until == "stdin" {
		go func() { _, _ = io.Copy(io.Discard, c.Stdin); stop() }()
	}
	text, err := recordMic(ctx, c, o, say, emit)
	if err != nil {
		return err
	}
	emit(listenEvent{Event: "final", Text: text})
	emit(listenEvent{Event: "end"})
	return nil
}

// silenceFor is the pause after speech that ends --until=silence.
func (o listenOpts) silenceFor() time.Duration {
	if o.Silence > 0 {
		return o.Silence
	}
	return silenceToStop
}

// recordMic records the microphone until its stop condition (or ctx ends) and
// returns what was said; "" when nobody spoke.
func recordMic(ctx context.Context, c *cli.Ctx, o listenOpts, say func(context.Context, []byte) (string, error), emit func(listenEvent)) (string, error) {
	if eng, err := listenEngine(ctx, c, &o); err != nil {
		return "", err
	} else if eng != nil {
		return eng.Listen(ctx, o, emit) // the built-in engine records and recognises by itself
	} else if o.Engine != engineHTTP && (o.Sim == nil || o.Engine == engineWhisper) {
		say = sayWith(o) // the server was chosen just now
	}
	if o.Sim != nil { // no microphone, no ffmpeg: the sound is made here
		return listenLoop(ctx, o.Sim.reader(ctx), o, say, emit)
	}
	ffmpeg, err := ffmpegPath(c.GOOS)
	if err != nil {
		return "", err
	}
	in, err := micInput(c.GOOS, o.Mic, ffmpeg)
	if err != nil {
		return "", setupExit(err)
	}
	cmd := exec.Command(ffmpeg, listenFFmpegArgs(in)...)
	hideChild(cmd)
	ffIn, err := cmd.StdinPipe()
	if err != nil {
		return "", err
	}
	pcm, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	var ffErr bytes.Buffer
	cmd.Stderr = &ffErr
	if err := cmd.Start(); err != nil {
		return "", err
	}
	// The recording ends when the loop says so: ffmpeg is asked to quit, then stopped.
	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
		case <-done:
		}
		_, _ = io.WriteString(ffIn, "q")
		_ = ffIn.Close()
		time.AfterFunc(800*time.Millisecond, func() { _ = cmd.Process.Kill() })
	}()
	text, lerr := listenLoop(ctx, pcm, o, say, emit)
	close(done)
	_ = cmd.Wait()
	if lerr != nil {
		if msg := lastLine(ffErr.String()); msg != "" && errors.Is(lerr, errNoAudio) {
			return "", &cli.ExitError{Code: 2, Message: "the microphone gave no audio: " + msg}
		}
		return "", lerr
	}
	return text, nil
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// micInput picks the microphone ffmpeg reads on this OS.
func micInput(goos, mic, ffmpeg string) (audioInput, error) {
	var ins []audioInput
	var err error
	switch goos {
	case "darwin":
		_, audio := parseAVFDevices(listAVFDevices(ffmpeg))
		ins, err = darwinAudio(audioMic, mic, audio)
	case "windows":
		_, audio := parseDshowDevices(listDshowDevices(ffmpeg))
		ins, err = windowsAudio(audioMic, mic, audio, false)
	default:
		ins = linuxAudio(audioMic, mic, "")
	}
	if err != nil {
		return audioInput{}, err
	}
	if len(ins) == 0 {
		return audioInput{}, errors.New("no microphone found")
	}
	return ins[0], nil
}

// listenFFmpegArgs records the microphone as raw 16 kHz mono 16-bit samples on stdout.
func listenFFmpegArgs(in audioInput) []string {
	return []string{"-hide_banner", "-loglevel", "error", "-f", in.Format, "-i", in.Input,
		"-ac", "1", "-ar", fmt.Sprint(listenRate), "-f", "s16le", "pipe:1"}
}

var errNoAudio = errors.New("no audio")

// Speech detection: plain loudness over short frames. Simple on purpose; it
// only decides when to stop and whether anything was said at all.
const (
	frameMS         = 30
	speechRMS       = 500.0                   // of 32768; above the hum of a quiet room
	silenceToStop   = 1200 * time.Millisecond // a pause this long ends --until=silence
	minSpeechFrames = 4                       // ~120 ms of sound counts as speech
)

func frameRMS(b []byte) float64 {
	n := len(b) / 2
	if n == 0 {
		return 0
	}
	var sum float64
	for i := 0; i < n; i++ {
		v := float64(int16(binary.LittleEndian.Uint16(b[2*i:])))
		sum += v * v
	}
	return math.Sqrt(sum / float64(n))
}

// listenLoop reads samples until its stop condition, and returns the final
// text. It calls say for partials (when asked) and once at the end, and never
// when nobody spoke.
func listenLoop(ctx context.Context, pcm io.Reader, o listenOpts, say func(context.Context, []byte) (string, error), emit func(listenEvent)) (string, error) {
	if o.Partial > 0 && !o.NoStream {
		return listenStream(ctx, pcm, o, say, emit) // streaming speech: listen_stream.go
	}
	raw := say
	say = func(ctx context.Context, wav []byte) (string, error) {
		text, err := raw(ctx, wav)
		return cleanSpeech(text), err // drop notes such as "[BLANK_AUDIO]" here too
	}
	frame := make([]byte, listenRate*2*frameMS/1000)
	var all []byte
	speech, quiet, heard := 0, 0, false
	maxBytes := int(o.Max.Seconds() * listenRate * 2)
	forBytes := int(o.For.Seconds() * listenRate * 2)
	partialBytes := int(o.Partial.Seconds() * listenRate * 2)
	nextPartial := partialBytes
	var partialBusy sync.WaitGroup
	busy := false
	var mu sync.Mutex

	type chunk struct {
		n   int
		err error
	}
	reads := make(chan chunk)
	quit := make(chan struct{})
	defer close(quit)
	next := make(chan struct{}, 1) // the reader fills frame again only after the loop has used it
	go func() {
		for {
			n, err := io.ReadFull(pcm, frame)
			select {
			case reads <- chunk{n, err}:
			case <-quit:
				return
			}
			if err != nil {
				return
			}
			select {
			case <-next:
			case <-quit:
				return
			}
		}
	}()
loop:
	for {
		var ch chunk
		select {
		case <-ctx.Done():
			break loop
		case ch = <-reads:
		}
		if ch.n > 0 {
			all = append(all, frame[:ch.n]...)
			if frameRMS(frame[:ch.n]) >= speechRMS {
				speech++
				quiet = 0
				if speech >= minSpeechFrames {
					if !heard && o.onSpeech != nil {
						o.onSpeech()
					}
					heard = true
				}
			} else {
				quiet++
			}
		}
		if ch.err != nil {
			break
		}
		next <- struct{}{}
		switch {
		case maxBytes > 0 && len(all) >= maxBytes:
			break loop
		case o.Until == "duration" && len(all) >= forBytes:
			break loop
		case o.Until == "silence" && heard && time.Duration(quiet*frameMS)*time.Millisecond >= o.silenceFor():
			break loop
		}
		if partialBytes > 0 && heard && len(all) >= nextPartial {
			nextPartial = len(all) + partialBytes
			mu.Lock()
			skip := busy // one partial at a time: a slow server never queues requests
			busy = true
			mu.Unlock()
			if !skip {
				snap := wavBytes(append([]byte(nil), all...))
				partialBusy.Add(1)
				go func() {
					defer partialBusy.Done()
					if t, err := say(ctx, snap); err == nil && t != "" {
						emit(listenEvent{Event: "partial", Text: t})
					}
					mu.Lock()
					busy = false
					mu.Unlock()
				}()
			}
		}
	}
	partialBusy.Wait()
	if len(all) == 0 {
		return "", errNoAudio
	}
	if !heard {
		return "", nil // nobody spoke: nothing is sent anywhere
	}
	// The final request must not die with the stop signal that ended the recording.
	fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 60*time.Second)
	defer cancel()
	return say(fctx, wavBytes(all))
}

// wavBytes wraps raw 16 kHz mono 16-bit samples in a WAV header.
func wavBytes(pcm []byte) []byte {
	var b bytes.Buffer
	le := func(v any) { _ = binary.Write(&b, binary.LittleEndian, v) }
	b.WriteString("RIFF")
	le(uint32(36 + len(pcm)))
	b.WriteString("WAVEfmt ")
	le(uint32(16))
	le(uint16(1)) // PCM
	le(uint16(1)) // mono
	le(uint32(listenRate))
	le(uint32(listenRate * 2))
	le(uint16(2))
	le(uint16(16))
	b.WriteString("data")
	le(uint32(len(pcm)))
	b.Write(pcm)
	return b.Bytes()
}

func transcribe(ctx context.Context, hc *http.Client, o listenOpts, wav []byte) (string, error) {
	return transcribeFile(ctx, hc, o, wav, "speech.wav")
}

// transcribeFile posts one audio file to <base-url>/audio/transcriptions and returns its text.
func transcribeFile(ctx context.Context, hc *http.Client, o listenOpts, audio []byte, name string) (string, error) {
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	_ = w.WriteField("model", o.Model)
	_ = w.WriteField("response_format", "json")
	if o.Language != "" && o.Language != "auto" {
		_ = w.WriteField("language", o.Language)
	}
	if p := promptOf(ctx); p != "" {
		_ = w.WriteField("prompt", p) // what was said before this segment: keeps context and casing
	}
	part, err := w.CreateFormFile("file", baseName(name))
	if err != nil {
		return "", err
	}
	_, _ = part.Write(audio)
	_ = w.Close()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(o.BaseURL, "/")+"/audio/transcriptions", &body)
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", w.FormDataContentType())
	if o.Key != "" {
		req.Header.Set("Authorization", "Bearer "+o.Key)
	}
	resp, err := hc.Do(req)
	if err != nil {
		if u, _ := url.Parse(o.BaseURL); u != nil && localHost(u) {
			return "", &cli.ExitError{Code: 2, Message: "no speech server answered at " + o.BaseURL +
				"; start a Whisper server there, or name another with --base-url"}
		}
		return "", fmt.Errorf("speech server: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode/100 != 2 {
		return "", fmt.Errorf("speech server said %s: %s", resp.Status, strings.TrimSpace(string(raw[:min(len(raw), 300)])))
	}
	var out struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &out) != nil {
		return strings.TrimSpace(string(raw)), nil // a server that answers in plain text
	}
	return strings.TrimSpace(out.Text), nil
}

func baseName(p string) string {
	if i := strings.LastIndexAny(p, `/\`); i >= 0 {
		p = p[i+1:]
	}
	if p == "" {
		return "speech.wav"
	}
	return p
}
