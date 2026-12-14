//go:build windows

// tabshare.go — the two primitives `aos remote tab` needs to share one
// browser tab rather than a whole screen:
//
//   - CaptureWindowRect renders one window's own pixels with PrintWindow
//     (PW_RENDERFULLCONTENT, which Chromium and Edge honour), so a window
//     stacked on top of the browser is never in the picture.
//   - WebAreaBounds is the screen rect of the Document element of the tab
//     the window shows: the page, without tab strip or toolbar.
package windows

import (
	"errors"
	"fmt"
	"image"
	"image/png"
	"os"
	"runtime"
	"unsafe"

	"github.com/muthuishere/aos/internal/engine/core"
)

var procPrintWindow = user32.NewProc("PrintWindow")

// pwRenderFullContent asks DWM-composed and GPU-rendered content (Chromium)
// to be drawn into the DC as well; without it a browser prints black.
const pwRenderFullContent = 0x2

// CaptureWindowRect writes a PNG of window w's own pixels inside crop
// (global coordinates), leaving out whatever covers it.
func (a *Adapter) CaptureWindowRect(w core.Window, crop core.Rect, outPath string) error {
	hwnd, err := parseHwnd(w.ID)
	if err != nil {
		return err
	}
	if crop.W <= 0 || crop.H <= 0 {
		return errors.New("capture: empty rect")
	}
	if isMinimised(hwnd) {
		return errors.New("capture: the window is minimised")
	}
	// A fully covered Chromium window stops painting; keep it awake for
	// the share (released by ReleaseWindowCapture).
	wakePage(hwnd)

	// PrintWindow draws the whole layout rect (GetWindowRect), invisible
	// resize borders included, at its top-left.
	win := layoutBounds(hwnd)
	if win.W <= 0 || win.H <= 0 {
		return errors.New("capture: the window has no size")
	}
	screenDC, _, _ := procGetDC.Call(0)
	if screenDC == 0 {
		return fmt.Errorf("GetDC failed")
	}
	defer procReleaseDC.Call(0, screenDC)
	memDC, _, _ := procCreateCompatibleDC.Call(screenDC)
	if memDC == 0 {
		return fmt.Errorf("CreateCompatibleDC failed")
	}
	defer procDeleteDC.Call(memDC)
	bmi := bitmapInfoHeader{
		Size:     uint32(unsafe.Sizeof(bitmapInfoHeader{})),
		Width:    int32(win.W),
		Height:   -int32(win.H),
		Planes:   1,
		BitCount: 32,
	}
	var bits unsafe.Pointer
	bitmap, _, _ := procCreateDIBSection.Call(memDC, uintptr(unsafe.Pointer(&bmi)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if bitmap == 0 || bits == nil {
		return fmt.Errorf("CreateDIBSection failed")
	}
	defer procDeleteObject.Call(bitmap)
	prev, _, _ := procSelectObject.Call(memDC, bitmap)
	defer procSelectObject.Call(memDC, prev)
	if ok, _, err := procPrintWindow.Call(hwnd, memDC, pwRenderFullContent); ok == 0 {
		return fmt.Errorf("PrintWindow failed: %v", err)
	}

	// The crop, in the bitmap's coordinates, clipped to the window.
	cx0, cy0 := max(crop.X-win.X, 0), max(crop.Y-win.Y, 0)
	cx1, cy1 := min(crop.X+crop.W-win.X, win.W), min(crop.Y+crop.H-win.Y, win.H)
	if cx1 <= cx0 || cy1 <= cy0 {
		return errors.New("capture: the rect is outside the window")
	}
	bgra := unsafe.Slice((*byte)(bits), win.W*win.H*4)
	img := image.NewRGBA(image.Rect(0, 0, cx1-cx0, cy1-cy0))
	for y := cy0; y < cy1; y++ {
		src := bgra[(y*win.W+cx0)*4 : (y*win.W+cx1)*4]
		dst := img.Pix[(y-cy0)*img.Stride:]
		for i := 0; i < len(src); i += 4 {
			dst[i], dst[i+1], dst[i+2], dst[i+3] = src[i+2], src[i+1], src[i], 0xFF
		}
	}
	f, err := os.Create(outPath)
	if err != nil {
		return fmt.Errorf("create %s: %w", outPath, err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		return fmt.Errorf("encode png: %w", err)
	}
	return nil
}

// ReleaseWindowCapture lets a window captured by CaptureWindowRect stop
// painting again when it is covered.
func (a *Adapter) ReleaseWindowCapture(w core.Window) {
	if hwnd, err := parseHwnd(w.ID); err == nil {
		sleepPage(hwnd)
	}
}

// WebAreaBounds returns the screen rect of the page of the tab window w is
// showing (its UI Automation Document element).
func (a *Adapter) WebAreaBounds(w core.Window) (core.Rect, error) {
	hwnd, err := parseHwnd(w.ID)
	if err != nil {
		return core.Rect{}, err
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if hr, _, _ := procCoInitializeEx.Call(0, 2); hr == 0 || hr == 1 {
		defer procCoUninitialize.Call()
	}
	u := &uiaWeb{}
	if u.uia, err = newQuietUIA(); err != nil {
		return core.Rect{}, err
	}
	defer release(u.uia)
	var root uintptr
	if hr := vcall(u.uia, uiaElementFromHandle, hwnd, uintptr(unsafe.Pointer(&root))); failed(hr) || root == 0 {
		return core.Rect{}, fmt.Errorf("%w: window %s is not in the UI Automation tree", core.ErrNoMatch, w.ID)
	}
	defer release(root)
	if hr := vcall(u.uia, uiaControlViewWalker, uintptr(unsafe.Pointer(&u.walker))); failed(hr) || u.walker == 0 {
		return core.Rect{}, hrErr("ControlViewWalker", hr)
	}
	defer release(u.walker)
	doc := u.shownDocument(root, hwnd)
	if doc == 0 {
		return core.Rect{}, errors.New(w.App + " shows no page to UI Automation for this window (is the tab still loading?)")
	}
	defer release(doc)
	var r rect
	vcall(doc, elCurrentBoundingRect, uintptr(unsafe.Pointer(&r)))
	b := core.Rect{X: int(r.Left), Y: int(r.Top), W: int(r.Right - r.Left), H: int(r.Bottom - r.Top)}
	if b.W <= 0 || b.H <= 0 {
		return core.Rect{}, fmt.Errorf("the page of window %s has no size", w.ID)
	}
	return b, nil
}
