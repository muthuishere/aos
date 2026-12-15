package engine

// live_bridge.go — the two platform capabilities `aos live` needs, found
// on the adapter by optional interfaces so other platforms keep building.

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	"time"
)

type imageIntoCapturer interface {
	CaptureImageInto(bounds Rect, dst *image.RGBA) error
}

// imageCapturer matches core.ImageCapturer from the computer-use work, so
// an adapter that only has that still captures in memory.
type imageCapturer interface {
	CaptureImage(bounds Rect) (*image.RGBA, error)
}

// CaptureFrame captures r into dst (reallocated when nil or the wrong
// size) and returns the image and how it was captured: "memory" when the
// adapter can fill a buffer directly, "file" when it had to go through a
// PNG in a private temporary directory, removed straight away.
func CaptureFrame(r Rect, dst *image.RGBA) (*image.RGBA, string, error) {
	return captureFrameWith(defaultAdapter, r, dst)
}

func captureFrameWith(a Adapter, r Rect, dst *image.RGBA) (*image.RGBA, string, error) {
	if r.W <= 0 || r.H <= 0 {
		return nil, "", fmt.Errorf("capture: empty rect %dx%d", r.W, r.H)
	}
	if dst == nil || dst.Rect.Dx() != r.W || dst.Rect.Dy() != r.H || dst.Stride != r.W*4 {
		dst = image.NewRGBA(image.Rect(0, 0, r.W, r.H))
	}
	if c, ok := a.(imageIntoCapturer); ok {
		return dst, "memory", c.CaptureImageInto(r, dst)
	}
	if c, ok := a.(imageCapturer); ok {
		img, err := c.CaptureImage(r)
		if err != nil {
			return nil, "memory", err
		}
		draw.Draw(dst, dst.Rect, img, img.Rect.Min, draw.Src)
		return dst, "memory", nil
	}
	dir, err := os.MkdirTemp("", "aos-live-")
	if err != nil {
		return nil, "file", err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "f.png")
	if err := a.CaptureRect(r, path); err != nil {
		return nil, "file", err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, "file", err
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, "file", err
	}
	draw.Draw(dst, dst.Rect, img, img.Bounds().Min, draw.Src)
	return dst, "file", nil
}

type humanInputWatcher interface {
	StartHumanInputWatch() (func() (int64, uint64, uint64), func(), error)
}

// ErrNoHumanWatch: this platform cannot tell the person's input from
// synthetic input; callers fall back to watching the pointer.
var ErrNoHumanWatch = errors.New("this platform cannot tell the person's input from synthetic input")

// HumanInput reports the person's own input (never aos's or other
// programs' synthetic input) while it runs.
type HumanInput struct {
	poll func() (int64, uint64, uint64)
	stop func()
}

// WatchHumanInput starts watching. Stop it when done.
func WatchHumanInput() (*HumanInput, error) {
	w, ok := defaultAdapter.(humanInputWatcher)
	if !ok {
		return nil, ErrNoHumanWatch
	}
	poll, stop, err := w.StartHumanInputWatch()
	if err != nil {
		return nil, err
	}
	return &HumanInput{poll: poll, stop: stop}, nil
}

// Read returns the time of the person's last input (zero when none yet),
// how many inputs they made, and how many times they pressed Escape twice.
func (h *HumanInput) Read() (time.Time, uint64, uint64) {
	ns, n, esc := h.poll()
	var t time.Time
	if ns > 0 {
		t = time.Unix(0, ns)
	}
	return t, n, esc
}

// Stop ends the watch.
func (h *HumanInput) Stop() {
	if h != nil && h.stop != nil {
		h.stop()
	}
}
