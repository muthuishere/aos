package groups

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/muthuishere/aos/internal/cli"
)

func TestEngineOrder(t *testing.T) {
	for _, tc := range []struct {
		explicit    string
		os, whisper bool
		want        []string
	}{
		{"", true, true, []string{"os", "whisper", "http"}},
		{"", true, false, []string{"os", "http"}},
		{"", false, true, []string{"whisper", "http"}},
		{"", false, false, []string{"http"}},
		{"whisper", true, true, []string{"whisper"}},
		{"http", true, true, []string{"http"}},
	} {
		if got := engineOrder(tc.explicit, tc.os, tc.whisper); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%+v: got %v", tc, got)
		}
	}
}

func TestEngineFlag(t *testing.T) {
	env := func(kv ...string) func(string) string {
		return func(k string) string {
			for i := 0; i+1 < len(kv); i += 2 {
				if kv[i] == k {
					return kv[i+1]
				}
			}
			return ""
		}
	}
	parse := func(e func(string) string, args ...string) (listenOpts, error) {
		return parseListen(&cli.Ctx{GOOS: "linux", Env: e}, args)
	}
	if o, err := parse(env()); err != nil || o.Engine != "" || o.URLSet {
		t.Fatalf("%+v %v", o, err)
	}
	if o, _ := parse(env(), "--engine=whisper"); o.Engine != "whisper" {
		t.Fatalf("%+v", o)
	}
	if o, _ := parse(env("AOS_LISTEN_ENGINE", "os")); o.Engine != "os" {
		t.Fatalf("%+v", o)
	}
	if o, _ := parse(env("AOS_LISTEN_ENGINE", "os"), "--engine=http"); o.Engine != "http" {
		t.Fatal("the flag wins over the environment")
	}
	if o, _ := parse(env(), "--base-url=http://127.0.0.1:9/v1"); o.Engine != "http" || !o.URLSet {
		t.Fatalf("--base-url implies http: %+v", o)
	}
	if o, _ := parse(env("AOS_LISTEN_URL", "http://127.0.0.1:9/v1")); o.Engine != "http" {
		t.Fatalf("AOS_LISTEN_URL implies http: %+v", o)
	}
	if _, err := parse(env(), "--engine=siri"); err == nil {
		t.Fatal("an unknown engine must be refused")
	}
}

func TestEnginesJSON(t *testing.T) {
	h, env := whisperTestHome(t, "AOS_WHISPER_SERVER", filepath.Join(t.TempDir(), "missing"))
	_ = h
	var out bytes.Buffer
	c := &cli.Ctx{GOOS: "linux", Env: env, Stdout: &out}
	if err := runListenEngines(c, []string{"--json"}); err != nil {
		t.Fatal(err)
	}
	var rep map[string]any
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatal(err)
	}
	osr, _ := rep["os"].(map[string]any)
	wh, _ := rep["whisper"].(map[string]any)
	if _, ok := osr["available"].(bool); !ok || osr["note"] == "" || wh["installed"] != false {
		t.Fatalf("%s", out.String())
	}
	if d := rep["default"]; d != "os" && d != "http" {
		t.Fatalf("default %v with Whisper not installed", d)
	}
}

// With nothing installed and no server, the default says the one thing to do.
func TestNoEngineIsOneActionableLine(t *testing.T) {
	if eng, _ := osSpeech(nil); eng != nil {
		t.Skip("this machine has built-in speech")
	}
	_, env := whisperTestHome(t, "AOS_WHISPER_SERVER", filepath.Join(t.TempDir(), "missing"), "AOS_LISTEN_URL", "")
	c := &cli.Ctx{GOOS: "linux", Env: env, Stderr: &bytes.Buffer{}}
	o, err := parseListen(c, nil)
	if err != nil {
		t.Fatal(err)
	}
	o.BaseURL = "http://127.0.0.1:1/v1" // nothing listens there
	_, err = listenEngine(context.Background(), c, &o)
	var ee *cli.ExitError
	if !errors.As(err, &ee) || ee.Code != 2 || ee.Message != `no speech engine: run "aos listen whisper install" (about 150 MB)` {
		t.Fatalf("err = %v", err)
	}
	// A speech server that is up is used, as before.
	srv := httptest.NewServer(simServerHandler("x", 0))
	defer srv.Close()
	o.BaseURL = srv.URL + "/v1"
	if eng, err := listenEngine(context.Background(), c, &o); eng != nil || err != nil {
		t.Fatalf("%v %v", eng, err)
	}
	// Asking for the built-in engine where there is none is an error, not a silent switch.
	o.Engine = engineOS
	if _, err := listenEngine(context.Background(), c, &o); !errors.As(err, &ee) || ee.Code != 2 {
		t.Fatalf("err = %v", err)
	}
}

// scripted is a recogniser that says a fixed sequence, one step per poll.
func scriptedSpeech(steps ...string) (osSession, *int) {
	i, stops := 0, 0
	return osSession{
		poll: func() (string, bool, error) {
			s := steps[min(i, len(steps)-1)]
			i++
			if rest, ok := strings.CutPrefix(s, "final:"); ok {
				return rest, true, nil
			}
			if rest, ok := strings.CutPrefix(s, "err:"); ok {
				return "", true, errors.New(rest)
			}
			return s, false, nil
		},
		stop: func() { stops++ },
	}, &stops
}

func TestOSSessionPartialsThenFinal(t *testing.T) {
	var evs []listenEvent
	emit := func(e listenEvent) { evs = append(evs, e) }
	s, stops := scriptedSpeech("", "open", "open", "open slack", "final:Open Slack.")
	text, err := runOSSession(context.Background(), listenOpts{Until: "signal"}, s, emit, time.Millisecond)
	if err != nil || text != "Open Slack." || *stops == 0 {
		t.Fatalf("%q %v", text, err)
	}
	want := []listenEvent{{Event: "partial", Text: "open"}, {Event: "partial", Text: "open slack"}}
	if !reflect.DeepEqual(evs, want) {
		t.Fatalf("%v", evs)
	}
}

func TestOSSessionStopConditions(t *testing.T) {
	none := func(listenEvent) {}
	// --hold and Ctrl+C: the context ends it, and the words so far are the answer.
	ctx, cancel := context.WithCancel(context.Background())
	s, stops := scriptedSpeech("hello", "hello there")
	go func() { time.Sleep(30 * time.Millisecond); cancel() }()
	start := time.Now()
	text, err := runOSSession(ctx, listenOpts{Until: "signal"}, s, none, 2*time.Millisecond)
	if err != nil || text != "hello there" || *stops == 0 {
		t.Fatalf("%q %v", text, err)
	}
	if time.Since(start) < 30*time.Millisecond {
		t.Fatal("ended before the context did")
	}
	// A duration.
	s, _ = scriptedSpeech("one", "final:one two")
	if text, _ := runOSSession(context.Background(), listenOpts{Until: "duration", For: 5 * time.Millisecond}, s, none, time.Millisecond); !strings.HasPrefix(text, "one") {
		t.Fatalf("%q", text)
	}
	// A recogniser that cannot start is "unavailable", so the next engine can try.
	s, _ = scriptedSpeech("err:not authorized")
	if _, err := runOSSession(context.Background(), listenOpts{Until: "signal"}, s, none, time.Millisecond); !errors.Is(err, errSpeechUnavailable) {
		t.Fatalf("err = %v", err)
	}
}

type failingEngine struct{}

func (failingEngine) Listen(context.Context, listenOpts, func(listenEvent)) (string, error) {
	return "", errors.Join(errSpeechUnavailable, errors.New("permission refused"))
}

// When the built-in engine cannot start, the recording moves to the next engine.
func TestFallbackWhenTheBuiltInEngineCannotStart(t *testing.T) {
	_, env := whisperTestHome(t, "AOS_WHISPER_SERVER", filepath.Join(t.TempDir(), "missing"))
	var stderr bytes.Buffer
	c := &cli.Ctx{GOOS: "darwin", Env: env, Stderr: &stderr}
	o := listenOpts{Until: "signal", BaseURL: "http://127.0.0.1:1/v1", Max: time.Second}
	f := &fallbackEngine{first: failingEngine{}, c: c, o: &o}
	_, err := f.Listen(context.Background(), o, func(listenEvent) {})
	var ee *cli.ExitError
	if !errors.As(err, &ee) || ee.Message != whisperNoEngine {
		t.Fatalf("err = %v", err) // nothing else is installed here: the one actionable line
	}
	o.Engine = engineOS // asked for by name: no silent switch
	_, err = f.Listen(context.Background(), o, func(listenEvent) {})
	if !errors.As(err, &ee) || !strings.Contains(ee.Message, "permission refused") {
		t.Fatalf("err = %v", err)
	}
}
