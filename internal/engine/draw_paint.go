package engine

// The general drawing code lives in internal/paint, without cgo, so that
// `aos show` can use it too. These are its names in this package. frect,
// Color and canvas are types of their own, not aliases, so that they keep
// the methods the rest of the package calls.

import (
	"fmt"
	"image"

	"github.com/muthuishere/aos/internal/paint"
	"golang.org/x/image/font/opentype"
)

type vec = paint.Vec

type frect paint.Rect

func (r frect) minX() float64              { return r.X }
func (r frect) maxX() float64              { return paint.Rect(r).MaxX() }
func (r frect) minY() float64              { return r.Y }
func (r frect) maxY() float64              { return paint.Rect(r).MaxY() }
func (r frect) center() vec                { return paint.Rect(r).Center() }
func (r frect) add(d vec) frect            { return frect(paint.Rect(r).Add(d)) }
func (r frect) inset(dx, dy float64) frect { return frect(paint.Rect(r).Inset(dx, dy)) }
func (r frect) contains(o frect) bool      { return paint.Rect(r).Contains(paint.Rect(o)) }
func (r frect) union(o frect) frect        { return frect(paint.Rect(r).Union(paint.Rect(o))) }
func (r frect) clampedInto(b frect) frect  { return frect(paint.Rect(r).ClampedInto(paint.Rect(b))) }
func (r frect) intersect(o frect) (frect, bool) {
	in, ok := paint.Rect(r).Intersect(paint.Rect(o))
	return frect(in), ok
}

// Color is an sRGB colour in 0..1.
type Color paint.Color

var whiteColor = Color{1, 1, 1}

// ParseColor accepts a preset name or a hex colour (#RRGGBB / #RGB,
// with or without '#').
func ParseColor(raw string) (Color, error) {
	c, err := paint.ParseColor(raw)
	return Color(c), err
}

// contrast is the sign text / border colour on c: white or ink.
func (c Color) contrast() Color { return Color(paint.Color(c).Contrast()) }

// canvas paints in layout units, scaled by px onto an RGBA image whose
// origin is the surface's top-left.
type canvas struct {
	img *image.RGBA
	px  float64
}

func newCanvas(wPx, hPx int, px float64) *canvas {
	return newCanvasIn(image.Rect(0, 0, wPx, hPx), px)
}

// newCanvasIn paints only the pixels inside r (surface pixel
// coordinates), for animation frames cropped to the drawing.
func newCanvasIn(r image.Rectangle, px float64) *canvas {
	return &canvas{img: paint.NewCanvasIn(r, px).Img, px: px}
}

func (cv *canvas) paint() *paint.Canvas { return &paint.Canvas{Img: cv.img, Px: cv.px} }

func (cv *canvas) fill(pts []vec, c Color) { cv.paint().Fill(pts, paint.Color(c)) }

func (cv *canvas) fillAlpha(pts []vec, c Color, a float64) {
	cv.paint().FillAlpha(pts, paint.Color(c), a)
}

func (cv *canvas) fillOutlined(pts []vec, w float64, c Color) {
	cv.paint().FillOutlined(pts, w, paint.Color(c))
}

func (cv *canvas) stroke(pts []vec, width float64, c Color) {
	cv.paint().Stroke(pts, width, paint.Color(c))
}

func (cv *canvas) text(st signText, box frect, c Color) {
	cv.paint().Text(st.Text, paint.Rect(box), paint.Color(c))
}

func (cv *canvas) textAligned(st signText, box frect, align string, c Color) {
	cv.paint().TextAligned(st.Text, paint.Rect(box), align, paint.Color(c))
}

// shadow paints the drop shadow of art onto cv.
func shadow(cv, art *canvas, ui float64) {
	cv.paint().Shadow(art.paint(), drawShadowRadius*ui, drawShadowDrop*ui, drawShadowOpacity)
}

func roundRect(r frect, rad float64) []vec { return paint.RoundRect(paint.Rect(r), rad) }

// signText is the sign's sentence laid out at one font size, in pixels.
type signText struct {
	paint.Text
	w, h float64
}

func layoutText(fnt *opentype.Font, text string, sizePx, maxWPx float64) signText {
	t := paint.LayoutText(fnt, text, sizePx, maxWPx)
	return signText{Text: t, w: t.W, h: t.H}
}

func loadTextFont(name, weight string) (*opentype.Font, error) {
	f, err := paint.LoadFont(name, weight)
	if err != nil {
		return nil, fmt.Errorf("draw: %w", err)
	}
	return f, nil
}

// ListFonts returns the font names (file names without extension)
// `--font` / the config's "font" can use.
func ListFonts() []string { return paint.ListFonts() }
