package groups

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"sync"
	"time"

	"github.com/muthuishere/aos/internal/cli"
)

// Which speech recognition `aos listen` uses (--engine, AOS_LISTEN_ENGINE):
//
//	os       the recognition built into the computer; it reads the microphone itself
//	whisper  Whisper, downloaded and run by aos on this machine (listen_whisper.go)
//	http     a speech server by URL (--base-url); the microphone is read through ffmpeg
//
// Not given: os where it can run, else whisper when installed, else http.
// When the first choice cannot start, the next is used and stderr says which.

const (
	engineOS      = "os"
	engineWhisper = "whisper"
	engineHTTP    = "http"
)

// speechEngine hears the microphone and recognises by itself. It emits partial
// events while the person speaks and returns the final text when its stop
// condition (o.Until, o.Max) is met or ctx ends; "" when nobody spoke.
type speechEngine interface {
	Listen(ctx context.Context, o listenOpts, emit func(listenEvent)) (string, error)
}

// errSpeechUnavailable: the engine could not start (no permission, no
// recogniser). Nothing was heard, so the next engine may try.
var errSpeechUnavailable = errors.New("speech engine unavailable")

func parseEngine(v string) (string, error) {
	switch v {
	case "", engineOS, engineWhisper, engineHTTP:
		return v, nil
	}
	return "", fmt.Errorf("--engine must be os, whisper or http, got %q", v)
}

// engineOrder is what to try, first to last.
func engineOrder(explicit string, osOK, whisperOK bool) []string {
	if explicit != "" {
		return []string{explicit}
	}
	var order []string
	if osOK {
		order = append(order, engineOS)
	}
	if whisperOK {
		order = append(order, engineWhisper)
	}
	return append(order, engineHTTP)
}

var engineSaid sync.Once

// listenEngine picks the engine for one recording. It returns a speechEngine
// that records by itself (os), or nil after pointing o at the speech server to
// use (whisper, http) — the caller then records through ffmpeg as before.
func listenEngine(ctx context.Context, c *cli.Ctx, o *listenOpts) (speechEngine, error) {
	if o.Sim != nil && o.Engine != engineWhisper {
		return nil, nil // a simulated microphone works as it always did
	}
	eng, note := osSpeech(c.Env)
	if o.noOS {
		eng, note = nil, "it could not start"
	}
	if o.Sim != nil || o.File != "" {
		if o.Engine == engineOS {
			return nil, errors.New("--engine=os listens to the microphone only; use whisper or a speech server for a file")
		}
		eng = nil
	}
	h, herr := whisperAt(c.Env)
	order := engineOrder(o.Engine, eng != nil, herr == nil && h.installed())
	said := func(name, why string) {
		if o.Engine == "" && why != "" {
			engineSaid.Do(func() { fmt.Fprintf(c.Stderr, "aos listen: %s; using %s\n", why, name) })
		}
	}
	why := ""
	if eng == nil && (c.GOOS == "darwin" || c.GOOS == "windows") && o.File == "" && o.Sim == nil {
		why = "built-in speech is not available (" + note + ")"
	}
	for _, name := range order {
		switch name {
		case engineOS:
			if eng == nil {
				return nil, &cli.ExitError{Code: 2, Message: "built-in speech is not available: " + note + `; try "aos listen whisper install"`}
			}
			return &fallbackEngine{first: eng, c: c, o: o}, nil
		case engineWhisper:
			if herr != nil {
				return nil, herr
			}
			u, err := h.ensure(ctx)
			if err != nil {
				if o.Engine == "" {
					why = "Whisper did not start (" + err.Error() + ")"
					continue
				}
				return nil, err
			}
			o.BaseURL, o.Key = u, ""
			said("Whisper on this machine", why)
			return nil, nil
		case engineHTTP:
			if o.Engine == "" && !o.URLSet && !listenServerUp(o.BaseURL) {
				return nil, &cli.ExitError{Code: 2, Message: whisperNoEngine}
			}
			said("the speech server at "+o.BaseURL, why)
			return nil, nil
		}
	}
	return nil, &cli.ExitError{Code: 2, Message: whisperNoEngine}
}

// fallbackEngine runs the built-in engine and, when that one cannot start
// (permission refused), hands the recording to the next engine once.
type fallbackEngine struct {
	first speechEngine
	c     *cli.Ctx
	o     *listenOpts
}

func (f *fallbackEngine) Listen(ctx context.Context, o listenOpts, emit func(listenEvent)) (string, error) {
	text, err := f.first.Listen(ctx, o, emit)
	if err == nil || !errors.Is(err, errSpeechUnavailable) {
		return text, err
	}
	if o.Engine == engineOS {
		return "", &cli.ExitError{Code: 2, Message: err.Error() + `; try "aos listen whisper install"`}
	}
	next := o
	next.Engine, next.noOS = "", true
	engineSaid.Do(func() { fmt.Fprintf(f.c.Stderr, "aos listen: %v; trying the next speech engine\n", err) })
	return recordMic(ctx, f.c, next, sayWith(next), emit)
}

// listenServerUp: does anything accept connections at a local speech server URL?
func listenServerUp(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || !localHost(u) {
		return true // a remote server is not probed; the request itself reports
	}
	port := u.Port()
	if port == "" {
		port = "80"
	}
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(u.Hostname(), port), 400*time.Millisecond)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

// osSession is a running built-in recogniser: poll returns everything heard so
// far, whether the recogniser has finished, and its error.
type osSession struct {
	poll func() (text string, final bool, err error)
	stop func() // no more audio; the recogniser finishes what it has
}

// runOSSession turns a polled recogniser into listen events: a partial each
// time the text grows, and the final text at the stop condition.
func runOSSession(ctx context.Context, o listenOpts, s osSession, emit func(listenEvent), every time.Duration) (string, error) {
	start := time.Now()
	last, lastChange := "", time.Now()
	tick := time.NewTicker(every)
	defer tick.Stop()
	ended := false
	for !ended {
		select {
		case <-ctx.Done():
			ended = true
		case <-tick.C:
		}
		text, final, err := s.poll()
		if err != nil && text == "" {
			s.stop()
			if last == "" && time.Since(start) < 2*time.Second {
				return "", fmt.Errorf("%w: %v", errSpeechUnavailable, err)
			}
			return last, nil // "no speech detected" after silence is not a failure
		}
		if text != "" && text != last {
			last, lastChange = text, time.Now()
			if !final && !ended {
				emit(listenEvent{Event: "partial", Text: text})
			}
		}
		switch {
		case final:
			s.stop()
			return last, nil
		case o.Max > 0 && time.Since(start) >= o.Max,
			o.Until == "duration" && time.Since(start) >= o.For,
			o.Until == "silence" && last != "" && time.Since(lastChange) >= o.silenceFor():
			ended = true
		}
	}
	s.stop()
	// The recogniser settles the last words after the audio ends.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		text, final, err := s.poll()
		if text != "" {
			last = text
		}
		if final || err != nil {
			break
		}
		time.Sleep(every)
	}
	return last, nil
}

func init() {
	register(func(r *cli.Registry) {
		r.Add(&cli.Command{
			Group: "listen", Name: "engines",
			Summary: "Which speech recognition this machine can use, and which one `aos listen` picks",
			Args:    "[--json]",
			Examples: []string{
				"aos listen engines --json     # {\"os\":{\"available\":…,\"note\":\"…\"},\"whisper\":{\"installed\":…},\"default\":\"os|whisper|http\"}",
				"aos listen --engine=os        # the recognition built into the computer (nothing to install)",
				"aos listen --engine=whisper   # Whisper run by aos on this machine: `aos listen whisper install` first",
				"aos listen --engine=http --base-url=http://127.0.0.1:8178/v1   # a speech server you run",
				"# not given: os where available, else whisper when installed, else http. AOS_LISTEN_ENGINE sets it.",
			},
			Run: runListenEngines,
		})
	})
}

type enginesReport struct {
	OS struct {
		Available bool   `json:"available"`
		Note      string `json:"note"`
	} `json:"os"`
	Whisper struct {
		Installed bool `json:"installed"`
	} `json:"whisper"`
	Default string `json:"default"`
}

func runListenEngines(c *cli.Ctx, args []string) error {
	set, err := parseArgs(args)
	if err != nil {
		return err
	}
	if err := set.Reject("json"); err != nil {
		return err
	}
	var rep enginesReport
	eng, note := osSpeech(c.Env)
	rep.OS.Available, rep.OS.Note = eng != nil, note
	if h, err := whisperAt(c.Env); err == nil {
		rep.Whisper.Installed = h.installed()
	}
	rep.Default = engineOrder("", rep.OS.Available, rep.Whisper.Installed)[0]
	if set.Has("json") {
		return json.NewEncoder(c.Stdout).Encode(rep)
	}
	yes := map[bool]string{true: "yes", false: "no"}
	c.Println("built-in (os):  " + yes[rep.OS.Available] + "  " + note)
	c.Println("whisper:        " + yes[rep.Whisper.Installed] + map[bool]string{true: "", false: "  run `aos listen whisper install` (about 150 MB)"}[rep.Whisper.Installed])
	c.Println("default:        " + rep.Default)
	return nil
}
