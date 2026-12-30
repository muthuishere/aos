package engine

// The look vocabulary of `windowctl draw`, ported from bigarrow
// (github.com/franzenzenhofer/big-arrow-on-the-screen, MIT): the same
// flag names, presets and size metrics, so an agent that knows one
// knows the other. Everything here is OS-agnostic.

import (
	"fmt"
	"strings"
)

// DrawStyle is how the target is marked: an arrow alone, or an outline
// ring/box around the target plus the arrow. Outlines never fill — the
// human must still see what is being pointed at.
type DrawStyle string

const (
	DrawArrow DrawStyle = "arrow"
	DrawRing  DrawStyle = "ring"
	DrawBox   DrawStyle = "box"
)

// DrawShape is the shaft between sign and head.
type DrawShape string

const (
	ShapeBend     DrawShape = "bend"
	ShapeStraight DrawShape = "straight"
	ShapeZigzag   DrawShape = "zigzag"
	ShapeSpiral   DrawShape = "spiral"
)

// DrawSize selects one of the S/M/L metric presets.
type DrawSize string

const (
	SizeS DrawSize = "S"
	SizeM DrawSize = "M"
	SizeL DrawSize = "L"
)

// DrawBorder is how arrow and sign stand off the screen behind them:
// contrast border + drop shadow (default), contrast border + thin black
// edge, or only a thin black outline.
type DrawAnimate string

const (
	AnimateOn  DrawAnimate = "on"
	AnimateOff DrawAnimate = "off"
)

type DrawBorder string

const (
	BorderShadow     DrawBorder = "shadow"
	BorderWhiteBlack DrawBorder = "white-black"
	BorderBlack      DrawBorder = "black"
)

// DrawCorners is the sign's corner style.
type DrawCorners string

const (
	CornersRound DrawCorners = "round"
	CornersSharp DrawCorners = "sharp"
)

// DrawFrom is the side of the target the sign sits on; the arrow
// approaches from there. Empty means auto (most free space).
type DrawFrom string

var drawFromUnits = map[DrawFrom]vec{
	"top-left":     vec{X: -1, Y: -1}.Norm(),
	"top-right":    vec{X: 1, Y: -1}.Norm(),
	"bottom-left":  vec{X: -1, Y: 1}.Norm(),
	"bottom-right": vec{X: 1, Y: 1}.Norm(),
	"left":         {X: -1, Y: 0},
	"right":        {X: 1, Y: 0},
	"top":          {X: 0, Y: -1},
	"bottom":       {X: 0, Y: 1},
}

// drawFromOrder is the deterministic order placement tries sides in.
var drawFromOrder = []DrawFrom{"top-left", "top-right", "bottom-left", "bottom-right", "left", "right", "top", "bottom"}

func (c Color) luminance() float64 { return 0.2126*c.R + 0.7152*c.G + 0.0722*c.B }

// outline is the thin line of --border black: black, white on near-black arrows.
func (c Color) outline() Color {
	if c.luminance() < 0.2 {
		return Color{1, 1, 1}
	}
	return Color{}
}

// drawMetrics are the size-dependent dimensions, in layout units
// (points on macOS, scaled by the monitor's DPI factor on Windows).
type drawMetrics struct {
	stroke, headLength, headWidth, fontSize, reach float64
}

func (s DrawSize) metrics() drawMetrics {
	switch s {
	case SizeS:
		return drawMetrics{10, 46, 48, 30, 130}
	case SizeL:
		return drawMetrics{21, 84, 88, 60, 220}
	case SizeXL:
		return drawMetrics{27, 106, 110, 78, 270}
	default:
		return drawMetrics{15, 62, 64, 44, 170}
	}
}

func (m drawMetrics) scaled(k float64) drawMetrics {
	return drawMetrics{m.stroke * k, m.headLength * k, m.headWidth * k, m.fontSize * k, m.reach * k}
}

const (
	drawMinFontSize   = 24
	drawMaxLines      = 3
	drawMaxSignShare  = 0.6
	drawOutlineWidth  = 6  // contrast border added to every stroke
	drawEdgeWidth     = 3  // thin black edge added on top of that
	drawMarkLineWidth = 6  // ring / box line
	drawShadowRadius  = 10 // drop-shadow blur radius
	drawShadowDrop    = 3  // drop-shadow offset, straight down
	drawShadowOpacity = 0.35
)

// validate normalizes enum fields, filling defaults and rejecting
// unknown values with an actionable message.
func (o *DrawOptions) validate() error {
	pick := func(field, val string, def string, allowed ...string) (string, error) {
		if val == "" {
			return def, nil
		}
		v := strings.ToLower(val)
		for _, a := range allowed {
			if strings.ToLower(a) == v {
				return a, nil
			}
		}
		return "", fmt.Errorf("draw: %s %q is not one of %s", field, val, strings.Join(allowed, ", "))
	}
	var err error
	var s string
	if s, err = pick("style", string(o.Style), "arrow", "arrow", "ring", "box", "text", "image", "bubble"); err != nil {
		return err
	}
	o.Style = DrawStyle(s)
	if s, err = pick("shape", string(o.Shape), "bend", "bend", "straight", "zigzag", "spiral"); err != nil {
		return err
	}
	o.Shape = DrawShape(s)
	if s, err = pick("size", string(o.Size), "M", "S", "M", "L", "XL"); err != nil {
		return err
	}
	o.Size = DrawSize(s)
	if s, err = pick("border", string(o.Border), "shadow", "shadow", "white-black", "black"); err != nil {
		return err
	}
	o.Border = DrawBorder(s)
	if s, err = pick("corners", string(o.Corners), "round", "round", "sharp"); err != nil {
		return err
	}
	o.Corners = DrawCorners(s)
	if s, err = pick("animate", string(o.Animate), "on", "on", "off"); err != nil {
		return err
	}
	o.Animate = DrawAnimate(s)
	// --position is the sign's side for arrow / ring / box (alias of From).
	if o.Style != DrawText && o.Style != DrawImage && o.Position != "" && o.From == "" {
		switch p := DrawFrom(strings.ToLower(string(o.Position))); p {
		case "center":
			return fmt.Errorf("draw: position center only applies to --style text; for an arrow give the sign's side (top-left, top, right, ...)")
		case "top-center":
			o.From = "top"
		case "bottom-center":
			o.From = "bottom"
		default:
			o.From = p
		}
	}
	if o.From == "auto" {
		o.From = ""
	}
	if o.From != "" {
		if _, ok := drawFromUnits[DrawFrom(strings.ToLower(string(o.From)))]; !ok {
			names := []string{"auto"}
			for _, d := range drawFromOrder {
				names = append(names, string(d))
			}
			return fmt.Errorf("draw: from %q is not one of %s", o.From, strings.Join(names, ", "))
		}
		o.From = DrawFrom(strings.ToLower(string(o.From)))
	}
	if o.Color == nil && o.Style != DrawText && o.Style != DrawImage && o.Style != DrawBubble {
		c, _ := ParseColor("red")
		o.Color = &c
	}
	return nil
}
