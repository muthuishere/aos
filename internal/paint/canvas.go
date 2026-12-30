package paint

import (
	"image"
	"image/color"
	"image/draw"
	"math"

	"golang.org/x/image/vector"
)

// Canvas paints in layout units, scaled by Px onto an RGBA image whose
// origin is the surface's top-left.
type Canvas struct {
	Img *image.RGBA // premultiplied
	Px  float64     // pixels per unit
}

// NewCanvas is an empty picture of wPx by hPx pixels.
func NewCanvas(wPx, hPx int, px float64) *Canvas {
	return NewCanvasIn(image.Rect(0, 0, wPx, hPx), px)
}

// NewCanvasIn paints only the pixels inside r (surface pixel
// coordinates), for animation frames cropped to the drawing.
func NewCanvasIn(r image.Rectangle, px float64) *Canvas {
	return &Canvas{Img: image.NewRGBA(r), Px: px}
}

func rgba(c Color) color.RGBA {
	return color.RGBA{uint8(c.R*255 + 0.5), uint8(c.G*255 + 0.5), uint8(c.B*255 + 0.5), 255}
}

func (cv *Canvas) toPx(pts []Vec) []Vec {
	out := make([]Vec, len(pts))
	for i, p := range pts {
		out[i] = p.Mul(cv.Px)
	}
	return out
}

func boundsOf(pts []Vec, pad float64, clip image.Rectangle) image.Rectangle {
	x0, y0, x1, y1 := math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)
	for _, p := range pts {
		x0, y0, x1, y1 = math.Min(x0, p.X), math.Min(y0, p.Y), math.Max(x1, p.X), math.Max(y1, p.Y)
	}
	r := image.Rect(int(math.Floor(x0-pad)), int(math.Floor(y0-pad)), int(math.Ceil(x1+pad))+1, int(math.Ceil(y1+pad))+1)
	return r.Intersect(clip)
}

func (cv *Canvas) paint(mask *image.Alpha, c Color) {
	draw.DrawMask(cv.Img, mask.Rect, image.NewUniform(rgba(c)), image.Point{}, mask, mask.Rect.Min, draw.Over)
}

// Fill paints a closed polygon (non-zero, anti-aliased).
func (cv *Canvas) Fill(pts []Vec, c Color) {
	if len(pts) < 3 {
		return
	}
	p := cv.toPx(pts)
	r := boundsOf(p, 1, cv.Img.Rect)
	if r.Empty() {
		return
	}
	z := vector.NewRasterizer(r.Dx(), r.Dy())
	o := Vec{float64(r.Min.X), float64(r.Min.Y)}
	z.MoveTo(float32(p[0].X-o.X), float32(p[0].Y-o.Y))
	for _, q := range p[1:] {
		z.LineTo(float32(q.X-o.X), float32(q.Y-o.Y))
	}
	z.ClosePath()
	mask := image.NewAlpha(r)
	z.Draw(mask, r, image.Opaque, image.Point{})
	cv.paint(mask, c)
}

// Stroke paints a polyline of the given width with round caps and
// joins, as an anti-aliased distance field: coverage is how far a pixel
// centre sits inside width/2 of the nearest segment.
func (cv *Canvas) Stroke(pts []Vec, width float64, c Color) {
	if len(pts) == 0 || width <= 0 {
		return
	}
	p := cv.toPx(pts)
	half := width * cv.Px / 2
	r := boundsOf(p, half+2, cv.Img.Rect)
	if r.Empty() {
		return
	}
	mask := image.NewAlpha(r)
	if len(p) == 1 {
		p = append(p, p[0])
	}
	for i := 0; i+1 < len(p); i++ {
		a, b := p[i], p[i+1]
		sr := boundsOf([]Vec{a, b}, half+2, r)
		ab := b.Sub(a)
		l2 := ab.Dot(ab)
		for y := sr.Min.Y; y < sr.Max.Y; y++ {
			for x := sr.Min.X; x < sr.Max.X; x++ {
				q := Vec{float64(x) + 0.5, float64(y) + 0.5}
				t := 0.0
				if l2 > 0 {
					t = math.Max(0, math.Min(1, q.Sub(a).Dot(ab)/l2))
				}
				cov := half - q.Dist(a.Add(ab.Mul(t))) + 0.5
				if cov <= 0 {
					continue
				}
				v := uint8(math.Min(cov, 1) * 255)
				off := mask.PixOffset(x, y)
				if v > mask.Pix[off] {
					mask.Pix[off] = v
				}
			}
		}
	}
	cv.paint(mask, c)
}

// FillOutlined fills a polygon and strokes its outline with width w, so
// the shape grows by w/2 on every side (a border under the coloured fill).
func (cv *Canvas) FillOutlined(pts []Vec, w float64, c Color) {
	if len(pts) < 3 {
		return
	}
	cv.Fill(pts, c)
	if w > 0 {
		cv.Stroke(append(pts, pts[0]), w, c)
	}
}

// FillAlpha fills a polygon at opacity a.
func (cv *Canvas) FillAlpha(pts []Vec, c Color, a float64) {
	if a >= 1 {
		cv.Fill(pts, c)
		return
	}
	layer := NewCanvasIn(cv.Img.Rect, cv.Px)
	layer.Fill(pts, c)
	draw.DrawMask(cv.Img, cv.Img.Rect, layer.Img, cv.Img.Rect.Min,
		image.NewUniform(color.Alpha{uint8(math.Round(clamp01(a) * 255))}), image.Point{}, draw.Over)
}

// Shadow paints a soft black drop shadow of art's alpha onto cv: a 3-pass
// box blur (≈ Gaussian) of the given radius, drop units straight down.
// art itself is not painted; it has the same scale as cv.
func (cv *Canvas) Shadow(art *Canvas, radius, drop, opacity float64) {
	sigma := radius / 2 * cv.Px
	dropPx := int(math.Round(drop * cv.Px))
	reach := int(math.Ceil(sigma * 3))
	src := art.Img
	used := OpaqueBounds(src)
	if used.Empty() {
		return
	}
	r := used.Inset(-reach - 2).Add(image.Pt(0, dropPx)).Intersect(cv.Img.Rect)
	w, h := r.Dx(), r.Dy()
	buf := make([]float64, w*h)
	for y := 0; y < h; y++ {
		sy := r.Min.Y + y - dropPx
		if sy < src.Rect.Min.Y || sy >= src.Rect.Max.Y {
			continue
		}
		for x := 0; x < w; x++ {
			buf[y*w+x] = float64(src.Pix[src.PixOffset(r.Min.X+x, sy)+3]) / 255
		}
	}
	box := int(math.Max(1, math.Round(sigma*math.Sqrt(3))))
	tmp := make([]float64, len(buf))
	for pass := 0; pass < 3; pass++ {
		blur1D(buf, tmp, w, h, box, true)
		blur1D(tmp, buf, w, h, box, false)
	}
	mask := image.NewAlpha(r)
	for i, v := range buf {
		mask.Pix[i] = uint8(math.Min(1, v*opacity) * 255)
	}
	cv.paint(mask, Color{})
}

func blur1D(src, dst []float64, w, h, rad int, horizontal bool) {
	n, m := w, h
	at := func(i, j int) int { return j*w + i }
	if !horizontal {
		n, m = h, w
		at = func(i, j int) int { return i*w + j }
	}
	norm := 1 / float64(2*rad+1)
	for j := 0; j < m; j++ {
		sum := 0.0
		for i := -rad; i <= rad; i++ {
			if i >= 0 && i < n {
				sum += src[at(i, j)]
			}
		}
		for i := 0; i < n; i++ {
			dst[at(i, j)] = sum * norm
			if k := i + rad + 1; k < n {
				sum += src[at(k, j)]
			}
			if k := i - rad; k >= 0 {
				sum -= src[at(k, j)]
			}
		}
	}
}

// OpaqueBounds is the smallest rectangle holding every pixel that is not
// fully transparent.
func OpaqueBounds(img *image.RGBA) image.Rectangle {
	b := img.Rect
	x0, y0, x1, y1 := b.Max.X, b.Max.Y, b.Min.X, b.Min.Y
	for y := b.Min.Y; y < b.Max.Y; y++ {
		row := img.Pix[img.PixOffset(b.Min.X, y) : img.PixOffset(b.Min.X, y)+b.Dx()*4]
		for x := 0; x < b.Dx(); x++ {
			if row[x*4+3] != 0 {
				x0, x1 = min(x0, b.Min.X+x), max(x1, b.Min.X+x+1)
				y0, y1 = min(y0, y), max(y1, y+1)
			}
		}
	}
	return image.Rect(x0, y0, x1, y1)
}
