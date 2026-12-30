package show

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// The copy of the test binary shows no window: AOS_SHOW_FAKE says what happens in it. A variable is set
// before any init runs.
var _ = func() bool {
	do := os.Getenv("AOS_SHOW_FAKE")
	if do == "" {
		return false
	}
	fmt.Println("another package prints at start-up")
	window = func(v view, shown func(), quit <-chan struct{}) (string, error) {
		if do == "broken" {
			return "", errors.New("no screen")
		}
		shown()
		if do == "crash" {
			fmt.Fprintln(os.Stderr, "it crashed")
			os.Exit(3)
		}
		if id, ok := strings.CutPrefix(do, "press:"); ok {
			return id, nil
		}
		<-quit
		return Closed, nil
	}
	return true
}()

func TestMain(m *testing.M) {
	if os.Getenv("AOS_SHOW_FAKE") != "" {
		fmt.Println("main ran in the copy")
		os.Exit(9)
	}
	os.Exit(m.Run())
}

var ask = Notice{Title: "Run this?", Code: "ls", Buttons: []Button{{ID: "no", Text: "No"}, {ID: "yes", Text: "Yes"}}, NeedsAll: "yes"}

func needWindows(t *testing.T) {
	if _, err := prepare(); err != nil {
		t.Skip(err)
	}
}

func TestAskReturnsThePress(t *testing.T) {
	needWindows(t)
	t.Setenv("AOS_SHOW_FAKE", "press:yes")
	a, err := Ask(context.Background(), ask)
	if err != nil || a.Answer != "yes" || !a.Pressed() || a.ID == "" {
		t.Fatalf("%+v %v", a, err)
	}
}

func TestCloseAndCancel(t *testing.T) {
	needWindows(t)
	t.Setenv("AOS_SHOW_FAKE", "wait")
	got := make(chan Answer, 2)
	n := ask
	n.On = func(a Answer) { got <- a }
	w, err := Open(context.Background(), n)
	if err != nil {
		t.Fatal(err)
	}
	a := w.Close()
	if b := <-got; a.Answer != Closed || a.Pressed() || b.Answer != Closed || b.ID != a.ID {
		t.Errorf("%+v %+v", a, b)
	}
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(300*time.Millisecond, cancel)
	if a, err := Ask(ctx, ask); a.Answer != Closed || !errors.Is(err, context.Canceled) {
		t.Errorf("%+v %v", a, err)
	}
}

func TestABrokenWindowIsAnError(t *testing.T) {
	needWindows(t)
	t.Setenv("AOS_SHOW_FAKE", "broken")
	if _, err := Open(context.Background(), ask); err == nil || !strings.Contains(err.Error(), "no screen") {
		t.Errorf("%v", err)
	}
	t.Setenv("AOS_SHOW_FAKE", "crash")
	if a, err := Ask(context.Background(), ask); a.Answer != Closed || err == nil || !strings.Contains(err.Error(), "it crashed") {
		t.Errorf("%+v %v", a, err)
	}
}

// A press that races with Close: one result, the same everywhere, and On is called once.
func TestOneResult(t *testing.T) {
	for range 300 {
		calls := make(chan Answer, 3)
		w := &Window{id: "n", done: make(chan struct{}), stop: func() {}, on: func(a Answer) { calls <- a }}
		go w.finish("yes", nil)
		a := w.Close()
		b, _ := w.Wait()
		if c := <-calls; a.Answer != b.Answer || a.Answer != c.Answer {
			t.Fatalf("%s %s %s", a.Answer, b.Answer, c.Answer)
		}
		w.finish("no", nil)
		if len(calls) != 0 {
			t.Fatal("On was called twice")
		}
	}
}

func TestCheck(t *testing.T) {
	for name, change := range map[string]func(*Notice){
		"no title":      func(n *Notice) { n.Title = " " },
		"no such":       func(n *Notice) { n.NeedsAll = "maybe" },
		"twice":         func(n *Notice) { n.Buttons[1].ID = "no" },
		"reserved":      func(n *Notice) { n.Buttons[1].ID = Timeout },
		"shape":         func(n *Notice) { n.Shape = "square" },
		"position":      func(n *Notice) { n.Position = "up" },
		"badge":         func(n *Notice) { n.Badge = "ABC" },
		"below zero":    func(n *Notice) { n.Timeout = -1 },
		"five buttons":  func(n *Notice) { n.Buttons = make([]Button, 5) },
		"empty caption": func(n *Notice) { n.Buttons[0].Text = "" },
	} {
		n := ask
		n.Buttons = append([]Button{}, ask.Buttons...)
		change(&n)
		if n.check() == nil {
			t.Errorf("%s was taken", name)
		}
	}
	n := ask
	if err := n.check(); err != nil || n.Shape != "pebble" || n.Position != defaultPosition {
		t.Errorf("%+v %v", n, err)
	}
}
