//go:build windows

// The live check of the show package: opens notices the way a caller does and meets them from this other
// process, as a person with a mouse and as a screen reader. Every click goes to a window of this check. It
// takes the mouse and the front window for about a minute, and only when nobody is at the PC.
package main

import (
	"context"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/muthuishere/aos/show"
	"github.com/muthuishere/aos/test/windows/harness"
	"golang.org/x/sys/windows"
)

var (
	user32 = windows.NewLazySystemDLL("user32.dll")
	gdi32  = windows.NewLazySystemDLL("gdi32.dll")

	createWindowEx      = user32.NewProc("CreateWindowExW")
	defWindowProc       = user32.NewProc("DefWindowProcW")
	dispatchMessage     = user32.NewProc("DispatchMessageW")
	findWindowEx        = user32.NewProc("FindWindowExW")
	getAncestor         = user32.NewProc("GetAncestor")
	getCursorPos        = user32.NewProc("GetCursorPos")
	getDpiForWindow     = user32.NewProc("GetDpiForWindow")
	getForegroundWindow = user32.NewProc("GetForegroundWindow")
	getLastInputInfo    = user32.NewProc("GetLastInputInfo")
	getMessage          = user32.NewProc("GetMessageW")
	getMonitorInfo      = user32.NewProc("GetMonitorInfoW")
	getWindowRect       = user32.NewProc("GetWindowRect")
	isWindow            = user32.NewProc("IsWindow")
	monitorFromWindow   = user32.NewProc("MonitorFromWindow")
	postMessage         = user32.NewProc("PostMessageW")
	registerClassEx     = user32.NewProc("RegisterClassExW")
	sendInput           = user32.NewProc("SendInput")
	setCursorPos        = user32.NewProc("SetCursorPos")
	setDpiAwareness     = user32.NewProc("SetProcessDpiAwarenessContext")
	setForegroundWindow = user32.NewProc("SetForegroundWindow")
	setWindowPos        = user32.NewProc("SetWindowPos")
	windowFromPoint     = user32.NewProc("WindowFromPoint")
	enumDisplayMonitors = user32.NewProc("EnumDisplayMonitors")
)

type rect struct{ L, T, R, B int32 }

func (r rect) mid() (int32, int32) { return (r.L + r.R) / 2, (r.T + r.B) / 2 }

func (r rect) String() string {
	return fmt.Sprintf("%d,%d %dx%d", r.L, r.T, r.R-r.L, r.B-r.T)
}

var failed int

func check(ok bool, what string, a ...any) bool {
	word := "PASS "
	if !ok {
		word = "FAIL "
		failed++
	}
	fmt.Println(word + fmt.Sprintf(what, a...))
	return ok
}

// stop ends the check early; run cleans up.
type stop string

const inUse = stop("somebody is using the PC")

func main() {
	harness.BePerson()
	runtime.LockOSThread()
	setDpiAwareness.Call(^uintptr(3)) // per monitor, version 2: pixels as they are
	if !harness.AwaitIdle(time.Minute, 2*time.Minute) {
		fmt.Println("NOT RUN: somebody is using the PC")
		os.Exit(2)
	}
	code := run()
	if failed > 0 {
		code = 1
	}
	fmt.Printf("\n%d failed\n", failed)
	os.Exit(code)
}

func run() (code int) {
	var pointer [2]int32
	getCursorPos.Call(uintptr(unsafe.Pointer(&pointer)))
	front, _, _ := getForegroundWindow.Call()
	defer func() {
		e := recover()
		if e != nil {
			fmt.Println("STOPPED:", e)
			code = 3
		}
		if holding {
			mouse(false)
		}
		if e == inUse {
			return // the mouse and the front window are theirs
		}
		setCursorPos.Call(uintptr(pointer[0]), uintptr(pointer[1]))
		time.Sleep(200 * time.Millisecond)
		if front != 0 {
			setForegroundWindow.Call(front)
		}
		now, _, _ := getForegroundWindow.Call()
		check(now == front, "the window that was in front is in front again")
	}()
	person := harness.NewPerson(harness.Tag("aos-show-person-"))
	if person.H == 0 {
		panic(stop("the window of the test did not open"))
	}
	person.Reading = true // no typing: a key could end up in a window of the owner
	defer harness.Post(person.H, harness.WMClose, 0, 0)
	behind := newBehind()
	mons := monitors()
	for i, m := range mons {
		fmt.Printf("monitor %d: work area %v\n", i, m)
	}
	person.Place(int(mons[0].L)+40, int(mons[0].T)+40, 500, 300)
	inFront(person)
	uia := newUIA()

	pressed(person, behind, uia)
	invoked(uia)
	escape(person)
	timeoutAndClose()
	corners(person, mons)
	return 0
}

func inFront(p *harness.Person) {
	if !p.Front() {
		panic(stop("the window of the test did not come to the front"))
	}
	touched()
}

var ask = show.Notice{
	Title: "Run this?", Code: "ls",
	Buttons:  []show.Button{{ID: "chat", Text: "R&D chat"}, {ID: "allow", Text: "Allow once"}},
	NeedsAll: "allow",
}

// notice is an open notice and its two windows.
type notice struct {
	*show.Window
	got              chan show.Answer
	picture, control uintptr
	area             rect
	pid              uint32
}

func open(n show.Notice) *notice {
	o := &notice{got: make(chan show.Answer, 1)}
	n.On = func(a show.Answer) { o.got <- a }
	w, err := show.Open(context.Background(), n)
	if err != nil {
		panic(stop("Open: " + err.Error()))
	}
	o.Window = w
	// Ours are the ones of a child of this process. The control window is above the picture it belongs to.
	class, _ := windows.UTF16PtrFromString("aos-show")
	for h := uintptr(0); ; {
		h, _, _ = findWindowEx.Call(0, h, uintptr(unsafe.Pointer(class)), 0)
		if h == 0 {
			break
		}
		var pid uint32
		_, _ = windows.GetWindowThreadProcessId(windows.HWND(h), &pid)
		if parentOf(pid) != uint32(os.Getpid()) {
			continue
		}
		o.pid = pid
		if o.control == 0 {
			o.control = h
		} else {
			o.picture = h
		}
	}
	if o.picture == 0 {
		w.Close()
		panic(stop("the windows of the notice were not found"))
	}
	o.area = windowRect(o.picture)
	return o
}

func (o *notice) answered(wait time.Duration) string {
	select { // an answer that is there wins over a wait of 0
	case a := <-o.got:
		o.got <- a
		return a.Answer
	default:
	}
	select {
	case a := <-o.got:
		o.got <- a
		return a.Answer
	case <-time.After(wait):
		return ""
	}
}

// beside is a point in the corner of the picture, outside the outline; body is one on the notice.
func (o *notice) beside() (int32, int32) { return o.area.L + 2, o.area.T + 2 }
func (o *notice) body() (int32, int32) {
	return (o.area.L + o.area.R) / 2, o.area.T + (o.area.B-o.area.T)*2/5
}

// pressed: the mouse, the screen reader's view, the arming, and the clicks that go elsewhere, all while
// a poll that never pauses looks for another window in front.
func pressed(person *harness.Person, behind *behind, uia *uia) {
	fmt.Println("\n-- pressed with the mouse")
	kept, report := person.Undisturbed(func() {
		// Behind the notice, so that no click and no picture meets a window of the owner.
		probe := open(ask)
		r := probe.area
		probe.Close()
		behind.cover(rect{r.L - 40, r.T - 40, r.R + 8, r.B + 8})

		o := open(ask)
		opened := time.Now()
		defer o.Close()
		check(o.area == r, "it opens in the same place: %v", o.area)
		els := uia.buttons(o.control)
		took := time.Since(opened)
		for _, e := range els {
			fmt.Printf("      UI Automation: type %d %q on=%v at %v\n", e.kind, e.name, e.on, e.at)
		}
		chat, allow := find(els, "R&D chat"), find(els, "Allow once")
		if !check(chat != nil && allow != nil, "a screen reader finds both buttons by name") {
			return
		}
		check(find(els, "Run this?\nls") != nil, "a screen reader finds the text")
		check(chat.on && !allow.on && took < time.Second, "Allow is off at first, the other is on (%v after opening)", took)

		behind.reset()
		x, y := allow.at.mid()
		click(x, y, o, behind)
		check(o.answered(200*time.Millisecond) == "" && behind.clicks() == 0, "a click on Allow while it is off does nothing (%v after opening)", time.Since(opened))
		time.Sleep(time.Until(opened.Add(1300 * time.Millisecond)))
		check(find(uia.buttons(o.control), "Allow once").on, "Allow is on after a second")
		shot(o.area, "waiting-under-the-mouse")

		move(o.beside())
		time.Sleep(200 * time.Millisecond)
		plain := shot(o.area, "notice")
		cx, cy := chat.at.mid()
		check(uia.at(cx, cy) == "R&D chat", "UI Automation meets the button at its centre")
		move(cx, cy)
		time.Sleep(200 * time.Millisecond)
		hot := shot(o.area, "hot")
		part := image.Rect(int(chat.at.L-o.area.L), int(chat.at.T-o.area.T), int(chat.at.R-o.area.L), int(chat.at.B-o.area.T))
		check(!same(plain, hot, part), "the button under the mouse is drawn differently")
		button(true, cx, cy, o, behind)
		time.Sleep(200 * time.Millisecond)
		down := shot(o.area, "down")
		check(!same(down, hot, part), "the pressed button is drawn differently")
		move(o.body())
		button(false, cx, cy, o, behind)
		check(o.answered(200*time.Millisecond) == "", "let go beside the button: no press")

		behind.reset()
		ox, oy := o.beside()
		click(ox, oy, o, behind)
		time.Sleep(200 * time.Millisecond)
		check(behind.clicks() == 1 && o.answered(0) == "", "a click outside the outline reaches the window behind")
		bx, by := o.body()
		click(bx, by, o, behind)
		time.Sleep(200 * time.Millisecond)
		check(behind.clicks() == 1 && o.answered(0) == "", "a click on the body stays there and is no answer")

		for _, h := range harness.Children(o.control) {
			if h.Class == "Button" {
				harness.Post(h.H, 0x100, ' ', 0)
				harness.Post(h.H, 0x101, ' ', 0)
				harness.Post(h.H, 0x100, '\r', 0)
			}
		}
		check(o.answered(300*time.Millisecond) == "", "Space and Enter sent to the buttons press nothing")

		a, b := cpu(o.pid), time.Now()
		time.Sleep(4 * time.Second)
		used := cpu(o.pid) - a
		check(used < 80*time.Millisecond, "idle: %v of CPU in %v", used, time.Since(b).Round(time.Millisecond))

		x, y = allow.at.mid()
		click(x, y, o, behind)
		check(o.answered(2*time.Second) == "allow", "a click on Allow answers %q", o.answered(0))
		time.Sleep(500 * time.Millisecond)
		there, _, _ := isWindow.Call(o.control)
		check(there == 0, "its windows are gone")
	})
	check(kept, "the front window stayed in front all the time %s", strings.TrimPrefix(report, "keys 0/0"))
	behind.hide()
}

func invoked(uia *uia) {
	fmt.Println("\n-- pressed by a screen reader")
	o := open(ask)
	defer o.Close()
	uia.invoke(o.control, "R&D chat")
	check(o.answered(2*time.Second) == "chat", "Invoke answers %q", o.answered(0))
}

// escape sends Esc to the window of the test, which is in front.
func escape(person *harness.Person) {
	fmt.Println("\n-- Esc")
	key(person, false)
	o := open(ask)
	defer o.Close()
	check(o.answered(500*time.Millisecond) == "", "an Esc that was down before does not close it")
	key(person, true)
	check(o.answered(300*time.Millisecond) == "", "nor does letting it go")
	key(person, false)
	key(person, true)
	check(o.answered(time.Second) == show.Closed, "a new Esc answers %q", o.answered(0))
}

func timeoutAndClose() {
	fmt.Println("\n-- timeout and Close")
	n := ask
	n.Timeout = 1500 * time.Millisecond
	o := open(n)
	a, err := o.Wait()
	check(err == nil && a.Answer == show.Timeout && a.After > 1400*time.Millisecond && a.After < 2*time.Second, "%q after %v, %v", a.Answer, a.After, err)
	o = open(ask)
	a = o.Close()
	time.Sleep(500 * time.Millisecond)
	there, _, _ := isWindow.Call(o.control)
	check(a.Answer == show.Closed && there == 0, "Close answers %q and the windows are gone", a.Answer)
}

// corners opens a notice in two corners of every monitor; the unit tests have the rest.
func corners(person *harness.Person, mons []rect) {
	fmt.Println("\n-- monitors and positions")
	for i, m := range mons {
		person.Place(int(m.L)+40, int(m.T)+40, 500, 300)
		inFront(person)
		for _, position := range []string{"top-left", "bottom-right"} {
			n := ask
			n.Position = position
			o := open(n)
			dpi, _, _ := getDpiForWindow.Call(o.picture)
			// The card is 16 points from the edges; its shadow may lie outside.
			at := func(points int32) int32 { return (points*int32(dpi) + 48) / 96 }
			a := rect{o.area.L + at(42), o.area.T + at(34), o.area.R - at(42), o.area.B - at(52)}
			near := func(x, want int32) bool { return x-want <= 1 && want-x <= 1 }
			gap := at(16)
			ok := a.L >= m.L && a.T >= m.T && a.R <= m.R && a.B <= m.B
			if strings.HasSuffix(position, "left") {
				ok = ok && near(a.L, m.L+gap)
			}
			if strings.HasSuffix(position, "right") {
				ok = ok && near(a.R, m.R-gap)
			}
			if strings.HasPrefix(position, "top") {
				ok = ok && near(a.T, m.T+gap)
			}
			if strings.HasPrefix(position, "bottom") {
				ok = ok && near(a.B, m.B-gap)
			}
			check(ok, "monitor %d at %d dpi, %s: %v", i, dpi, position, a)
			o.Close()
		}
	}
}

// ---- mouse and keyboard

// mine is the tick of the last input this check made.
var mine uint32

func lastInput() uint32 {
	info := struct{ Size, Tick uint32 }{Size: 8}
	getLastInputInfo.Call(uintptr(unsafe.Pointer(&info)))
	return info.Tick
}

func touched() { mine = lastInput() }

// alone stops the check when there was input that it did not make.
func alone() {
	if lastInput() != mine {
		panic(inUse)
	}
}

func move(x, y int32) {
	alone()
	setCursorPos.Call(uintptr(x), uintptr(y))
	time.Sleep(30 * time.Millisecond)
	touched()
}

var holding bool

func mouse(down bool) {
	in := struct {
		Type, _           uint32
		X, Y              int32
		Data, Flags, Time uint32
		Extra             uintptr
	}{Flags: 4}
	if down {
		in.Flags = 2
	}
	holding = down
	sendInput.Call(1, uintptr(unsafe.Pointer(&in)), unsafe.Sizeof(in))
	time.Sleep(30 * time.Millisecond)
	touched()
}

// button presses or lets go the left button at x, y, only over a window of this check.
func button(down bool, x, y int32, o *notice, b *behind) {
	if down {
		move(x, y)
		h, _, _ := windowFromPoint.Call(uintptr(uint32(x)) | uintptr(uint32(y))<<32)
		if top, _, _ := getAncestor.Call(h, 2); top != o.control && top != b.h {
			panic(stop(fmt.Sprintf("a window that is not of this check is at %d,%d: %q", x, y, harness.Title(top))))
		}
	}
	mouse(down)
}

func click(x, y int32, o *notice, b *behind) {
	button(true, x, y, o, b)
	time.Sleep(40 * time.Millisecond)
	button(false, x, y, o, b)
}

// key sends Esc, only while the window of the test is in front.
func key(p *harness.Person, up bool) {
	if h, _, _ := getForegroundWindow.Call(); h != p.H {
		panic(stop("another window is in front: no key was sent"))
	}
	alone()
	in := struct {
		Type, _     uint32
		Key, Scan   uint16
		Flags, Time uint32
		Extra       uintptr
		_           [8]byte
	}{Type: 1, Key: 0x1B, Scan: 1}
	if up {
		in.Flags = 2
	}
	sendInput.Call(1, uintptr(unsafe.Pointer(&in)), unsafe.Sizeof(in))
	time.Sleep(60 * time.Millisecond)
	touched()
}

// ---- the window behind

type behind struct {
	h uintptr
	n chan struct{}
}

func newBehind() *behind {
	b := &behind{n: make(chan struct{}, 100)}
	ready := make(chan struct{})
	go func() {
		runtime.LockOSThread()
		class, _ := windows.UTF16PtrFromString("aos-show-behind")
		wc := struct {
			Size, Style                              uint32
			Proc                                     uintptr
			_, _                                     int32
			Instance, Icon, Cursor, Background, Menu uintptr
			Class                                    *uint16
			Small                                    uintptr
		}{Background: 6 /* COLOR_WINDOW+1 */, Class: class}
		wc.Size = uint32(unsafe.Sizeof(wc))
		wc.Proc = syscall.NewCallback(func(h, m, wp, lp uintptr) uintptr {
			switch m {
			case 0x21: // WM_MOUSEACTIVATE
				return 3
			case harness.WMLButtonDown:
				b.n <- struct{}{}
				return 0
			}
			r, _, _ := defWindowProc.Call(h, m, wp, lp)
			return r
		})
		registerClassEx.Call(uintptr(unsafe.Pointer(&wc)))
		// topmost, tool window, never active; a plain popup
		b.h, _, _ = createWindowEx.Call(0x08000088, uintptr(unsafe.Pointer(class)), 0, 0x80000000, 0, 0, 10, 10, 0, 0, 0, 0)
		close(ready)
		var m [8]uintptr
		for {
			if r, _, _ := getMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0); int32(r) <= 0 {
				return
			}
			dispatchMessage.Call(uintptr(unsafe.Pointer(&m)))
		}
	}()
	<-ready
	if b.h == 0 {
		panic(stop("the window behind did not open"))
	}
	return b
}

func (b *behind) cover(r rect) {
	setWindowPos.Call(b.h, ^uintptr(0), uintptr(r.L), uintptr(r.T), uintptr(r.R-r.L), uintptr(r.B-r.T), 0x50) // no activation, show
	time.Sleep(200 * time.Millisecond)
}

func (b *behind) hide()       { setWindowPos.Call(b.h, 0, 0, 0, 0, 0, 0x97) }
func (b *behind) clicks() int { return len(b.n) }
func (b *behind) reset() {
	for len(b.n) > 0 {
		<-b.n
	}
}

// ---- windows, monitors, processes

func windowRect(h uintptr) (r rect) {
	getWindowRect.Call(h, uintptr(unsafe.Pointer(&r)))
	return r
}

// monitors are the work areas, the main one first.
func monitors() (out []rect) {
	cb := syscall.NewCallback(func(m, _, _, _ uintptr) uintptr {
		info := struct {
			Size      uint32
			All, Work rect
			Flags     uint32
		}{Size: 40}
		getMonitorInfo.Call(m, uintptr(unsafe.Pointer(&info)))
		if info.Flags&1 != 0 {
			out = append([]rect{info.Work}, out...)
		} else {
			out = append(out, info.Work)
		}
		return 1
	})
	enumDisplayMonitors.Call(0, 0, cb, 0)
	if len(out) == 0 {
		panic(stop("no monitor"))
	}
	return out
}

func parentOf(pid uint32) uint32 {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return 0
	}
	defer windows.CloseHandle(snap)
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		if e.ProcessID == pid {
			return e.ParentProcessID
		}
	}
	return 0
}

func cpu(pid uint32) time.Duration {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return 0
	}
	defer windows.CloseHandle(h)
	var made, ended, kernel, user windows.Filetime
	_ = windows.GetProcessTimes(h, &made, &ended, &kernel, &user)
	ticks := func(f windows.Filetime) int64 { return int64(f.HighDateTime)<<32 | int64(f.LowDateTime) }
	return time.Duration(ticks(kernel)+ticks(user)) * 100
}

// same compares a part of two pictures.
func same(a, b *image.RGBA, part image.Rectangle) bool {
	for y := part.Min.Y; y < part.Max.Y; y++ {
		for x := part.Min.X; x < part.Max.X; x++ {
			if a.RGBAAt(x, y) != b.RGBAAt(x, y) {
				return false
			}
		}
	}
	return true
}

// shot saves what is on the screen in r, which the window behind covers.
func shot(r rect, name string) *image.RGBA {
	w, h := int(r.R-r.L), int(r.B-r.T)
	call := func(name string, a ...uintptr) uintptr { v, _, _ := gdi32.NewProc(name).Call(a...); return v }
	screen, _, _ := user32.NewProc("GetDC").Call(0)
	defer user32.NewProc("ReleaseDC").Call(0, screen)
	dc := call("CreateCompatibleDC", screen)
	defer call("DeleteDC", dc)
	head := [11]uint32{40, uint32(w), uint32(-h), 1 | 32<<16}
	var bits unsafe.Pointer
	bmp, _, _ := gdi32.NewProc("CreateDIBSection").Call(dc, uintptr(unsafe.Pointer(&head)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if bmp == 0 {
		panic(stop("no picture of the screen"))
	}
	defer call("DeleteObject", bmp)
	old := call("SelectObject", dc, bmp)
	call("BitBlt", dc, 0, 0, uintptr(w), uintptr(h), screen, uintptr(r.L), uintptr(r.T), 0x40CC0020) // SRCCOPY|CAPTUREBLT
	call("GdiFlush")
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	src := unsafe.Slice((*byte)(bits), w*h*4)
	for i := 0; i < len(src); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = src[i+2], src[i+1], src[i], 255
	}
	call("SelectObject", dc, old)
	f, err := os.Create(filepath.Join(harness.Dir, "shot-show-"+name+".png"))
	if err == nil {
		err = png.Encode(f, img)
		f.Close()
	}
	if err != nil {
		check(false, "the picture was not saved: %v", err)
	}
	return img
}
