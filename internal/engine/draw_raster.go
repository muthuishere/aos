package engine

// Rasterizer for `windowctl draw`: turns a drawLayout into one
// transparent RGBA image the size of the surface. Pure Go, so the pixels
// are identical on every OS and testable anywhere; the adapters only put
// the finished image on screen.
//
// Layer order follows bigarrow: the target mark, every thin black edge,
// the sign's edge, every contrast border, the sign body, then the
// coloured shaft, root and head, then the sign text. Every border sits
// below every coloured fill, so shaft and head share one continuous
// border and the shaft grows out of the sign with no line across it.

import (
	"image"
	"image/color"
	"image/draw"
	"math"

	"github.com/muthuishere/aos/internal/paint"
	"golang.org/x/image/font/opentype"
)

const (
	signPadX     = 30.0
	signPadY     = 16.0
	signOutline  = 3.5
	signEdgeLine = 1.5
)

// fitText shrinks the font until the text fits in drawMaxLines lines,
// never below the minimum size.
func fitText(fnt *opentype.Font, text string, m drawMetrics, ui, px, maxW float64) signText {
	size := m.fontSize
	for {
		st := layoutText(fnt, text, size*px, maxW*px)
		if len(st.Lines) <= drawMaxLines || size <= drawMinFontSize*ui {
			return st
		}
		size = math.Max(size-2*ui, drawMinFontSize*ui)
	}
}

// ---- composition ----------------------------------------------------

type drawLook struct {
	color, border, text, edge Color
	style                     DrawBorder
}

func lookOf(o DrawOptions) drawLook {
	c := *o.Color
	l := drawLook{color: c, border: c.contrast(), text: c.contrast(), edge: Color{}, style: o.Border}
	if o.Border == BorderBlack {
		l.edge = c.outline()
	}
	if o.BorderColor != nil {
		l.border = *o.BorderColor
	}
	if o.TextColor != nil {
		l.text = *o.TextColor
	}
	if o.EdgeColor != nil {
		l.edge = *o.EdgeColor
	}
	return l
}

// borders returns the (colour, extra width) layers drawn under each
// part, outermost first.
func (l drawLook) borders(ui float64) []struct {
	c Color
	w float64
} {
	type b = struct {
		c Color
		w float64
	}
	switch l.style {
	case BorderWhiteBlack:
		return []b{{l.edge, (drawOutlineWidth + drawEdgeWidth) * ui}, {l.border, drawOutlineWidth * ui}}
	case BorderBlack:
		return []b{{l.edge, drawEdgeWidth * ui}}
	}
	return []b{{l.border, drawOutlineWidth * ui}}
}

// renderLayout paints one drawing onto cv.
func renderLayout(cv *canvas, lay drawLayout, st signText, look drawLook) {
	renderLayoutPose(cv, lay, st, look, finalPose)
}

// renderLayoutPose paints one drawing in an animation pose; finalPose
// paints exactly what renderLayout always did.
func renderLayoutPose(cv *canvas, lay drawLayout, st signText, look drawLook, pose drawPose) {
	ui := lay.uiScale
	art := newCanvasIn(cv.img.Rect, cv.px)
	borders := look.borders(ui)
	a := pose.arrow(lay.arrow)
	stroke := lay.metrics.stroke

	// The target mark: border(s) then the coloured line. Outline only.
	var markPath []vec
	switch lay.mark.kind {
	case markBox:
		markPath = append(roundRect(lay.mark.rect, 12*ui), roundRect(lay.mark.rect, 12*ui)[0])
	case markRing:
		markPath = paint.Ellipse(lay.mark.center, lay.mark.rx, lay.mark.ry)
	}
	markPath = pose.markPath(markPath, lay.mark)
	if len(markPath) > 0 {
		for _, b := range borders {
			art.stroke(markPath, drawMarkLineWidth*ui+b.w, b.c)
		}
		art.stroke(markPath, drawMarkLineWidth*ui, look.color)
	}
	part := func(b struct {
		c Color
		w float64
	}) {
		art.stroke(a.shaft, stroke+b.w, b.c)
		art.fillOutlined(a.head, b.w, b.c)
		art.fillOutlined(a.root, b.w, b.c)
	}
	// Every black edge below every contrast border.
	for _, b := range borders[:len(borders)-1] {
		part(b)
	}
	// The sign goes on its own layer while it fades / slides in.
	sg, signDY := art, 0.0
	if !pose.signSettled() {
		sg, signDY = newCanvasIn(cv.img.Rect, cv.px), pose.signDY
	}
	sign := lay.sign
	sign.Y += signDY
	pill := roundRect(sign, lay.radius)
	if look.style != BorderShadow {
		sg.fill(pill, look.edge)
	}
	part(borders[len(borders)-1])
	// Sign body: fill + contrast border fully inside its rect.
	inset := 0.0
	if look.style != BorderShadow {
		inset = signEdgeLine*ui - 0.5*ui
	}
	body := sign.inset(inset, inset)
	rad := math.Max(0, lay.radius-inset)
	if look.style == BorderBlack {
		sg.fill(roundRect(body, rad), look.color)
	} else {
		sg.fill(roundRect(body, rad), look.border)
		in := body.inset(signOutline*ui, signOutline*ui)
		sg.fill(roundRect(in, math.Max(0, rad-signOutline*ui)), look.color)
	}
	if sg != art {
		sg.text(st, sign, look.text)
		draw.DrawMask(art.img, art.img.Rect, sg.img, sg.img.Rect.Min,
			image.NewUniform(color.Alpha{uint8(math.Round(clamp01(pose.signAlpha) * 255))}), image.Point{}, draw.Over)
	}
	if len(a.shaft) > 0 {
		art.stroke(a.shaft, stroke, look.color)
	}
	art.fill(a.root, look.color)
	art.fill(a.head, look.color)
	if sg == art {
		art.text(st, sign, look.text)
	}

	if look.style == BorderShadow {
		shadow(cv, art, ui)
	}
	draw.Draw(cv.img, cv.img.Rect, art.img, cv.img.Rect.Min, draw.Over)
}
