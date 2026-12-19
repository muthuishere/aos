package groups

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/muthuishere/aos/internal/cli"
)

// tone is d of a 440 Hz tone, loud enough to count as speech; hush is d of silence.
func tone(d time.Duration) []byte {
	n := int(d.Seconds() * listenRate)
	b := make([]byte, 2*n)
	for i := 0; i < n; i++ {
		v := int16(8000 * math.Sin(2*math.Pi*440*float64(i)/listenRate))
		binary.LittleEndian.PutUint16(b[2*i:], uint16(v))
	}
	return b
}

func hush(d time.Duration) []byte { return make([]byte, 2*int(d.Seconds()*listenRate)) }

type heard struct {
	mu    sync.Mutex
	calls int
	bytes []int
}

func (h *heard) say(text string) func(context.Context, []byte) (string, error) {
	return func(ctx context.Context, wav []byte) (string, error) {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		h.mu.Lock()
		defer h.mu.Unlock()
		h.calls++
		h.bytes = append(h.bytes, len(wav))
		return text, nil
	}
}

func events(dst *[]listenEvent) func(listenEvent) {
	var mu sync.Mutex
	return func(e listenEvent) { mu.Lock(); *dst = append(*dst, e); mu.Unlock() }
}

func TestListenSilenceSendsNothing(t *testing.T) {
	h := &heard{}
	text, err := listenLoop(context.Background(), bytes.NewReader(hush(2*time.Second)), listenOpts{Until: "silence", Max: time.Minute}, h.say("x"), func(listenEvent) {})
	if err != nil || text != "" || h.calls != 0 {
		t.Fatalf("text %q err %v calls %d: nobody spoke, so nothing may be sent", text, err, h.calls)
	}
	if _, err := listenLoop(context.Background(), bytes.NewReader(nil), listenOpts{Until: "silence", Max: time.Minute}, h.say("x"), func(listenEvent) {}); err != errNoAudio {
		t.Fatalf("no samples at all should be errNoAudio, got %v", err)
	}
}

func TestListenStopsAtSilenceAndSendsOnce(t *testing.T) {
	h := &heard{}
	audio := append(append(tone(time.Second), hush(1500*time.Millisecond)...), tone(5*time.Second)...) // the later speech must not be read
	text, err := listenLoop(context.Background(), bytes.NewReader(audio), listenOpts{Until: "silence", Max: time.Minute}, h.say("open slack"), func(listenEvent) {})
	if err != nil || text != "open slack" || h.calls != 1 {
		t.Fatalf("text %q err %v calls %d", text, err, h.calls)
	}
	// about 1 s of speech and 1.2 s of pause, not the 7.5 s that was available
	if secs := float64(h.bytes[0]-44) / (listenRate * 2); secs < 2.0 || secs > 2.6 {
		t.Fatalf("sent %.2f s of audio", secs)
	}
}

func TestListenDurationAndMax(t *testing.T) {
	h := &heard{}
	if _, err := listenLoop(context.Background(), bytes.NewReader(tone(5*time.Second)), listenOpts{Until: "duration", For: time.Second, Max: time.Minute}, h.say("a"), func(listenEvent) {}); err != nil {
		t.Fatal(err)
	}
	if _, err := listenLoop(context.Background(), bytes.NewReader(tone(5*time.Second)), listenOpts{Until: "signal", Max: 2 * time.Second}, h.say("a"), func(listenEvent) {}); err != nil {
		t.Fatal(err)
	}
	for i, want := range []float64{1, 2} {
		if secs := float64(h.bytes[i]-44) / (listenRate * 2); math.Abs(secs-want) > 0.1 {
			t.Fatalf("call %d sent %.2f s, want %.0f", i, secs, want)
		}
	}
}

// Push to talk: the caller ends the recording; what was said is still transcribed.
func TestListenStopByCallerStillGivesTheFinalText(t *testing.T) {
	h := &heard{}
	pr, pw := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		_, _ = pw.Write(tone(time.Second))
		cancel() // key released
	}()
	text, err := listenLoop(ctx, pr, listenOpts{Until: "signal", Max: time.Minute}, h.say("hello"), func(listenEvent) {})
	_ = pw.Close()
	if err != nil || text != "hello" || h.calls != 1 {
		t.Fatalf("text %q err %v calls %d", text, err, h.calls)
	}
}

func TestListenPartials(t *testing.T) {
	h := &heard{}
	var got []listenEvent
	text, err := listenLoop(context.Background(), bytes.NewReader(tone(3*time.Second)), listenOpts{Until: "signal", Max: time.Minute, Partial: time.Second}, h.say("so far"), events(&got))
	if err != nil || text != "so far" {
		t.Fatalf("%q %v", text, err)
	}
	if len(got) == 0 || got[0].Event != "partial" || got[0].Text != "so far" {
		t.Fatalf("events %+v", got)
	}
	if h.calls < 2 || h.calls > 4 { // partials plus the final one; never one per frame
		t.Fatalf("%d requests", h.calls)
	}
}

func TestWavHeader(t *testing.T) {
	w := wavBytes(tone(100 * time.Millisecond))
	if string(w[:4]) != "RIFF" || string(w[8:16]) != "WAVEfmt " || binary.LittleEndian.Uint32(w[24:]) != listenRate ||
		binary.LittleEndian.Uint16(w[22:]) != 1 || binary.LittleEndian.Uint16(w[34:]) != 16 || int(binary.LittleEndian.Uint32(w[40:])) != len(w)-44 {
		t.Fatalf("bad header % x", w[:44])
	}
}

func TestTranscribeTalksOpenAITranscription(t *testing.T) {
	var gotAuth, gotModel, gotLang, gotFile, gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotAuth = r.URL.Path, r.Header.Get("Authorization")
		_ = r.ParseMultipartForm(1 << 20)
		gotModel, gotLang = r.FormValue("model"), r.FormValue("language")
		if f, hdr, err := r.FormFile("file"); err == nil {
			b, _ := io.ReadAll(f)
			gotFile = hdr.Filename + ":" + string(b[:4])
		}
		_, _ = w.Write([]byte(`{"text":" volume thirty "}`))
	}))
	defer srv.Close()
	o := listenOpts{BaseURL: srv.URL + "/v1/", Model: "small", Language: "ta", Key: "YOUR_KEY_HERE"}
	text, err := transcribe(context.Background(), srv.Client(), o, wavBytes(tone(100*time.Millisecond)))
	if err != nil || text != "volume thirty" {
		t.Fatalf("%q %v", text, err)
	}
	if gotPath != "/v1/audio/transcriptions" || gotAuth != "Bearer YOUR_KEY_HERE" || gotModel != "small" || gotLang != "ta" || gotFile != "speech.wav:RIFF" {
		t.Fatalf("path %q auth %q model %q lang %q file %q", gotPath, gotAuth, gotModel, gotLang, gotFile)
	}
	// no key: no header. auto language: not sent.
	o.Key, o.Language = "", "auto"
	if _, err := transcribe(context.Background(), srv.Client(), o, []byte("x")); err != nil || gotAuth != "" || gotLang != "" {
		t.Fatalf("auth %q lang %q err %v", gotAuth, gotLang, err)
	}
}

func TestTranscribeErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("plain") != "" {
			_, _ = w.Write([]byte("just text\n"))
			return
		}
		http.Error(w, "model not found", http.StatusNotFound)
	}))
	defer srv.Close()
	if _, err := transcribe(context.Background(), srv.Client(), listenOpts{BaseURL: srv.URL}, nil); err == nil || !strings.Contains(err.Error(), "404") || !strings.Contains(err.Error(), "model not found") {
		t.Fatalf("%v", err)
	}
	// nothing listening on this machine: a setup message, exit 2
	_, err := transcribe(context.Background(), http.DefaultClient, listenOpts{BaseURL: "http://127.0.0.1:1/v1"}, nil)
	var ee *cli.ExitError
	if !asExit(err, &ee) || ee.Code != 2 || !strings.Contains(ee.Message, "no speech server answered") {
		t.Fatalf("%v", err)
	}
}

func asExit(err error, target **cli.ExitError) bool {
	e, ok := err.(*cli.ExitError)
	if ok {
		*target = e
	}
	return ok
}

func TestParseListen(t *testing.T) {
	env := map[string]string{"OPENAI_API_KEY": "YOUR_KEY_HERE", "EMPTY": ""}
	c := &cli.Ctx{Env: func(k string) string { return env[k] }}
	o, err := parseListen(c, nil)
	if err != nil || o.Until != "signal" || o.BaseURL != listenDefaultURL || o.Model != "whisper-1" || o.Max != listenDefaultMax || o.Key != "" {
		t.Fatalf("defaults: %+v %v", o, err)
	}
	o, err = parseListen(c, []string{"--until=10s", "--partial=1500ms", "--base-url=https://api.example.com/v1", "--key-env=OPENAI_API_KEY", "--language=ta", "--json"})
	if err != nil || o.Until != "duration" || o.For != 10*time.Second || o.Partial != 1500*time.Millisecond || o.Key != "YOUR_KEY_HERE" || !o.JSON {
		t.Fatalf("%+v %v", o, err)
	}
	for _, bad := range [][]string{
		{"--until=sometimes"},
		{"--partial=100ms"},                  // a request every 100 ms is a bill, not a feature
		{"--base-url=http://example.com/v1"}, // audio never leaves the machine unencrypted
		{"--base-url=nonsense"},
		{"--key-env=sk-abc123-not-a-name"}, // a key pasted where a name goes
		{"--key-env=EMPTY"},
		{"hello"},
	} {
		if _, err := parseListen(c, bad); err == nil {
			t.Errorf("%v should be refused", bad)
		}
	}
	env["AOS_LISTEN_URL"], env["AOS_LISTEN_MODEL"] = "http://localhost:9000/v1", "large-v3-turbo"
	if o, err := parseListen(c, nil); err != nil || o.BaseURL != "http://localhost:9000/v1" || o.Model != "large-v3-turbo" {
		t.Fatalf("env: %+v %v", o, err)
	}
}

func TestListenFFmpegArgsAndMic(t *testing.T) {
	got := strings.Join(listenFFmpegArgs(audioInput{"pulse", "default"}), " ")
	if !strings.Contains(got, "-f pulse -i default") || !strings.HasSuffix(got, "-ac 1 -ar 16000 -f s16le pipe:1") {
		t.Fatal(got)
	}
	if in, err := micInput("linux", "", ""); err != nil || in != (audioInput{"pulse", "default"}) {
		t.Fatalf("%+v %v", in, err)
	}
	if in, _ := micInput("linux", "usb-mic", ""); in.Input != "usb-mic" {
		t.Fatalf("%+v", in)
	}
}
