package show

import (
	"bytes"
	"image"
	"math"
	"os/exec"
	"runtime"
	"slices"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestPlace(t *testing.T) {
	left := rect{-2560, -200, 0, 1200} // a monitor left of the main one, and higher
	for position, want := range map[string]point32{
		"top-left":     {-2548, -188},
		"top-right":    {-702, -188},
		"bottom-left":  {-2548, 678},
		"bottom-right": {-702, 678},
		"center":       {-1625, 245},
	} {
		if got := place(left, 690, 510, px(edge, 1.5), position); got != want {
			t.Errorf("%s: %v, want %v", position, got, want)
		}
	}
}

func TestBGRA(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 3, 2)).SubImage(image.Rect(0, 0, 2, 2)).(*image.RGBA) // rows with a gap
	copy(img.Pix[img.Stride+4:], []byte{1, 2, 3, 4})
	dst := make([]byte, 16)
	bgra(dst, img)
	if want := append(make([]byte, 12), 3, 2, 1, 4); !bytes.Equal(dst, want) {
		t.Errorf("%v, want %v", dst, want)
	}
}

func TestEscape(t *testing.T) {
	const down, tapped = 0x8000, 1
	for name, c := range map[string]struct {
		states []uint16
		want   int // the look that finds it, -1 for none
	}{
		"nothing":           {[]uint16{0, 0, 0}, -1},
		"press":             {[]uint16{0, 0, down | tapped}, 2},
		"between two looks": {[]uint16{0, 0, tapped}, 2},
		"tapped before":     {[]uint16{tapped, 0, 0}, -1},
		"held at the start": {[]uint16{down, down | tapped, down, 0, 0}, -1},
		"held, then again":  {[]uint16{down, down, 0, down | tapped}, 3},
	} {
		e, got := escape{down: true}, -1
		for i, s := range c.states {
			if e.pressed(s) && got < 0 {
				got = i
			}
		}
		if got != c.want {
			t.Errorf("%s: found at %d, want %d", name, got, c.want)
		}
	}
}

func TestHideConsole(t *testing.T) {
	cmd := exec.Command("x")
	hideConsole(cmd)
	if a := cmd.SysProcAttr; a.CreationFlags != windows.CREATE_NO_WINDOW || a.HideWindow {
		t.Errorf("%+v", a) // HideWindow would hide the notice too
	}
}

func TestInPill(t *testing.T) {
	for _, c := range []struct {
		x, y, w, h int32
		want       bool
	}{
		{50, 15, 100, 30, true}, {1, 15, 100, 30, true}, {99, 15, 100, 30, true}, {50, 1, 100, 30, true},
		{2, 2, 100, 30, false}, {98, 28, 100, 30, false}, {-1, 15, 100, 30, false}, {50, 31, 100, 30, false},
		{15, 2, 30, 100, true}, {2, 2, 30, 100, false}, // upright
		{36, 36, 72, 72, true}, {8, 8, 72, 72, false}, // a ball
	} {
		if got := inPill(c.x, c.y, c.w, c.h); got != c.want {
			t.Errorf("%+v: %v", c, got)
		}
	}
}

// The real window, on a desktop that nobody sees. The real mouse is in test/windows/show.
func TestWindow(t *testing.T) {
	desktop, _, err := user32.NewProc("CreateDesktopW").Call(uintptr(unsafe.Pointer(utf16("aos-show-test"))), 0, 0, 0, windows.GENERIC_ALL, 0)
	if desktop == 0 {
		t.Skip("no hidden desktop: ", err)
	}
	enter := func() bool {
		runtime.LockOSThread() // and never unlocked: the thread ends with the goroutine
		r, _, _ := user32.NewProc("SetThreadDesktop").Call(desktop)
		return r != 0
	}
	if !enter() {
		t.Fatal("SetThreadDesktop")
	}
	if _, err := prepare(); err != nil {
		t.Skip(err)
	}
	const arm = 600 * time.Millisecond
	k := monitor.scale
	v := view{
		W: 201.5, H: 150.3, Label: "Run this?\nls", Position: "bottom-right", Timeout: 10 * time.Second,
		Outline: []point{{10, 10}, {190, 10}, {190, 100}, {10, 100}},
		Buttons: []viewButton{
			{ID: "no", Label: "No", At: point{50, 110}, W: 70, H: 30},
			{ID: "yes", Label: "R&D", At: point{140, 110}, W: 80, H: 30, Arm: arm},
		},
	}
	var looks [][2]int
	size := image.Rect(0, 0, int(math.Ceil(v.W*k)), int(math.Ceil(v.H*k)))
	v.Draw = func(_ float64, hot, down int) *image.RGBA {
		looks = append(looks, [2]int{hot, down})
		return image.NewRGBA(size)
	}
	proc := func(name string, a ...uintptr) uintptr { r, _, _ := user32.NewProc(name).Call(a...); return r }
	var start time.Time
	tried := make(chan struct{})
	shown := func() {
		start = time.Now()
		go func() {
			defer close(tried)
			if !enter() {
				t.Error("SetThreadDesktop")
				return
			}
			class, text := utf16("aos-show"), utf16("BUTTON")
			control, _, _ := user32.NewProc("FindWindowW").Call(uintptr(unsafe.Pointer(class)), uintptr(unsafe.Pointer(utf16("Run this?"))))
			no, _, _ := user32.NewProc("FindWindowExW").Call(control, 0, uintptr(unsafe.Pointer(text)), uintptr(unsafe.Pointer(utf16("No"))))
			yes, _, _ := user32.NewProc("FindWindowExW").Call(control, 0, uintptr(unsafe.Pointer(text)), uintptr(unsafe.Pointer(utf16("R&&D"))))
			if no == 0 || yes == 0 {
				t.Error("the buttons were not found")
				return
			}
			if proc("IsWindowEnabled", no) == 0 || proc("IsWindowEnabled", yes) != 0 {
				t.Error("only the first button is on at the start")
			}
			// One pixel of the picture is one of the screen.
			picture := proc("GetWindow", control, 4) // GW_OWNER
			for _, h := range []uintptr{picture, control} {
				var r rect
				user32.NewProc("GetWindowRect").Call(h, uintptr(unsafe.Pointer(&r)))
				at := place(monitor.work, int32(size.Dx()), int32(size.Dy()), px(edge, k), v.Position)
				if (r != rect{at.X, at.Y, at.X + int32(size.Dx()), at.Y + int32(size.Dy())}) {
					t.Errorf("a window at %v, not %v and %v", r, at, size)
				}
				if aware := proc("GetAwarenessFromDpiAwarenessContext", proc("GetWindowDpiAwarenessContext", h)); aware != 2 {
					t.Errorf("Windows may scale the window: awareness %d", aware)
				}
			}
			// What a click meets.
			var r rect
			user32.NewProc("GetWindowRect").Call(no, uintptr(unsafe.Pointer(&r)))
			mid := (r.Top + r.Bottom) / 2
			for what, c := range map[string]struct {
				at   point32
				want bool
			}{
				"the middle":   {point32{(r.Left + r.Right) / 2, mid}, true},
				"the left end": {point32{r.Left + 2, mid}, true},
				"a corner":     {point32{r.Left + 1, r.Bottom - 2}, false},
			} {
				if got := under(c.at) == no; got != c.want {
					t.Errorf("%s of a button: %v", what, got)
				}
			}
			top := func(p point32) uintptr { return proc("GetAncestor", under(p), 2) } // GA_ROOT: over the text it is the STATIC
			if got := top(point32{r.Left + 1, r.Bottom - 2}); got == control || got == picture {
				t.Error("a click beside the outline stays in the notice")
			}
			if got := top(point32{r.Left, r.Top - px(40, k)}); got != control {
				t.Error("a click on the body does not stay in the notice")
			}

			send := func(h uintptr, m, w uintptr, x, y int32) {
				sendMessage.Call(h, m, w, uintptr(uint16(x))|uintptr(uint16(y))<<16)
			}
			mx, my := px(35, k), px(15, k)
			send(no, wmLButtonUp, 0, mx, my)   // pressed somewhere else
			send(no, wmLButtonDown, 1, mx, my) // let go outside
			send(no, wmLButtonUp, 0, 1, 1)
			send(no, wmKeyFirst, ' ', 0, 0)
			send(no, wmKeyFirst+1, ' ', 0, 0)
			send(control, wmCommand, firstBtn+7, 0, 0)
			for time.Since(start) < arm-100*time.Millisecond {
				sendMessage.Call(control, wmCommand, firstBtn+1, yes)
				sendMessage.Call(yes, bmClick, 0, 0)
				time.Sleep(20 * time.Millisecond)
			}
			time.Sleep(time.Until(start.Add(arm + 300*time.Millisecond)))
			if proc("IsWindowEnabled", yes) == 0 {
				t.Error("the second button is still off")
			}
			send(yes, wmLButtonDown, 1, px(40, k), my)
			send(yes, wmLButtonUp, 0, px(40, k), my)
		}()
	}
	got, err := showWindow(v, shown, make(chan struct{}))
	took := time.Since(start)
	<-tried
	if err != nil || got != "yes" || took < arm {
		t.Errorf("%q %v after %v", got, err, took)
	}
	if !slices.Contains(looks, [2]int{0, 0}) || !slices.Contains(looks, [2]int{1, 1}) {
		t.Errorf("no picture of a pressed button: %v", looks)
	}
}
