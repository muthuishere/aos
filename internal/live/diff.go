package live

import (
	"bytes"
	"image"
)

// Region is a changed rectangle in screen coordinates.
type Region struct {
	X int `json:"x"`
	Y int `json:"y"`
	W int `json:"w"`
	H int `json:"h"`
}

const (
	tileSize   = 32
	maxRegions = 24
)

// diffFrames compares two frames of the same size tile by tile and
// returns the changed area as rectangles (offset by ox, oy) and the
// fraction of tiles that changed. A nil or differently sized prev counts
// as a full change.
func diffFrames(prev, cur *image.RGBA, ox, oy int) ([]Region, float64) {
	w, h := cur.Rect.Dx(), cur.Rect.Dy()
	if prev == nil || prev.Rect.Dx() != w || prev.Rect.Dy() != h {
		return []Region{{X: ox, Y: oy, W: w, H: h}}, 1
	}
	cols, rows := (w+tileSize-1)/tileSize, (h+tileSize-1)/tileSize
	changed := make([]bool, cols*rows)
	n := 0
	for ty := 0; ty < rows; ty++ {
		y0, y1 := ty*tileSize, min((ty+1)*tileSize, h)
		for tx := 0; tx < cols; tx++ {
			x0, x1 := tx*tileSize*4, min((tx+1)*tileSize, w)*4
			for y := y0; y < y1; y++ {
				a := prev.Pix[y*prev.Stride+x0 : y*prev.Stride+x1]
				b := cur.Pix[y*cur.Stride+x0 : y*cur.Stride+x1]
				if !bytes.Equal(a, b) {
					changed[ty*cols+tx] = true
					n++
					break
				}
			}
		}
	}
	if n == 0 {
		return nil, 0
	}
	return mergeTiles(changed, cols, rows, w, h, ox, oy), float64(n) / float64(cols*rows)
}

// mergeTiles turns a grid of changed tiles into rectangles: runs along
// each row, then runs with the same columns stacked down. Too many
// rectangles collapse into their bounding box.
func mergeTiles(changed []bool, cols, rows, w, h, ox, oy int) []Region {
	type run struct{ c0, c1, r0, r1 int }
	var done, open []run
	for r := 0; r < rows; r++ {
		var cur []run
		for c := 0; c < cols; {
			if !changed[r*cols+c] {
				c++
				continue
			}
			c0 := c
			for c < cols && changed[r*cols+c] {
				c++
			}
			cur = append(cur, run{c0: c0, c1: c, r0: r, r1: r + 1})
		}
		var next []run
		for _, cr := range cur {
			merged := false
			for i, o := range open {
				if o.c0 == cr.c0 && o.c1 == cr.c1 && o.r1 == r {
					open[i].r1 = r + 1
					next = append(next, open[i])
					open[i].c0 = -1
					merged = true
					break
				}
			}
			if !merged {
				next = append(next, cr)
			}
		}
		for _, o := range open {
			if o.c0 >= 0 {
				done = append(done, o)
			}
		}
		open = next
	}
	done = append(done, open...)
	out := make([]Region, 0, len(done))
	for _, d := range done {
		x0, y0 := d.c0*tileSize, d.r0*tileSize
		x1, y1 := min(d.c1*tileSize, w), min(d.r1*tileSize, h)
		out = append(out, Region{X: ox + x0, Y: oy + y0, W: x1 - x0, H: y1 - y0})
	}
	if len(out) > maxRegions {
		b := out[0]
		for _, r := range out[1:] {
			b = union(b, r)
		}
		out = []Region{b}
	}
	return out
}

func union(a, b Region) Region {
	x0, y0 := min(a.X, b.X), min(a.Y, b.Y)
	x1, y1 := max(a.X+a.W, b.X+b.W), max(a.Y+a.H, b.Y+b.H)
	return Region{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
}
