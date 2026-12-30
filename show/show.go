// Package show puts a window on the screen of the person at the machine and reports what they pressed.
// It never decides anything. It needs no cgo.
//
// Each window lives in a second copy of the calling program, which ends before main: see init in child.go.
package show

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// Answers that are not a button. They never mean yes.
const (
	Timeout = "timeout"
	Closed  = "closed" // Esc, Close, or the end of the context
)

// Button is one choice.
type Button struct {
	ID   string `json:"id"`
	Text string `json:"text"`
	Warn bool   `json:"warn,omitempty"` // drawn in a warning colour
}

// Notice is a card with a title, a text, code and buttons.
type Notice struct {
	Title   string   `json:"title"`
	Text    string   `json:"text,omitempty"`
	Code    string   `json:"code,omitempty"` // shown as it is, in a fixed-width font
	Buttons []Button `json:"buttons,omitempty"`
	Default string   `json:"default,omitempty"` // the button drawn filled; it is not pressed by itself

	// NeedsAll is a button that is only there when title, text and code are shown whole, and that is off
	// for the first second on screen.
	NeedsAll string `json:"needs_all,omitempty"`

	Shape    string        `json:"shape,omitempty"`    // one of Shapes; "" is the first
	Position string        `json:"position,omitempty"` // one of Positions; "" is where the system shows its own
	Badge    string        `json:"badge,omitempty"`    // one or two letters in a coloured square
	Timeout  time.Duration `json:"timeout,omitempty"`  // counted from when it is on screen; 0 is none

	// On is called once, on its own goroutine, with the one result.
	On func(Answer) `json:"-"`
}

// Shapes and Positions are the values Notice takes.
var (
	Shapes    = []string{"card"}
	Positions = []string{"top-right", "top-left", "bottom-right", "bottom-left", "center"}
)

// Answer is the one result of a window.
type Answer struct {
	ID     string            `json:"id"`     // of the window
	Answer string            `json:"answer"` // the ID of a button, Timeout or Closed
	Values map[string]string `json:"values,omitempty"`
	After  time.Duration     `json:"-"` // from when it was on screen
}

// MarshalJSON writes After as after_ms.
func (a Answer) MarshalJSON() ([]byte, error) {
	type plain Answer
	return json.Marshal(struct {
		plain
		AfterMS int64 `json:"after_ms"`
	}{plain(a), a.After.Milliseconds()})
}

// UnmarshalJSON reads what MarshalJSON writes.
func (a *Answer) UnmarshalJSON(b []byte) error {
	type plain Answer
	var v struct {
		plain
		AfterMS int64 `json:"after_ms"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	*a = Answer(v.plain)
	a.After = time.Duration(v.AfterMS) * time.Millisecond
	return nil
}

// Pressed says whether the answer is a button.
func (a Answer) Pressed() bool { return a.Answer != Timeout && a.Answer != Closed }

func (n *Notice) check() error {
	if strings.TrimSpace(n.Title) == "" {
		return errors.New("show: a notice needs a title")
	}
	if len(n.Buttons) > 4 {
		return errors.New("show: a notice has at most 4 buttons")
	}
	seen := map[string]bool{}
	for _, b := range n.Buttons {
		switch {
		case b.ID == "" || strings.TrimSpace(b.Text) == "":
			return errors.New("show: a button needs an ID and a text")
		case b.ID == Timeout || b.ID == Closed || b.ID == "any":
			return fmt.Errorf("show: %q cannot be the ID of a button", b.ID)
		case seen[b.ID]:
			return fmt.Errorf("show: two buttons have the ID %q", b.ID)
		}
		if len([]rune(b.Text)) > 30 {
			return fmt.Errorf("show: the text of button %q is longer than 30 characters", b.ID)
		}
		seen[b.ID] = true
	}
	for _, id := range []string{n.Default, n.NeedsAll} {
		if id != "" && !seen[id] {
			return fmt.Errorf("show: there is no button %q", id)
		}
	}
	oneOf := func(what string, v *string, all []string, none string) error {
		if *v == "" {
			*v = none
			return nil
		}
		for _, a := range all {
			if a == *v {
				return nil
			}
		}
		return fmt.Errorf("show: %s is one of %s, not %q", what, strings.Join(all, ", "), *v)
	}
	if err := oneOf("a shape", &n.Shape, Shapes, Shapes[0]); err != nil {
		return err
	}
	if err := oneOf("a position", &n.Position, Positions, defaultPosition); err != nil {
		return err
	}
	if len([]rune(n.Badge)) > 2 {
		return errors.New("show: a badge has one or two letters")
	}
	if n.Timeout < 0 {
		return errors.New("show: the timeout is below zero")
	}
	return nil
}

// Window is an open window.
type Window struct {
	id    string
	shown time.Time
	stop  func() // ends the copy that shows it
	on    func(Answer)

	once sync.Once
	done chan struct{}
	ans  Answer
	err  error
}

// ID names the window, as in Answer.ID.
func (w *Window) ID() string { return w.id }

// finish keeps the first result; later ones are dropped.
func (w *Window) finish(answer string, err error) {
	w.finishAt(answer, time.Since(w.shown), err)
}

func (w *Window) finishAt(answer string, after time.Duration, err error) {
	w.once.Do(func() {
		w.ans = Answer{ID: w.id, Answer: answer, After: after}
		w.err = err
		close(w.done)
		w.stop()
		if w.on != nil {
			go w.on(w.ans)
		}
	})
}

// Wait blocks until there is a result. The error says that the window broke; the answer is then Closed.
func (w *Window) Wait() (Answer, error) {
	<-w.done
	return w.ans, w.err
}

// Close takes the window off the screen and returns the result: Closed, or the press that came first.
func (w *Window) Close() Answer {
	w.finish(Closed, nil)
	return w.ans
}

// Open shows a notice and returns once it is on screen. The end of ctx closes it.
func Open(ctx context.Context, n Notice) (*Window, error) {
	if err := n.check(); err != nil {
		return nil, err
	}
	return start(ctx, request{Notice: &n}, n.On)
}

// Ask shows a notice and waits for the result. When ctx ends first the error is ctx.Err().
func Ask(ctx context.Context, n Notice) (Answer, error) {
	w, err := Open(ctx, n)
	if err != nil {
		return Answer{Answer: Closed}, err
	}
	a, err := w.Wait()
	if err == nil && a.Answer == Closed && ctx.Err() != nil {
		err = ctx.Err()
	}
	return a, err
}
