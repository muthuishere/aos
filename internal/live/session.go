// Package live runs an `aos live` session: an opt-in background process
// that watches the screen, runs cancellable actions under a control lease
// and hands control back the moment the person uses the mouse or keyboard.
// See docs/adr/0008-live-session.md.
package live

import (
	"context"
	"errors"
	"fmt"
	"image"
	"sort"
	"sync"
	"time"

	"github.com/muthuishere/aos/internal/engine/core"
)

// Holders of the control lease.
const (
	HolderAgent  = "agent"
	HolderHuman  = "human"
	HolderPaused = "paused"
)

// Options configure a session.
type Options struct {
	ID         string
	FPS        float64       // capture rate after a change
	MinFPS     float64       // floor while the screen is still
	AX         bool          // emit accessibility diffs of the focused window
	AXEvery    time.Duration // accessibility poll interval
	TTL        time.Duration // the session stops after this long (0 = never)
	LeaseTTL   time.Duration // the agent loses the lease after this long without a call (0 = never)
	NoLease    bool          // actions need no lease token
	ResumeIdle time.Duration // the person must be idle this long before resume
	TypeChunk  int           // runes typed between cancellation checks
	NoNotice   bool          // allow running when no on-screen notice can be shown (headless)
}

func (o *Options) defaults() {
	if o.FPS <= 0 {
		o.FPS = 10
	}
	if o.MinFPS <= 0 {
		o.MinFPS = 1
	}
	if o.AXEvery <= 0 {
		o.AXEvery = time.Second
	}
	if o.ResumeIdle <= 0 {
		o.ResumeIdle = 2 * time.Second
	}
	if o.TypeChunk <= 0 {
		o.TypeChunk = 4
	}
}

// WindowInfo names the window an accessibility event is about.
type WindowInfo struct {
	ID    string `json:"id"`
	App   string `json:"app"`
	Title string `json:"title"`
}

// HumanSource reports the person's own input (see engine.HumanInput).
type HumanSource interface {
	Read() (time.Time, uint64, uint64)
	Stop()
}

// Platform is everything a session needs from the machine. The real one
// (enginePlatform) uses internal/engine; tests use a fake.
type Platform interface {
	ObservedRect() (core.Rect, error)
	Capture(r core.Rect, dst *image.RGBA) (*image.RGBA, string, error)
	Cursor() (int, int, error)
	WatchHuman() (HumanSource, error)
	FocusedTexts() (WindowInfo, []core.TextItem, error)
	Move(x, y int) error
	Click(x, y int, button string, double bool) error
	Type(text, app string) error
	Key(chord, app string) error
	ClickText(text, app, title string) (map[string]any, error)
	Indicator(on bool) error
}

// ActionSpec is one action an agent asks for.
type ActionSpec struct {
	Kind   string `json:"kind"` // click, move, type, key, click-text, wait
	X      *int   `json:"x,omitempty"`
	Y      *int   `json:"y,omitempty"`
	Button string `json:"button,omitempty"`
	Double bool   `json:"double,omitempty"`
	Text   string `json:"text,omitempty"`
	Keys   string `json:"keys,omitempty"`
	App    string `json:"app,omitempty"`
	Title  string `json:"title,omitempty"`
	Ms     int    `json:"ms,omitempty"`
}

// Validate checks the fields each kind needs.
func (a ActionSpec) Validate() error {
	switch a.Kind {
	case "click", "move":
		if a.X == nil || a.Y == nil {
			return fmt.Errorf("%s needs x and y", a.Kind)
		}
	case "type":
		if a.Text == "" {
			return errors.New("type needs text")
		}
	case "key":
		if a.Keys == "" {
			return errors.New("key needs a chord, e.g. cmd+s")
		}
	case "click-text":
		if a.Text == "" || (a.App == "" && a.Title == "") {
			return errors.New("click-text needs the text and --app or --title")
		}
	case "wait":
		if a.Ms <= 0 {
			return errors.New("wait needs milliseconds")
		}
	default:
		return fmt.Errorf("unknown action %q (click, move, type, key, click-text, wait)", a.Kind)
	}
	return nil
}

// Action is a queued or finished action, as events and status show it.
type Action struct {
	ID         string         `json:"id"`
	Spec       ActionSpec     `json:"action"`
	State      string         `json:"state"` // queued, running, done, failed, cancelled
	Reason     string         `json:"reason,omitempty"`
	Error      string         `json:"error,omitempty"`
	Result     map[string]any `json:"result,omitempty"`
	Typed      int            `json:"typed,omitempty"`
	AcceptedMs int64          `json:"accepted_ms"`
	StartedMs  int64          `json:"started_ms,omitempty"`
	EndedMs    int64          `json:"ended_ms,omitempty"`
	FeedbackMs int64          `json:"feedback_ms,omitempty"`
	Feedback   string         `json:"feedback,omitempty"` // frame | none

	ctx     context.Context
	cancel  context.CancelFunc
	started time.Time
	ended   time.Time
	fbDone  chan struct{}
	doneCh  chan struct{}
}

type frame struct {
	seq     uint64
	img     *image.RGBA
	rect    core.Rect
	capture time.Time
	ready   time.Time
}

// Session is one running live session.
type Session struct {
	opts  Options
	p     Platform
	ring  *ring
	start time.Time

	mu           sync.Mutex
	holder       string
	holderReason string
	lease        string
	lastClient   time.Time
	queue        []*Action
	current      *Action
	recent       []*Action
	pendingFB    []*Action
	nextAction   int
	frame        *frame
	lastHuman    time.Time
	humanEvents  uint64
	ownUntil     time.Time
	expectX      int
	expectY      int
	captureMode  string
	humanMode    string
	fpsNow       float64
	rect         core.Rect
	captures     uint64
	frames       uint64
	frameBytes   uint64
	counts       map[string]int
	latCapture   []float64
	latFeedback  []float64
	latAction    []float64
	warnings     []string
	stopReason   string

	kick    chan struct{}
	wake    chan struct{}
	axWake  chan struct{}
	stopped chan struct{}
	once    sync.Once
}

// New makes a session; Run starts it.
func New(opts Options, p Platform, lease string) *Session {
	opts.defaults()
	return &Session{
		opts: opts, p: p, ring: newRing(4096), start: time.Now(),
		holder: HolderAgent, holderReason: "start", lease: lease, lastClient: time.Now(),
		counts: map[string]int{},
		kick:   make(chan struct{}, 1), wake: make(chan struct{}, 1), axWake: make(chan struct{}, 1),
		stopped: make(chan struct{}),
	}
}

// Run blocks until the session stops (Stop, ctx, TTL or Escape twice).
func (s *Session) Run(ctx context.Context) string {
	if err := s.p.Indicator(true); err != nil {
		s.warn("no on-screen indicator: " + err.Error())
	}
	s.ring.add("started", map[string]any{"id": s.opts.ID, "fps": s.opts.FPS, "ax": s.opts.AX})
	var wg sync.WaitGroup
	for _, f := range []func(){s.observe, s.executor, s.humanLoop, s.housekeeping, s.axLoop} {
		wg.Add(1)
		go func(f func()) { defer wg.Done(); f() }(f)
	}
	select {
	case <-ctx.Done():
		s.Stop("signal")
	case <-s.stopped:
	}
	wg.Wait()
	_ = s.p.Indicator(false)
	return s.stopReason
}

// Stop ends the session once.
func (s *Session) Stop(reason string) {
	s.once.Do(func() {
		s.mu.Lock()
		s.stopReason = reason
		s.cancelAllLocked("stop")
		s.mu.Unlock()
		s.ring.add("stopped", map[string]any{"reason": reason})
		close(s.stopped)
		s.ring.close()
	})
}

// Stopped is closed when the session has stopped.
func (s *Session) Stopped() <-chan struct{} { return s.stopped }

func (s *Session) warn(msg string) {
	s.mu.Lock()
	s.warnings = append(s.warnings, msg)
	if len(s.warnings) > 20 {
		s.warnings = s.warnings[len(s.warnings)-20:]
	}
	s.mu.Unlock()
	s.ring.add("warning", map[string]any{"message": msg})
}

func signal(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

// --- observation -----------------------------------------------------

func (s *Session) observe() {
	p := newPacer(s.opts.MinFPS, s.opts.FPS)
	var prev, spare *image.RGBA
	var rect core.Rect
	var rectAt time.Time
	var lastWarn time.Time
	for {
		if rectAt.IsZero() || time.Since(rectAt) > 5*time.Second {
			r, err := s.p.ObservedRect()
			if err == nil {
				if r != rect {
					prev, spare = nil, nil
				}
				rect = r
				rectAt = time.Now()
				s.mu.Lock()
				s.rect = r
				s.mu.Unlock()
			} else if rect.W == 0 {
				s.warn("no screen to watch: " + err.Error())
				if !s.sleep(time.Second) {
					return
				}
				continue
			}
		}
		t0 := time.Now()
		img, mode, err := s.p.Capture(rect, spare)
		if err != nil {
			if time.Since(lastWarn) > 10*time.Second {
				s.warn("capture failed: " + err.Error())
				lastWarn = time.Now()
			}
			if !s.sleep(time.Second) {
				return
			}
			continue
		}
		regions, frac := diffFrames(prev, img, rect.X, rect.Y)
		t1 := time.Now()
		changed := len(regions) > 0
		s.mu.Lock()
		s.captures++
		s.captureMode = mode
		if changed {
			s.frames++
			f := &frame{img: img, rect: rect, capture: t0, ready: t1}
			s.frame = f
			spare, prev = prev, img
			s.latCapture = addSample(s.latCapture, ms(t1.Sub(t0)))
			f.seq = s.ring.add("frame", map[string]any{
				"capture_ms": t0.UnixMilli(), "ready_ms": t1.UnixMilli(),
				"x": rect.X, "y": rect.Y, "w": rect.W, "h": rect.H,
				"regions": regions, "changed": round3(frac), "fps": round3(p.cur), "capture": mode,
			})
			s.feedbackLocked(f)
		} else {
			spare = img
			s.feedbackTimeoutLocked()
		}
		s.fpsNow = p.cur
		s.mu.Unlock()
		d := p.next(changed) - time.Since(t0)
		if d < 0 {
			d = 0
		}
		t := time.NewTimer(d)
		select {
		case <-s.stopped:
			t.Stop()
			return
		case <-s.wake:
			t.Stop()
			p.bump()
		case <-t.C:
		}
	}
}

func (s *Session) sleep(d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-s.stopped:
		return false
	case <-t.C:
		return true
	}
}

// feedbackLocked: the first changed frame that finished after an action
// started is that action's feedback. A capture already running when the
// action began can catch the change, and the screen may answer before
// the call that sent the input returns.
func (s *Session) feedbackLocked(f *frame) {
	keep := s.pendingFB[:0]
	for _, a := range s.pendingFB {
		if f.ready.After(a.started) {
			a.FeedbackMs = f.ready.UnixMilli()
			a.Feedback = "frame"
			lat := ms(f.ready.Sub(a.started))
			s.latFeedback = addSample(s.latFeedback, lat)
			ev := map[string]any{
				"id": a.ID, "frame": f.seq, "latency_ms": round3(lat),
				"since_accepted_ms": f.ready.UnixMilli() - a.AcceptedMs,
			}
			if !a.ended.IsZero() {
				ev["after_end_ms"] = round3(ms(f.ready.Sub(a.ended)))
			}
			s.ring.add("feedback", ev)
			close(a.fbDone)
			continue
		}
		keep = append(keep, a)
	}
	s.pendingFB = keep
}

func (s *Session) feedbackTimeoutLocked() {
	keep := s.pendingFB[:0]
	for _, a := range s.pendingFB {
		if !a.ended.IsZero() && time.Since(a.ended) > 3*time.Second {
			a.Feedback = "none"
			s.ring.add("feedback", map[string]any{"id": a.ID, "frame": nil, "latency_ms": nil, "note": "no change on screen within 3s"})
			close(a.fbDone)
			continue
		}
		keep = append(keep, a)
	}
	s.pendingFB = keep
}

func (s *Session) dropPendingLocked(a *Action) {
	keep := s.pendingFB[:0]
	for _, p := range s.pendingFB {
		if p != a {
			keep = append(keep, p)
		}
	}
	s.pendingFB = keep
}

// --- actions ----------------------------------------------------------

// ErrNotHolder: the agent does not hold the lease right now.
type ErrNotHolder struct{ Holder, Reason string }

func (e ErrNotHolder) Error() string {
	if e.Holder == HolderHuman {
		return "the person has control (they used the mouse or keyboard); run `aos live resume` when they are done"
	}
	return fmt.Sprintf("control is %s (%s); run `aos live resume`", e.Holder, e.Reason)
}

// ErrLease: wrong or missing lease token.
var ErrLease = errors.New("this session's control lease is needed: pass --lease=<the lease `aos live start` printed>")

// Submit queues an action and returns it.
func (s *Session) Submit(spec ActionSpec, lease string) (*Action, error) {
	if err := spec.Validate(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.opts.NoLease && lease != s.lease {
		return nil, ErrLease
	}
	if s.holder != HolderAgent {
		return nil, ErrNotHolder{s.holder, s.holderReason}
	}
	s.nextAction++
	ctx, cancel := context.WithCancel(context.Background())
	a := &Action{ID: fmt.Sprintf("a%d", s.nextAction), Spec: spec, State: "queued", AcceptedMs: time.Now().UnixMilli(),
		ctx: ctx, cancel: cancel, fbDone: make(chan struct{}), doneCh: make(chan struct{})}
	s.queue = append(s.queue, a)
	s.remember(a)
	s.ring.add("action", actionFields(a))
	signal(s.kick)
	return a, nil
}

func (s *Session) remember(a *Action) {
	s.recent = append(s.recent, a)
	if len(s.recent) > 50 {
		s.recent = s.recent[len(s.recent)-50:]
	}
}

// Wait waits until the action has finished and its feedback is known.
func (s *Session) Wait(a *Action, timeout time.Duration) Action {
	t := time.NewTimer(timeout)
	defer t.Stop()
	for _, ch := range []chan struct{}{a.doneCh, a.fbDone} {
		select {
		case <-ch:
		case <-t.C:
		case <-s.stopped:
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return *a
}

func (s *Session) executor() {
	for {
		select {
		case <-s.stopped:
			return
		case <-s.kick:
		}
		for {
			s.mu.Lock()
			if len(s.queue) == 0 {
				s.mu.Unlock()
				break
			}
			a := s.queue[0]
			s.queue = s.queue[1:]
			if a.ctx.Err() != nil {
				s.mu.Unlock()
				continue
			}
			if s.holder != HolderAgent {
				s.finishLocked(a, "cancelled", "lease:"+s.holder, nil)
				s.mu.Unlock()
				continue
			}
			s.current = a
			a.State = "running"
			a.started = time.Now()
			a.StartedMs = a.started.UnixMilli()
			s.pendingFB = append(s.pendingFB, a)
			s.ring.add("action", actionFields(a))
			s.mu.Unlock()
			signal(s.wake) // back to the full rate while the action runs

			err := s.exec(a)

			s.mu.Lock()
			s.current = nil
			switch {
			case a.ctx.Err() != nil:
				s.finishLocked(a, "cancelled", a.Reason, nil)
			case err != nil:
				s.finishLocked(a, "failed", "", err)
			default:
				s.finishLocked(a, "done", "", nil)
			}
			s.mu.Unlock()
			signal(s.wake)
			signal(s.axWake)
		}
	}
}

func (s *Session) finishLocked(a *Action, state, reason string, err error) {
	if a.State == "done" || a.State == "failed" || a.State == "cancelled" {
		return
	}
	a.State = state
	if reason != "" {
		a.Reason = reason
	}
	if err != nil {
		a.Error = err.Error()
	}
	a.ended = time.Now()
	a.EndedMs = a.ended.UnixMilli()
	if a.StartedMs > 0 {
		s.latAction = addSample(s.latAction, float64(a.EndedMs-a.StartedMs))
	}
	s.counts[state]++
	s.ring.add("action", actionFields(a))
	if state != "done" {
		s.dropPendingLocked(a)
		select {
		case <-a.fbDone:
		default:
			close(a.fbDone)
		}
	}
	close(a.doneCh)
	a.cancel()
}

func (s *Session) markOwn(x, y int) {
	s.mu.Lock()
	s.expectX, s.expectY = x, y
	s.ownUntil = time.Now().Add(300 * time.Millisecond)
	s.mu.Unlock()
}

func (s *Session) exec(a *Action) error {
	sp := a.Spec
	switch sp.Kind {
	case "wait":
		t := time.NewTimer(time.Duration(sp.Ms) * time.Millisecond)
		defer t.Stop()
		select {
		case <-a.ctx.Done():
		case <-t.C:
		}
		return nil
	case "move":
		s.markOwn(*sp.X, *sp.Y)
		return s.p.Move(*sp.X, *sp.Y)
	case "click":
		s.markOwn(*sp.X, *sp.Y)
		err := s.p.Click(*sp.X, *sp.Y, sp.Button, sp.Double)
		s.markOwn(*sp.X, *sp.Y)
		return err
	case "key":
		return s.p.Key(sp.Keys, sp.App)
	case "click-text":
		res, err := s.p.ClickText(sp.Text, sp.App, sp.Title)
		if x, y, err2 := s.p.Cursor(); err2 == nil {
			s.markOwn(x, y)
		}
		s.mu.Lock()
		a.Result = res
		s.mu.Unlock()
		return err
	case "type":
		r := []rune(sp.Text)
		for i := 0; i < len(r); i += s.opts.TypeChunk {
			if a.ctx.Err() != nil {
				return nil
			}
			j := min(i+s.opts.TypeChunk, len(r))
			if err := s.p.Type(string(r[i:j]), sp.App); err != nil {
				return err
			}
			s.mu.Lock()
			a.Typed = j
			s.mu.Unlock()
		}
		return nil
	}
	return fmt.Errorf("unknown action %q", sp.Kind)
}

// Cancel cancels one action by id, or the running one and the queue.
func (s *Session) Cancel(id string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if id == "" {
		return s.cancelAllLocked("cancel")
	}
	for _, a := range append([]*Action{s.current}, s.queue...) {
		if a != nil && a.ID == id {
			s.cancelLocked(a, "cancel")
			return 1
		}
	}
	return 0
}

func (s *Session) cancelLocked(a *Action, reason string) {
	a.Reason = reason
	a.cancel()
	if a != s.current {
		s.finishLocked(a, "cancelled", reason, nil)
	}
}

func (s *Session) cancelAllLocked(reason string) int {
	n := 0
	if s.current != nil {
		s.cancelLocked(s.current, reason)
		n++
	}
	for _, a := range s.queue {
		s.cancelLocked(a, reason)
		n++
	}
	s.queue = nil
	return n
}

// --- the person ------------------------------------------------------

func (s *Session) humanLoop() {
	src, err := s.p.WatchHuman()
	s.mu.Lock()
	if err != nil {
		s.humanMode = "pointer"
		s.expectX, s.expectY, _ = s.p.Cursor()
	} else {
		s.humanMode = "input-events"
	}
	s.mu.Unlock()
	if err != nil {
		s.warn("watching the pointer only (" + err.Error() + "): the person's typing does not take control on this platform")
	}
	var lastN, lastEsc uint64
	if src != nil {
		defer src.Stop()
		_, lastN, lastEsc = src.Read()
	}
	t := time.NewTicker(25 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-s.stopped:
			return
		case <-t.C:
		}
		if src != nil {
			last, n, esc := src.Read()
			if esc > lastEsc {
				s.Stop("escape")
				return
			}
			if n > lastN {
				lastN = n
				s.HumanInputAt("input", last)
			}
			continue
		}
		x, y, err := s.p.Cursor()
		if err != nil {
			continue
		}
		s.mu.Lock()
		moved := x != s.expectX || y != s.expectY
		own := time.Now().Before(s.ownUntil)
		s.expectX, s.expectY = x, y
		s.mu.Unlock()
		if moved && !own {
			s.HumanInputAt("pointer", time.Now())
		}
	}
}

// HumanInputAt records the person's input (at is when the OS saw it):
// they take control, and the running action and the queue are cancelled.
func (s *Session) HumanInputAt(source string, at time.Time) {
	if at.IsZero() {
		at = time.Now()
	}
	s.mu.Lock()
	s.lastHuman = time.Now()
	s.humanEvents++
	took := s.holder == HolderAgent
	if took {
		s.holder, s.holderReason = HolderHuman, "human-input"
		n := s.cancelAllLocked("human-input")
		s.ring.add("lease", map[string]any{"holder": HolderHuman, "reason": "human-input", "source": source, "cancelled": n,
			"input_ms": at.UnixMilli(), "latency_ms": round3(ms(time.Since(at)))})
	}
	s.mu.Unlock()
	if took {
		signal(s.wake)
	}
}

// Pause hands control to the person.
func (s *Session) Pause() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.holder == HolderPaused {
		return
	}
	s.holder, s.holderReason = HolderPaused, "pause"
	n := s.cancelAllLocked("pause")
	s.ring.add("lease", map[string]any{"holder": HolderPaused, "reason": "pause", "cancelled": n})
}

// ErrPersonActive: resume was refused because the person is still busy.
type ErrPersonActive struct{ IdleFor, Need time.Duration }

func (e ErrPersonActive) Error() string {
	return fmt.Sprintf("the person used the mouse or keyboard %.1fs ago; resume needs %.0fs of quiet (or --force)", e.IdleFor.Seconds(), e.Need.Seconds())
}

// Resume gives control back to the agent.
func (s *Session) Resume(lease string, force bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.opts.NoLease && lease != s.lease {
		return ErrLease
	}
	if s.holder == HolderAgent {
		return nil
	}
	if idle := time.Since(s.lastHuman); !force && !s.lastHuman.IsZero() && idle < s.opts.ResumeIdle {
		return ErrPersonActive{idle, s.opts.ResumeIdle}
	}
	s.holder, s.holderReason = HolderAgent, "resume"
	s.ring.add("lease", map[string]any{"holder": HolderAgent, "reason": "resume"})
	signal(s.wake)
	return nil
}

// Touch records that the agent called in (keeps the lease alive).
func (s *Session) Touch() {
	s.mu.Lock()
	s.lastClient = time.Now()
	s.mu.Unlock()
}

func (s *Session) housekeeping() {
	t := time.NewTicker(500 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-s.stopped:
			return
		case <-t.C:
		}
		if s.opts.TTL > 0 && time.Since(s.start) > s.opts.TTL {
			s.Stop("ttl")
			return
		}
		s.mu.Lock()
		if s.opts.LeaseTTL > 0 && s.holder == HolderAgent && time.Since(s.lastClient) > s.opts.LeaseTTL {
			s.holder, s.holderReason = HolderPaused, "expired"
			n := s.cancelAllLocked("expired")
			s.ring.add("lease", map[string]any{"holder": HolderPaused, "reason": "expired", "cancelled": n})
		}
		s.feedbackTimeoutLocked()
		s.mu.Unlock()
	}
}

// --- accessibility ---------------------------------------------------

type axItem struct {
	Text  string `json:"text"`
	Role  string `json:"role"`
	Value string `json:"value,omitempty"`
	X     int    `json:"x"`
	Y     int    `json:"y"`
	W     int    `json:"w"`
	H     int    `json:"h"`
}

func (s *Session) axLoop() {
	if !s.opts.AX {
		return
	}
	var prevWin WindowInfo
	prev := map[string]axItem{}
	t := time.NewTicker(s.opts.AXEvery)
	defer t.Stop()
	for {
		select {
		case <-s.stopped:
			return
		case <-t.C:
		case <-s.axWake:
		}
		t0 := time.Now()
		win, items, err := s.p.FocusedTexts()
		if err != nil {
			continue
		}
		cur := make(map[string]axItem, len(items))
		for _, it := range items {
			k := it.Role + "\x00" + it.Text
			cur[k] = axItem{Text: it.Text, Role: it.Role, Value: it.Value, X: it.Bounds.X, Y: it.Bounds.Y, W: it.Bounds.W, H: it.Bounds.H}
		}
		var added, removed, changed []axItem
		for k, v := range cur {
			if o, ok := prev[k]; !ok {
				added = append(added, v)
			} else if o != v {
				changed = append(changed, v)
			}
		}
		for k, v := range prev {
			if _, ok := cur[k]; !ok {
				removed = append(removed, v)
			}
		}
		winChanged := win.ID != prevWin.ID
		if winChanged || len(added)+len(removed)+len(changed) > 0 {
			ev := map[string]any{"window": win, "source": "poll", "items": len(items),
				"read_ms": ms(time.Since(t0)), "focus_changed": winChanged,
				"n_added": len(added), "n_removed": len(removed), "n_changed": len(changed)}
			ev["added"] = capItems(added)
			ev["removed"] = capItems(removed)
			ev["changed"] = capItems(changed)
			s.ring.add("ax", ev)
		}
		prevWin, prev = win, cur
	}
}

func capItems(v []axItem) []axItem {
	sort.Slice(v, func(i, j int) bool {
		if v[i].Y != v[j].Y {
			return v[i].Y < v[j].Y
		}
		return v[i].X < v[j].X
	})
	if len(v) > 40 {
		return v[:40]
	}
	return v
}

// --- helpers ---------------------------------------------------------

func actionFields(a *Action) map[string]any {
	m := map[string]any{"id": a.ID, "state": a.State, "action": a.Spec, "accepted_ms": a.AcceptedMs}
	if a.StartedMs > 0 {
		m["started_ms"] = a.StartedMs
	}
	if a.EndedMs > 0 {
		m["ended_ms"] = a.EndedMs
	}
	if a.Reason != "" {
		m["reason"] = a.Reason
	}
	if a.Error != "" {
		m["error"] = a.Error
	}
	if a.Typed > 0 {
		m["typed"] = a.Typed
	}
	if a.Result != nil {
		m["result"] = a.Result
	}
	return m
}

func ms(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

func round3(f float64) float64 { return float64(int64(f*1000+0.5)) / 1000 }

func addSample(v []float64, x float64) []float64 {
	v = append(v, x)
	if len(v) > 2000 {
		v = v[len(v)-2000:]
	}
	return v
}

// Percentiles of a sample, nearest rank.
func percentiles(v []float64) map[string]any {
	if len(v) == 0 {
		return map[string]any{"n": 0}
	}
	c := append([]float64(nil), v...)
	sort.Float64s(c)
	at := func(p float64) float64 {
		i := int(p*float64(len(c))+0.5) - 1
		if i < 0 {
			i = 0
		}
		if i >= len(c) {
			i = len(c) - 1
		}
		return round3(c[i])
	}
	return map[string]any{"n": len(c), "p50": at(0.5), "p95": at(0.95), "max": round3(c[len(c)-1])}
}
