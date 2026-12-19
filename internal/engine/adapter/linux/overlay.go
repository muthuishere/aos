//go:build linux

package linux

import (
	"errors"
	"fmt"
	"image"
	"io"
	"log"
	"os"
	"time"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/shape"
	"github.com/jezek/xgb/xproto"

	"github.com/muthuishere/aos/internal/engine/core"
)

// OverlayScale: X11 coordinates are pixels; no HiDPI handling yet.
func (a *Adapter) OverlayScale(core.Rect) (float64, float64) { return 1, 1 }

// errNoX11 is what an overlay reports where there is no X server to draw on.
var errNoX11 = errors.New("captions on Linux need X11 or XWayland (DISPLAY is not set)")

// x11Dial opens the X display named by DISPLAY, in pure Go.
func x11Dial() (*xgb.Conn, error) {
	if os.Getenv("DISPLAY") == "" {
		return nil, errNoX11
	}
	// xgb logs a missing ~/.Xauthority to stderr; that is not an error here.
	xgb.Logger = log.New(io.Discard, "", 0)
	c, err := xgb.NewConn()
	if err != nil {
		return nil, fmt.Errorf("cannot reach the X display %s: %w", os.Getenv("DISPLAY"), err)
	}
	return c, nil
}

// x11Monitors is the monitor list when xrandr is not installed: the whole
// X screen as one monitor.
func x11Monitors() ([]core.Monitor, error) {
	c, err := x11Dial()
	if err != nil {
		return nil, err
	}
	defer c.Close()
	s := xproto.Setup(c).DefaultScreen(c)
	return []core.Monitor{{Width: int(s.WidthInPixels), Height: int(s.HeightInPixels), Primary: true}}, nil
}

// ShowOverlay shows img over bounds in an override-redirect X11 window (no
// frame, no focus, above normal windows) until done() reports true. Only the
// drawn part of img gets a window. With a compositing manager the window is
// 32-bit ARGB, so translucent pixels blend with what is behind; without one
// the picture is laid over black and the window is cut to its shape with the
// X Shape extension. An empty input shape makes clicks pass through.
func (a *Adapter) ShowOverlay(bounds core.Rect, img *image.RGBA, done func() bool) error {
	if img == nil {
		return errors.New("overlay: no image")
	}
	crop := opaqueBounds(img, 1)
	if crop.Empty() {
		// nothing to show; still honour the duration.
		for !done() {
			time.Sleep(50 * time.Millisecond)
		}
		return nil
	}
	c, err := x11Dial()
	if err != nil {
		return err
	}
	defer c.Close()
	screen := xproto.Setup(c).DefaultScreen(c)
	hasShape := shape.Init(c) == nil

	x := int16(bounds.X + crop.Min.X - img.Rect.Min.X)
	y := int16(bounds.Y + crop.Min.Y - img.Rect.Min.Y)
	w, h := uint16(crop.Dx()), uint16(crop.Dy())

	win, depth, err := x11OverlayWindow(c, screen, x, y, w, h)
	if err != nil {
		return err
	}
	argb := depth == 32
	if hasShape {
		if !argb {
			rects := shapeRects(img, crop, shapeAlpha)
			if len(rects) > 0 && len(rects) <= maxShapeRects {
				shape.Rectangles(c, shape.SoSet, shape.SkBounding, xproto.ClipOrderingUnsorted, win, 0, 0, rects)
			}
		}
		// nothing takes the mouse: an empty input region.
		shape.Rectangles(c, shape.SoSet, shape.SkInput, xproto.ClipOrderingUnsorted, win, 0, 0, nil)
	}
	gc, err := xproto.NewGcontextId(c)
	if err != nil {
		return err
	}
	if err := xproto.CreateGCChecked(c, gc, xproto.Drawable(win), 0, nil).Check(); err != nil {
		return fmt.Errorf("overlay: %w", err)
	}
	pix := x11Pixels(img, crop, argb)
	paint := func() {
		// PutImage is bounded by the server's request size: send strips.
		stride := int(w) * 4
		rows := (int(xproto.Setup(c).MaximumRequestLength)*4 - 64) / stride
		if rows < 1 {
			rows = 1
		}
		for top := 0; top < int(h); top += rows {
			n := min(rows, int(h)-top)
			xproto.PutImage(c, xproto.ImageFormatZPixmap, xproto.Drawable(win), gc,
				w, uint16(n), 0, int16(top), 0, depth, pix[top*stride:(top+n)*stride])
		}
	}
	if err := xproto.MapWindowChecked(c, win).Check(); err != nil {
		return fmt.Errorf("overlay: %w", err)
	}
	raise := func() {
		xproto.ConfigureWindow(c, win, xproto.ConfigWindowStackMode, []uint32{xproto.StackModeAbove})
	}
	raise()
	paint()
	c.Sync()

	// Repaint on Expose; stay above windows opened after this one.
	events := make(chan struct{}, 8)
	go func() {
		for {
			ev, xerr := c.WaitForEvent()
			if ev == nil && xerr == nil {
				close(events)
				return
			}
			if _, ok := ev.(xproto.ExposeEvent); ok {
				select {
				case events <- struct{}{}:
				default:
				}
			}
		}
	}()
	tick := time.NewTicker(40 * time.Millisecond)
	defer tick.Stop()
	lastRaise := time.Now()
	for !done() {
		select {
		case _, ok := <-events:
			if !ok {
				return errors.New("overlay: the X display went away")
			}
			paint()
		case <-tick.C:
			if time.Since(lastRaise) > time.Second {
				raise()
				lastRaise = time.Now()
			}
		}
	}
	xproto.DestroyWindow(c, win)
	c.Sync()
	return nil
}

// x11OverlayWindow creates the unmapped overlay window and reports its depth:
// 32 (ARGB) when a compositing manager is running and the screen has such a
// visual, else the root depth.
func x11OverlayWindow(c *xgb.Conn, screen *xproto.ScreenInfo, x, y int16, w, h uint16) (xproto.Window, byte, error) {
	if vis, ok := argbVisual(screen); ok && x11Composited(c) {
		win, _ := xproto.NewWindowId(c)
		cmap, _ := xproto.NewColormapId(c)
		xproto.CreateColormap(c, xproto.ColormapAllocNone, cmap, screen.Root, vis)
		err := xproto.CreateWindowChecked(c, 32, win, screen.Root, x, y, w, h, 0,
			xproto.WindowClassInputOutput, vis,
			xproto.CwBackPixel|xproto.CwBorderPixel|xproto.CwOverrideRedirect|xproto.CwEventMask|xproto.CwColormap,
			[]uint32{0, 0, 1, xproto.EventMaskExposure, uint32(cmap)}).Check()
		if err == nil {
			return win, 32, nil
		}
	}
	win, err := xproto.NewWindowId(c)
	if err != nil {
		return 0, 0, err
	}
	err = xproto.CreateWindowChecked(c, screen.RootDepth, win, screen.Root, x, y, w, h, 0,
		xproto.WindowClassInputOutput, screen.RootVisual,
		xproto.CwBackPixel|xproto.CwOverrideRedirect|xproto.CwEventMask,
		[]uint32{screen.BlackPixel, 1, xproto.EventMaskExposure}).Check()
	if err != nil {
		return 0, 0, fmt.Errorf("overlay: %w", err)
	}
	if screen.RootDepth != 24 && screen.RootDepth != 32 {
		return 0, 0, fmt.Errorf("overlay: the X screen is %d-bit; captions need a 24-bit screen", screen.RootDepth)
	}
	return win, screen.RootDepth, nil
}

// argbVisual finds a 32-bit TrueColor visual.
func argbVisual(screen *xproto.ScreenInfo) (xproto.Visualid, bool) {
	for _, d := range screen.AllowedDepths {
		if d.Depth != 32 {
			continue
		}
		for _, v := range d.Visuals {
			if v.Class == xproto.VisualClassTrueColor {
				return v.VisualId, true
			}
		}
	}
	return 0, false
}

// x11Composited reports whether a compositing manager owns _NET_WM_CM_S0;
// only then do ARGB windows blend with what is behind them.
func x11Composited(c *xgb.Conn) bool {
	name := "_NET_WM_CM_S0"
	atom, err := xproto.InternAtom(c, true, uint16(len(name)), name).Reply()
	if err != nil || atom.Atom == 0 {
		return false
	}
	owner, err := xproto.GetSelectionOwner(c, atom.Atom).Reply()
	return err == nil && owner.Owner != 0
}

const (
	// shapeAlpha is the least alpha (0..255) a pixel needs to be part of the
	// window when there is no compositor to blend it.
	shapeAlpha = 96
	// maxShapeRects keeps the shape request under the X request size limit.
	maxShapeRects = 30000
)

// opaqueBounds is the smallest rectangle holding every pixel whose alpha is
// at least minAlpha.
func opaqueBounds(img *image.RGBA, minAlpha uint8) image.Rectangle {
	b := img.Rect
	out := image.Rectangle{Min: b.Max, Max: b.Min}
	for y := b.Min.Y; y < b.Max.Y; y++ {
		row := img.Pix[(y-b.Min.Y)*img.Stride:]
		for x := 0; x < b.Dx(); x++ {
			if row[x*4+3] < minAlpha {
				continue
			}
			gx := b.Min.X + x
			out.Min.X, out.Max.X = min(out.Min.X, gx), max(out.Max.X, gx+1)
			out.Min.Y, out.Max.Y = min(out.Min.Y, y), max(out.Max.Y, y+1)
		}
	}
	if out.Min.X >= out.Max.X || out.Min.Y >= out.Max.Y {
		return image.Rectangle{}
	}
	return out
}

// shapeRects describes the pixels of crop with alpha >= minAlpha as
// rectangles relative to crop's corner: one per horizontal run, with equal
// runs on following rows merged into a taller rectangle.
func shapeRects(img *image.RGBA, crop image.Rectangle, minAlpha uint8) []xproto.Rectangle {
	var out []xproto.Rectangle
	open := map[[2]int]int{} // run (x0,x1) -> index in out, for the row above
	for y := crop.Min.Y; y < crop.Max.Y; y++ {
		row := img.Pix[(y-img.Rect.Min.Y)*img.Stride:]
		next := map[[2]int]int{}
		for x := crop.Min.X; x < crop.Max.X; {
			if row[(x-img.Rect.Min.X)*4+3] < minAlpha {
				x++
				continue
			}
			x0 := x
			for x < crop.Max.X && row[(x-img.Rect.Min.X)*4+3] >= minAlpha {
				x++
			}
			key := [2]int{x0, x}
			if i, ok := open[key]; ok {
				out[i].Height++
				next[key] = i
				continue
			}
			out = append(out, xproto.Rectangle{
				X: int16(x0 - crop.Min.X), Y: int16(y - crop.Min.Y), Width: uint16(x - x0), Height: 1,
			})
			next[key] = len(out) - 1
		}
		open = next
	}
	return out
}

// x11Pixels converts the crop of img (premultiplied RGBA) to the little-
// endian BGRA an X server takes as 32 bits per pixel. With argb the alpha is
// kept (premultiplied, as compositors expect); without it the picture is laid
// over black, which premultiplied colour already is, and alpha is dropped.
func x11Pixels(img *image.RGBA, crop image.Rectangle, argb bool) []byte {
	w, h := crop.Dx(), crop.Dy()
	out := make([]byte, w*h*4)
	for y := 0; y < h; y++ {
		src := img.Pix[(crop.Min.Y+y-img.Rect.Min.Y)*img.Stride+(crop.Min.X-img.Rect.Min.X)*4:]
		dst := out[y*w*4:]
		for x := 0; x < w; x++ {
			dst[x*4], dst[x*4+1], dst[x*4+2] = src[x*4+2], src[x*4+1], src[x*4]
			if argb {
				dst[x*4+3] = src[x*4+3]
			}
		}
	}
	return out
}
