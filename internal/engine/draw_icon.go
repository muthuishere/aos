package engine

import (
	"math"

	"github.com/muthuishere/aos/internal/paint"
)

// DrawIcons are the marks a text drawing can carry left of its words. They
// are drawn from lines and curves, so they look the same on every OS and
// need no symbol font.
var DrawIcons = []string{"mic", "working", "done", "problem"}

func drawIconKnown(name string) bool {
	for _, n := range DrawIcons {
		if n == name {
			return true
		}
	}
	return false
}

// Icon colours: listening is red (recording), working amber, done green.
var (
	iconRed   = Color{R: 1, G: 0.27, B: 0.23}
	iconAmber = Color{R: 1, G: 0.72, B: 0.1}
	iconGreen = Color{R: 0.2, G: 0.84, B: 0.4}
)

// icon paints one mark inside the square b; fg is the colour of the words.
func (cv *canvas) icon(name string, b frect, fg Color) {
	s := math.Min(b.W, b.H)
	c := vec{X: b.X + b.W/2, Y: b.Y + b.H/2}
	at := func(x, y float64) vec { return vec{X: c.X + x*s, Y: c.Y + y*s} } // -0.5..0.5 across the square
	w := 0.09 * s
	switch name {
	case "mic":
		// the capsule, the cradle under it, the stem and the foot
		cv.fill(roundRect(frect{c.X - 0.14*s, c.Y - 0.46*s, 0.28 * s, 0.56 * s}, 0.14*s), iconRed)
		var arc []vec
		for i := 0; i <= 24; i++ {
			a := math.Pi * float64(i) / 24
			arc = append(arc, at(-0.27*math.Cos(a), -0.06+0.27*math.Sin(a)))
		}
		cv.stroke(arc, w, fg)
		cv.stroke([]vec{at(0, 0.21), at(0, 0.4)}, w, fg)
		cv.stroke([]vec{at(-0.16, 0.42), at(0.16, 0.42)}, w, fg)
	case "working":
		// three quarters of a ring with a dot at its head: something is turning
		var arc []vec
		for i := 0; i <= 36; i++ {
			a := -math.Pi/2 + 1.5*math.Pi*float64(i)/36
			arc = append(arc, at(0.32*math.Cos(a), 0.32*math.Sin(a)))
		}
		cv.stroke(arc, 1.3*w, iconAmber)
		cv.fill(paint.Ellipse(at(-0.32, 0), 0.1*s, 0.1*s), iconAmber)
	case "done":
		cv.fill(paint.Ellipse(c, 0.44*s, 0.44*s), iconGreen)
		cv.stroke([]vec{at(-0.2, 0.02), at(-0.05, 0.17), at(0.21, -0.14)}, 1.2*w, Color{R: 1, G: 1, B: 1})
	case "problem":
		cv.fill(paint.Ellipse(c, 0.44*s, 0.44*s), iconAmber)
		dark := Color{R: 0.1, G: 0.1, B: 0.1}
		cv.stroke([]vec{at(0, -0.22), at(0, 0.04)}, 1.2*w, dark)
		cv.fill(paint.Ellipse(at(0, 0.22), 0.07*s, 0.07*s), dark)
	}
}
