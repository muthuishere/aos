package show

import (
	"errors"
	"fmt"
	"image"
	"math"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// A notice is two windows. The lower one is the picture: every pixel has its own transparency and clicks go
// through it. The upper one, owned by it, is all but invisible (opacity 1 of 255) and cut to the outline and
// the buttons. It holds a STATIC with the text and a real BUTTON over each drawn one, so the mouse and screen
// readers meet controls they know, and a click anywhere else reaches the app behind.

const defaultPosition = "bottom-right"

const (
	tick     = 50 * time.Millisecond // for Esc, the timeout, the end of quit, and buttons that are still off
	firstBtn = 100                   // control ID of the first button
)

var monitor struct {
	work  rect // in pixels of the desktop; left and top are below zero on a monitor left of or above the main one
	scale float64
}

// hideConsole keeps a console program from opening a console window for its copy.
func hideConsole(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
}

func prepare() (screen, error) {
	// Without this, a service or an SSH session would "show" a window that nobody can see.
	var flags struct{ Inherit, Reserved, Flags uint32 }
	station, _, _ := getProcessWindowStation.Call()
	r, _, _ := getUserObjectInformation.Call(station, uoiFlags, uintptr(unsafe.Pointer(&flags)), unsafe.Sizeof(flags), 0)
	if r == 0 || flags.Flags&wsfVisible == 0 {
		return screen{}, errors.New("there is no desktop to show a window on: this runs as a service or over SSH")
	}
	// The first call fails when a manifest has decided already; the second is for this thread and its windows.
	if setProcessDpiAwarenessContext.Find() == nil {
		setProcessDpiAwarenessContext.Call(perMonitorV2)
	}
	// With it a pixel of the picture is a pixel of the screen: Windows scales nothing.
	if setThreadDpiAwarenessContext.Find() == nil {
		if r, _, _ := setThreadDpiAwarenessContext.Call(perMonitorV2); r == 0 {
			setThreadDpiAwarenessContext.Call(perMonitor) // Windows Server 2016
		}
	}
	front, _, _ := getForegroundWindow.Call()
	mon, _, _ := monitorFromWindow.Call(front, monitorDefaultToPrimary)
	info := struct {
		Size          uint32
		Monitor, Work rect
		Flags         uint32
	}{}
	info.Size = uint32(unsafe.Sizeof(info))
	if r, _, err := getMonitorInfo.Call(mon, uintptr(unsafe.Pointer(&info))); r == 0 {
		return screen{}, fmt.Errorf("no monitor was found: %w", err)
	}
	var dx, dy uint32
	if hr, _, _ := getDpiForMonitor.Call(mon, 0, uintptr(unsafe.Pointer(&dx)), uintptr(unsafe.Pointer(&dy))); hr != 0 || dx == 0 {
		dx = 96
	}
	monitor.work, monitor.scale = info.Work, float64(dx)/96
	return screen{
		W:     float64(info.Work.Right-info.Work.Left) / monitor.scale,
		H:     float64(info.Work.Bottom-info.Work.Top) / monitor.scale,
		Scale: monitor.scale,
		Dark:  darkMode(),
	}, nil
}

// showWindow runs once in a process, on the thread that called prepare.
func showWindow(v view, shown func(), quit <-chan struct{}) (string, error) {
	k := monitor.scale
	img := v.Draw(k, -1, -1)
	w, h := int32(img.Rect.Dx()), int32(img.Rect.Dy())
	at := v.at()

	var (
		picture, control uintptr
		buttons          = make([]uintptr, len(v.Buttons))
		on               = make([]bool, len(v.Buttons))
		hot, down        = -1, -1
		answer           string
		since            time.Time // on screen since; zero before that
		seen             time.Time // the same, but later when the screen was locked at first
	)
	look := func(newHot, newDown int) {
		if newHot == hot && newDown == down {
			return
		}
		hot, down = newHot, newDown
		_ = putPicture(picture, at, v.Draw(k, hot, down)) // the old picture stays when this fails
	}
	press := func(i int) {
		// Looks at the clock itself: a message can be sent to a button that is off.
		if answer == "" && i >= 0 && i < len(buttons) && !seen.IsZero() && time.Since(seen) >= v.Buttons[i].Arm {
			answer = v.Buttons[i].ID
		}
	}

	var oldButton uintptr
	button := syscall.NewCallback(func(hwnd, m, wp, lp uintptr) uintptr {
		id, _, _ := getDlgCtrlID.Call(hwnd)
		i := int(id) - firstBtn
		inside := func() bool {
			b := v.Buttons[i]
			return inPill(int32(int16(lp)), int32(int16(lp>>16)), px(b.W, k), px(b.H, k))
		}
		click := func() { sendMessage.Call(control, wmCommand, bnClicked<<16|id, hwnd) }
		switch m := uint32(m); {
		// A BUTTON takes the focus when it is clicked, so the mouse is handled here.
		case m == wmLButtonDown || m == wmLButtonDblClk:
			setCapture.Call(hwnd)
			look(i, i)
			return 0
		case m == wmMouseMove:
			held, _, _ := getCapture.Call()
			switch {
			case !inside():
				look(-1, -1)
			case held == hwnd:
				look(i, i)
			default:
				look(i, -1)
				watchLeave(hwnd)
			}
			return 0
		case m == wmLButtonUp:
			held, _, _ := getCapture.Call()
			if held != hwnd {
				return 0 // pressed somewhere else
			}
			hit := inside()
			releaseCapture.Call()
			if hit {
				look(i, -1)
				watchLeave(hwnd)
				click()
			}
			return 0
		case m == wmMouseLeave || m == wmCaptureChanged:
			look(-1, -1)
			return 0
		case m == bmClick: // how a screen reader presses it
			click()
			return 0
		case m >= wmKeyFirst && m <= wmKeyLast: // no key presses a button, even if something gives it the focus
			return 0
		}
		r, _, _ := callWindowProc.Call(oldButton, hwnd, m, wp, lp)
		return r
	})

	// Esc is only read: the app in front gets it too.
	esc := escape{down: true}
	proc := syscall.NewCallback(func(hwnd, m, wp, lp uintptr) uintptr {
		switch uint32(m) {
		case wmMouseActivate:
			return maNoActivate
		case wmCommand:
			if wp>>16&0xffff == bnClicked && lp != 0 {
				press(int(wp&0xffff) - firstBtn)
			}
			return 0
		case wmClose:
			if answer == "" {
				answer = Closed
			}
			return 0
		case wmTimer:
			if answer != "" || since.IsZero() {
				return 0
			}
			select {
			case <-quit:
				answer = Closed
				return 0
			default:
			}
			if esc.pressed(keyState(vkEscape)) {
				answer = Closed
				return 0
			}
			if v.Timeout > 0 && time.Since(since) >= v.Timeout {
				answer = Timeout
				return 0
			}
			if slices.Contains(on, false) && !unlocked() {
				seen = time.Now()
			}
			for i, b := range v.Buttons {
				if on[i] || time.Since(seen) < b.Arm {
					continue
				}
				on[i] = true
				enableWindow.Call(buttons[i], 1)
				// A mouse that waits over it gets no message until it moves.
				var p point32
				getCursorPos.Call(uintptr(unsafe.Pointer(&p)))
				if under(p) == buttons[i] {
					look(i, -1)
					watchLeave(buttons[i])
				}
			}
			return 0
		}
		r, _, _ := defWindowProc.Call(hwnd, m, wp, lp)
		return r
	})

	inst, _, _ := getModuleHandle.Call(0)
	arrow, _, _ := loadCursor.Call(0, idcArrow)
	class := wndClassEx{Proc: proc, Instance: inst, Cursor: arrow, ClassName: utf16("aos-show")}
	class.Size = uint32(unsafe.Sizeof(class))
	if r, _, err := registerClassEx.Call(uintptr(unsafe.Pointer(&class))); r == 0 {
		return "", fmt.Errorf("RegisterClassEx: %w", err)
	}
	create := func(ex uintptr, class, text string, style uintptr, x, y, w, h int32, parent, id uintptr) (uintptr, error) {
		r, _, err := createWindowEx.Call(ex, uintptr(unsafe.Pointer(utf16(class))), uintptr(unsafe.Pointer(utf16(text))), style,
			uintptr(x), uintptr(y), uintptr(w), uintptr(h), parent, id, inst, 0)
		if r == 0 {
			return 0, fmt.Errorf("CreateWindowEx %s: %w", class, err)
		}
		return r, nil
	}
	const ex = wsExLayered | wsExTopmost | wsExToolWindow | wsExNoActivate
	name, _, _ := strings.Cut(v.Label, "\n")
	var err error
	if picture, err = create(ex|wsExTransparent, "aos-show", "", wsPopup, at.X, at.Y, w, h, 0, 0); err != nil {
		return "", err
	}
	defer destroyWindow.Call(picture) // and the window it owns
	if err := putPicture(picture, at, img); err != nil {
		return "", err
	}
	if control, err = create(ex, "aos-show", name, wsPopup|wsClipChildren, at.X, at.Y, w, h, picture, 0); err != nil {
		return "", err
	}
	if r, _, err := setLayeredWindowAttributes.Call(control, 0, 1, lwaAlpha); r == 0 {
		return "", fmt.Errorf("SetLayeredWindowAttributes: %w", err)
	}

	// The text comes first, as a screen reader reads it, with holes where the buttons are.
	text, err := create(0, "STATIC", v.Label, wsChild|wsVisible|ssNoPrefix, 0, 0, w, h, control, 0)
	if err != nil {
		return "", err
	}
	body := make([]point32, len(v.Outline))
	for i, p := range v.Outline {
		body[i] = point32{px(p.X, k), px(p.Y, k)}
	}
	whole, holes := polygon(body), polygon(body)
	for i, b := range v.Buttons {
		bw, bh := px(b.W, k), px(b.H, k)
		x, y := px(b.At.X-b.W/2, k), px(b.At.Y-b.H/2, k)
		style := uintptr(wsChild | wsVisible | wsClipSiblings)
		if on[i] = b.Arm <= 0; !on[i] {
			style |= wsDisabled
		}
		// A single & would underline the next letter.
		label := strings.ReplaceAll(b.Label, "&", "&&")
		if buttons[i], err = create(0, "BUTTON", label, style, x, y, bw, bh, control, uintptr(firstBtn+i)); err != nil {
			return "", err
		}
		oldButton, _, _ = setWindowLongPtr.Call(buttons[i], gwlpWndProc, button)
		setWindowRgn.Call(buttons[i], pill(0, 0, bw, bh), 0) // Windows owns the region from here on
		shape := pill(x, y, bw, bh)
		combineRgn.Call(whole, whole, shape, rgnOr)
		combineRgn.Call(holes, holes, shape, rgnDiff)
		deleteObject.Call(shape)
	}
	setWindowRgn.Call(text, holes, 0)
	if r, _, err := setWindowRgn.Call(control, whole, 0); r == 0 {
		return "", fmt.Errorf("SetWindowRgn: %w", err)
	}

	for _, hwnd := range []uintptr{picture, control} {
		if r, _, err := setWindowPos.Call(hwnd, hwndTopmost, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoActivate|swpShowWindow); r == 0 {
			return "", fmt.Errorf("SetWindowPos: %w", err)
		}
	}
	dwmFlush.Call() // returns when the frame with the windows has been drawn
	if r, _, err := setTimer.Call(control, 1, uintptr(tick.Milliseconds()), 0); r == 0 {
		return "", fmt.Errorf("SetTimer: %w", err)
	}
	esc.pressed(keyState(vkEscape)) // whatever was pressed until now was not for this window
	since = time.Now()
	seen = since
	if v.Timeout > 0 {
		// A timer's own message waits behind every other one; a posted one does not.
		late := time.AfterFunc(v.Timeout, func() { postMessage.Call(control, wmTimer, 1, 0) })
		defer late.Stop()
	}
	shown()

	var m message
	for answer == "" {
		switch r, _, err := getMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0); int32(r) {
		case -1:
			return "", fmt.Errorf("GetMessage: %w", err)
		case 0:
			return Closed, nil
		}
		dispatchMessage.Call(uintptr(unsafe.Pointer(&m)))
	}
	return answer, nil
}

// at is the pixel of the desktop where the top left of the picture goes.
func (v view) at() point32 {
	k := monitor.scale
	o := v.origin(screen{W: float64(monitor.work.Right-monitor.work.Left) / k, H: float64(monitor.work.Bottom-monitor.work.Top) / k})
	return point32{monitor.work.Left + px(o.X, k), monitor.work.Top + px(o.Y, k)}
}

// darkMode is the setting for apps. Without one Windows is light.
func darkMode() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Themes\Personalize`, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	v, _, err := k.GetIntegerValue("AppsUseLightTheme")
	return err == nil && v == 0
}

// px turns points into pixels.
func px(v, scale float64) int32 { return int32(math.Round(v * scale)) }

// escape finds a new press of Esc in what GetAsyncKeyState says. One that is already down does not count
// until it has been let go.
type escape struct{ down bool }

func (e *escape) pressed(state uint16) bool {
	const isDown, wasPressed = 0x8000, 1 // wasPressed: down and up again since the last look
	if e.down {
		e.down = state&isDown != 0
		return false
	}
	e.down = state&isDown != 0
	return state&(isDown|wasPressed) != 0
}

func keyState(key uintptr) uint16 {
	r, _, _ := getAsyncKeyState.Call(key)
	return uint16(r)
}

// unlocked says whether the person sees the desktop, and not the lock screen or a question from Windows.
func unlocked() bool {
	d, _, _ := openInputDesktop.Call(0, 0, desktopReadObjects)
	if d == 0 {
		return false
	}
	closeDesktop.Call(d)
	return true
}

// under is the window that a click at p goes to.
func under(p point32) uintptr {
	if unsafe.Sizeof(uintptr(0)) == 4 {
		r, _, _ := windowFromPoint.Call(uintptr(p.X), uintptr(p.Y))
		return r
	}
	r, _, _ := windowFromPoint.Call(uintptr(uint64(uint32(p.X)) | uint64(uint32(p.Y))<<32))
	return r
}

// watchLeave asks for WM_MOUSELEAVE.
func watchLeave(hwnd uintptr) {
	t := struct {
		Size, Flags uint32
		Window      uintptr
		Hover       uint32
	}{Flags: tmeLeave, Window: hwnd}
	t.Size = uint32(unsafe.Sizeof(t))
	trackMouseEvent.Call(uintptr(unsafe.Pointer(&t)))
}

func polygon(p []point32) uintptr {
	if len(p) == 0 {
		return pill(0, 0, 0, 0)
	}
	r, _, _ := createPolygonRgn.Call(uintptr(unsafe.Pointer(&p[0])), uintptr(len(p)), windingFill)
	return r
}

// pill is the region of a button; Windows leaves out the last row and column.
func pill(x, y, w, h int32) uintptr {
	d := uintptr(min(w, h))
	r, _, _ := createRoundRectRgn.Call(uintptr(x), uintptr(y), uintptr(x+w+1), uintptr(y+h+1), d, d)
	return r
}

// inPill says whether x, y is in a w by h pill at 0, 0.
func inPill(x, y, w, h int32) bool {
	r := float64(min(w, h)) / 2
	dx := math.Abs(float64(x)-float64(w)/2) - (float64(w)/2 - r)
	dy := math.Abs(float64(y)-float64(h)/2) - (float64(h)/2 - r)
	return math.Hypot(max(dx, 0), max(dy, 0)) <= r
}

// putPicture puts img on a layered window.
func putPicture(hwnd uintptr, at point32, img *image.RGBA) error {
	w, h := int32(img.Rect.Dx()), int32(img.Rect.Dy())
	dc, _, _ := createCompatibleDC.Call(0)
	defer deleteDC.Call(dc)
	head := struct {
		Size              uint32
		W, H              int32
		Planes, Bits      uint16
		Compress, Bytes   uint32
		XPerM, YPerM      int32
		Used, Importantly uint32
	}{W: w, H: -h, Planes: 1, Bits: 32} // below zero: the first row is the top
	head.Size = uint32(unsafe.Sizeof(head))
	var bits unsafe.Pointer
	bmp, _, err := createDIBSection.Call(dc, uintptr(unsafe.Pointer(&head)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if bmp == 0 || bits == nil {
		return fmt.Errorf("CreateDIBSection: %w", err)
	}
	defer deleteObject.Call(bmp)
	bgra(unsafe.Slice((*byte)(bits), int(w)*int(h)*4), img)
	old, _, _ := selectObject.Call(dc, bmp)
	defer selectObject.Call(dc, old)
	size, from := point32{w, h}, point32{}
	blend := [4]byte{0, 0, 255, 1} // over, no flags, full opacity, transparency per pixel
	if r, _, err := updateLayeredWindow.Call(hwnd, 0, uintptr(unsafe.Pointer(&at)), uintptr(unsafe.Pointer(&size)), dc, uintptr(unsafe.Pointer(&from)), 0, uintptr(unsafe.Pointer(&blend)), ulwAlpha); r == 0 {
		return fmt.Errorf("UpdateLayeredWindow: %w", err)
	}
	return nil
}

// bgra copies img to dst in the order Windows wants. Both are premultiplied.
func bgra(dst []byte, img *image.RGBA) {
	row := img.Rect.Dx() * 4
	for y := range img.Rect.Dy() {
		src := img.Pix[y*img.Stride:][:row]
		out := dst[y*row:][:row]
		for i := 0; i < row; i += 4 {
			out[i], out[i+1], out[i+2], out[i+3] = src[i+2], src[i+1], src[i], src[i+3]
		}
	}
}
