package groups

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/muthuishere/aos/internal/cli"
)

const tapKeys = modCtrl | modAlt

// tap presses the shortcut and lets go once holdLoop has polled the press
// (an 8ms sleep can finish between 15.6ms timer ticks on Windows).
func (b *board) tap() {
	b.press(tapKeys)
	b.waitPoll()
	b.press(0)
	b.waitPoll()
}

// tapDeps is the board in tap mode. The microphone ends by itself, as a pause
// after speech does: it says `says` when `spoken` is closed.
func (b *board) tapDeps(spoken <-chan struct{}) holdDeps {
	d := b.deps()
	d.tap, d.timeout, d.second = true, 5*time.Second, time.Second
	d.record = func(ctx context.Context, partial func(string)) (string, error) {
		b.mu.Lock()
		b.records++
		p, says := b.partial, b.says
		b.mu.Unlock()
		if p != "" {
			partial("") // speech starts
			partial(p)
		}
		select {
		case <-ctx.Done():
			if p == "" {
				return "", nil // cut off before anything was said
			}
			return p, nil // the words so far
		case <-spoken:
			return says, nil
		}
	}
	return d
}

func TestTapListensAndEndsWhenThePersonStops(t *testing.T) {
	b := &board{says: "open slack", partial: "open"}
	spoken := make(chan struct{})
	runHold(t, b, b.tapDeps(spoken), func() {
		b.tap() // one press, nothing held
		b.until(t, "open")
		close(spoken) // the pause after the words
		b.until(t, "open slack")
	})
	if !reflect.DeepEqual(b.heard, []string{"open slack"}) {
		t.Fatalf("heard %q", b.heard)
	}
	if got := b.shown(); got[0] != "Listening · 5s" {
		t.Fatalf("the first thing on screen must be listening with the time left, got %q", got)
	}
}

func TestTapGivesUpWhenNothingIsSaidAndWaitsForTheNextTap(t *testing.T) {
	b := &board{}
	d := b.tapDeps(nil)
	d.timeout, d.second = 60*time.Millisecond, 20*time.Millisecond
	var stages []string
	d.stage = func(e, _ string) { b.mu.Lock(); stages = append(stages, e); b.mu.Unlock() }
	var left []int
	d.left = func(e string, n int) {
		b.mu.Lock()
		stages = append(stages, e)
		left = append(left, n)
		b.mu.Unlock()
	}
	runHold(t, b, d, func() {
		b.tap()
		b.until(t, "Heard nothing")
		b.mu.Lock()
		b.captions = nil
		b.mu.Unlock()
		b.tap() // it went back to waiting: a second tap listens again
		b.until(t, "Listening · 3s")
		b.until(t, "Heard nothing")
	})
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.records != 2 {
		t.Fatalf("listened %d times, want 2", b.records)
	}
	if len(b.heard) != 0 {
		t.Fatalf("heard %q", b.heard)
	}
	if !reflect.DeepEqual(left[:3], []int{3, 2, 1}) {
		t.Fatalf("seconds left %v, want 3 2 1", left)
	}
	if got := strings.Join(stages[:4], " "); got != "listening countdown countdown timeout" {
		t.Fatalf("stages %q", stages)
	}
}

func TestTapCountdownStopsOnceSpeechStarts(t *testing.T) {
	b := &board{says: "hello", partial: "hel"}
	d := b.tapDeps(nil)
	d.timeout, d.second = 40*time.Millisecond, 20*time.Millisecond
	runHold(t, b, d, func() {
		b.tap()
		b.until(t, "hel")
		time.Sleep(120 * time.Millisecond) // well past the timeout: speech keeps it listening
		for _, c := range b.shown() {
			if c == "Heard nothing" {
				t.Errorf("gave up while the person was speaking: %q", b.shown())
			}
		}
		b.tap() // ends it
		b.until(t, "hel")
	})
	if !reflect.DeepEqual(b.heard, []string{"hel"}) {
		t.Fatalf("heard %q", b.heard)
	}
}

func TestSecondTapWhileListeningEndsAtOnceWithTheWordsSoFar(t *testing.T) {
	b := &board{says: "never reached", partial: "open slack and"}
	var got string
	d := b.tapDeps(nil)
	acted := make(chan struct{})
	d.act = func(_ context.Context, text string) (string, error) {
		got = text
		close(acted)
		return "ok", nil
	}
	runHold(t, b, d, func() {
		b.tap()
		b.until(t, "open slack and")
		b.tap()
		<-acted
		b.until(t, "ok")
	})
	if got != "open slack and" {
		t.Fatalf("acted on %q", got)
	}
	if b.records != 1 {
		t.Fatalf("the tap that ended the listening started another: %d recordings", b.records)
	}
}

func TestTapWhileWorkingStopsTheWork(t *testing.T) {
	b := &board{says: "do it", partial: "do"}
	spoken := make(chan struct{})
	close(spoken)
	d := b.tapDeps(spoken)
	stopped := make(chan struct{})
	d.act = func(ctx context.Context, _ string) (string, error) {
		<-ctx.Done()
		close(stopped)
		return "", ctx.Err()
	}
	runHold(t, b, d, func() {
		b.tap()
		b.until(t, "Working: do it")
		b.tap()
		<-stopped
		b.until(t, "Stopped")
	})
}

func TestTapIgnoresABiggerShortcut(t *testing.T) {
	b := &board{says: "x"}
	runHold(t, b, b.tapDeps(nil), func() {
		b.press(tapKeys)
		time.Sleep(5 * time.Millisecond)
		b.press(tapKeys | modShift) // ctrl+alt+shift is somebody else's shortcut
		time.Sleep(5 * time.Millisecond)
		b.press(0)
		time.Sleep(30 * time.Millisecond)
	})
	if b.records != 0 || strings.Join(b.shown(), "") != "" {
		t.Fatalf("listened %d times, showed %q", b.records, b.shown())
	}
}

func TestSecondsLeftAndListeningLine(t *testing.T) {
	s := time.Second
	for _, c := range []struct {
		left time.Duration
		want int
	}{{8 * s, 8}, {7*s + 1, 8}, {7 * s, 7}, {1, 1}, {0, 0}, {-s, 0}} {
		if got := secondsLeft(c.left, s); got != c.want {
			t.Errorf("secondsLeft(%v) = %d, want %d", c.left, got, c.want)
		}
	}
	if got := secondsLeft(100*time.Millisecond, 40*time.Millisecond); got != 3 { // a sped-up simulation
		t.Errorf("sped up: %d", got)
	}
	if listeningLine(6) != "Listening · 6s" || listeningLine(0) != "Listening…" {
		t.Errorf("%q %q", listeningLine(6), listeningLine(0))
	}
}

func TestIndicatorArguments(t *testing.T) {
	for _, c := range []struct {
		mode, icon string
		want       []string
	}{
		{indicatorIcon, "mic", []string{"subtitle", "show", "--seconds=180", "--icon=mic", "Listening · 6s"}},
		{indicatorIcon, "working", []string{"subtitle", "show", "--seconds=180", "--icon=working", "Listening · 6s"}},
		{indicatorIcon, "", []string{"subtitle", "show", "--seconds=180", "Listening · 6s"}},
		{indicatorText, "mic", []string{"subtitle", "show", "--seconds=180", "Listening · 6s"}},
	} {
		if got := captionArgs(c.mode, c.icon, "Listening · 6s", 180); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s/%s: %q", c.mode, c.icon, got)
		}
	}
	// The icon is one `subtitle show` knows.
	opts, _, _, err := subtitleOptions(captionArgs(indicatorIcon, "mic", "hi", 3)[2:])
	if err != nil || opts.Icon != "mic" || opts.Text != "hi" {
		t.Fatalf("%+v %v", opts.Icon, err)
	}
}

func TestParseListenTap(t *testing.T) {
	c := &cli.Ctx{GOOS: "linux", Env: func(string) string { return "" }}
	o, err := parseListen(c, []string{"--tap=ctrl+alt"})
	if err != nil {
		t.Fatal(err)
	}
	if !o.Tap || o.Hold.Mods != tapKeys || o.Until != "silence" || o.Silence != 1500*time.Millisecond ||
		o.Timeout != 8*time.Second || o.Indicator != indicatorIcon || o.Max != listenDefaultMax || o.Partial == 0 {
		t.Fatalf("defaults: %+v", o)
	}
	o, err = parseListen(c, []string{"--tap=ctrl+alt+space", "--silence=900ms", "--timeout=5s", "--max=30s", "--indicator=text", "--type"})
	if err != nil {
		t.Fatal(err)
	}
	if o.Silence != 900*time.Millisecond || o.Timeout != 5*time.Second || o.Max != 30*time.Second || o.Indicator != indicatorText || !o.Type || o.Hold.Key != "space" {
		t.Fatalf("%+v", o)
	}
	if o, err = parseListen(c, []string{"--hold=ctrl+alt"}); err != nil || o.Tap || o.Indicator != indicatorIcon || o.Until != "signal" {
		t.Fatalf("hold: %+v %v", o, err)
	}
	if o, err = parseListen(c, []string{"--hold=ctrl+alt", "--no-caption"}); err != nil || o.Indicator != indicatorOff || o.Caption {
		t.Fatalf("--no-caption is --indicator=off: %+v %v", o, err)
	}
	if o, err = parseListen(c, []string{"--tap=ctrl+alt", "--indicator=off"}); err != nil || o.Caption {
		t.Fatalf("off: %+v %v", o, err)
	}
	if o, err = parseListen(c, []string{"--until=silence", "--silence=2s"}); err != nil || o.silenceFor() != 2*time.Second {
		t.Fatalf("--silence with --until=silence: %+v %v", o, err)
	}
	for _, bad := range [][]string{
		{"--hold=ctrl+alt", "--tap=ctrl+alt"},
		{"--tap=a"},
		{"--tap=ctrl+alt", "--until=silence"},
		{"--tap=ctrl+alt", "--indicator=big"},
		{"--tap=ctrl+alt", "--silence=100ms"},
		{"--tap=ctrl+alt", "--timeout=soon"},
		{"--tap=ctrl+alt", "--no-caption", "--indicator=icon"},
		{"--hold=ctrl+alt", "--timeout=5s"},
		{"--timeout=5s"},
		{"--silence=2s"},
		{"--indicator=text"},
	} {
		if _, err := parseListen(c, bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
	if _, err := parseListen(c, []string{"--tap=a"}); err == nil || !strings.Contains(err.Error(), "--tap") {
		t.Errorf("the message must name --tap: %v", err)
	}
}

func TestHoldScriptTap(t *testing.T) {
	s, err := parseHoldScript("wait 300ms, tap, wait 6s", 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.steps) != 3 || !s.steps[1].hold || s.steps[1].d != simTapFor || s.total != 300*time.Millisecond+simTapFor+6*time.Second {
		t.Fatalf("%+v", s)
	}
	if _, err := parseHoldScript("tap 2s", 1); err == nil {
		t.Error("`tap 2s` was accepted")
	}
}

func simEvents(t *testing.T, out string) (seen []string, all []listenEvent) {
	t.Helper()
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		var e listenEvent
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatalf("stdout must be JSON events only, got %q", line)
		}
		all = append(all, e)
		if len(seen) == 0 || seen[len(seen)-1] != e.Event {
			seen = append(seen, e.Event)
		}
	}
	return seen, all
}

func TestListenSimulateTapJSONStages(t *testing.T) {
	var out, errOut lockedBuf
	c := &cli.Ctx{GOOS: "linux", Stdout: &out, Stderr: &errOut, Env: simEnv()}
	if err := runListenSimulate(c, []string{"open slack and reply", "--tap", "--indicator=off", "--json", "--", "printf", "did %s"}); err != nil {
		t.Fatal(err)
	}
	seen, all := simEvents(t, out.String())
	got := strings.Join(seen, " ")
	// The countdown may tick before the first word; the rest is fixed.
	if got = strings.Replace(got, "listening countdown", "listening", 1); got != "listening partial final working result end" {
		t.Fatalf("stages: %s\n%s", got, out.String())
	}
	if all[0].Event != "listening" || all[0].TimeoutS != 8 {
		t.Fatalf("listening must carry the timeout: %+v", all[0])
	}
	if r := all[len(all)-2]; r.Event != "result" || r.Text != "did open slack and reply" {
		t.Fatalf("result %+v", r)
	}
	if !strings.Contains(errOut.String(), "[caption] Listening · 8s") || !strings.Contains(errOut.String(), "[caption] Working: open slack and reply") {
		t.Fatalf("captions:\n%s", errOut.String())
	}
}

func TestListenSimulateTapNobodySpeaks(t *testing.T) {
	var out, errOut lockedBuf
	c := &cli.Ctx{GOOS: "linux", Stdout: &out, Stderr: &errOut, Env: simEnv()}
	if err := runListenSimulate(c, []string{"...", "--tap", "--timeout=3s", "--indicator=off", "--json"}); err != nil {
		t.Fatal(err)
	}
	seen, all := simEvents(t, out.String())
	if got := strings.Join(seen, " "); got != "listening countdown timeout end" {
		t.Fatalf("stages: %s\n%s", got, out.String())
	}
	var left []int
	for _, e := range all {
		if e.TimeoutS > 0 {
			left = append(left, e.TimeoutS)
		}
	}
	if !reflect.DeepEqual(left, []int{3, 2, 1}) {
		t.Fatalf("seconds left %v", left)
	}
	if !strings.Contains(errOut.String(), "[caption] Heard nothing") {
		t.Fatalf("captions:\n%s", errOut.String())
	}
}

// A scripted tap with a real (simulated) microphone: silence after the words ends it.
func TestScriptedTapEndsOnSilence(t *testing.T) {
	var out, errOut lockedBuf
	c := &cli.Ctx{GOOS: "linux", Stdout: &out, Stderr: &errOut, Env: simEnv("AOS_HOLD_SIM", "wait 300ms, tap, wait 6s")}
	if err := runListen(c, []string{"--tap=ctrl+alt", "--mic=sim:what time is it", "--indicator=off"}); err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(out.String()); got != "what time is it" {
		t.Fatalf("printed %q\n%s", got, errOut.String())
	}
}
