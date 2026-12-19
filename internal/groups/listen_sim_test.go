package groups

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/muthuishere/aos/internal/cli"
)

// simEnv is an environment for the simulator, run 25 times faster than real time.
func simEnv(kv ...string) func(string) string {
	m := map[string]string{"AOS_SIM_SPEED": "25"}
	for i := 0; i+1 < len(kv); i += 2 {
		m[kv[i]] = kv[i+1]
	}
	return func(k string) string { return m[k] }
}

type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func TestSimMicGivesPartialsThenTheWholePhrase(t *testing.T) {
	const phrase = "open slack and reply to priya"
	c := &cli.Ctx{GOOS: "linux", Env: simEnv()}
	o, err := parseListen(c, []string{"--mic=sim:" + phrase, "--until=silence", "--partial=500ms"})
	if err != nil {
		t.Fatal(err)
	}
	if o.Sim == nil || !o.SimLocal {
		t.Fatalf("%+v: words from the simulated microphone need no server", o)
	}
	var evs []listenEvent
	text, err := recordMic(context.Background(), c, o, sayWith(o), func(e listenEvent) {
		if e.Event == "partial" {
			evs = append(evs, e)
		}
	})
	if err != nil || text != phrase {
		t.Fatalf("text %q err %v", text, err)
	}
	if len(evs) < 2 {
		t.Fatalf("partials %v: want the words growing", evs)
	}
	last := ""
	for _, e := range evs {
		if !strings.HasPrefix(phrase, e.Text) || len(e.Text) < len(last) {
			t.Fatalf("partial %q after %q is not the phrase growing", e.Text, last)
		}
		last = e.Text
	}
	if evs[0].Text == phrase {
		t.Fatalf("the first partial is already everything: %v", evs)
	}
}

func TestSimMicIsSwitchedOnFromTheEnvironment(t *testing.T) {
	c := &cli.Ctx{GOOS: "windows", Env: simEnv("AOS_LISTEN_SIM", "hello there")}
	o, err := parseListen(c, []string{"--until=silence"})
	if err != nil || o.Sim == nil || !o.SimLocal {
		t.Fatalf("%+v %v", o, err)
	}
	if o, _ := parseListen(c, []string{"--mic=USB microphone"}); o.Sim != nil {
		t.Fatal("a named microphone must win over AOS_LISTEN_SIM")
	}
	if o, _ := parseListen(c, []string{"--base-url=http://127.0.0.1:1/v1"}); o.Sim == nil || o.SimLocal {
		t.Fatal("with --base-url the simulated sound goes to that server")
	}
	for _, bad := range []string{"--mic=sim:", "--mic=sim:nothing-here.wav"} {
		if _, err := parseListen(c, []string{bad}); err == nil {
			t.Errorf("%s was accepted", bad)
		}
	}
}

func TestSimSpeechIsHeardAsSpeechAndCutShortGivesFewerWords(t *testing.T) {
	pcm := simSpeech("what time is it")
	if got, ok := simTranscribe(wavBytes(pcm)); !ok || got != "what time is it" {
		t.Fatalf("%q %v", got, ok)
	}
	half := pcm[:(len(pcm)/3)&^1]
	if got, ok := simTranscribe(wavBytes(half)); !ok || got == "what time is it" || !strings.HasPrefix("what time is it", got) {
		t.Fatalf("a third of the sound gave %q", got)
	}
	if _, ok := simTranscribe(wavBytes(tone(time.Second))); ok {
		t.Fatal("a plain tone is not from the simulated microphone")
	}
}

func TestWavFileIsPlayedAsTheMicrophone(t *testing.T) {
	// A stereo 8 kHz file: it is converted, not refused.
	mono := tone(time.Second)
	stereo8k := make([]byte, 0, len(mono))
	for i := 0; i+1 < len(mono); i += 4 { // every second sample, twice (left, right)
		stereo8k = append(stereo8k, mono[i], mono[i+1], mono[i], mono[i+1])
	}
	w := wavBytes(stereo8k)
	w[22], w[24], w[25] = 2, 0x40, 0x1f // 2 channels, 8000 Hz
	path := filepath.Join(t.TempDir(), "memo.wav")
	if err := os.WriteFile(path, w, 0o600); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(simServerHandler("from a file", 0))
	defer srv.Close()
	c := &cli.Ctx{GOOS: "darwin", Env: simEnv()}
	o, err := parseListen(c, []string{"--mic=sim:" + path, "--base-url=" + srv.URL + "/v1"})
	if err != nil {
		t.Fatal(err)
	}
	if got := len(o.Sim.PCM); got < len(mono)*9/10 || got > len(mono)*11/10 {
		t.Fatalf("converted to %d bytes, want about %d", got, len(mono))
	}
	text, err := recordMic(context.Background(), c, o, sayWith(o), func(listenEvent) {})
	if err != nil || text != "from a file" {
		t.Fatalf("text %q err %v", text, err)
	}
	bad := wavBytes(mono)
	bad[34] = 8 // 8-bit
	if _, err := wavToPCM(bad); err == nil || !strings.Contains(err.Error(), "16-bit") {
		t.Fatalf("an 8-bit file: %v", err)
	}
}

func TestSimServerAnswersTheRealTranscribeCall(t *testing.T) {
	srv := httptest.NewServer(simServerHandler("", 0))
	defer srv.Close()
	o := listenOpts{BaseURL: srv.URL + "/v1", Model: "whisper-1"}
	got, err := transcribe(context.Background(), http.DefaultClient, o, wavBytes(simSpeech("turn the lights off")))
	if err != nil || got != "turn the lights off" {
		t.Fatalf("%q %v", got, err)
	}
	if got, err = transcribe(context.Background(), http.DefaultClient, o, wavBytes(tone(time.Second))); err != nil || got != simFallback {
		t.Fatalf("other sound: %q %v", got, err)
	}
	resp, err := http.Get(srv.URL + "/v1/models")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status %d", resp.StatusCode)
	}
}

func TestHoldScript(t *testing.T) {
	s, err := parseHoldScript("wait 300ms, hold 2s, wait 1s, hold 1s", 1)
	if err != nil || len(s.steps) != 4 || s.total != 4300*time.Millisecond {
		t.Fatalf("%+v %v", s, err)
	}
	want := holdKeys{Mods: modCtrl | modAlt}
	for _, tc := range []struct {
		at   time.Duration
		down bool
	}{{100 * time.Millisecond, false}, {time.Second, true}, {2500 * time.Millisecond, false}, {4 * time.Second, true}, {5 * time.Second, false}} {
		s.start = time.Now().Add(-tc.at)
		if mods, _, _ := s.state(want); (mods == want.Mods) != tc.down {
			t.Errorf("at %s: down %v, want %v", tc.at, mods == want.Mods, tc.down)
		}
	}
	for _, bad := range []string{"", "hold", "press 2s", "hold soon", "hold -1s"} {
		if _, err := parseHoldScript(bad, 1); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

// The real hold loop, on every OS, with scripted keys, the simulated
// microphone and a real program: two utterances, then it ends by itself.
func TestScriptedKeysRunTheWholeHoldLoopTwice(t *testing.T) {
	var out, errOut lockedBuf
	c := &cli.Ctx{GOOS: "linux", Stdout: &out, Stderr: &errOut,
		// 5 times real time, not 25: starting a program is slow on Windows, and
		// the scripted keys do not wait for it.
		Env: simEnv("AOS_HOLD_SIM", "wait 300ms, hold 3s, wait 2s, hold 4s", "AOS_SIM_SPEED", "5")}
	done := make(chan error, 1)
	go func() {
		done <- runListen(c, []string{"--hold=ctrl+alt", "--mic=sim:what time is it | open the door please", "--no-caption", "--", "printf", "[%s]"})
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the scripted keys ran out but listen --hold did not end")
	}
	if got := out.String(); got != "[what time is it][open the door please]" {
		t.Fatalf("the program got %q\n%s", got, errOut.String())
	}
	if !strings.Contains(errOut.String(), "SIMULATED") {
		t.Fatalf("it must say it is a simulation: %q", errOut.String())
	}
}

func TestListenSimulateShowsTheWholeFlow(t *testing.T) {
	var out, errOut lockedBuf
	c := &cli.Ctx{GOOS: "windows", Stdout: &out, Stderr: &errOut,
		Env: simEnv("AOS_LISTEN_URL", "https://example.invalid/v1")} // never used: a simulation stays here
	if err := runListenSimulate(c, []string{"open slack and", "reply to priya", "--", "printf", "<%s>"}); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); got != "<open slack and reply to priya>" {
		t.Fatalf("the program got %q\n%s", got, errOut.String())
	}
	shown := errOut.String()
	at := -1
	for _, want := range []string{"SIMULATION", "[caption] Listening…", "[caption] Working: open slack and reply to priya", "[caption] <open slack and reply to priya>"} {
		i := strings.Index(shown, want)
		if i < 0 || i < at {
			t.Fatalf("missing or out of order %q in:\n%s", want, shown)
		}
		at = i
	}

	out, errOut = lockedBuf{}, lockedBuf{}
	if err := runListenSimulate(c, []string{"just the words"}); err != nil || out.String() != "just the words\n" {
		t.Fatalf("printed %q err %v", out.String(), err)
	}
	for _, bad := range [][]string{{}, {"--type", "hi", "--", "echo"}, {"a | b"}, {"hi", "--until=silence"}} {
		if err := runListenSimulate(c, bad); err == nil {
			t.Errorf("%v was accepted", bad)
		}
	}
}

// A simulated run is a self-check: a failing program fails the run, with the reason.
func TestListenSimulateFailsWhenTheWorkFails(t *testing.T) {
	var out, errOut lockedBuf
	c := &cli.Ctx{GOOS: "linux", Stdout: &out, Stderr: &errOut, Env: simEnv()}
	err := runListenSimulate(c, []string{"open slack", "--no-caption", "--", "false"})
	var ee *cli.ExitError
	if !errors.As(err, &ee) || ee.Code != 1 || !strings.Contains(ee.Message, "did not work") {
		t.Fatalf("want exit 1 with the reason, got %v", err)
	}
	if n := strings.Count(errOut.String(), "SIMULAT"); n != 1 {
		t.Fatalf("it should say once that it is a simulation, said it %d times:\n%s", n, errOut.String())
	}

	// scripted keys are a check too
	c = &cli.Ctx{GOOS: "linux", Stdout: &out, Stderr: &errOut, Env: simEnv("AOS_HOLD_SIM", "wait 300ms, hold 3s")}
	err = runListen(c, []string{"--hold=ctrl+alt", "--mic=sim:what time is it", "--no-caption", "--", "false"})
	if !errors.As(err, &ee) || ee.Code != 1 {
		t.Fatalf("scripted keys: want exit 1, got %v", err)
	}
}

func TestListenSimulateJSONGivesOneEventPerStage(t *testing.T) {
	var out, errOut lockedBuf
	c := &cli.Ctx{GOOS: "linux", Stdout: &out, Stderr: &errOut, Env: simEnv()}
	if err := runListenSimulate(c, []string{"open slack and reply", "--no-caption", "--json", "--", "printf", "did %s"}); err != nil {
		t.Fatal(err)
	}
	var seen []string
	var result string
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		var e listenEvent
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatalf("stdout must be JSON events only, got %q", line)
		}
		if len(seen) == 0 || seen[len(seen)-1] != e.Event {
			seen = append(seen, e.Event)
		}
		if e.Event == "result" {
			result = e.Text
		}
	}
	if got := strings.Join(seen, " "); got != "listening partial final working result end" {
		t.Fatalf("stages: %s\n%s", got, out.String())
	}
	if result != "did open slack and reply" {
		t.Fatalf("result %q", result)
	}

	out = lockedBuf{}
	err := runListenSimulate(c, []string{"open slack", "--no-caption", "--json", "--", "false"})
	if err == nil || !strings.Contains(out.String(), `"event":"error"`) || !strings.Contains(out.String(), `"event":"end"`) {
		t.Fatalf("a failure is an error event, then end, and a failed run: %v\n%s", err, out.String())
	}
}

func TestTypeNeedsSaysWhatToInstall(t *testing.T) {
	none := func(string) bool { return false }
	all := func(string) bool { return true }
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	if err := typeNeeds("linux", env(nil), none); err == nil || !strings.Contains(err.Error(), "apt install xdotool") {
		t.Fatalf("no xdotool: %v", err)
	}
	if err := typeNeeds("linux", env(nil), all); err == nil || !strings.Contains(err.Error(), "DISPLAY") {
		t.Fatalf("no display: %v", err)
	}
	if err := typeNeeds("linux", env(map[string]string{"DISPLAY": ":99"}), all); err != nil {
		t.Fatal(err)
	}
	if err := typeNeeds("darwin", env(nil), none); err != nil {
		t.Fatal(err)
	}
}
