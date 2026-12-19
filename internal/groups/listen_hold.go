package groups

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/muthuishere/aos/internal/cli"
	"github.com/muthuishere/aos/internal/engine"
	"github.com/muthuishere/aos/internal/sys"
)

// `aos listen --hold=<keys>`: a talk shortcut. While the keys are held the
// microphone records; on release the words are typed, printed, or handed to a
// program. A caption says what is happening the whole time, so nobody has to
// wonder whether it heard them.
//
// The keys are watched by asking the OS whether they are down, a few times a
// second. That needs no hook and no permission, works the same on macOS and
// Windows, and leaves the keys to every other app.

const (
	modCtrl uint8 = 1 << iota
	modAlt
	modShift
	modCmd
	modFn
)

// holdKeys is a parsed --hold value.
type holdKeys struct {
	Mods uint8
	Key  string // "" or one of a-z 0-9 space f1-f12
	Text string // as the person wrote it, for messages
}

func (h holdKeys) empty() bool { return h.Mods == 0 && h.Key == "" }

func parseHoldKeys(v, goos string) (holdKeys, error) {
	h := holdKeys{Text: v}
	for _, part := range strings.Split(strings.ToLower(v), "+") {
		switch part = strings.TrimSpace(part); part {
		case "ctrl", "control":
			h.Mods |= modCtrl
		case "alt", "option", "opt":
			h.Mods |= modAlt
		case "shift":
			h.Mods |= modShift
		case "cmd", "command", "win", "super", "meta":
			h.Mods |= modCmd
		case "fn":
			if goos != "darwin" {
				return h, errors.New("--hold: the fn key can only be read on macOS")
			}
			h.Mods |= modFn
		default:
			if !holdKeyKnown(part) {
				return h, fmt.Errorf("--hold: unknown key %q (use ctrl, alt/option, shift, cmd/win, fn and at most one of a-z, 0-9, space, f1-f12)", part)
			}
			if h.Key != "" {
				return h, errors.New("--hold takes at most one key besides the modifiers, like ctrl+alt+space")
			}
			h.Key = part
		}
	}
	if h.Mods == 0 && !strings.HasPrefix(h.Key, "f") || h.Mods == modShift && len(h.Key) == 1 {
		return h, errors.New("--hold needs a modifier that is not typing, like ctrl+alt or ctrl+alt+space")
	}
	return h, nil
}

func holdKeyKnown(k string) bool {
	if k == "space" {
		return true
	}
	if len(k) == 1 {
		return k[0] >= 'a' && k[0] <= 'z' || k[0] >= '0' && k[0] <= '9'
	}
	for i := 1; i <= 12; i++ {
		if k == fmt.Sprintf("f%d", i) {
			return true
		}
	}
	return false
}

// holdDeps is everything the loop touches outside itself; tests swap it.
type holdDeps struct {
	// state: which modifiers are down, and whether the shortcut's key is.
	state func() (mods uint8, key bool, err error)
	// record listens until ctx ends and returns the text; partial gets the words so far.
	record func(ctx context.Context, partial func(string)) (string, error)
	// act does the work with the heard text and returns what to show. nil = nothing to do.
	act func(ctx context.Context, text string) (string, error)
	// caption shows a line on screen for at most secs seconds; "" removes it.
	caption func(text string, secs float64)
	// heard reports each finished utterance (stdout).
	heard func(text string)
	// done, when set, ends the loop once it is idle (a scripted keyboard ran out).
	// A scripted run is a check: it fails if listening or the work failed.
	done func() bool
	// stage, when set, is told each step: listening, working, result, error, stopped, end.
	stage    func(event, text string)
	tick     time.Duration // how often the keys are read
	debounce time.Duration // how long the keys must be down before recording starts
}

const (
	holdTick     = 25 * time.Millisecond
	holdDebounce = 180 * time.Millisecond // shorter presses are other shortcuts passing through
	captionMax   = 220                    // characters of a result shown on screen
)

// holdLoop runs until ctx ends: wait for the keys, record while they are held, act.
func holdLoop(ctx context.Context, want holdKeys, d holdDeps) error {
	held := func() (down, extra bool, err error) {
		mods, key, err := d.state()
		if err != nil {
			return false, false, err
		}
		down = mods&want.Mods == want.Mods && (want.Key == "" || key)
		return down, mods&^want.Mods != 0, nil
	}
	sleep := func() bool {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(d.tick):
			return true
		}
	}
	// waitUp: the keys must come up before they can start anything new.
	waitUp := func() bool {
		for {
			down, _, err := held()
			if err != nil || !down {
				return true
			}
			if !sleep() {
				return false
			}
		}
	}
	stage := func(event, text string) {
		if d.stage != nil {
			d.stage(event, text)
		}
	}
	var failed string // the first thing that went wrong, for a scripted run
	fail := func(msg string) {
		stage("error", msg)
		if failed == "" {
			failed = msg
		}
	}
	var since time.Time
	for sleep() {
		down, extra, err := held()
		if err != nil {
			return err
		}
		if !down && d.done != nil && d.done() {
			break
		}
		if !down || extra { // not held, or a bigger shortcut that only contains ours
			since = time.Time{}
			continue
		}
		if since.IsZero() {
			since = time.Now()
		}
		if time.Since(since) < d.debounce {
			continue
		}
		since = time.Time{}

		// ---- listening: until the keys come up ----
		stage("listening", "")
		d.caption("Listening…", 180)
		rctx, release := context.WithCancel(ctx)
		var dropped bool
		watched := make(chan struct{})
		go func() {
			defer close(watched)
			for {
				down, extra, err := held()
				if extra { // another key joined: this was not for us, send nothing
					dropped = true
				}
				if err != nil || !down || extra {
					release()
					return
				}
				select {
				case <-rctx.Done():
					return
				case <-time.After(d.tick):
				}
			}
		}()
		text, rerr := d.record(rctx, func(p string) {
			if p = strings.TrimSpace(p); p != "" && rctx.Err() == nil {
				d.caption(p, 180)
			}
		})
		release()
		<-watched
		text = strings.TrimSpace(text)
		switch {
		case ctx.Err() != nil:
			d.caption("", 0)
			return nil
		case dropped:
			d.caption("", 0)
		case rerr != nil:
			d.caption("Could not listen: "+captionLine(errText(rerr), captionMax), 6)
			fmt.Fprintln(os.Stderr, "aos listen:", errText(rerr))
			fail("could not listen: " + errText(rerr))
		case text == "":
			d.caption("Heard nothing", 2)
			stage("result", "")
		default:
			d.heard(text)
			if d.act == nil {
				d.caption(captionLine(text, captionMax), 3)
				stage("result", text)
				break
			}
			// ---- working: hold the keys again to stop it ----
			stage("working", text)
			d.caption("Working: "+captionLine(text, captionMax), 900)
			actx, stopWork := context.WithCancel(ctx)
			var stopped bool
			worked := make(chan struct{})
			go func() {
				defer close(worked)
				if !waitUp() {
					return
				}
				for {
					if down, _, err := held(); err == nil && down {
						stopped = true
						stopWork()
						return
					}
					select {
					case <-actx.Done():
						return
					case <-time.After(d.tick):
					}
				}
			}()
			out, aerr := d.act(actx, text)
			stopWork()
			<-worked
			switch out = strings.TrimSpace(out); {
			case ctx.Err() != nil:
				d.caption("", 0)
				return nil
			case stopped:
				d.caption("Stopped", 2)
				stage("stopped", "")
			case aerr != nil:
				d.caption("Did not work: "+captionLine(errText(aerr), captionMax), 7)
				fail("did not work: " + errText(aerr))
			case out == "":
				d.caption("Done", 2)
				stage("result", "")
			default:
				d.caption(captionLine(out, captionMax), readingSeconds(out))
				stage("result", out)
			}
		}
		if !waitUp() {
			break
		}
	}
	if d.done == nil { // a scripted run leaves its last caption up for its own few seconds
		d.caption("", 0)
	}
	stage("end", "")
	if d.done != nil && failed != "" {
		return &cli.ExitError{Code: 1, Message: "listen: " + failed}
	}
	return nil
}

func errText(err error) string {
	var ee *cli.ExitError
	if errors.As(err, &ee) && ee.Message != "" {
		return ee.Message
	}
	return err.Error()
}

// captionLine keeps a caption to one readable line.
func captionLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return strings.TrimSpace(string(r[:n-1])) + "…"
	}
	return s
}

// readingSeconds: long enough to read the result, never so long it is in the way.
func readingSeconds(s string) float64 {
	secs := 2 + float64(len(strings.Fields(captionLine(s, captionMax))))/3
	return min(secs, 12)
}

func runListenHold(c *cli.Ctx, o listenOpts) error {
	state := func() (uint8, bool, error) { return holdState(o.Hold.Key) }
	tick, debounce := holdTick, holdDebounce
	var done func() bool
	if s := o.HoldSim; s != nil { // a scripted keyboard, the same on every OS
		s.start = time.Now()
		state = func() (uint8, bool, error) { return s.state(o.Hold) }
		done = s.done
		tick = max(time.Duration(float64(tick)/s.speed), time.Millisecond)
		debounce = time.Duration(float64(debounce) / s.speed)
	} else if _, _, err := state(); err != nil {
		return &cli.ExitError{Code: 2, Message: err.Error()}
	}
	if o.Type {
		if err := typeNeeds(runtime.GOOS, c.Env, sys.Has); err != nil {
			return &cli.ExitError{Code: 2, Message: err.Error()}
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var mu sync.Mutex
	say := sayWith(o)
	d := holdDeps{
		tick: tick, debounce: debounce, state: state, done: done,
		record: func(ctx context.Context, partial func(string)) (string, error) {
			return recordMic(ctx, c, o, say, func(e listenEvent) {
				if e.Event != "partial" {
					return
				}
				partial(e.Text)
				if o.JSON {
					mu.Lock()
					_ = json.NewEncoder(c.Stdout).Encode(e)
					mu.Unlock()
				}
			})
		},
		heard: func(text string) {
			mu.Lock()
			defer mu.Unlock()
			if o.JSON {
				_ = json.NewEncoder(c.Stdout).Encode(listenEvent{Event: "final", Text: text})
			} else if !o.Type && len(o.Command) == 0 {
				c.Println(text)
			}
		},
		caption: func(string, float64) {},
	}
	var heardAny bool
	if heard := d.heard; o.Echo { // `listen simulate`: hearing nothing is a failed check
		d.heard = func(text string) { heardAny = true; heard(text) }
	}
	if o.JSON {
		d.stage = func(event, text string) {
			mu.Lock()
			defer mu.Unlock()
			_ = json.NewEncoder(c.Stdout).Encode(listenEvent{Event: event, Text: strings.TrimSpace(text)})
		}
	}
	// With --json stdout is the events only; a program's output is in "result".
	runCtx := c
	if o.JSON {
		quiet := *c
		quiet.Stdout = io.Discard
		runCtx = &quiet
	}
	// A caption that cannot be shown (no display) never fails the run.
	show := func(text string, secs float64) {
		if !o.Caption || c.Registry == nil {
			return
		}
		if text == "" {
			cli.Invoke(c, []string{"subtitle", "stop"}, "")
			return
		}
		cli.Invoke(c, captionArgs(text, secs), "")
	}
	d.caption = func(text string, secs float64) {
		if o.Echo && text != "" {
			fmt.Fprintln(c.Stderr, "  [caption] "+text)
		}
		show(text, secs)
	}
	switch {
	case o.Type:
		d.act = func(ctx context.Context, text string) (string, error) {
			// The shortcut's own keys must be up, or the text arrives as shortcuts.
			for end := time.Now().Add(2 * time.Second); time.Now().Before(end); time.Sleep(holdTick) {
				if mods, key, err := state(); err != nil || mods == 0 && !key {
					break
				}
			}
			defer noteOwnInput()
			return text, engine.TypeText(text)
		}
	case len(o.Command) > 0:
		d.act = func(ctx context.Context, text string) (string, error) {
			return runHeard(ctx, runCtx, o.Command, text)
		}
	}
	what := "prints what it hears"
	if o.Type {
		what = "types what it hears where the cursor is"
	} else if len(o.Command) > 0 {
		what = "runs `" + strings.Join(o.Command, " ") + " <what it hears>`"
	}
	if o.Sim != nil && !o.Echo {
		fmt.Fprintln(c.Stderr, "aos listen: SIMULATED microphone; nothing is recorded.")
	}
	if o.Echo {
		// `listen simulate` has already said what it is.
	} else if o.HoldSim != nil {
		fmt.Fprintf(c.Stderr, "aos listen: SIMULATED keys (%s) hold %s; it %s, and ends with the script.\n", o.HoldSim.Text, o.Hold.Text, what)
	} else {
		fmt.Fprintf(c.Stderr, "aos listen: hold %s and speak; it %s. Ctrl+C to quit.\n", o.Hold.Text, what)
	}
	if err := holdLoop(ctx, o.Hold, d); err != nil {
		return err
	}
	if o.Echo && !heardAny && ctx.Err() == nil {
		return &cli.ExitError{Code: 1, Message: "listen simulate: nothing was heard"}
	}
	return nil
}

// typeNeeds says what is missing before words can be typed, or nil. Only
// Linux needs anything: an X display and xdotool.
func typeNeeds(goos string, env func(string) string, has func(string) bool) error {
	if goos == "" {
		goos = runtime.GOOS
	}
	if goos != "linux" {
		return nil
	}
	if !has("xdotool") {
		return errors.New("--type needs xdotool on Linux: install it with `sudo apt install xdotool` (or `aos pkg install xdotool`), or hand the words to a program with `-- <command>`")
	}
	display := os.Getenv("DISPLAY")
	if env != nil {
		display = env("DISPLAY")
	}
	if display == "" {
		return errors.New("--type needs an X display on Linux and DISPLAY is not set: start one with `aos headless start`, then `export DISPLAY=:99`")
	}
	return nil
}

// captionArgs is the `subtitle show` call for one caption. The words are the
// person's or a program's: leading dashes go, so they are never read as a flag.
func captionArgs(text string, secs float64) []string {
	return []string{"subtitle", "show", fmt.Sprintf("--seconds=%g", secs), strings.TrimLeft(text, "- ")}
}

// runHeard runs the program with the heard text as its last argument (never
// through a shell: the words are data) and returns its output for the caption.
func runHeard(ctx context.Context, c *cli.Ctx, argv []string, text string) (string, error) {
	argv = append(append([]string{}, argv...), text)
	if isAosWord(argv[0]) {
		res := cli.Invoke(c, argv[1:], "")
		fmt.Fprint(c.Stdout, res.Stdout)
		if res.Exit != 0 {
			return "", errors.New(firstNonEmpty(lastLine(res.Stderr), fmt.Sprintf("exit %d", res.Exit)))
		}
		return res.Stdout, nil
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	hideChild(cmd)
	var out, errOut bytes.Buffer
	cmd.Stdout = io.MultiWriter(c.Stdout, &limitWriter{w: &out, left: 16 << 10})
	cmd.Stderr = io.MultiWriter(c.Stderr, &limitWriter{w: &errOut, left: 16 << 10})
	if err := cmd.Run(); err != nil {
		return "", errors.New(firstNonEmpty(lastLine(errOut.String()), err.Error()))
	}
	return out.String(), nil
}

func firstNonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

// limitWriter keeps the first bytes and drops the rest without failing the writer.
type limitWriter struct {
	w    io.Writer
	left int
}

func (l *limitWriter) Write(p []byte) (int, error) {
	if n := min(len(p), l.left); n > 0 {
		_, _ = l.w.Write(p[:n])
		l.left -= n
	}
	return len(p), nil
}
