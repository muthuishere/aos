package live

import (
	"context"
	"encoding/json"
	"image"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/muthuishere/aos/internal/engine/core"
)

func TestDiffFramesFindsChangedTilesAndMergesThem(t *testing.T) {
	a := image.NewRGBA(image.Rect(0, 0, 200, 100))
	b := image.NewRGBA(image.Rect(0, 0, 200, 100))
	if r, f := diffFrames(a, b, 10, 20); r != nil || f != 0 {
		t.Fatalf("identical frames: got %v %v", r, f)
	}
	// change a 2x2 block of tiles (pixels 40..100 x 40..70) and one far pixel
	for y := 40; y < 70; y++ {
		for x := 40; x < 100; x++ {
			b.Pix[y*b.Stride+x*4] = 255
		}
	}
	b.Pix[5*b.Stride+190*4+1] = 1
	r, f := diffFrames(a, b, 10, 20)
	if len(r) != 2 {
		t.Fatalf("want 2 regions, got %v", r)
	}
	want := map[Region]bool{{X: 10 + 32, Y: 20 + 32, W: 96 - 32 + 32, H: 64}: true, {X: 10 + 160, Y: 20, W: 32, H: 32}: true}
	for _, g := range r {
		if !want[g] {
			t.Errorf("unexpected region %+v (want %v)", g, want)
		}
	}
	if f <= 0 || f >= 1 {
		t.Errorf("fraction %v", f)
	}
	if r, f := diffFrames(nil, b, 0, 0); len(r) != 1 || f != 1 || r[0].W != 200 {
		t.Errorf("first frame should be a full change: %v %v", r, f)
	}
}

func TestMergeTilesCollapsesManyRegions(t *testing.T) {
	cols, rows := 60, 2
	g := make([]bool, cols*rows)
	for c := 0; c < cols; c += 2 {
		g[c] = true
	}
	r := mergeTiles(g, cols, rows, cols*tileSize, rows*tileSize, 0, 0)
	if len(r) != 1 || r[0].X != 0 || r[0].W != 59*tileSize {
		t.Fatalf("want one bounding box, got %v", r)
	}
}

func TestRingSinceWaitsAndReportsDrops(t *testing.T) {
	r := newRing(4)
	go func() { time.Sleep(30 * time.Millisecond); r.add("x", nil) }()
	start := time.Now()
	evs, next, dropped := r.since(0, time.Second, 10)
	if len(evs) != 1 || next != 1 || dropped != 0 {
		t.Fatalf("got %d %d %d", len(evs), next, dropped)
	}
	if time.Since(start) > 500*time.Millisecond {
		t.Fatalf("since did not wake on add")
	}
	for i := 0; i < 6; i++ {
		r.add("y", map[string]any{"i": i})
	}
	evs, next, dropped = r.since(1, 0, 10)
	if len(evs) != 4 || dropped != 2 || next != 7 {
		t.Fatalf("got %d events, next %d, dropped %d", len(evs), next, dropped)
	}
	evs, _, _ = r.since(7, 10*time.Millisecond, 10)
	if len(evs) != 0 {
		t.Fatalf("want none after the newest")
	}
}

func TestPacerSlowsWhenStillAndBumps(t *testing.T) {
	p := newPacer(1, 8)
	if p.next(true) != 125*time.Millisecond {
		t.Fatal("full rate after a change")
	}
	p.next(false)
	p.next(false)
	p.next(false)
	if d := p.next(false); d != time.Second {
		t.Fatalf("floor: %v", d)
	}
	p.bump()
	if p.interval() != 125*time.Millisecond {
		t.Fatal("bump")
	}
}

// fake is a machine whose screen changes when something is typed.
type fake struct {
	mu      sync.Mutex
	typed   strings.Builder
	screen  byte
	humanN  uint64
	escN    uint64
	clicks  int
	typeGap time.Duration
}

func (f *fake) ObservedRect() (core.Rect, error) { return core.Rect{W: 64, H: 64}, nil }
func (f *fake) Capture(r core.Rect, dst *image.RGBA) (*image.RGBA, string, error) {
	if dst == nil {
		dst = image.NewRGBA(image.Rect(0, 0, r.W, r.H))
	}
	f.mu.Lock()
	v := f.screen
	f.mu.Unlock()
	for i := range dst.Pix {
		dst.Pix[i] = v
	}
	return dst, "memory", nil
}
func (f *fake) Cursor() (int, int, error)        { return 0, 0, nil }
func (f *fake) WatchHuman() (HumanSource, error) { return fakeHuman{f}, nil }
func (f *fake) FocusedTexts() (WindowInfo, []core.TextItem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return WindowInfo{ID: "w1", App: "Fake"}, []core.TextItem{{Text: f.typed.String(), Role: "textfield"}}, nil
}
func (f *fake) Move(x, y int) error { return nil }
func (f *fake) Click(x, y int, b string, d bool) error {
	f.mu.Lock()
	f.clicks++
	f.screen++
	f.mu.Unlock()
	return nil
}
func (f *fake) Type(text, app string) error {
	time.Sleep(f.typeGap)
	f.mu.Lock()
	f.typed.WriteString(text)
	f.screen++
	f.mu.Unlock()
	return nil
}
func (f *fake) Key(c, a string) error { return nil }
func (f *fake) ClickText(t, a, ti string) (map[string]any, error) {
	return map[string]any{"Route": "press"}, nil
}
func (f *fake) Indicator(on bool) error { return nil }
func (f *fake) person()                 { f.mu.Lock(); f.humanN++; f.mu.Unlock() }

type fakeHuman struct{ f *fake }

func (h fakeHuman) Read() (time.Time, uint64, uint64) {
	h.f.mu.Lock()
	defer h.f.mu.Unlock()
	return time.Now(), h.f.humanN, h.f.escN
}
func (h fakeHuman) Stop() {}

func start(t *testing.T, f *fake, o Options) (*Session, func()) {
	t.Helper()
	o.ID = "t"
	o.FPS, o.MinFPS = 50, 20
	s := New(o, f, "L")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Run(ctx); close(done) }()
	return s, func() { cancel(); <-done }
}

func TestTypingIsCancelledWhenThePersonTakesOver(t *testing.T) {
	f := &fake{typeGap: 20 * time.Millisecond}
	s, stop := start(t, f, Options{TypeChunk: 2})
	defer stop()
	a, err := s.Submit(ActionSpec{Kind: "type", Text: strings.Repeat("ab", 50)}, "L")
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(120 * time.Millisecond)
	took := time.Now()
	f.person()
	got := s.Wait(a, 2*time.Second)
	if got.State != "cancelled" || got.Reason != "human-input" {
		t.Fatalf("want cancelled by human-input, got %s %q", got.State, got.Reason)
	}
	if lag := time.Since(took); lag > 300*time.Millisecond {
		t.Errorf("takeover took %v", lag)
	}
	if got.Typed == 0 || got.Typed >= 100 {
		t.Errorf("typed %d of 100: should stop partway", got.Typed)
	}
	if _, err := s.Submit(ActionSpec{Kind: "wait", Ms: 1}, "L"); err == nil {
		t.Fatal("new actions must be refused while the person has control")
	}
	if err := s.Resume("L", false); err == nil {
		t.Fatal("resume right after the person's input must be refused")
	}
	if err := s.Resume("L", true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Submit(ActionSpec{Kind: "wait", Ms: 1}, "L"); err != nil {
		t.Fatalf("after resume: %v", err)
	}
}

func TestLeaseIsRequired(t *testing.T) {
	s, stop := start(t, &fake{}, Options{})
	defer stop()
	if _, err := s.Submit(ActionSpec{Kind: "wait", Ms: 1}, "wrong"); err != ErrLease {
		t.Fatalf("want ErrLease, got %v", err)
	}
	if _, err := s.Submit(ActionSpec{Kind: "nope"}, "L"); err == nil {
		t.Fatal("unknown action accepted")
	}
}

func TestActionGetsFeedbackFromTheNextChangedFrame(t *testing.T) {
	f := &fake{}
	s, stop := start(t, f, Options{})
	defer stop()
	time.Sleep(60 * time.Millisecond)
	x, y := 5, 5
	a, err := s.Submit(ActionSpec{Kind: "click", X: &x, Y: &y}, "L")
	if err != nil {
		t.Fatal(err)
	}
	got := s.Wait(a, 2*time.Second)
	if got.State != "done" || got.Feedback != "frame" || got.FeedbackMs < got.StartedMs {
		t.Fatalf("got %+v", got)
	}
}

func TestPauseCancelsAndEscapeTwiceStops(t *testing.T) {
	f := &fake{}
	s, stop := start(t, f, Options{})
	defer stop()
	a, _ := s.Submit(ActionSpec{Kind: "wait", Ms: 5000}, "L")
	time.Sleep(50 * time.Millisecond)
	s.Pause()
	if got := s.Wait(a, time.Second); got.State != "cancelled" || got.Reason != "pause" {
		t.Fatalf("pause: %s %s", got.State, got.Reason)
	}
	f.mu.Lock()
	f.escN++
	f.mu.Unlock()
	select {
	case <-s.Stopped():
	case <-time.After(time.Second):
		t.Fatal("Escape twice did not stop the session")
	}
	if s.stopReason != "escape" {
		t.Fatalf("reason %q", s.stopReason)
	}
}

func TestHTTPAPINeedsTheToken(t *testing.T) {
	f := &fake{}
	s, stop := start(t, f, Options{AX: true, AXEvery: 20 * time.Millisecond})
	defer stop()
	srv := httptest.NewServer(s.Handler("tok"))
	defer srv.Close()
	e := Entry{Addr: strings.TrimPrefix(srv.URL, "http://"), Token: "bad"}
	if _, _, err := Call(e, "GET", "/status", nil, time.Second); err == nil {
		t.Fatal("bad token accepted")
	}
	e.Token = "tok"
	raw, _, err := Call(e, "POST", "/act", map[string]any{"lease": "L", "action": ActionSpec{Kind: "type", Text: "hi"}, "wait": true}, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	var a Action
	_ = json.Unmarshal(raw, &a)
	if a.State != "done" {
		t.Fatalf("act: %s", raw)
	}
	time.Sleep(80 * time.Millisecond)
	raw, _, err = Call(e, "GET", "/events?since=0&wait=100", nil, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"\"kind\":\"frame\"", "\"kind\":\"action\"", "\"kind\":\"feedback\"", "\"kind\":\"ax\""} {
		if !strings.Contains(string(raw), k) {
			t.Errorf("events lack %s: %.400s", k, raw)
		}
	}
	if _, _, err := Call(e, "GET", "/frame", nil, time.Second); err != nil {
		t.Fatalf("frame: %v", err)
	}
}
