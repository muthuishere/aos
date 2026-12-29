// Package events tells a Go program what happens on the machine: memory running low, the battery, the
// network, the lock screen, a person who is away, waking up. It is the reading half of `aos watch` as
// a library, so a program can follow many conditions in one process. It needs no cgo.
package events

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os/exec"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
)

// Power is one reading of the power source and the battery.
type Power struct {
	OnAC       bool
	HasBattery bool
	Percent    int    // -1 when unknown
	Status     string // charging, discharging, charged, unknown
	Remaining  string // free-form, "" when the platform does not report it
}

// Memory is one reading of the machine's memory, in bytes.
type Memory struct {
	Total     uint64
	Available uint64 // what programs can still take without swapping: free memory and cache that can go
}

// Online says whether the machine has a way out to a network: a route, and an address of its own to use
// on it. It sends nothing, so it cannot tell that the network behind it is down.
func Online() bool {
	for _, a := range []string{"192.0.2.1:9", "[2001:db8::1]:9"} { // documentation addresses
		c, err := net.Dial("udp", a)
		if err != nil {
			continue
		}
		own, ok := c.LocalAddr().(*net.UDPAddr)
		c.Close()
		// A link-local address (fe80::, 169.254.x) is what an interface has without a network.
		if ok && own.IP.IsGlobalUnicast() {
			return true
		}
	}
	return false
}

// ErrNoNotifier is what Notify returns on a Linux machine that has nothing to post a notification with.
var ErrNoNotifier = errors.New("a notification needs notify-send (libnotify) or gdbus; install libnotify-bin")

// Notify posts a native notification. The title is cut to 63 and the body to 255 UTF-16 units, which is
// what Windows shows. On Windows it returns when the notification has been shown, after 8 seconds, so
// call it in a goroutine from a Watch callback. On Linux the desktop decides about the sound.
func Notify(title, body string, sound bool) error {
	return notify(clip(title, 63), clip(body, 255), sound)
}

// clip trims text and cuts it to n UTF-16 units, not in the middle of a character. A NUL cannot be
// passed to any of the platforms.
func clip(s string, n int) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\x00", ""))
	if len(utf16.Encode([]rune(s))) <= n {
		return s
	}
	used := 0
	for i, r := range s {
		if used += len(utf16.Encode([]rune{r})); used > n-1 {
			return s[:i] + "…"
		}
	}
	return s
}

// notifySendArgs is the Linux notify-send line. "--" ends options so a title starting with a dash is
// still text.
func notifySendArgs(title, body string) []string {
	args := []string{"--app-name=aos", "--", title}
	if body != "" {
		args = append(args, body)
	}
	return args
}

// Condition is something to wait for, as Parse reads it.
type Condition struct {
	Kind  string // memory | battery | network | screen | idle | wake
	Bytes uint64 // memory below this many bytes
	Pct   int    // memory or battery below this percentage
	State string // online | offline | locked | unlocked
	For   time.Duration
	text  string
}

// String is the condition as Parse was given it, or in the same words when it was not made by Parse.
func (c Condition) String() string {
	switch {
	case c.text != "":
		return c.text
	case c.Pct > 0:
		return c.Kind + " below " + strconv.Itoa(c.Pct) + "%"
	case c.Kind == "memory":
		return "memory below " + strconv.FormatFloat(float64(c.Bytes)/(1<<20), 'f', -1, 64) + "MB"
	case c.Kind == "idle":
		return "idle " + c.For.String()
	}
	return strings.TrimSpace(c.Kind + " " + c.State)
}

// Forms are the conditions Parse takes.
var Forms = []string{"memory below 10GB", "memory below 15%", "battery below 20%", "network online", "network offline",
	"screen locked", "screen unlocked", "idle 10m", "wake"}

// Parse reads a condition such as "memory below 10GB". Forms lists the kinds.
func Parse(s string) (Condition, error) {
	w := strings.Fields(strings.ToLower(s))
	c := Condition{text: strings.Join(strings.Fields(s), " ")}
	bad := fmt.Errorf("%q is not an event: use one like %s", s, strings.Join(Forms, ", "))
	if len(w) == 0 {
		return c, bad
	}
	c.Kind = w[0]
	switch {
	case c.Kind == "wake" && len(w) == 1:
		return c, nil
	case c.Kind == "network" && len(w) == 2 && (w[1] == "online" || w[1] == "offline"),
		c.Kind == "screen" && len(w) == 2 && (w[1] == "locked" || w[1] == "unlocked"):
		c.State = w[1]
		return c, nil
	case c.Kind == "idle" && len(w) == 2:
		d, err := time.ParseDuration(w[1])
		if err != nil || d < time.Minute {
			return c, fmt.Errorf("%q: idle takes a time of at least 1m, such as idle 10m", s)
		}
		c.For = d
		return c, nil
	case (c.Kind == "memory" || c.Kind == "battery") && len(w) >= 3 && w[1] == "below":
		v := strings.Join(w[2:], "") // "10 GB" and "10GB"
		if p, ok := strings.CutSuffix(v, "%"); ok {
			n, err := strconv.Atoi(p)
			if err != nil || n < 1 || n > 99 {
				return c, fmt.Errorf("%q: a percentage is from 1 to 99", s)
			}
			c.Pct = n
			return c, nil
		}
		if c.Kind == "battery" {
			return c, fmt.Errorf("%q: the battery takes a percentage, such as battery below 20%%", s)
		}
		b, err := ParseBytes(v)
		if err != nil {
			return c, fmt.Errorf("%q: %v", s, err)
		}
		c.Bytes = b
		return c, nil
	}
	return c, bad
}

// ParseBytes reads a size such as 10GB or 512MB. A GB is 1024 MB, as the machine's memory is counted.
func ParseBytes(s string) (uint64, error) {
	v := strings.ToUpper(strings.TrimSpace(s))
	for _, u := range []struct {
		name string
		n    float64
	}{{"TB", 1 << 40}, {"GB", 1 << 30}, {"MB", 1 << 20}} {
		if num, ok := strings.CutSuffix(v, u.name); ok {
			f, err := strconv.ParseFloat(strings.TrimSpace(num), 64)
			if err != nil || !(f*u.n >= 1 && f < 1<<20) {
				break
			}
			return uint64(f * u.n), nil
		}
	}
	return 0, fmt.Errorf("%q is not a size such as 10GB or 512MB", s)
}

// GB is a size as text, such as "8.3 GB".
func GB(b uint64) string { return strconv.FormatFloat(float64(b)/(1<<30), 'f', 1, 64) + " GB" }

// Event is a condition that has come true.
type Event struct {
	Index     int       // of the condition in the list given to Watch
	Condition Condition // what was waited for
	At        time.Time
	Detail    string // the reading, in words: "8.3 GB of 48.0 GB available"
}

// sample is what was read of the machine at one moment. A field that was not read is nil.
type sample struct {
	At     time.Time
	Memory *Memory
	Power  *Power
	Online *bool
	Locked *bool
	Idle   *time.Duration
}

// tracker turns samples into events for one condition. An event is a change: a level fires when it is
// reached, at the first sample too, and again only after it has clearly recovered; the network and the
// screen fire when they change, not for the state they were in at the start.
type tracker struct {
	c       Condition
	started bool
	on      bool
	last    time.Time
}

// sleepGap is how late a sample must be before the machine is taken to have slept.
const sleepGap = 30 * time.Second

func (t *tracker) step(s sample, every time.Duration) (string, bool) {
	level := func(under, recovered bool, detail string) (string, bool) {
		if t.on {
			t.on = !recovered
			return "", false
		}
		t.on = under
		return detail, under
	}
	change := func(is bool, detail string) (string, bool) {
		was, first := t.on, !t.started
		t.on, t.started = is, true
		return detail, is && !was && !first
	}
	switch t.c.Kind {
	case "memory":
		if s.Memory == nil || s.Memory.Total == 0 {
			return "", false
		}
		limit := t.c.Bytes
		if t.c.Pct > 0 {
			limit = s.Memory.Total / 100 * uint64(t.c.Pct)
		}
		// Recovered is a tenth above the limit, but never more than halfway to the total: a limit near the
		// total would otherwise never fire a second time.
		margin := limit / 10
		if limit < s.Memory.Total {
			margin = min(margin, (s.Memory.Total-limit)/2)
		}
		a := s.Memory.Available
		return level(a < limit, a >= limit+margin, GB(a)+" of "+GB(s.Memory.Total)+" available")
	case "battery":
		if s.Power == nil || !s.Power.HasBattery || s.Power.Percent < 0 {
			return "", false
		}
		p := s.Power.Percent
		return level(p < t.c.Pct && !s.Power.OnAC, p >= t.c.Pct+5 || s.Power.OnAC, strconv.Itoa(p)+"% left")
	case "idle":
		if s.Idle == nil {
			return "", false
		}
		return level(*s.Idle >= t.c.For, *s.Idle < t.c.For, "no key or mouse for "+s.Idle.Round(time.Second).String())
	case "network":
		if s.Online == nil {
			return "", false
		}
		return change(*s.Online == (t.c.State == "online"), "the network is "+t.c.State)
	case "screen":
		if s.Locked == nil {
			return "", false
		}
		return change(*s.Locked == (t.c.State == "locked"), "the screen is "+t.c.State)
	case "wake":
		now := s.At.Round(0) // wall clocks: the monotonic one can stop while the machine sleeps
		gap := now.Sub(t.last)
		first := t.last.IsZero()
		t.last = now
		return "after " + gap.Round(time.Second).String(), !first && gap > every+sleepGap
	}
	return "", false
}

// slow readings start a program on macOS, and do not change from one second to the next.
const slow = 15 * time.Second

// Watch reads the machine every so often (at least a second) and calls fn for each condition that comes
// true, until ctx ends. It blocks; with no conditions it returns at once. Only what the conditions need
// is read, and memory, battery and idle time at most every 15 seconds. A reading that fails is tried
// again at the next turn; Check tells beforehand what this machine cannot say.
//
// A level (memory, battery, idle) fires when it is reached, also when it already is at the start, and
// again only after it has recovered. The network and the screen fire when they change, not for the state
// they are in at the start. The battery does not fire while the machine is on mains. Wake is a gap of
// more than 30 seconds in the clock, so setting the clock forward counts as one.
//
// fn runs on the goroutine of Watch: nothing is read while it runs, and one that blocks for more than
// 30 seconds looks like a wake. Start a goroutine for slow work.
func Watch(ctx context.Context, conds []Condition, every time.Duration, fn func(Event)) {
	if len(conds) == 0 {
		return
	}
	if every < time.Second {
		every = time.Second
	}
	need := map[string]bool{}
	ts := make([]*tracker, len(conds))
	for i, c := range conds {
		need[c.Kind] = true
		ts[i] = &tracker{c: c}
	}
	tick := time.NewTicker(every)
	defer tick.Stop()
	var lastSlow time.Time
	for {
		if ctx.Err() != nil {
			return
		}
		s := sample{At: time.Now()}
		if s.At.Sub(lastSlow) >= slow {
			lastSlow = s.At
			if need["memory"] {
				if m, err := ReadMemory(); err == nil {
					s.Memory = &m
				}
			}
			if need["battery"] {
				if p, err := ReadPower(); err == nil {
					s.Power = &p
				}
			}
			if need["idle"] {
				if d, ok := Idle(); ok {
					s.Idle = &d
				}
			}
		}
		if need["screen"] {
			if l, err := Locked(); err == nil {
				s.Locked = &l
			}
		}
		if need["network"] {
			o := Online()
			s.Online = &o
		}
		for i, t := range ts {
			if ctx.Err() != nil {
				return
			}
			if detail, ok := t.step(s, every); ok {
				fn(Event{Index: i, Condition: t.c, At: s.At, Detail: detail})
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// Check says why this machine cannot report a condition, or nil.
func Check(c Condition) error {
	switch c.Kind {
	case "memory":
		_, err := ReadMemory()
		return err
	case "battery":
		p, err := ReadPower()
		if err == nil && !p.HasBattery {
			err = errors.New("this machine has no battery")
		}
		return err
	case "screen":
		_, err := Locked()
		return err
	case "idle":
		if _, ok := Idle(); !ok {
			return errors.New("this machine cannot report idle time (on Linux it needs xprintidle on X11)")
		}
	case "network", "wake":
	default:
		return fmt.Errorf("%q is not a kind of event", c.Kind)
	}
	return nil
}

func has(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}

// output runs a system tool and returns what it printed.
func output(name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = 2 * time.Second
	b, err := cmd.Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && len(ee.Stderr) > 0 {
			return "", fmt.Errorf("%s: %s", name, strings.TrimSpace(string(ee.Stderr)))
		}
		return "", fmt.Errorf("%s: %v", name, err)
	}
	return strings.TrimSpace(string(b)), nil
}
