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
	return &pacedReader{ctx: ctx, pcm: m.next(), speed: m.Speed, start: time.Now()}
}

type pacedReader struct {
	ctx   context.Context
	pcm   []byte
	pos   int
	speed float64
	start time.Time
}

func (r *pacedReader) Read(p []byte) (int, error) {
	if r.pos >= len(r.pcm) {
		return 0, io.EOF
	}
	n := copy(p, r.pcm[r.pos:])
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

// simWordSpans gives where each word starts and ends, in samples after the lead.
func simWordSpans(words []string) (starts, ends []int) {
	at := 0
	for _, w := range words {
		ms := min(140+45*len([]rune(w)), 600)
		starts = append(starts, at)
		at += listenRate * ms / 1000
		ends = append(ends, at)
		at += listenRate * 90 / 1000
	}
	return starts, ends
}

// simSpeechDuration is how long a phrase takes to say, without the quiet after it.
func simSpeechDuration(phrase string) time.Duration {
	words := strings.Fields(phrase)
	_, ends := simWordSpans(words)
	n := len(simMagic) + 2 + len(strings.Join(words, " ")) + simLead
	if len(ends) > 0 {
		n += ends[len(ends)-1]
	}
	return time.Duration(n) * time.Second / listenRate
}

// simSpeech makes the sound of a phrase: a tone burst per word, short gaps,
// then quiet. The first samples carry the words themselves (far below the
// loudness of speech), so a simulated speech server can give them back.
func simSpeech(phrase string) []byte {
	words := strings.Fields(phrase)
	text := strings.Join(words, " ")
	starts, ends := simWordSpans(words)
	head := len(simMagic) + 2 + len(text)
	total := head + simLead + int(simTail.Seconds()*listenRate)
	if len(ends) > 0 {
		total += ends[len(ends)-1]
	}
	b := make([]byte, 2*total)
	put := func(i int, v int16) { binary.LittleEndian.PutUint16(b[2*i:], uint16(v)) }
	for i := 0; i < len(simMagic); i++ {
		put(i, int16(simMagic[i]))
	}
	put(len(simMagic), int16(len(text)&0xff))
	put(len(simMagic)+1, int16(len(text)>>8))
	for i := 0; i < len(text); i++ {
		put(len(simMagic)+2+i, int16(text[i]))
	}
	ramp := listenRate / 100
	for w := range words {
		hz := float64(180 + 40*(w%5))
		n := ends[w] - starts[w]
		for i := 0; i < n; i++ {
			amp := 9000.0
			if edge := min(i, n-1-i); edge < ramp {
				amp *= float64(edge) / float64(ramp)
			}
			put(head+simLead+starts[w]+i, int16(amp*math.Sin(2*math.Pi*hz*float64(i)/listenRate)))
		}
	}
	return b
}

// simTranscribe reads the words back from sound made by simSpeech: as many
// words as have been said so far, so partials grow as real ones do. ok is
// false for any other sound.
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
	if n < len(simMagic)+2 {
		return "", false
	}
	for i := 0; i < len(simMagic); i++ {
		if at(i) != int(simMagic[i]) {
			return "", false
		}
	}
	size := at(len(simMagic)) | at(len(simMagic)+1)<<8
	head := len(simMagic) + 2 + size
	if size < 0 || size > simMaxPhrase || n < head {
		return "", false
	}
	text := make([]byte, size)
	for i := range text {
		v := at(len(simMagic) + 2 + i)
		if v < 0 || v > 255 {
			return "", false
		}
		text[i] = byte(v)
	}
	words := strings.Fields(string(text))
	starts, ends := simWordSpans(words)
	said := 0
	for i := range words {
		if n-head-simLead >= (starts[i]+ends[i])/2 { // at least half the word was said
			said = i + 1
		}
	}
	return strings.Join(words[:said], " "), true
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
}

// parseHoldScript reads "wait 300ms, hold 2s, wait 1s, hold 1s".
func parseHoldScript(v string, speed float64) (*holdScript, error) {
	s := &holdScript{Text: strings.TrimSpace(v), speed: speed}
	for _, part := range strings.Split(v, ",") {
		f := strings.Fields(strings.ToLower(part))
		if len(f) == 0 {
			continue
		}
		bad := fmt.Errorf("AOS_HOLD_SIM: %q is not `hold <duration>` or `wait <duration>` (example: \"wait 300ms, hold 2s\")", strings.TrimSpace(part))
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
	for _, st := range s.steps {
		if at < st.d {
			if st.hold {
				return want.Mods, want.Key != "", nil
			}
			break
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
			Args:    "<words...> [--type] [--no-caption] [--json] [-- <command...>]",
			Examples: []string{
				"aos listen simulate \"what time is it\"                   # the whole flow in one line: Listening, the words, done",
				"aos listen simulate \"what time is it\" -- echo            # ...and hands the words to a program, as --hold does",
				"aos listen simulate \"hello from aos\" --type              # ...or types them where the cursor is",
				"# The pieces, for tests and other programs (all work with no microphone, on every OS):",
				"aos listen --mic=\"sim:open slack\" --until=silence        # a simulated microphone that says the words; --mic=sim:memo.wav plays a file",
				"AOS_LISTEN_SIM=\"open slack\" aos listen --until=silence   # the same, switched on from outside",
				"AOS_HOLD_SIM=\"wait 300ms, hold 2s\" aos listen --hold=ctrl+alt --mic=\"sim:first | second\" -- echo   # scripted keys; ends with the script",
				"# sim:a | b says one phrase per recording. AOS_SIM_SPEED=20 runs the simulation 20 times faster.",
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
				"# Sound from --mic=sim:<words> is answered with those words. Only 127.0.0.1 can reach it. Ctrl+C stops it.",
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
	set, err := parseArgs(args)
	if err != nil {
		return err
	}
	if err := set.Reject("type", "no-caption", "json"); err != nil {
		return err
	}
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
	largs := []string{"--hold=ctrl+alt", "--mic=sim:" + words, "--partial=500ms"}
	for _, f := range []string{"type", "no-caption", "json"} {
		if set.Has(f) {
			largs = append(largs, "--"+f)
		}
	}
	o, err := parseListen(c, largs)
	if err != nil {
		return err
	}
	o.Command = command
	o.BaseURL, o.SimLocal = listenDefaultURL, true // never a real server, whatever the environment says
	hold := holdDebounce + simSpeechDuration(words) + 400*time.Millisecond
	if o.HoldSim, err = parseHoldScript(fmt.Sprintf("wait 300ms, hold %s", hold.Round(10*time.Millisecond)), o.Sim.Speed); err != nil {
		return err
	}
	o.Echo = true
	fmt.Fprintf(c.Stderr, "aos listen: SIMULATION. No microphone, no speech server, no keys: aos says %q itself, as if you held the shortcut and spoke.\n", words)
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
	srv := &http.Server{Handler: simServerHandler(set.String("text", "")), ReadHeaderTimeout: 10 * time.Second}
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
func simServerHandler(text string) http.Handler {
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
			if text, ok := simTranscribe(wav); ok {
				return text, nil
			}
		}
		return transcribe(ctx, http.DefaultClient, o, wav)
	}
}
