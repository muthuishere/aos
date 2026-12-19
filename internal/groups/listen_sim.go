package groups

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/muthuishere/aos/internal/cli"
)

// The voice simulator: `aos listen` without a microphone, a speech server or
// a keyboard, the same on every OS. It is how a person tries the talk
// shortcut before setting anything up, and how tests and other programs
// (Spot) check the whole chain.
//
//   - a simulated microphone: --mic=sim:<words> (or AOS_LISTEN_SIM=<words>)
//     makes speech-shaped sound in-process; --mic=sim:<file.wav> plays a file.
//   - simulated speech to text: sound made from words carries the words, so
//     they are read back in-process, or by `aos listen sim-server` over HTTP.
//   - simulated keys: AOS_HOLD_SIM="wait 300ms, hold 2s" presses the --hold
//     shortcut on a script, and the command ends when the script does.
//   - `aos listen simulate "<words>"` is all three in one line.

const (
	simMagic     = "AOSSIM1"
	simLead      = listenRate * 60 / 1000 // quiet after the header, in samples
	simTail      = 1500 * time.Millisecond
	simFallback  = "this is the aos speech simulator"
	simMaxPhrase = 4000 // bytes of text one phrase can carry
)

// simMic is a microphone that is not there.
type simMic struct {
	Phrases []string // spoken in turn, one per recording
	PCM     []byte   // or a file, played as it is
	Speed   float64  // 1 = real time
	Endless bool     // quiet goes on after the sound, as a real microphone's does
	n       atomic.Int32
}

// words reports whether the sound is made from words (so the words can be read back from it).
func (m *simMic) words() bool { return len(m.Phrases) > 0 }

// parseSimMic reads the part after "sim:": words, `a | b` for one phrase per
// recording, or the path of a .wav file.
func parseSimMic(v string, speed float64) (*simMic, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return nil, errors.New("the simulated microphone needs words or a .wav file: --mic=\"sim:what time is it\"")
	}
	m := &simMic{Speed: speed}
	if strings.HasSuffix(strings.ToLower(v), ".wav") {
		b, err := os.ReadFile(v)
		if err != nil {
			return nil, err
		}
		if m.PCM, err = wavToPCM(b); err != nil {
			return nil, fmt.Errorf("%s: %w", v, err)
		}
		return m, nil
	}
	for _, p := range strings.Split(v, "|") {
		if p = strings.Join(strings.Fields(p), " "); p != "" {
			if len(p) > simMaxPhrase {
				return nil, fmt.Errorf("a simulated phrase can be at most %d bytes", simMaxPhrase)
			}
			if simWords(p) == "" {
				if !strings.Contains(v, "|") { // only pauses: nobody speaks
					m.Phrases = append(m.Phrases, p)
				}
				continue
			}
			m.Phrases = append(m.Phrases, p)
		}
	}
	if len(m.Phrases) == 0 {
		return nil, errors.New("the simulated microphone needs words")
	}
	return m, nil
}

// simSpeed reads AOS_SIM_SPEED: how many times faster than real time the simulation runs.
func simSpeed(env func(string) string) (float64, error) {
	if env == nil {
		return 1, nil
	}
	v := strings.TrimSpace(env("AOS_SIM_SPEED"))
	if v == "" {
		return 1, nil
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil || f <= 0 || f > 1000 {
		return 0, fmt.Errorf("AOS_SIM_SPEED must be a number like 1 or 20, got %q", v)
	}
	return f, nil
}

// next is the sound of one recording.
func (m *simMic) next() []byte {
	if !m.words() {
		return m.PCM
	}
	i := int(m.n.Add(1)-1) % len(m.Phrases)
	return simSpeech(m.Phrases[i])
}

// reader plays one recording at the speed a microphone would give it.
func (m *simMic) reader(ctx context.Context) io.Reader {
	return &pacedReader{ctx: ctx, pcm: m.next(), speed: m.Speed, start: time.Now(), endless: m.Endless}
}

type pacedReader struct {
	ctx   context.Context
	pcm   []byte
	pos   int
	speed float64
	start time.Time

	endless bool // after the sound: quiet, until ctx ends
}

func (r *pacedReader) Read(p []byte) (int, error) {
	var n int
	switch {
	case r.pos < len(r.pcm):
		n = copy(p, r.pcm[r.pos:])
	case !r.endless || r.ctx.Err() != nil:
		return 0, io.EOF
	default:
		n = min(len(p), listenRate*2*frameMS/1000)
		clear(p[:n])
	}
	r.pos += n
	due := time.Duration(float64(r.pos) / (listenRate * 2) / r.speed * float64(time.Second))
	if wait := due - time.Since(r.start); wait > 0 {
		select {
		case <-r.ctx.Done():
			return 0, io.EOF
		case <-time.After(wait):
		}
	}
	return n, nil
}

// simTapFor is how long the scripted `tap` keeps the shortcut down.
const simTapFor = 120 * time.Millisecond

// simPause is the token that is a pause, not a word: "open slack ... and reply".
const simPauseFor = 700 * time.Millisecond

func simIsPause(w string) bool { return w == "..." || w == "…" }

// simWords is what a phrase is heard as: its words, without the pauses.
func simWords(phrase string) string {
	var out []string
	for _, w := range strings.Fields(phrase) {
		if !simIsPause(w) {
			out = append(out, w)
		}
	}
	return strings.Join(out, " ")
}

func simWordSamples(w string) int { return listenRate * min(140+45*len([]rune(w)), 600) / 1000 }

// simSpan is one word in the sound: its tone from start to end (in samples),
// with a label (the word itself, far below the loudness of speech) right
// before the tone.
type simSpan struct {
	word       string
	start, end int
}

func simLabelLen(w string) int { return len(simMagic) + 2 + len(w) }

// simLayout places the words of a phrase in time and gives where the speech ends.
func simLayout(phrase string) ([]simSpan, int) {
	var spans []simSpan
	at, prevEnd := simLead, 0
	for _, w := range strings.Fields(phrase) {
		if simIsPause(w) {
			at += listenRate * int(simPauseFor/time.Millisecond) / 1000
			continue
		}
		start := max(at, prevEnd+simLabelLen(w))
		end := start + simWordSamples(w)
		spans = append(spans, simSpan{w, start, end})
		prevEnd, at = end, end+listenRate*90/1000
	}
	return spans, max(prevEnd, simLead)
}

// simSpeechDuration is how long a phrase takes to say, without the quiet after it.
func simSpeechDuration(phrase string) time.Duration {
	_, end := simLayout(phrase)
	return time.Duration(end) * time.Second / listenRate
}

// simSpeech makes the sound of a phrase: a tone burst per word, short gaps
// (`...` is a longer pause), then quiet. Each word carries its own label just
// before its tone, so any piece of the sound (a segment of streaming speech)
// can be read back by a simulated speech server.
func simSpeech(phrase string) []byte {
	spans, end := simLayout(phrase)
	b := make([]byte, 2*(end+int(simTail.Seconds()*listenRate)))
	put := func(i int, v int16) { binary.LittleEndian.PutUint16(b[2*i:], uint16(v)) }
	ramp := listenRate / 100
	for w, sp := range spans {
		at := sp.start - simLabelLen(sp.word)
		for i := 0; i < len(simMagic); i++ {
			put(at+i, int16(simMagic[i]))
		}
		put(at+len(simMagic), int16(len(sp.word)&0xff))
		put(at+len(simMagic)+1, int16(len(sp.word)>>8))
		for i := 0; i < len(sp.word); i++ {
			put(at+len(simMagic)+2+i, int16(sp.word[i]))
		}
		hz := float64(180 + 40*(w%5))
		n := sp.end - sp.start
		for i := 0; i < n; i++ {
			amp := 9000.0
			if edge := min(i, n-1-i); edge < ramp {
				amp *= float64(edge) / float64(ramp)
			}
			put(sp.start+i, int16(amp*math.Sin(2*math.Pi*hz*float64(i)/listenRate)))
		}
	}
	return b
}

// simTranscribe reads the words back from sound made by simSpeech, or from
// any piece of it: every word whose label is there and that was at least half
// said, so partials grow as real ones do and a segment gives just its own
// words. ok is false for sound with no word of the simulated microphone in it.
func simTranscribe(audio []byte) (string, bool) {
	pcm := audio
	if len(audio) >= 12 && string(audio[:4]) == "RIFF" {
		var err error
		if pcm, err = wavToPCM(audio); err != nil {
			return "", false
		}
	}
	at := func(i int) int { return int(int16(binary.LittleEndian.Uint16(pcm[2*i:]))) }
	n := len(pcm) / 2
	var words []string
	found := false
scan:
	for i := 0; i+len(simMagic)+2 <= n; i++ {
		if at(i) != int(simMagic[0]) {
			continue
		}
		for k := 1; k < len(simMagic); k++ {
			if at(i+k) != int(simMagic[k]) {
				continue scan
			}
		}
		lo, hi := at(i+len(simMagic)), at(i+len(simMagic)+1)
		size := lo | hi<<8
		start := i + len(simMagic) + 2 + size
		if lo < 0 || lo > 255 || hi < 0 || hi > 255 || size == 0 || size > simMaxPhrase || start > n {
			continue
		}
		word := make([]byte, size)
		for k := range word {
			v := at(i + len(simMagic) + 2 + k)
			if v < 0 || v > 255 {
				continue scan
			}
			word[k] = byte(v)
		}
		found = true
		if n >= start+simWordSamples(string(word))/2 { // at least half the word was said
			words = append(words, string(word))
		}
		i = start - 1
	}
	return strings.Join(words, " "), found
}

// simDelay reads AOS_SIM_STT_DELAY: how long the simulated speech to text
// takes to answer, to stand in for a real server.
func simDelay(env func(string) string) (time.Duration, error) {
	if env == nil {
		return 0, nil
	}
	v := strings.TrimSpace(env("AOS_SIM_STT_DELAY"))
	if v == "" {
		return 0, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil || d < 0 || d > time.Minute {
		return 0, fmt.Errorf("AOS_SIM_STT_DELAY must be a duration like 150ms, got %q", v)
	}
	return d, nil
}

// simWait waits d, or less when ctx ends.
func simWait(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

// wavToPCM turns a 16-bit PCM WAV file into 16 kHz mono samples.
func wavToPCM(b []byte) ([]byte, error) {
	if len(b) < 12 || string(b[:4]) != "RIFF" || string(b[8:12]) != "WAVE" {
		return nil, errors.New("not a WAV file")
	}
	var channels, rate, bits, format int
	var data []byte
	for p := 12; p+8 <= len(b); {
		id, size := string(b[p:p+4]), int(binary.LittleEndian.Uint32(b[p+4:]))
		p += 8
		if size < 0 || size > len(b)-p {
			size = len(b) - p // a recorder that never wrote the length
		}
		switch id {
		case "fmt ":
			if size < 16 {
				return nil, errors.New("not a WAV file")
			}
			format = int(binary.LittleEndian.Uint16(b[p:]))
			channels = int(binary.LittleEndian.Uint16(b[p+2:]))
			rate = int(binary.LittleEndian.Uint32(b[p+4:]))
			bits = int(binary.LittleEndian.Uint16(b[p+14:]))
		case "data":
			data = b[p : p+size]
		}
		p += size + size&1
	}
	if (format != 1 && format != 0xfffe) || bits != 16 || channels < 1 || rate < 1 {
		return nil, fmt.Errorf("the simulated microphone plays 16-bit PCM WAV files only (this one is format %d, %d-bit); convert it with: ffmpeg -i in.wav -ac 1 -ar 16000 -c:a pcm_s16le out.wav", format, bits)
	}
	if data == nil {
		return nil, errors.New("the WAV file has no audio")
	}
	if channels == 1 && rate == listenRate {
		return data[:len(data)&^1], nil
	}
	frames := len(data) / (2 * channels)
	mono := make([]float64, frames)
	for i := range mono {
		var sum int
		for ch := 0; ch < channels; ch++ {
			sum += int(int16(binary.LittleEndian.Uint16(data[2*(i*channels+ch):])))
		}
		mono[i] = float64(sum) / float64(channels)
	}
	out := make([]byte, 2*(frames*listenRate/rate))
	for i := 0; i < len(out)/2; i++ {
		pos := float64(i) * float64(rate) / listenRate
		j := int(pos)
		v := mono[min(j, frames-1)]
		if j+1 < frames {
			v += (mono[j+1] - v) * (pos - float64(j))
		}
		binary.LittleEndian.PutUint16(out[2*i:], uint16(int16(v)))
	}
	return out, nil
}

// ---- simulated keys ----

// holdScript presses the --hold shortcut on a timetable.
type holdScript struct {
	Text  string
	steps []holdStep
	total time.Duration
	speed float64
	start time.Time
}

type holdStep struct {
	hold bool
	d    time.Duration
	seen bool
}

// parseHoldScript reads "wait 300ms, hold 2s, wait 1s, hold 1s".
func parseHoldScript(v string, speed float64) (*holdScript, error) {
	s := &holdScript{Text: strings.TrimSpace(v), speed: speed}
	for _, part := range strings.Split(v, ",") {
		f := strings.Fields(strings.ToLower(part))
		if len(f) == 0 {
			continue
		}
		bad := fmt.Errorf("AOS_HOLD_SIM: %q is not `hold <duration>`, `wait <duration>` or `tap` (example: \"wait 300ms, hold 2s\", or \"wait 300ms, tap, wait 6s\" with --tap)", strings.TrimSpace(part))
		if len(f) == 1 && f[0] == "tap" { // a quick press and release
			s.steps = append(s.steps, holdStep{hold: true, d: simTapFor})
			s.total += simTapFor
			continue
		}
		if len(f) != 2 || f[0] != "hold" && f[0] != "wait" {
			return nil, bad
		}
		d, err := time.ParseDuration(f[1])
		if err != nil || d <= 0 || d > time.Hour {
			return nil, bad
		}
		s.steps = append(s.steps, holdStep{hold: f[0] == "hold", d: d})
		s.total += d
	}
	if len(s.steps) == 0 {
		return nil, errors.New("AOS_HOLD_SIM is empty; example: \"wait 300ms, hold 2s\"")
	}
	return s, nil
}

func (s *holdScript) elapsed() time.Duration {
	if s.start.IsZero() {
		s.start = time.Now()
	}
	return time.Duration(float64(time.Since(s.start)) * s.speed)
}

// state is the keyboard at this moment of the script: the shortcut down, or nothing.
func (s *holdScript) state(want holdKeys) (uint8, bool, error) {
	at := s.elapsed()
	for i := range s.steps {
		st := &s.steps[i]
		if at < st.d {
			if st.hold {
				st.seen = true
				return want.Mods, want.Key != "", nil
			}
			break
		}
		// Never silently drop a short scripted press (such as a 4.8ms tap at
		// high AOS_SIM_SPEED) if the OS scheduler skips past its window.
		if st.hold && !st.seen {
			st.seen = true
			return want.Mods, want.Key != "", nil
		}
		at -= st.d
	}
	return 0, false, nil
}

func (s *holdScript) done() bool { return s.elapsed() >= s.total }

// ---- the commands ----

func init() {
	register(func(r *cli.Registry) {
		r.Add(&cli.Command{
			Group: "listen", Name: "simulate",
			Summary: "Try the talk shortcut with no microphone, speech server or keys: simulated speech, heard, shown and acted on",
			Args:    "<words...> [--tap] [--timeout=<duration>] [--silence=<duration>] [--type] [--indicator=icon|text|off] [--json] [-- <command...>]",
			Examples: []string{
				"aos listen simulate \"what time is it\"                   # the whole flow in one line: Listening, the words, done",
				"aos listen simulate \"what time is it\" -- echo            # ...and hands the words to a program, as --hold does",
				"aos listen simulate \"hello from aos\" --type              # ...or types them where the cursor is",
				"aos listen simulate \"open slack and reply to priya\" --tap -- echo   # tap to talk: one press, it stops when the words stop",
				"aos listen simulate \"...\" --tap --timeout=4s           # nobody speaks: the countdown runs out, `Heard nothing`",
				"AOS_HOLD_SIM=\"wait 300ms, tap, wait 6s\" aos listen --tap=ctrl+alt --mic=\"sim:open slack\" -- echo   # a scripted tap",
				"# The pieces, for tests and other programs (all work with no microphone, on every OS):",
				"aos listen --mic=\"sim:open slack\" --until=silence        # a simulated microphone that says the words; --mic=sim:memo.wav plays a file",
				"AOS_LISTEN_SIM=\"open slack\" aos listen --until=silence   # the same, switched on from outside",
				"AOS_HOLD_SIM=\"wait 300ms, hold 2s\" aos listen --hold=ctrl+alt --mic=\"sim:first | second\" -- echo   # scripted keys; ends with the script",
				"# sim:a | b says one phrase per recording. AOS_SIM_SPEED=20 runs the simulation 20 times faster.",
				"# `...` between words is a pause (\"open slack ... and reply\"). AOS_SIM_STT_DELAY=150ms makes the simulated speech to text answer as slowly as a real server.",
				"# Words from the simulated microphone need no speech server unless --base-url is given.",
			},
			Run: runListenSimulate,
		}, &cli.Command{
			Group: "listen", Name: "sim-server",
			Summary: "Run a stand-in speech server on this machine (OpenAI transcription API) for testing",
			Args:    "[--port=8178] [--text=<what to answer>]",
			Examples: []string{
				"aos listen sim-server                      # http://127.0.0.1:8178/v1, the default server of `aos listen`",
				"aos listen sim-server --port=0             # any free port; the URL is printed on stdout",
				"aos listen sim-server --text=\"hello there\" # what it answers for sound that is not from the simulated microphone",
				"# Sound from --mic=sim:<words> is answered with those words (any piece of it: just the words in that piece). Only 127.0.0.1 can reach it. Ctrl+C stops it.",
				"# AOS_SIM_STT_DELAY=150ms: each answer takes that long, like a real server.",
			},
			Run: runListenSimServer,
		})
	})
}

func runListenSimulate(c *cli.Ctx, args []string) error {
	var command []string
	if own, cmd, ok := splitDashDash(args); ok {
		args, command = own, cmd
	}
	set, err := parseArgs(args, "timeout", "silence", "indicator")
	if err != nil {
		return err
	}
	if err := set.Reject("type", "no-caption", "json", "tap", "timeout", "silence", "indicator"); err != nil {
		return err
	}
	tap := set.Has("tap")
	words := strings.Join(strings.Fields(strings.Join(set.Rest, " ")), " ")
	if words == "" {
		return errors.New("say what to simulate: aos listen simulate \"what time is it\"")
	}
	if strings.Contains(words, "|") {
		return errors.New("`listen simulate` says one phrase; for several use --mic=\"sim:a | b\" with AOS_HOLD_SIM")
	}
	if set.Has("type") && len(command) > 0 {
		return errors.New("choose one: --type, or a command after `--`")
	}
	if tap && simWords(words) != "" {
		words = "... ... " + words // a moment before the first word, as a person takes: the countdown shows
	}
	largs := []string{"--hold=ctrl+alt", "--mic=sim:" + words, "--partial=500ms"}
	if tap {
		largs[0] = "--tap=ctrl+alt"
	}
	for _, f := range []string{"type", "no-caption", "json"} {
		if set.Has(f) {
			largs = append(largs, "--"+f)
		}
	}
	for _, f := range []string{"timeout", "silence", "indicator"} {
		if v := set.String(f, ""); v != "" {
			largs = append(largs, "--"+f+"="+v)
		}
	}
	o, err := parseListen(c, largs)
	if err != nil {
		return err
	}
	o.Command = command
	o.BaseURL, o.SimLocal = listenDefaultURL, true // never a real server, whatever the environment says
	hold := holdDebounce + simSpeechDuration(words) + 400*time.Millisecond
	script := fmt.Sprintf("wait 300ms, hold %s", hold.Round(10*time.Millisecond))
	if tap { // one press; the script lasts until the listening has ended by itself
		wait := simSpeechDuration(words) + o.Silence + 500*time.Millisecond
		if simWords(words) == "" {
			wait = o.Timeout + 500*time.Millisecond
		}
		script = fmt.Sprintf("wait 300ms, tap, wait %s", wait.Round(10*time.Millisecond))
	}
	if o.HoldSim, err = parseHoldScript(script, o.Sim.Speed); err != nil {
		return err
	}
	o.Echo = true
	if simWords(words) == "" {
		o.ExpectNothing = true
		fmt.Fprintln(c.Stderr, "aos listen: SIMULATION. No microphone, no speech server, no keys: aos presses the shortcut itself and nobody speaks.")
	} else if tap {
		fmt.Fprintf(c.Stderr, "aos listen: SIMULATION. No microphone, no speech server, no keys: aos says %q itself, as if you pressed the shortcut once and spoke.\n", simWords(words))
	} else {
		fmt.Fprintf(c.Stderr, "aos listen: SIMULATION. No microphone, no speech server, no keys: aos says %q itself, as if you held the shortcut and spoke.\n", simWords(words))
	}
	return runListenHold(c, o)
}

func runListenSimServer(c *cli.Ctx, args []string) error {
	set, err := parseArgs(args, "port", "text")
	if err != nil {
		return err
	}
	if err := set.Reject("port", "text"); err != nil {
		return err
	}
	if len(set.Rest) > 0 {
		return fmt.Errorf("`listen sim-server` takes flags only, got %q", set.Rest[0])
	}
	port, err := strconv.Atoi(set.String("port", "8178"))
	if err != nil || port < 0 || port > 65535 {
		return errors.New("--port must be a port number (0 picks a free one)")
	}
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return &cli.ExitError{Code: 2, Message: fmt.Sprintf("cannot listen on 127.0.0.1:%d: %v", port, err)}
	}
	base := fmt.Sprintf("http://%s/v1", ln.Addr())
	fmt.Fprintf(c.Stderr, "aos listen sim-server: a SIMULATED speech server; it does not understand speech. Use it with: aos listen --base-url=%s\n", base)
	c.Println(base)
	delay, err := simDelay(c.Env)
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: simServerHandler(set.String("text", ""), delay), ReadHeaderTimeout: 10 * time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
	}()
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// simServerHandler speaks the OpenAI transcription API: sound from the
// simulated microphone is answered with its words, anything else with text.
func simServerHandler(text string, delay time.Duration) http.Handler {
	if strings.TrimSpace(text) == "" {
		text = simFallback
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || !strings.HasSuffix(strings.TrimRight(r.URL.Path, "/"), "/audio/transcriptions") {
			http.Error(w, `{"error":{"message":"the aos simulated speech server answers POST /v1/audio/transcriptions only"}}`, http.StatusNotFound)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 64<<20)
		f, _, err := r.FormFile("file")
		if err != nil {
			http.Error(w, `{"error":{"message":"send the audio as the multipart field \"file\""}}`, http.StatusBadRequest)
			return
		}
		audio, _ := io.ReadAll(f)
		_ = f.Close()
		answer, ok := simTranscribe(audio)
		if !ok {
			answer = text
		}
		if simWait(r.Context(), delay) != nil {
			return
		}
		if r.FormValue("response_format") == "text" {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			fmt.Fprintln(w, answer)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"text": answer})
	})
}

// sayWith is how one `aos listen` call turns sound into words: in-process
// for the simulated microphone's own words, else the speech server.
func sayWith(o listenOpts) func(context.Context, []byte) (string, error) {
	return func(ctx context.Context, wav []byte) (string, error) {
		if o.SimLocal {
			// Never a real server: a piece with no word in it (the quiet
			// before the first word, read early by a slow machine) is silence.
			text, _ := simTranscribe(wav)
			return text, simWait(ctx, o.SimDelay)
		}
		return transcribe(ctx, http.DefaultClient, o, wav)
	}
}
