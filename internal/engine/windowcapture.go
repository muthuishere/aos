package engine

import (
	"errors"

	"github.com/muthuishere/aos/internal/engine/core"
)

// ErrWindowCaptureUnsupported: this platform cannot capture one window on
// its own or locate a browser's page area (Linux).
var ErrWindowCaptureUnsupported = errors.New("this platform cannot capture a single window's own pixels (macOS and Windows only)")

// CaptureWindowRect writes a PNG of window w's own pixels inside crop
// (global coordinates). Windows stacked on top of w are not in the image:
// this is what lets a share show one window without what covers it.
func CaptureWindowRect(w Window, crop Rect, outPath string) error {
	c, ok := defaultAdapter.(core.WindowCapturer)
	if !ok {
		return ErrWindowCaptureUnsupported
	}
	return c.CaptureWindowRect(w, crop, outPath)
}

// ReleaseWindowCapture ends what CaptureWindowRect started for w.
func ReleaseWindowCapture(w Window) {
	if c, ok := defaultAdapter.(core.WindowCapturer); ok {
		c.ReleaseWindowCapture(w)
	}
}

// WebAreaBounds returns the global rect of the page of the tab browser
// window w is showing, without its tab strip and toolbar.
func WebAreaBounds(w Window) (Rect, error) {
	l, ok := defaultAdapter.(core.WebAreaLocator)
	if !ok {
		return Rect{}, ErrWindowCaptureUnsupported
	}
	return l.WebAreaBounds(w)
}

// WindowTitle returns window id's current title straight from the window
// list (no monitor or focus stamping, so it is cheap enough to call per
// frame), and false when the window is gone.
func WindowTitle(id string) (string, bool) {
	ws, err := defaultAdapter.ListWindows()
	if err != nil {
		return "", false
	}
	for _, w := range ws {
		if w.ID == id {
			return w.Title, true
		}
	}
	return "", false
}
