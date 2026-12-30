package show

import (
	"image"
	"math"
	"time"
)

// layoutNotice is a stand-in until internal/paint is there: a plain disc with grey balls.
func layoutNotice(n Notice, _ screen) (view, error) {
	v := view{W: 460, H: 340, Label: n.Title, Position: n.Position, Timeout: n.Timeout}
	for i := range 90 {
		a := float64(i) * math.Pi / 45
		v.Outline = append(v.Outline, point{230 + 140*math.Cos(a), 160 + 140*math.Sin(a)})
	}
	for i, b := range n.Buttons {
		q := viewButton{ID: b.ID, Label: b.Text, At: point{140 + 90*float64(i), 270}, W: 72, H: 72}
		if b.ID == n.NeedsAll {
			q.Arm = time.Second
		}
		v.Buttons = append(v.Buttons, q)
	}
	v.Draw = func(k float64, hot, down int) *image.RGBA {
		img := image.NewRGBA(image.Rect(0, 0, int(v.W*k), int(v.H*k)))
		disc := func(c point, r float64, g uint8) {
			for y := range img.Rect.Dy() {
				for x := range img.Rect.Dx() {
					if math.Hypot(float64(x)/k-c.X, float64(y)/k-c.Y) <= r {
						o := img.PixOffset(x, y)
						img.Pix[o], img.Pix[o+1], img.Pix[o+2], img.Pix[o+3] = g, g, g, 255
					}
				}
			}
		}
		disc(point{230, 160}, 140, 255)
		for i, b := range v.Buttons {
			g := uint8(120)
			if i == hot {
				g = 80
			}
			if i == down {
				g = 20
			}
			disc(b.At, b.W/2, g)
		}
		return img
	}
	return v, nil
}
