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
func run(t *testing.T, cond string, ss ...Sample) string {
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
	mem := func(gb float64) Sample {
		return Sample{Memory: &Memory{Total: 48 << 30, Available: uint64(gb * (1 << 30))}}
	}
	if g := run(t, "memory below 10GB", mem(20), mem(9), mem(8), mem(10.5), mem(9), Sample{}, mem(12), mem(9)); g != ".!.....!" {
		t.Errorf("memory: %s", g)
	}
	if g := run(t, "memory below 50%", mem(20)); g != "!" {
		t.Errorf("low at the start: %s", g)
	}
	bat := func(p int, ac bool) Sample { return Sample{Power: &Power{HasBattery: true, Percent: p, OnAC: ac}} }
	if g := run(t, "battery below 20%", bat(15, true), bat(30, false), bat(19, false), bat(18, false), bat(18, true), bat(18, false)); g != "..!..!" {
		t.Errorf("battery: %s", g)
	}
	idle := func(d time.Duration) Sample { return Sample{Idle: &d} }
	if g := run(t, "idle 10m", idle(time.Minute), idle(10*time.Minute), idle(11*time.Minute), idle(0), idle(10*time.Minute)); g != ".!..!" {
		t.Errorf("idle: %s", g)
	}
}

func TestAStateFiresWhenItChanges(t *testing.T) {
	yes, no := true, false
	on, off := Sample{Online: &yes}, Sample{Online: &no}
	if g := run(t, "network online", on, on, off, Sample{}, on, on); g != "....!." {
		t.Errorf("online: %s", g)
	}
	if g := run(t, "network offline", on, off, off, on, off); g != ".!..!" {
		t.Errorf("offline: %s", g)
	}
	if g := run(t, "screen locked", Sample{Locked: &no}, Sample{Locked: &yes}); g != ".!" {
		t.Errorf("locked: %s", g)
	}
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if g := run(t, "wake", Sample{At: at}, Sample{At: at.Add(5 * time.Second)}, Sample{At: at.Add(time.Hour)}, Sample{At: at.Add(time.Hour + 5*time.Second)}); g != "..!." {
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
