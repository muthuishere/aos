package groups

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/muthuishere/aos/internal/engine"
)

// fakeTabShare is a tab share whose OS is a script: the window "w1" shows
// the page at 100,200 sized 800x600, titled "Docs".
type fakeTabShare struct {
	*tabShare
	title    string // the window's current title
	active   bool   // the shared tab is the one its window shows
	front    string
	sent     []string
	captured int
}

func newFakeTabShare(control bool) *fakeTabShare {
	f := &fakeTabShare{title: "Docs", active: true, front: "other"}
	s := newTabShare("chrome:1:2", control, nil)
	s.goos = "windows"
	s.resolve = func(id string) (Tab, engine.Window, error) {
		if !f.active {
			return Tab{}, engine.Window{}, fmt.Errorf("%s is not the tab its window is showing", id)
		}
		return Tab{ID: id, Title: "Docs"}, engine.Window{ID: "w1", Title: f.title, Bounds: engine.Rect{X: 90, Y: 120, W: 820, H: 690}}, nil
	}
	s.webArea = func(engine.Window) (engine.Rect, error) { return engine.Rect{X: 100, Y: 200, W: 800, H: 600}, nil }
	s.capture = func(engine.Window, engine.Rect, string) error { f.captured++; return nil }
	s.titleOf = func(string) (string, bool) { return f.title, true }
	s.front = func() string { return f.front }
	s.focus = func(id string) error { f.front = id; return nil }
	s.click = func(x, y int, double bool) error {
		f.sent = append(f.sent, fmt.Sprintf("click %d,%d", x, y))
		return nil
	}
	s.typeIn = func(t string) error { f.sent = append(f.sent, "text "+t); return nil }
	s.press = func(c string) error { f.sent = append(f.sent, "key "+c); return nil }
	f.tabShare = s
	s.refresh()
	return f
}

// Clicks are mapped from the page's own top-left, the window is raised
// first, and a click outside the page or with another button is refused.
func TestTabShareClickIsConfinedToThePage(t *testing.T) {
	f := newFakeTabShare(true)
	if err := f.Input(engine.RemoteInput{Type: "click", X: 10, Y: 20}); err != nil {
		t.Fatal(err)
	}
	if f.front != "w1" || len(f.sent) != 1 || f.sent[0] != "click 110,220" {
		t.Fatalf("front %q sent %v", f.front, f.sent)
	}
	for _, a := range []engine.RemoteInput{
		{Type: "click", X: 800, Y: 10},
		{Type: "click", X: -1, Y: 10},
		{Type: "click", X: 10, Y: 600},
		{Type: "click", X: 10, Y: 10, Button: "right"},
		{Type: "move", X: 10, Y: 10},
	} {
		if err := f.Input(a); err == nil {
			t.Errorf("%+v was allowed", a)
		}
	}
	if len(f.sent) != 1 {
		t.Fatalf("refused input reached the desktop: %v", f.sent)
	}
}

func TestTabShareViewOnlyRefusesInput(t *testing.T) {
	f := newFakeTabShare(false)
	if err := f.Input(engine.RemoteInput{Type: "text", Text: "hi"}); !errors.Is(err, engine.ErrRemoteViewOnly) {
		t.Fatalf("got %v", err)
	}
	if len(f.sent) != 0 || f.front != "other" {
		t.Fatal("a view-only share touched the desktop")
	}
}

// Switching the window to another tab pauses at the very next frame (the
// window retitles), and the watcher keeps it paused while the tab is away.
func TestTabSharePausesWhenTheTabIsNotShowing(t *testing.T) {
	f := newFakeTabShare(true)
	if w, h, err := f.Capture("x.png"); err != nil || w != 800 || h != 600 {
		t.Fatalf("live capture: %d %d %v", w, h, err)
	}
	f.title, f.active = "Inbox (3)", false
	if _, _, err := f.Capture("x.png"); !errors.Is(err, engine.ErrRemotePaused) {
		t.Fatalf("frame after a tab switch: %v", err)
	}
	f.refresh()
	st := f.State()
	if !st.Paused || strings.Contains(st.Reason, "Inbox") {
		t.Fatalf("state %+v (must pause, and never name the other tab)", st)
	}
	if err := f.Input(engine.RemoteInput{Type: "text", Text: "x"}); !errors.Is(err, engine.ErrRemotePaused) {
		t.Fatalf("input while paused: %v", err)
	}
	if f.captured != 1 {
		t.Fatalf("captured %d frames, want only the live one", f.captured)
	}
	f.title, f.active = "Docs", true
	f.refresh()
	if _, _, err := f.Capture("x.png"); err != nil {
		t.Fatalf("after switching back: %v", err)
	}
}

// A switch that lands while the frame is being captured throws the frame away.
func TestTabShareDiscardsAFrameTakenDuringASwitch(t *testing.T) {
	f := newFakeTabShare(true)
	f.capture = func(engine.Window, engine.Rect, string) error { f.title = "Bank"; return nil }
	if _, _, err := f.Capture("x.png"); !errors.Is(err, engine.ErrRemotePaused) {
		t.Fatalf("got %v", err)
	}
}

// The page area is clipped to the window, so a page that reports itself
// larger than its window cannot pull in pixels beyond it.
func TestTabShareClipsThePageToTheWindow(t *testing.T) {
	f := newFakeTabShare(true)
	f.webArea = func(engine.Window) (engine.Rect, error) { return engine.Rect{X: 0, Y: 200, W: 5000, H: 600}, nil }
	f.refresh()
	if st := f.State(); st.Width != 820 {
		t.Fatalf("width %d, want the window's 820", st.Width)
	}
}

func TestAllowTabKey(t *testing.T) {
	for combo, want := range map[string]string{
		"enter": "enter", "shift+tab": "shift+tab", "a": "a", "backspace": "backspace",
		"cmd+c": "ctrl+c", "ctrl+v": "ctrl+v", "ctrl+shift+z": "ctrl+shift+z",
	} {
		if got, ok := allowTabKey(combo, "windows"); !ok || got != want {
			t.Errorf("windows %q: got %q %v, want %q", combo, got, ok, want)
		}
	}
	if got, ok := allowTabKey("ctrl+a", "darwin"); !ok || got != "cmd+a" {
		t.Errorf("darwin ctrl+a: got %q %v", got, ok)
	}
	for _, combo := range []string{
		"cmd+l", "ctrl+t", "ctrl+w", "ctrl+tab", "ctrl+shift+tab", "cmd+q", "alt+left", "alt+f4",
		"f6", "cmd+ctrl+c", "ctrl+n", "cmd+1", "", "win+r", "ctrl+shift+n",
	} {
		if got, ok := allowTabKey(combo, "windows"); ok {
			t.Errorf("%q allowed as %q", combo, got)
		}
	}
}
