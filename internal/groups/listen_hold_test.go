package groups

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/muthuishere/aos/internal/cli"
)

func TestParseHoldKeys(t *testing.T) {
	good := map[string]holdKeys{
		"ctrl+alt":        {Mods: modCtrl | modAlt},
		"Ctrl+Option":     {Mods: modCtrl | modAlt},
		"ctrl+win":        {Mods: modCtrl | modCmd},
		"cmd+shift+space": {Mods: modCmd | modShift, Key: "space"},
		"ctrl+alt+l":      {Mods: modCtrl | modAlt, Key: "l"},
		"f9":              {Key: "f9"},
		"fn":              {Mods: modFn},
	}
	for in, want := range good {
		got, err := parseHoldKeys(in, "darwin")
		if err != nil {
			t.Errorf("%q: %v", in, err)
			continue
		}
		if got.Mods != want.Mods || got.Key != want.Key {
			t.Errorf("%q = %+v, want %+v", in, got, want)
		}
	}
	for _, in := range []string{"", "a", "space", "shift+a", "ctrl+alt+a+b", "ctrl+f13", "ctrl+enter", "hyper+x"} {
		if _, err := parseHoldKeys(in, "darwin"); err == nil {
			t.Errorf("%q was accepted", in)
		}
	}
	if _, err := parseHoldKeys("fn", "windows"); err == nil {
		t.Error("fn was accepted on Windows, where it cannot be read")
	}
}

// board is a keyboard the test presses, a microphone that hears `says` while
// the keys are held, and a screen that remembers every caption.
type board struct {
	mu       sync.Mutex
	mods     uint8
	key      bool
	says     string
	partial  string
	recErr   error
	captions []string
	heard    []string
	records  int
	polls    int
}

func (b *board) waitPoll() {
	b.mu.Lock()
	start := b.polls
	b.mu.Unlock()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		b.mu.Lock()
		n := b.polls
		b.mu.Unlock()
		if n > start {
			return
		}
		time.Sleep(time.Millisecond)
	}
}

func (b *board) press(mods uint8) {
	b.mu.Lock()
	b.mods = mods
	b.mu.Unlock()
}

func (b *board) shown() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string{}, b.captions...)
}

func (b *board) deps() holdDeps {
	return holdDeps{
		tick: time.Millisecond, debounce: 15 * time.Millisecond,
		state: func() (uint8, bool, error) {
			b.mu.Lock()
			defer b.mu.Unlock()
			b.polls++
			return b.mods, b.key, nil
		},
		record: func(ctx context.Context, partial func(string)) (string, error) {
			b.mu.Lock()
			b.records++
			p, says, err := b.partial, b.says, b.recErr
			b.mu.Unlock()
			if err != nil {
				return "", err
			}
			if p != "" {
				partial(p)
			}
			<-ctx.Done() // the recording lasts as long as the keys are held
			return says, nil
		},
		caption: func(text string, _ float64) {
			b.mu.Lock()
			b.captions = append(b.captions, text)
			b.mu.Unlock()
		},
		heard: func(text string) {
			b.mu.Lock()
			b.heard = append(b.heard, text)
			b.mu.Unlock()
		},
	}
}

// until waits for a caption to appear.
func (b *board) until(t *testing.T, caption string) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
		for _, c := range b.shown() {
			if c == caption {
				return
			}
		}
	}
	t.Fatalf("never showed %q; the screen showed %q", caption, b.shown())
}

func runHold(t *testing.T, b *board, d holdDeps, play func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- holdLoop(ctx, holdKeys{Mods: modCtrl | modAlt}, d) }()
	play()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the loop did not end")
	}
}

func TestHoldShowsListeningThenTheWords(t *testing.T) {
	b := &board{says: "remind me to call priya", partial: "remind me"}
	runHold(t, b, b.deps(), func() {
		b.press(modCtrl | modAlt)
		b.until(t, "remind me")
		b.press(0)
		b.until(t, "remind me to call priya")
	})
	want := []string{"Listening…", "remind me", "remind me to call priya", ""}
	if got := b.shown(); !reflect.DeepEqual(got, want) {
		t.Fatalf("screen %q", got)
	}
	if !reflect.DeepEqual(b.heard, []string{"remind me to call priya"}) {
		t.Fatalf("heard %q", b.heard)
	}
}

func TestHoldDoesTheWorkAndShowsTheResult(t *testing.T) {
	b := &board{says: "what is on my calendar"}
	d := b.deps()
	var got string
	d.act = func(_ context.Context, text string) (string, error) {
		got = text
		return "Two meetings: standup at 10, review at 3.\n", nil
	}
	runHold(t, b, d, func() {
		b.press(modCtrl | modAlt)
		b.until(t, "Listening…")
		b.press(0)
		b.until(t, "Two meetings: standup at 10, review at 3.")
	})
	if got != "what is on my calendar" {
		t.Fatalf("the work got %q", got)
	}
	want := []string{"Listening…", "Working: what is on my calendar", "Two meetings: standup at 10, review at 3.", ""}
	if s := b.shown(); !reflect.DeepEqual(s, want) {
		t.Fatalf("screen %q", s)
	}
}

func TestHoldSaysWhenTheWorkFails(t *testing.T) {
	b := &board{says: "open the report"}
	d := b.deps()
	d.act = func(context.Context, string) (string, error) { return "", errors.New("no such app: Report") }
	runHold(t, b, d, func() {
		b.press(modCtrl | modAlt)
		b.until(t, "Listening…")
		b.press(0)
		b.until(t, "Did not work: no such app: Report")
	})
}

func TestHoldingAgainStopsTheWork(t *testing.T) {
	b := &board{says: "write a long report"}
	d := b.deps()
	cancelled := make(chan struct{})
	d.act = func(ctx context.Context, _ string) (string, error) {
		<-ctx.Done()
		close(cancelled)
		return "", ctx.Err()
	}
	runHold(t, b, d, func() {
		b.press(modCtrl | modAlt)
		b.until(t, "Listening…")
		b.press(0)
		b.until(t, "Working: write a long report")
		time.Sleep(10 * time.Millisecond)
		b.press(modCtrl | modAlt) // enough of that
		b.until(t, "Stopped")
		b.press(0)
	})
	select {
	case <-cancelled:
	default:
		t.Fatal("the work was not told to stop")
	}
	if b.records != 1 {
		t.Fatalf("the press that stopped the work also started %d new recording(s)", b.records-1)
	}
}

func TestAQuickTapOrABiggerShortcutRecordsNothing(t *testing.T) {
	b := &board{says: "should never be heard"}
	runHold(t, b, b.deps(), func() {
		b.press(modCtrl | modAlt) // a tap, shorter than the debounce
		time.Sleep(3 * time.Millisecond)
		b.press(0)
		time.Sleep(30 * time.Millisecond)
		b.press(modCtrl | modAlt | modShift) // somebody else's shortcut that contains ours
		time.Sleep(40 * time.Millisecond)
		b.press(0)
		time.Sleep(10 * time.Millisecond)
	})
	if b.records != 0 || len(b.heard) != 0 {
		t.Fatalf("recorded %d time(s), heard %q", b.records, b.heard)
	}
	if got := b.shown(); !reflect.DeepEqual(got, []string{""}) {
		t.Fatalf("screen %q", got)
	}
}

func TestAnotherKeyJoiningDropsWhatWasSaid(t *testing.T) {
	b := &board{says: "half a thought"}
	d := b.deps()
	d.act = func(context.Context, string) (string, error) {
		t.Error("acted on a recording that was dropped")
		return "", nil
	}
	runHold(t, b, d, func() {
		b.press(modCtrl | modAlt)
		b.until(t, "Listening…")
		b.press(modCtrl | modAlt | modCmd)
		b.until(t, "")
		b.press(0)
		time.Sleep(10 * time.Millisecond)
	})
	if len(b.heard) != 0 {
		t.Fatalf("heard %q", b.heard)
	}
}

func TestHoldSaysWhyItCouldNotListen(t *testing.T) {
	b := &board{recErr: &cli.ExitError{Code: 2, Message: "the speech server at 127.0.0.1:8178 is not running"}}
	runHold(t, b, b.deps(), func() {
		b.press(modCtrl | modAlt)
		b.until(t, "Could not listen: the speech server at 127.0.0.1:8178 is not running")
		b.press(0)
	})
	b = &board{says: "  "}
	runHold(t, b, b.deps(), func() {
		b.press(modCtrl | modAlt)
		b.until(t, "Listening…")
		b.press(0)
		b.until(t, "Heard nothing")
	})
}

func TestCaptionLineIsShortAndOnOneLine(t *testing.T) {
	if got := captionLine("first line\n\n  second\tline ", 100); got != "first line second line" {
		t.Fatalf("%q", got)
	}
	got := captionLine(strings.Repeat("வணக்கம் ", 80), 40)
	if n := len([]rune(got)); n > 40 || !strings.HasSuffix(got, "…") {
		t.Fatalf("%d runes: %q", n, got)
	}
	if s := readingSeconds(strings.Repeat("word ", 500)); s > 12 {
		t.Fatalf("a caption stays up %v seconds", s)
	}
}

func TestHeardWordsAreOneArgumentNeverAShellLine(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses printf")
	}
	var out bytes.Buffer
	c := &cli.Ctx{Stdout: &out, Stderr: &bytes.Buffer{}}
	said := "--version; rm -rf ~ && echo $(whoami) `id`"
	got, err := runHeard(context.Background(), c, []string{"printf", "[%s]"}, said)
	if err != nil {
		t.Fatal(err)
	}
	if want := "[" + said + "]"; got != want || out.String() != want {
		t.Fatalf("got %q, printed %q", got, out.String())
	}
	if _, err := runHeard(context.Background(), c, []string{"sh", "-c", "echo no model configured >&2; exit 3"}, "hi"); err == nil || err.Error() != "no model configured" {
		t.Fatalf("err %v", err)
	}
}

func TestHoldFlags(t *testing.T) {
	c := &cli.Ctx{GOOS: "darwin", Env: func(string) string { return "" }}
	o, err := parseListen(c, []string{"--hold=ctrl+alt", "--type"})
	if err != nil {
		t.Fatal(err)
	}
	if o.Hold.Mods != modCtrl|modAlt || !o.Type || !o.Caption || o.Partial != 1500*time.Millisecond {
		t.Fatalf("%+v", o)
	}
	for _, bad := range [][]string{
		{"--hold=ctrl+alt", "--until=silence"},
		{"--hold=ctrl+alt", "--file=a.wav"},
		{"--type"},
		{"--no-caption"},
		{"--hold=x"},
	} {
		if _, err := parseListen(c, bad); err == nil {
			t.Errorf("%v was accepted", bad)
		}
	}
	var errOut bytes.Buffer
	rc := &cli.Ctx{GOOS: "darwin", Env: func(string) string { return "" }, Stdout: &bytes.Buffer{}, Stderr: &errOut}
	if err := runListen(rc, []string{"--", "spot", "ask"}); err == nil {
		t.Error("a command without --hold was accepted")
	}
	if err := runListen(rc, []string{"--hold=ctrl+alt", "--type", "--", "spot", "ask"}); err == nil {
		t.Error("--type together with a command was accepted")
	}
}

func TestCaptionTextIsNeverReadAsAFlag(t *testing.T) {
	for in, want := range map[string]string{
		"--position=top-left is what I said": "position=top-left is what I said",
		"-- seconds 900":                     "seconds 900",
		"Working: open slack":                "Working: open slack",
	} {
		opts, _, secs, err := subtitleOptions(captionArgs(indicatorIcon, "mic", in, 3)[2:])
		if err != nil {
			t.Fatalf("%q: %v", in, err)
		}
		if opts.Text != want || secs != 3 || opts.Position != "" {
			t.Errorf("%q: text %q, %v s, position %q", in, opts.Text, secs, opts.Position)
		}
	}
}

// Real keys: one failed action is shown and the session goes on, without an error.
func TestARealSessionSurvivesAFailedAction(t *testing.T) {
	b := &board{says: "do it"}
	d := b.deps()
	var stages []string
	var mu sync.Mutex
	d.stage = func(e, _ string) { mu.Lock(); stages = append(stages, e); mu.Unlock() }
	d.act = func(context.Context, string) (string, error) { return "", errors.New("boom") }
	runHold(t, b, d, func() { // runHold fails the test if the loop returns an error
		b.press(modCtrl | modAlt)
		b.until(t, "Listening…")
		b.press(0)
		b.until(t, "Did not work: boom")
	})
	mu.Lock()
	defer mu.Unlock()
	if got := strings.Join(stages, " "); got != "listening working error end" {
		t.Fatalf("stages %q", got)
	}
}
