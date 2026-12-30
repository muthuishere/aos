package show

import (
	"image"
	"strings"
	"time"
)

// This file is the contract between the drawing (layoutNotice) and the window layers (window_*.go). All
// lengths are in points: pixels of a screen at 100 %, y down, from the top left of the picture.

type point struct{ X, Y float64 }

// screen is the monitor the person works on, without the menu bar, Dock and task bar.
type screen struct {
	W, H  float64
	Scale float64 // pixels per point
	Dark  bool    // the system is in dark mode
}

type viewButton struct {
	ID    string
	Label string        // for a screen reader
	At    point         // centre
	W, H  float64       // a pill: the corners have a radius of half the shorter side, so W == H is a ball
	Arm   time.Duration // off until this long after the window is on screen
}

// view is a finished window.
type view struct {
	W, H     float64
	Outline  []point // of the body, closed; clicks outside it and the buttons go to what is behind
	Buttons  []viewButton
	Label    string // everything written on it, for a screen reader
	Position string // one of Positions
	Timeout  time.Duration

	// Draw paints the picture, W*scale by H*scale pixels, premultiplied. hot is the button under the mouse
	// and down the one being pressed, -1 for none; a button that is not armed yet is neither.
	Draw func(scale float64, hot, down int) *image.RGBA
}

const screenEdge = 16 // points between the outline and the edges of the screen

// origin is where the top left of the picture goes, from the top left of the screen. The outline is what is
// placed; the shadow around it may lie outside.
func (v view) origin(s screen) point {
	lo, hi := v.Outline[0], v.Outline[0]
	for _, p := range v.Outline {
		lo.X, lo.Y = min(lo.X, p.X), min(lo.Y, p.Y)
		hi.X, hi.Y = max(hi.X, p.X), max(hi.Y, p.Y)
	}
	at := point{(s.W-hi.X+lo.X)/2 - lo.X, (s.H-hi.Y+lo.Y)/2 - lo.Y}
	switch {
	case strings.HasSuffix(v.Position, "left"):
		at.X = screenEdge - lo.X
	case strings.HasSuffix(v.Position, "right"):
		at.X = s.W - screenEdge - hi.X
	}
	switch {
	case strings.HasPrefix(v.Position, "top"):
		at.Y = screenEdge - lo.Y
	case strings.HasPrefix(v.Position, "bottom"):
		at.Y = s.H - screenEdge - hi.Y
	}
	return at
}

// Each system has:
//
//	const defaultPosition string
//	func hideConsole(*exec.Cmd)
//	// prepare makes the process ready for windows and finds the screen.
//	func prepare() (screen, error)
//	// showWindow shows v without taking the focus, calls shown once it is on screen, and returns the ID
//	// of the pressed button, Timeout, or Closed for Esc and the end of quit. It runs on the main thread.
//	func showWindow(v view, shown func(), quit <-chan struct{}) (string, error)
