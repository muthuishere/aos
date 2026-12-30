package show

import (
	"bytes"
	"image"
	"os"
	"os/exec"
	"runtime"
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

// The real window, pressed with messages as a screen reader does. The mouse is in test/windows/show.
// It opens a small window for a second, so it only runs where nobody is at the screen, or when asked to.
func TestWindow(t *testing.T) {
	if os.Getenv("CI") == "" && os.Getenv("AOS_TEST_WINDOW") == "" {
		t.Skip("opens a window: set AOS_TEST_WINDOW=1")
	}
	runtime.LockOSThread()
	if _, err := prepare(); err != nil {
		t.Skip(err)
	}
	const arm = 600 * time.Millisecond
	v := view{
		W: 200, H: 150, Label: "Run this?\nls", Position: "bottom-right", Timeout: 10 * time.Second,
		Outline: []point{{10, 10}, {190, 10}, {190, 100}, {10, 100}},
		Buttons: []viewButton{{ID: "no", Label: "No", At: point{60, 110}, R: 20}, {ID: "yes", Label: "R&D", At: point{130, 110}, R: 20, Arm: arm}},
		Draw: func(k float64, _, _ int) *image.RGBA {
			return image.NewRGBA(image.Rect(0, 0, int(200*k), int(150*k)))
		},
	}
	front, _, _ := getForegroundWindow.Call()
	findWindowEx, isEnabled, post := user32.NewProc("FindWindowExW"), user32.NewProc("IsWindowEnabled"), user32.NewProc("PostMessageW")
	var start time.Time
	early := make(chan bool, 1)
	shown := func() {
		start = time.Now()
		var control, yes uintptr
		for h := uintptr(0); yes == 0; {
			h, _, _ = findWindowEx.Call(0, h, uintptr(unsafe.Pointer(utf16("aos-show"))), 0)
			if h == 0 {
				break
			}
			var pid uint32
			_, _ = windows.GetWindowThreadProcessId(windows.HWND(h), &pid)
			if pid == uint32(os.Getpid()) {
				control = h
				yes, _, _ = findWindowEx.Call(control, 0, uintptr(unsafe.Pointer(utf16("BUTTON"))), uintptr(unsafe.Pointer(utf16("R&&D"))))
			}
		}
		if yes == 0 {
			t.Error("no BUTTON with the label")
			early <- false
			return
		}
		go func() {
			on, _, _ := isEnabled.Call(yes)
			early <- on != 0
			for range 100 { // the early ones must do nothing; so must the keys
				post.Call(yes, wmKeyFirst, ' ', 0)
				post.Call(yes, wmKeyFirst+1, ' ', 0)
				post.Call(control, wmCommand, firstBtn+1, yes)
				post.Call(yes, bmClick, 0, 0)
				time.Sleep(20 * time.Millisecond)
			}
		}()
	}
	got, err := showWindow(v, shown, make(chan struct{}))
	if took := time.Since(start); err != nil || got != "yes" || took < arm {
		t.Errorf("%q %v after %v", got, err, took)
	}
	if <-early {
		t.Error("the button was on at once")
	}
	if now, _, _ := getForegroundWindow.Call(); now != front {
		t.Error("the foreground window changed")
	}
}
