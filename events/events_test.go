package events

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestParse(t *testing.T) {
	for _, f := range Forms {
		if c, err := Parse(f); err != nil || c.String() != f {
			t.Errorf("%q: %+v %v", f, c, err)
		}
	}
	if c, err := Parse("  Memory below 10 GB "); err != nil || c.Bytes != 10<<30 {
		t.Errorf("%+v %v", c, err)
	}
	for _, bad := range []string{"", "memory", "memory below", "memory below ten", "memory below 0GB", "memory below NaNGB", "memory below 100%", "memory above 1GB",
		"battery below 2GB", "network", "network up", "screen off", "idle", "idle 5s", "wake up", "shutdown"} {
		if _, err := Parse(bad); err == nil {
			t.Errorf("%q was taken", bad)
		}
	}
}

// run feeds samples to one condition and says at which it fired.
func run(t *testing.T, cond string, ss ...sample) string {
	t.Helper()
	c, err := Parse(cond)
	if err != nil {
		t.Fatal(err)
	}
	tr, out := &tracker{c: c}, ""
	for _, s := range ss {
		if _, ok := tr.step(s, 5*time.Second); ok {
			out += "!"
		} else {
			out += "."
		}
	}
	return out
}

func TestAConditionFiresOnceUntilItHasRecovered(t *testing.T) {
	mem := func(gb float64) sample {
		return sample{Memory: &Memory{Total: 48 << 30, Available: uint64(gb * (1 << 30))}}
	}
	if g := run(t, "memory below 10GB", mem(20), mem(9), mem(8), mem(10.5), mem(9), sample{}, mem(12), mem(9)); g != ".!.....!" {
		t.Errorf("memory: %s", g)
	}
	if g := run(t, "memory below 50%", mem(20)); g != "!" {
		t.Errorf("low at the start: %s", g)
	}
	bat := func(p int, ac bool) sample { return sample{Power: &Power{HasBattery: true, Percent: p, OnAC: ac}} }
	if g := run(t, "battery below 20%", bat(15, true), bat(30, false), bat(19, false), bat(18, false), bat(18, true), bat(18, false)); g != "..!..!" {
		t.Errorf("battery: %s", g)
	}
	idle := func(d time.Duration) sample { return sample{Idle: &d} }
	if g := run(t, "idle 10m", idle(time.Minute), idle(10*time.Minute), idle(11*time.Minute), idle(0), idle(10*time.Minute)); g != ".!..!" {
		t.Errorf("idle: %s", g)
	}
}

func TestAMemoryLimitNearTheTotalFiresAgain(t *testing.T) {
	mem := func(gb uint64) sample { return sample{Memory: &Memory{Total: 48 << 30, Available: gb << 30}} }
	if g := run(t, "memory below 46GB", mem(40), mem(47), mem(40)); g != "!.!" {
		t.Errorf("got %s", g)
	}
}

func TestWatchStopsWhenItsContextEnds(t *testing.T) {
	c, _ := Parse("memory below 1000GB")
	ctx, cancel := context.WithCancel(context.Background())
	n := 0
	Watch(ctx, []Condition{c, c}, time.Second, func(Event) { n++; cancel() })
	if n != 1 {
		t.Errorf("%d events; the first one ended the context", n)
	}
	Watch(ctx, []Condition{c}, time.Second, func(Event) { t.Error("fired after the end") })
}

func TestCheckRefusesAnUnknownKind(t *testing.T) {
	if Check(Condition{}) == nil || Check(Condition{Kind: "network", State: "online"}) != nil {
		t.Error("an empty condition is not an event, the network is")
	}
}

func TestAConditionMadeByHandHasText(t *testing.T) {
	for want, c := range map[string]Condition{
		"memory below 10240MB": {Kind: "memory", Bytes: 10 << 30},
		"battery below 20%":    {Kind: "battery", Pct: 20},
		"screen locked":        {Kind: "screen", State: "locked"},
		"idle 10m0s":           {Kind: "idle", For: 10 * time.Minute},
		"wake":                 {Kind: "wake"},
	} {
		if got := c.String(); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
		if _, err := Parse(want); err != nil {
			t.Error(err)
		}
	}
}

func TestClip(t *testing.T) {
	for in, want := range map[string]string{
		" abc ": "abc", "abcd": "abcd", "abcde": "abc…", "a\x00b": "ab",
		"😀😀": "😀😀", "😀😀😀": "😀…", // two units each: a half one is never left
	} {
		if got := clip(in, 4); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

// The readings that a machine may not have (a battery, a session, xprintidle) are only run and shown.
func TestReadingsOfThisMachine(t *testing.T) {
	p, err := ReadPower()
	t.Logf("power %+v %v", p, err)
	l, err := Locked()
	t.Logf("locked %v %v", l, err)
	d, ok := Idle()
	t.Logf("idle %v %v", d, ok)
	t.Logf("online %v", Online())
	if ok && d < 0 {
		t.Error("idle time below zero")
	}
}

func TestAStateFiresWhenItChanges(t *testing.T) {
	yes, no := true, false
	on, off := sample{Online: &yes}, sample{Online: &no}
	if g := run(t, "network online", on, on, off, sample{}, on, on); g != "....!." {
		t.Errorf("online: %s", g)
	}
	if g := run(t, "network offline", on, off, off, on, off); g != ".!..!" {
		t.Errorf("offline: %s", g)
	}
	if g := run(t, "screen locked", sample{Locked: &no}, sample{Locked: &yes}); g != ".!" {
		t.Errorf("locked: %s", g)
	}
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if g := run(t, "wake", sample{At: at}, sample{At: at.Add(5 * time.Second)}, sample{At: at.Add(time.Hour)}, sample{At: at.Add(time.Hour + 5*time.Second)}); g != "..!." {
		t.Errorf("wake: %s", g)
	}
}

func TestThisMachine(t *testing.T) {
	m, err := ReadMemory()
	if err != nil || m.Total < 1<<28 || m.Available == 0 || m.Available > m.Total {
		t.Fatalf("%+v %v", m, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	c, _ := Parse("memory below 1000GB")
	var got Event
	Watch(ctx, []Condition{c}, time.Second, func(e Event) { got = e; cancel() })
	if !strings.Contains(got.Detail, " available") {
		t.Errorf("%+v", got)
	}
}

func TestNotifySendArgs(t *testing.T) {
	if got := strings.Join(notifySendArgs("-x", "body"), "|"); got != "--app-name=aos|--|-x|body" {
		t.Errorf("got %q", got)
	}
	if got := notifySendArgs("t", ""); len(got) != 3 {
		t.Errorf("empty body should be left out: %v", got)
	}
}
