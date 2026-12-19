//go:build linux

package linux

import (
	"image"
	"image/color"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/muthuishere/aos/internal/engine/core"
)

func pill() *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, 40, 20))
	for y := 5; y < 15; y++ {
		for x := 10; x < 30; x++ {
			img.SetRGBA(x, y, color.RGBA{R: 10, G: 20, B: 30, A: 200})
		}
	}
	// a rounded corner: one faint pixel that must not become window
	img.SetRGBA(10, 5, color.RGBA{A: 20})
	return img
}

func TestOverlayCropsToWhatIsDrawn(t *testing.T) {
	img := pill()
	if got := opaqueBounds(img, 1); got != image.Rect(10, 5, 30, 15) {
		t.Fatalf("bounds %v", got)
	}
	if got := opaqueBounds(image.NewRGBA(image.Rect(0, 0, 8, 8)), 1); !got.Empty() {
		t.Fatalf("an empty picture has no bounds, got %v", got)
	}
}

func TestShapeRectsCoverExactlyTheSolidPixels(t *testing.T) {
	img := pill()
	crop := opaqueBounds(img, 1)
	rects := shapeRects(img, crop, shapeAlpha)
	// row 0 lacks the faint corner (19 wide), rows 1..9 are one merged rectangle
	if len(rects) != 2 {
		t.Fatalf("want 2 rectangles, got %+v", rects)
	}
	area := 0
	for _, r := range rects {
		area += int(r.Width) * int(r.Height)
	}
	if area != 20*10-1 {
		t.Fatalf("area %d", area)
	}
	if rects[0].X != 1 || rects[0].Width != 19 || rects[1].Height != 9 {
		t.Fatalf("%+v", rects)
	}
}

func TestPixelsAreBGRAOverBlack(t *testing.T) {
	img := pill()
	crop := opaqueBounds(img, 1)
	px := x11Pixels(img, crop, false)
	if len(px) != 20*10*4 {
		t.Fatalf("len %d", len(px))
	}
	if i := (1*20 + 1) * 4; px[i] != 30 || px[i+1] != 20 || px[i+2] != 10 || px[i+3] != 0 {
		t.Fatalf("pixel %v", px[i:i+4])
	}
	if i := (1*20 + 1) * 4; x11Pixels(img, crop, true)[i+3] != 200 {
		t.Fatal("an ARGB window keeps the alpha")
	}
}

func TestNoDisplayIsAClearError(t *testing.T) {
	t.Setenv("DISPLAY", "")
	err := New().ShowOverlay(core.Rect{W: 40, H: 20}, pill(), func() bool { return true })
	if err == nil || !strings.Contains(err.Error(), "X11 or XWayland") {
		t.Fatalf("got %v", err)
	}
}

func TestOverlayShowsOnARealDisplay(t *testing.T) {
	if os.Getenv("DISPLAY") == "" {
		t.Skip("no DISPLAY")
	}
	end := time.Now().Add(200 * time.Millisecond)
	if err := New().ShowOverlay(core.Rect{X: 5, Y: 5, W: 40, H: 20}, pill(), func() bool { return time.Now().After(end) }); err != nil {
		t.Fatal(err)
	}
}
