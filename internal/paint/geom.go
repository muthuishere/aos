// Package paint is aos's general drawing code: polygons, colours, fonts and
// text on an RGBA image. Pure Go without cgo, so the pixels are the same on
// every OS. `aos draw` and `aos show` both use it.
package paint

import "math"

// Vec is a point or a direction, y down.
type Vec struct{ X, Y float64 }

func (a Vec) Add(b Vec) Vec      { return Vec{a.X + b.X, a.Y + b.Y} }
func (a Vec) Sub(b Vec) Vec      { return Vec{a.X - b.X, a.Y - b.Y} }
func (a Vec) Mul(k float64) Vec  { return Vec{a.X * k, a.Y * k} }
func (a Vec) Dot(b Vec) float64  { return a.X*b.X + a.Y*b.Y }
func (a Vec) Length() float64    { return math.Hypot(a.X, a.Y) }
func (a Vec) Dist(b Vec) float64 { return b.Sub(a).Length() }
func (a Vec) Perp() Vec          { return Vec{-a.Y, a.X} }
func (a Vec) Norm() Vec {
	if l := a.Length(); l > 0 {
		return Vec{a.X / l, a.Y / l}
	}
	return Vec{}
}

// Rect is a rectangle: its top left corner and its size.
type Rect struct{ X, Y, W, H float64 }

func (r Rect) MinX() float64  { return r.X }
func (r Rect) MaxX() float64  { return r.X + r.W }
func (r Rect) MinY() float64  { return r.Y }
func (r Rect) MaxY() float64  { return r.Y + r.H }
func (r Rect) Center() Vec    { return Vec{r.X + r.W/2, r.Y + r.H/2} }
func (r Rect) Add(d Vec) Rect { return Rect{r.X + d.X, r.Y + d.Y, r.W, r.H} }
func (r Rect) Inset(dx, dy float64) Rect {
	return Rect{r.X + dx, r.Y + dy, r.W - 2*dx, r.H - 2*dy}
}
func (r Rect) Contains(o Rect) bool {
	return o.MinX() >= r.MinX() && o.MaxX() <= r.MaxX() && o.MinY() >= r.MinY() && o.MaxY() <= r.MaxY()
}

// Intersect is the part both have; false when there is none.
func (r Rect) Intersect(o Rect) (Rect, bool) {
	x0, y0 := math.Max(r.MinX(), o.MinX()), math.Max(r.MinY(), o.MinY())
	x1, y1 := math.Min(r.MaxX(), o.MaxX()), math.Min(r.MaxY(), o.MaxY())
	if x1 <= x0 || y1 <= y0 {
		return Rect{}, false
	}
	return Rect{x0, y0, x1 - x0, y1 - y0}, true
}

// Union is the smallest rectangle holding both.
func (r Rect) Union(o Rect) Rect {
	x0, y0 := math.Min(r.MinX(), o.MinX()), math.Min(r.MinY(), o.MinY())
	x1, y1 := math.Max(r.MaxX(), o.MaxX()), math.Max(r.MaxY(), o.MaxY())
	return Rect{x0, y0, x1 - x0, y1 - y0}
}

// ClampedInto is r moved so that it lies inside b.
func (r Rect) ClampedInto(b Rect) Rect {
	r.X = math.Min(math.Max(r.X, b.MinX()), b.MaxX()-r.W)
	r.Y = math.Min(math.Max(r.Y, b.MinY()), b.MaxY()-r.H)
	return r
}

// CubicPoints are n points on a cubic Bezier, without its start p0.
func CubicPoints(p0, p1, p2, p3 Vec, n int) []Vec {
	out := make([]Vec, 0, n)
	for i := 1; i <= n; i++ {
		t := float64(i) / float64(n)
		u := 1 - t
		out = append(out, p0.Mul(u*u*u).Add(p1.Mul(3*u*u*t)).Add(p2.Mul(3*u*t*t)).Add(p3.Mul(t*t*t)))
	}
	return out
}

// RoundRect is a rounded rectangle as a closed polygon.
func RoundRect(r Rect, rad float64) []Vec {
	rad = math.Max(0, math.Min(rad, math.Min(r.W, r.H)/2))
	if rad == 0 {
		return []Vec{{r.MinX(), r.MinY()}, {r.MaxX(), r.MinY()}, {r.MaxX(), r.MaxY()}, {r.MinX(), r.MaxY()}}
	}
	corners := []struct {
		c     Vec
		start float64
	}{
		{Vec{r.MaxX() - rad, r.MinY() + rad}, -math.Pi / 2},
		{Vec{r.MaxX() - rad, r.MaxY() - rad}, 0},
		{Vec{r.MinX() + rad, r.MaxY() - rad}, math.Pi / 2},
		{Vec{r.MinX() + rad, r.MinY() + rad}, math.Pi},
	}
	var out []Vec
	for _, k := range corners {
		for i := 0; i <= 12; i++ {
			a := k.start + float64(i)/12*math.Pi/2
			out = append(out, k.c.Add(Vec{rad * math.Cos(a), rad * math.Sin(a)}))
		}
	}
	return out
}

// Ellipse is an ellipse as a closed polygon; its last point is its first.
func Ellipse(c Vec, rx, ry float64) []Vec {
	out := make([]Vec, 0, 97)
	for i := 0; i <= 96; i++ {
		a := float64(i) / 96 * 2 * math.Pi
		out = append(out, c.Add(Vec{rx * math.Cos(a), ry * math.Sin(a)}))
	}
	return out
}

func clamp01(v float64) float64 { return math.Max(0, math.Min(1, v)) }
