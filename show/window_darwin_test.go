package show

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"math"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

// trial has a round body, a ball and a pill on its edge; the second one works after a second. It is never
// put on a screen.
func trial() view {
	v := view{W: 300, H: 260, Label: "Run this? ls", Position: "bottom-right"}
	for i := range 60 {
		a := float64(i) * math.Pi / 30
		v.Outline = append(v.Outline, point{150 + 100*math.Cos(a), 110 + 100*math.Sin(a)})
	}
	v.Buttons = []viewButton{
		{ID: "no", Label: "No", At: point{100, 210}, W: 60, H: 60},
		{ID: "yes", Label: "Yes", At: point{210, 210}, W: 100, H: 40, Arm: time.Second},
	}
	v.Draw = func(k float64, hot, down int) *image.RGBA {
		img := image.NewRGBA(image.Rect(0, 0, int(v.W*k), int(v.H*k)))
		for y := range img.Rect.Dy() {
			for x := range img.Rect.Dx() {
				switch on, i := v.hit(point{float64(x) / k, float64(y) / k}); {
				case i >= 0 && i == down:
					img.Set(x, y, color.Black)
				case i >= 0:
					img.Set(x, y, color.RGBA{200, uint8(80 * i), 0, 255})
				case on:
					img.Set(x, y, color.White)
				}
			}
		}
		return img
	}
	return v
}

func TestPlace(t *testing.T) {
	area := nsRect{-1000, 90, 1000, 800} // a monitor to the left, with a Dock
	for position, want := range map[string]point{
		"top-right":    {-308, 682},
		"top-left":     {-992, 682},
		"bottom-right": {-308, 98},
		"bottom-left":  {-992, 98},
		"center":       {-650, 390},
	} {
		if r := place(position, area, 300, 200); r != (nsRect{want.X, want.Y, 300, 200}) {
			t.Errorf("%s: %v", position, r)
		}
	}
}

func TestHit(t *testing.T) {
	v := trial()
	for _, c := range []struct {
		p  point
		on bool
		i  int
	}{
		{point{150, 110}, true, -1},
		{point{100, 210}, true, 0},
		{point{100, 238}, true, 0},   // on the ball, below the body
		{point{75, 235}, false, -1},  // in the corner of the ball's square
		{point{200, 229}, true, 1},   // on the pill
		{point{258, 210}, true, 1},   // at its end
		{point{257, 227}, false, -1}, // in its corner
		{point{200, 232}, false, -1}, // below it
		{point{5, 5}, false, -1},
		{point{-50, 110}, false, -1},
	} {
		if on, i := v.hit(c.p); on != c.on || i != c.i {
			t.Errorf("%v: %v %d", c.p, on, i)
		}
	}
	tall := viewButton{At: point{50, 50}, W: 20, H: 60}
	if !tall.has(point{50, 79}) || !tall.has(point{59, 35}) || tall.has(point{59, 79}) {
		t.Error("a pill that stands")
	}
}

func TestInWindow(t *testing.T) {
	w := &panel{v: trial()}
	if p := w.inWindow(point{-900, 350}, point{-1000, 100}); p != (point{100, 10}) {
		t.Error(p)
	}
}

func TestEscHeldFromBeforeIsNoPress(t *testing.T) {
	k := escKey{down: true}
	for i, c := range []struct{ down, press bool }{{true, false}, {true, false}, {false, false}, {true, true}, {true, false}, {false, false}, {true, true}} {
		if k.pressed(c.down) != c.press {
			t.Errorf("step %d", i)
		}
	}
}

// All of this on the clock of the events: the window came on screen at 100 and stays 30 seconds.
func TestPresses(t *testing.T) {
	no, yes, body := point{100, 210}, point{200, 210}, point{150, 110}
	for name, c := range map[string]struct {
		down, up point
		at, to   float64
		want     string
	}{
		"a press":                    {yes, yes, 102, 102.1, "yes"},
		"no delay for the other":     {no, no, 100, 100.1, "no"},
		"before it is on screen":     {no, no, 99, 99.1, ""},
		"too early":                  {yes, yes, 100.9, 100.95, ""},
		"down too early, up in time": {yes, yes, 100.9, 101.5, ""},
		"let go beside it":           {yes, body, 102, 102.1, ""},
		"let go on the other":        {yes, no, 102, 102.1, ""},
		"from the body":              {body, yes, 102, 102.1, ""},
		"after the timeout":          {no, no, 129.9, 130, ""},
	} {
		w := &panel{v: trial(), shown: 100, press: -1}
		w.v.Timeout = 30 * time.Second
		w.mouseDown(c.down, c.at)
		w.mouseUp(c.up, c.to)
		if w.answer != c.want || w.press != -1 || w.now.down != -1 {
			t.Errorf("%s: %q %+v", name, w.answer, w.now)
		}
	}
	w := &panel{v: trial(), press: -1}
	if w.choose(0, 5); w.answer != "" {
		t.Error("pressed before it was on screen")
	}
	w.shown = 1
	w.choose(0, 5)
	if w.choose(1, 6); w.answer != "no" {
		t.Error("the first press does not count")
	}
}

func TestDragShowsWhereItWouldPress(t *testing.T) {
	w := &panel{v: trial(), shown: 100, press: -1}
	w.mouseDown(point{200, 210}, 102)
	for _, c := range []struct {
		p    point
		down int
	}{{point{201, 211}, 1}, {point{100, 210}, -1}, {point{200, 210}, 1}} {
		if w.mouseDragged(c.p); w.now.down != c.down {
			t.Errorf("%v: %d", c.p, w.now.down)
		}
	}
}

func TestNoSessionIsAnError(t *testing.T) {
	needWindows(t)
	was := sessionInfo
	defer func() { sessionInfo = was }()
	sessionInfo = func() uintptr { return 0 }
	if _, err := prepare(); err == nil || !strings.Contains(err.Error(), "nobody is logged in") {
		t.Error(err)
	}
}

func TestCGImage(t *testing.T) {
	if err := load(); err != nil {
		t.Skip(err)
	}
	if _, err := cgImage(image.NewRGBA(image.Rectangle{})); err == nil {
		t.Error("an empty picture was taken")
	}
	img, err := cgImage(image.NewRGBA(image.Rect(0, 0, 3, 5)))
	if err != nil {
		t.Fatal(err)
	}
	cfRelease(img)
}

// The tests below run in the copy of the test program that Ask starts, because AppKit needs its main thread.
const liveEnv = "AOS_SHOW_LIVE_COPY"

var _ = func() bool {
	switch os.Getenv(liveEnv) {
	case "hidden":
		window = hidden
	case "press":
		window = livePress
	case "route":
		window = liveRoute
	}
	return true
}()

type checks []string

func (c *checks) that(ok bool, what string, args ...any) {
	if !ok {
		*c = append(*c, fmt.Sprintf(what, args...))
	}
}

func (c checks) result(answer string) (string, error) {
	if len(c) > 0 {
		return "", errors.New(strings.Join(c, "; "))
	}
	return answer, nil
}

// Everything about the window that can be seen without putting it on a screen.
func TestWindowOffScreen(t *testing.T) {
	needWindows(t)
	t.Setenv(liveEnv, "hidden")
	if a, err := Ask(context.Background(), ask); err != nil || a.Answer != "yes" {
		t.Fatalf("%+v %v", a, err)
	}
}

func hidden(_ view, shown func(), _ <-chan struct{}) (string, error) {
	shown() // so that the caller listens; nothing is shown
	var c checks
	v := trial()
	v.W, v.H = 299.5, 259.2 // has to become whole
	w, err := newPanel(v)
	if err != nil {
		return "", err
	}
	yes := w.buttons[1]

	// The picture goes to the screen pixel for pixel: the window is on whole pixels, and what the layer
	// paints is what Draw made, the right way up.
	f := objc.Send[nsRect](w.id, sel("frame"))
	c.that(f == w.frame && f.W == 300 && f.H == 260 && f.X == math.Trunc(f.X) && f.Y == math.Trunc(f.Y), "frame %v", f)
	for _, k := range []float64{1, 2} {
		if err := w.draw(k); err != nil {
			return "", err
		}
		c.that(objc.Send[float64](w.layer, sel("contentsScale")) == k, "the layer has another scale than %v", k)
		want, got := v.Draw(k, -1, -1), render(w, k)
		wrong := 0
		for y := range want.Rect.Dy() {
			for x := range want.Rect.Dx() {
				if want.RGBAAt(x, y) != got.RGBAAt(x, y) {
					wrong++
				}
			}
		}
		c.that(wrong == 0, "at scale %v %d pixels differ from the picture", k, wrong)
	}
	// The controls lie where the picture has the buttons.
	for i, b := range w.buttons {
		q, r := v.Buttons[i], objc.Send[nsRect](b, sel("frame"))
		c.that(r == nsRect{q.At.X - q.W/2, 260 - q.At.Y - q.H/2, q.W, q.H}, "button %d is at %v", i, r)
	}

	text := func(o objc.ID, get string) string {
		s := objc.Send[objc.ID](o, sel(get))
		if s == 0 {
			return ""
		}
		return objc.Send[string](s, sel("UTF8String"))
	}
	picture := w.id.Send(sel("contentView")).Send(sel("subviews")).Send(sel("objectAtIndex:"), 0)
	c.that(text(picture, "accessibilityRole") == "AXStaticText" && text(picture, "accessibilityValue") == v.Label, "the text for a screen reader is %q, %q", text(picture, "accessibilityRole"), text(picture, "accessibilityValue"))
	c.that(text(yes, "accessibilityLabel") == "Yes", "the button is called %q", text(yes, "accessibilityLabel"))
	c.that(text(yes, "keyEquivalent") == "", "a key presses it")
	c.that(objc.Send[bool](yes, sel("acceptsFirstMouse:"), objc.ID(0)), "the first click is lost")
	c.that(!objc.Send[bool](w.id, sel("canBecomeKeyWindow")) && !objc.Send[bool](w.app, sel("isActive")), "it can take the focus")

	// The shape, with places given and not from the mouse.
	ignores := func() bool { return objc.Send[bool](w.id, sel("ignoresMouseEvents")) }
	c.that(ignores(), "it starts with taking clicks")
	w.shown = uptime()
	w.follow(point{150, 110}, w.shown)
	c.that(!ignores(), "a click on the body goes through")
	w.follow(point{5, 5}, w.shown)
	c.that(ignores(), "a click beside it does not go through")
	w.follow(v.Buttons[1].At, w.shown+0.5)
	c.that(!ignores() && w.now.hot == -1, "hot before it is armed")
	w.follow(v.Buttons[1].At, w.shown+1.5)
	c.that(w.now.hot == 1, "not hot")

	// Presses before the time, also on a control that is on by mistake.
	click := func(at float64) {
		for i, how := range []string{"mouseDown:", "mouseUp:"} {
			yes.Send(sel(how), mouseEvent(uint64(i+1), v.Buttons[1].At, at))
		}
	}
	c.that(!objc.Send[bool](yes, sel("isEnabled")), "enabled too early")
	yes.Send(sel("accessibilityPerformPress"))
	yes.Send(sel("aosPress:"), yes)
	click(uptime())
	c.that(w.answer == "", "pressed too early")
	w.shown -= 1.1
	w.buttonsOn(uptime())
	c.that(objc.Send[bool](yes, sel("isEnabled")), "not enabled after a second")
	click(w.shown + 0.5)
	c.that(w.answer == "", "a click from too early came late and counted")
	click(uptime())
	c.that(w.answer == "yes", "the click did not press")
	w.answer = ""
	yes.Send(sel("accessibilityPerformPress"))
	return c.result(w.answer)
}

// render paints the layer into a picture, as the system would on a screen of that scale.
func render(w *panel, scale float64) *image.RGBA {
	cg, _ := purego.Dlopen("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics", purego.RTLD_NOW)
	var bitmap func(data unsafe.Pointer, w, h, bits, stride, space uintptr, info uint32) uintptr
	var scaleBy func(ctx uintptr, x, y float64)
	purego.RegisterLibFunc(&bitmap, cg, "CGBitmapContextCreate")
	purego.RegisterLibFunc(&scaleBy, cg, "CGContextScaleCTM")
	img := image.NewRGBA(image.Rect(0, 0, int(w.v.W*scale), int(w.v.H*scale)))
	space := colorSpaceNamed(nsString("kCGColorSpaceSRGB"))
	ctx := bitmap(unsafe.Pointer(&img.Pix[0]), uintptr(img.Rect.Dx()), uintptr(img.Rect.Dy()), 8, uintptr(img.Stride), space, 1)
	scaleBy(ctx, scale, scale)
	w.layer.Send(sel("renderInContext:"), ctx)
	cfRelease(ctx)
	cfRelease(space)
	return img
}

func mouseEvent(kind uint64, p point, at float64) objc.ID {
	return objc.Send[objc.ID](cls("NSEvent"), sel("mouseEventWithType:location:modifierFlags:timestamp:windowNumber:context:eventNumber:clickCount:pressure:"),
		kind, point{p.X, current.v.H - p.Y}, uint64(0), at, objc.Send[int](current.id, sel("windowNumber")), objc.ID(0), 0, 1, float32(1))
}

// The live tests put the notice on the screen for about two seconds each, so they only run when asked:
// AOS_SHOW_LIVE=1 go test -run Live ./show. All events are posted inside the process that shows the window.
// The real mouse and keys are not touched, and so not tested.

func live(t *testing.T, what string) (Answer, error) {
	if os.Getenv("AOS_SHOW_LIVE") == "" {
		t.Skip("shows windows; set AOS_SHOW_LIVE=1")
	}
	needWindows(t)
	t.Setenv(liveEnv, what)
	return Ask(context.Background(), ask)
}

func TestLivePress(t *testing.T) {
	a, err := live(t, "press")
	if err != nil || a.Answer != "yes" || a.After < 1700*time.Millisecond {
		t.Fatalf("%+v %v", a, err)
	}
}

func TestLiveRoute(t *testing.T) {
	if a, err := live(t, "route"); err != nil || a.Answer != Closed {
		t.Fatalf("%+v %v", a, err)
	}
}

// middle is a place on the body, if the shape is not too odd.
func middle(v view) (m point) {
	for _, p := range v.Outline {
		m.X += p.X / float64(len(v.Outline))
		m.Y += p.Y / float64(len(v.Outline))
	}
	return m
}

// livePress posts everything that must not press, and then a real press.
func livePress(v view, shown func(), quit <-chan struct{}) (string, error) {
	v.Timeout = 5 * time.Second
	paint, pressed := v.Draw, false
	v.Draw = func(k float64, hot, down int) *image.RGBA {
		pressed = pressed || down == 1
		return paint(k, hot, down)
	}
	post := func(event func() objc.ID) { // postEvent: works from other threads
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		pool := poolPush()
		defer poolPop(pool)
		current.app.Send(sel("postEvent:atStart:"), event(), false)
	}
	click := func(p point, at float64) {
		post(func() objc.ID { return mouseEvent(1, p, at) })
		time.Sleep(300 * time.Millisecond)
		post(func() objc.ID { return mouseEvent(2, p, at) })
	}
	key := func(kind uint64, text string, code uint16) {
		post(func() objc.ID {
			s := nsString(text)
			return objc.Send[objc.ID](cls("NSEvent"), sel("keyEventWithType:location:modifierFlags:timestamp:windowNumber:context:characters:charactersIgnoringModifiers:isARepeat:keyCode:"),
				kind, point{}, uint64(0), uptime(), objc.Send[int](current.id, sel("windowNumber")), objc.ID(0), s, s, false, code)
		})
	}
	yes := v.Buttons[1].At
	a, err := showWindow(v, func() {
		shown()
		go func() {
			start := uptime()
			click(yes, start) // too early
			time.Sleep(900 * time.Millisecond)
			click(yes, start+0.5) // arrives in time, was made too early
			for _, kind := range []uint64{10, 11} {
				key(kind, "\r", 36)
				key(kind, " ", 49)
			}
			click(middle(v), uptime())
			time.Sleep(200 * time.Millisecond)
			click(yes, uptime())
		}()
	}, quit)
	if err == nil && !pressed {
		err = errors.New("the pressed button was not drawn")
	}
	return a, err
}

// liveRoute tells the window where the mouse would be and asks the window server who gets a click there.
func liveRoute(v view, shown func(), _ <-chan struct{}) (string, error) {
	var c checks
	w, err := newPanel(v)
	if err != nil {
		return "", err
	}
	if err := w.draw(w.scale()); err != nil {
		return "", err
	}
	w.id.Send(sel("orderFrontRegardless"))
	for start := time.Now(); w.shown == 0; {
		if err := w.step(shown); err != nil {
			return "", err
		}
		if time.Since(start) > showWait {
			return "", errors.New("not on screen")
		}
	}
	places := []point{middle(v), {1, 1}, {w.v.W - 1, w.v.H - 1}}
	for _, b := range v.Buttons {
		places = append(places, b.At, point{1, w.v.H - 1}, point{b.At.X + b.W/2 - 1, b.At.Y + b.H/2 - 1})
	}
	number := objc.Send[int](w.id, sel("windowNumber"))
	for _, p := range places {
		w.follow(p, uptime())
		w.turn(100 * time.Millisecond)
		got := objc.Send[int](cls("NSWindow"), sel("windowNumberAtPoint:belowWindowWithWindowNumber:"), point{w.frame.X + p.X, w.frame.Y + w.v.H - p.Y}, 0)
		on, _ := w.v.hit(p)
		c.that((got == number) == on, "a click at %v goes to the wrong window", p)
	}
	c.that(!objc.Send[bool](w.id, sel("isKeyWindow")) && !objc.Send[bool](w.app, sel("isActive")), "it took the focus")
	return c.result(Closed)
}
