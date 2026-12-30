package show

import (
	"errors"
	"fmt"
	"math"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/ebitengine/purego/objc"
)

const (
	defaultPosition = "top-right"

	margin = 8 // points from the edges of the screen
	// tick is how often the mouse and Esc are looked at: shorter than a tap on a key.
	tick = 25 * time.Millisecond
	// showWait is how long the window may take to come on screen. It is shorter than startWait, so that the
	// caller gets this error and not a general one.
	showWait = 10 * time.Second

	levelStatus = 25 // NSStatusWindowLevel
	keyEsc      = 53
)

// workArea is the part of the screen prepare found that is free of the menu bar and the Dock.
var workArea nsRect

func hideConsole(*exec.Cmd) {}

// prepare only reads, so it works on any thread.
func prepare() (screen, error) {
	if err := load(); err != nil {
		return screen{}, err
	}
	runtime.LockOSThread() // a pool belongs to its thread
	defer runtime.UnlockOSThread()
	pool := poolPush()
	defer poolPop(pool)
	// Without a session (SSH with nobody logged in, a system service) AppKit can end the process: ask first.
	session := sessionInfo()
	if session == 0 {
		return screen{}, errors.New("there is no desktop to show a window on: nobody is logged in at the screen, or this runs outside their session")
	}
	cfRelease(session)
	// mainScreen is the monitor with the keyboard focus, not the first one.
	s := cls("NSScreen").Send(sel("mainScreen"))
	if s == 0 {
		return screen{}, errors.New("there is no screen")
	}
	workArea = objc.Send[nsRect](s, sel("visibleFrame"))
	return screen{W: workArea.W, H: workArea.H, Scale: objc.Send[float64](s, sel("backingScaleFactor"))}, nil
}

// place is where a window of w by h goes in area.
func place(position string, area nsRect, w, h float64) nsRect {
	r := nsRect{area.X + (area.W-w)/2, area.Y + (area.H-h)/2, w, h}
	switch {
	case strings.HasSuffix(position, "left"):
		r.X = area.X + margin
	case strings.HasSuffix(position, "right"):
		r.X = area.X + area.W - w - margin
	}
	switch {
	case strings.HasPrefix(position, "top"):
		r.Y = area.Y + area.H - h - margin
	case strings.HasPrefix(position, "bottom"):
		r.Y = area.Y + margin
	}
	r.X, r.Y = math.Round(r.X), math.Round(r.Y) // whole pixels, or the picture gets soft
	return r
}

// has says whether p is on the pill.
func (b *viewButton) has(p point) bool {
	r := min(b.W, b.H) / 2
	// The distance to the line, or for a ball the point, that the pill is drawn around.
	x := max(math.Abs(p.X-b.At.X)-(b.W/2-r), 0)
	y := max(math.Abs(p.Y-b.At.Y)-(b.H/2-r), 0)
	return math.Hypot(x, y) <= r
}

// hit says whether p is on the window, so on its body or a button, and on which button, -1 for none.
func (v *view) hit(p point) (on bool, button int) {
	for i := len(v.Buttons) - 1; i >= 0; i-- { // the last one is drawn on top
		if v.Buttons[i].has(p) {
			return true, i
		}
	}
	j := len(v.Outline) - 1
	for i, a := range v.Outline {
		b := v.Outline[j]
		if (a.Y > p.Y) != (b.Y > p.Y) && p.X < (b.X-a.X)*(p.Y-a.Y)/(b.Y-a.Y)+a.X {
			on = !on
		}
		j = i
	}
	return on, -1
}

// escKey turns the state of the key into presses. One that is held from before is not a press.
type escKey struct{ down bool }

func (k *escKey) pressed(down bool) bool {
	was := k.down
	k.down = down
	return down && !was
}

func escDown() bool { return keyState(0, keyEsc) } // 0: as all programs of this session see it

// look is what the picture depends on.
type look struct {
	scale     float64
	hot, down int
}

// panel is the open window. Everything in it belongs to the main thread.
type panel struct {
	v       view
	app, id objc.ID
	layer   objc.ID
	buttons []objc.ID
	mode    objc.ID // of the event loop
	frame   nsRect

	shown  float64 // uptime when it came on screen, 0 before
	takes  bool    // it takes clicks now; otherwise they go to what is behind
	press  int     // the button the mouse went down on, -1
	calm   int     // rounds since the window last had to do with the mouse
	now    look
	drawn  look
	answer string
}

// current is the window the methods of the button class work for: a process shows one.
var current *panel

// armed says whether button i worked at the time t.
func (w *panel) armed(i int, t float64) bool {
	return w.shown > 0 && t >= w.shown+w.v.Buttons[i].Arm.Seconds()
}

func (w *panel) late(t float64) bool {
	return w.v.Timeout > 0 && w.shown > 0 && t >= w.shown+w.v.Timeout.Seconds()
}

// choose takes a press on button i made at the time t. The first one counts.
func (w *panel) choose(i int, t float64) {
	if w.answer == "" && w.armed(i, t) && !w.late(t) {
		w.answer = w.v.Buttons[i].ID
	}
}

// The mouse on a button. NSButton's own mouseDown: runs a loop until the mouse is up, and Esc, the timeout and
// quit would wait for it, so these take its place. A press is down and up on the same button. t is the time of
// the event and not of its arrival: a click that waited in the queue is as old as it is.

func (w *panel) mouseDown(p point, t float64) {
	if _, i := w.v.hit(p); i >= 0 && w.armed(i, t) {
		w.press, w.now.down = i, i
	}
}

func (w *panel) mouseDragged(p point) {
	w.now.down = -1
	if _, i := w.v.hit(p); i == w.press {
		w.now.down = i
	}
}

func (w *panel) mouseUp(p point, t float64) {
	i := w.press
	w.press, w.now.down = -1, -1
	if _, up := w.v.hit(p); i >= 0 && up == i {
		w.choose(i, t)
	}
}

// follow is told where the mouse is. Clicks outside the shape have to reach the app behind, and a window
// can only take all clicks or none, so that changes with the mouse.
func (w *panel) follow(p point, t float64) {
	on, i := w.v.hit(p)
	if on != w.takes && w.press < 0 {
		w.takes, w.calm = on, 0
		w.id.Send(sel("setIgnoresMouseEvents:"), !on)
	}
	if i >= 0 && !w.armed(i, t) {
		i = -1
	}
	w.now.hot = i
}

// inWindow turns a place in AppKit's coordinates into one in the picture. from is the zero point of the
// window in the same coordinates.
func (w *panel) inWindow(p, from point) point {
	return point{p.X - from.X, w.v.H - (p.Y - from.Y)}
}

func (w *panel) mouse() point {
	f := objc.Send[nsRect](w.id, sel("frame")) // it moves when a monitor goes away
	return w.inWindow(objc.Send[point](cls("NSEvent"), sel("mouseLocation")), point{f.X, f.Y})
}

func event(e objc.ID) (point, float64) {
	return current.inWindow(objc.Send[point](e, sel("locationInWindow")), point{}), objc.Send[float64](e, sel("timestamp"))
}

func registerClasses() error {
	no := func(objc.ID, objc.SEL) bool { return false }
	_, err := objc.RegisterClass("AosShowPanel", objc.GetClass("NSPanel"), nil, nil, []objc.MethodDef{
		{Cmd: sel("canBecomeKeyWindow"), Fn: no}, // so no key ever gets here
		{Cmd: sel("canBecomeMainWindow"), Fn: no},
	})
	if err != nil {
		return err
	}
	_, err = objc.RegisterClass("AosShowButton", objc.GetClass("NSButton"), nil, nil, []objc.MethodDef{
		{Cmd: sel("acceptsFirstMouse:"), Fn: func(objc.ID, objc.SEL, objc.ID) bool { return true }},
		{Cmd: sel("performKeyEquivalent:"), Fn: func(objc.ID, objc.SEL, objc.ID) bool { return false }},
		{Cmd: sel("keyDown:"), Fn: func(objc.ID, objc.SEL, objc.ID) {}},
		{Cmd: sel("mouseDown:"), Fn: func(_ objc.ID, _ objc.SEL, e objc.ID) { current.mouseDown(event(e)) }},
		{Cmd: sel("mouseDragged:"), Fn: func(_ objc.ID, _ objc.SEL, e objc.ID) { p, _ := event(e); current.mouseDragged(p) }},
		{Cmd: sel("mouseUp:"), Fn: func(_ objc.ID, _ objc.SEL, e objc.ID) { current.mouseUp(event(e)) }},
		// VoiceOver presses the control itself, not with the mouse.
		{Cmd: sel("aosPress:"), Fn: func(b objc.ID, _ objc.SEL, _ objc.ID) {
			current.choose(objc.Send[int](b, sel("tag")), uptime())
		}},
	})
	return err
}

// newPanel builds the window and does not show it yet.
func newPanel(v view) (*panel, error) {
	if !objc.Send[bool](cls("NSThread"), sel("isMainThread")) {
		return nil, errors.New("a window needs the main thread")
	}
	if objc.GetClass("AosShowPanel") == 0 {
		if err := registerClasses(); err != nil {
			return nil, err
		}
	}
	v.W, v.H = math.Ceil(v.W), math.Ceil(v.H) // whole pixels
	w := &panel{v: v, press: -1, now: look{hot: -1, down: -1}, frame: place(v.Position, workArea, v.W, v.H)}
	current = w
	w.mode = nsString("kCFRunLoopDefaultMode")
	w.app = cls("NSApplication").Send(sel("sharedApplication"))
	w.app.Send(sel("setActivationPolicy:"), 1) // accessory: no Dock icon, no menu bar
	w.app.Send(sel("finishLaunching"))

	const nonactivating, buffered = uint64(1 << 7), uint64(2)
	w.id = objc.Send[objc.ID](cls("AosShowPanel").Send(sel("alloc")), sel("initWithContentRect:styleMask:backing:defer:"), w.frame, nonactivating, buffered, false)
	if w.id == 0 {
		return nil, errors.New("the window cannot be made")
	}
	w.id.Send(sel("setReleasedWhenClosed:"), false)
	w.id.Send(sel("setOpaque:"), false)
	w.id.Send(sel("setBackgroundColor:"), cls("NSColor").Send(sel("clearColor")))
	w.id.Send(sel("setHasShadow:"), false) // it is in the picture
	w.id.Send(sel("setLevel:"), levelStatus)
	w.id.Send(sel("setHidesOnDeactivate:"), false) // this app is never the active one
	w.id.Send(sel("setCanHide:"), false)           // stays with "Hide Others"
	w.id.Send(sel("setAnimationBehavior:"), 2)     // none
	const allSpaces, stationary, notInCycle, overFullScreen = 1 << 0, 1 << 4, 1 << 6, 1 << 8
	w.id.Send(sel("setCollectionBehavior:"), uint64(allSpaces|stationary|notInCycle|overFullScreen))
	w.id.Send(sel("setIgnoresMouseEvents:"), true)

	// The picture, which is also the text for VoiceOver, and over it the buttons.
	content := w.id.Send(sel("contentView"))
	picture := objc.Send[objc.ID](cls("NSView").Send(sel("alloc")), sel("initWithFrame:"), nsRect{0, 0, v.W, v.H})
	w.layer = cls("CALayer").Send(sel("layer"))
	picture.Send(sel("setLayer:"), w.layer)
	picture.Send(sel("setWantsLayer:"), true)
	w.layer.Send(sel("setContentsGravity:"), nsString("topLeft")) // pixel for pixel, never stretched
	role, label := nsString("AXStaticText"), nsString(v.Label)
	picture.Send(sel("setAccessibilityElement:"), true)
	picture.Send(sel("setAccessibilityRole:"), role)
	picture.Send(sel("setAccessibilityValue:"), label)
	content.Send(sel("addSubview:"), picture)
	empty := nsString("")
	for i, b := range v.Buttons {
		q := objc.Send[objc.ID](cls("AosShowButton").Send(sel("alloc")), sel("initWithFrame:"), nsRect{b.At.X - b.W/2, v.H - b.At.Y - b.H/2, b.W, b.H})
		q.Send(sel("setTitle:"), empty)
		q.Send(sel("setKeyEquivalent:"), empty)
		q.Send(sel("setBordered:"), false)
		q.Send(sel("setTransparent:"), true) // draws nothing and works
		q.Send(sel("setFocusRingType:"), 1)  // none
		q.Send(sel("setRefusesFirstResponder:"), true)
		q.Send(sel("setAccessibilityLabel:"), nsString(b.Label))
		q.Send(sel("setTag:"), i)
		q.Send(sel("setTarget:"), q)
		q.Send(sel("setAction:"), sel("aosPress:"))
		q.Send(sel("setEnabled:"), false)
		content.Send(sel("addSubview:"), q)
		w.buttons = append(w.buttons, q)
	}
	return w, nil
}

// scale is that of the monitor the window is on now.
func (w *panel) scale() float64 { return objc.Send[float64](w.id, sel("backingScaleFactor")) }

// draw makes a new picture when something about it changed.
func (w *panel) draw(scale float64) error {
	w.now.scale = scale
	if w.now == w.drawn {
		return nil
	}
	img, err := cgImage(w.v.Draw(w.now.scale, w.now.hot, w.now.down))
	if err != nil {
		return err
	}
	defer cfRelease(img) // the layer keeps it
	change := cls("CATransaction")
	change.Send(sel("begin"))
	change.Send(sel("setDisableActions:"), true) // no fade
	w.layer.Send(sel("setContentsScale:"), w.now.scale)
	w.layer.Send(sel("setContents:"), objc.ID(img))
	change.Send(sel("commit"))
	w.drawn = w.now
	return nil
}

// turn waits up to d for events and passes on all there are.
func (w *panel) turn(d time.Duration) {
	until := objc.Send[objc.ID](cls("NSDate"), sel("dateWithTimeIntervalSinceNow:"), d.Seconds())
	for {
		e := objc.Send[objc.ID](w.app, sel("nextEventMatchingMask:untilDate:inMode:dequeue:"), ^uint64(0), until, w.mode, true)
		if e == 0 {
			return
		}
		w.app.Send(sel("sendEvent:"), e)
		until = 0 // the others without waiting
	}
}

// buttonsOn switches on the controls whose time has come.
func (w *panel) buttonsOn(t float64) {
	for i, b := range w.buttons {
		if b != 0 && w.armed(i, t) {
			b.Send(sel("setEnabled:"), true)
			w.buttons[i] = 0 // done
		}
	}
}

// step is one round of the loop: events, then the buttons, the mouse and the picture.
func (w *panel) step(shown func()) error {
	pool := poolPush()
	defer poolPop(pool)
	// Asking AppKit for events is most of the work here. While the mouse is elsewhere there are hardly any,
	// so then it is done in every tenth round.
	if w.calm++; w.shown == 0 || w.takes || w.press >= 0 || w.calm < 5 || w.calm%10 == 0 {
		w.turn(tick)
	} else {
		time.Sleep(tick)
	}
	t := uptime()
	if w.shown == 0 {
		// Asking for a window is not having it on screen: only the window server says that it can be seen.
		const visible = uint64(1 << 1)
		if objc.Send[uint64](w.id, sel("occlusionState"))&visible != 0 {
			w.shown = t
			shown()
		}
	}
	w.buttonsOn(t)
	w.follow(w.mouse(), t)
	return w.draw(w.scale())
}

func showWindow(v view, shown func(), quit <-chan struct{}) (string, error) {
	pool := poolPush()
	defer poolPop(pool)
	w, err := newPanel(v)
	if err != nil {
		return "", err
	}
	defer w.id.Send(sel("orderOut:"), objc.ID(0))
	w.follow(w.mouse(), 0)
	if err := w.draw(w.scale()); err != nil {
		return "", err
	}
	esc := escKey{down: escDown()}
	w.id.Send(sel("orderFrontRegardless"))
	start := time.Now()
	for {
		if err := w.step(shown); err != nil {
			return "", err
		}
		escaped := esc.pressed(escDown())
		if w.answer != "" {
			return w.answer, nil
		}
		select {
		case <-quit:
			return Closed, nil
		default:
		}
		switch {
		case w.shown == 0 && time.Since(start) > showWait:
			return "", fmt.Errorf("the window did not come on screen in %s: is the screen locked or off?", showWait)
		case w.shown == 0:
		case escaped:
			return Closed, nil
		case w.late(uptime()):
			return Timeout, nil
		}
	}
}
