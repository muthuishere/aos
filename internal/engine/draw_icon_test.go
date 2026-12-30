package engine

import (
	"image"
	"testing"

	"github.com/muthuishere/aos/internal/paint"
)

func TestEveryIconPaintsInsideItsSquare(t *testing.T) {
	for _, name := range DrawIcons {
		cv := newCanvas(64, 64, 1)
		cv.icon(name, frect{16, 16, 32, 32}, Color{R: 1, G: 1, B: 1})
		b := paint.OpaqueBounds(cv.img)
		if b.Empty() {
			t.Errorf("%s painted nothing", name)
		}
		if !b.In(image.Rect(14, 14, 50, 50)) {
			t.Errorf("%s spills out of its square: %v", name, b)
		}
	}
	if drawIconKnown("star") {
		t.Error("an unknown icon was accepted")
	}
}
