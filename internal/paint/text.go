package paint

import (
	"image"
	"math"
	"strings"

	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
)

// Text is a text laid out at one font size. Every length is in pixels.
type Text struct {
	face     font.Face
	fallback font.Face      // embedded Go Bold, for runes the font lacks
	symbols  []font.Face    // system symbol fonts, for runes Go Bold lacks too (✓ ✗ ★)
	font     *opentype.Font // for glyph-coverage checks
	Lines    []string
	Widths   []float64
	LineH    float64
	Ascent   float64
	W, H     float64 // of the whole block
}

// LayoutText breaks text into lines of at most maxWPx, at spaces and at \n.
// Runs of spaces become one; a word wider than maxWPx stays whole.
func LayoutText(fnt *opentype.Font, text string, sizePx, maxWPx float64) Text {
	opts := &opentype.FaceOptions{Size: sizePx, DPI: 72, Hinting: font.HintingNone}
	face, _ := opentype.NewFace(fnt, opts)
	fb, _ := opentype.NewFace(fallbackFont(), opts)
	st0 := Text{face: face, fallback: fb, font: fnt}
	for _, sf := range symbolFonts() {
		f, _ := opentype.NewFace(sf, opts)
		st0.symbols = append(st0.symbols, f)
	}
	measure := func(s string) float64 {
		w := 0.0
		for _, r := range st0.runs(s) {
			w += float64(font.MeasureString(r.face, r.text)) / 64
		}
		return w
	}
	var lines []string
	for _, para := range strings.Split(text, "\n") {
		words := strings.Fields(para)
		cur := ""
		for _, w := range words {
			try := w
			if cur != "" {
				try = cur + " " + w
			}
			if cur != "" && measure(try) > maxWPx {
				lines = append(lines, cur)
				cur = w
			} else {
				cur = try
			}
		}
		lines = append(lines, cur)
	}
	met := face.Metrics()
	st := st0
	st.Lines, st.LineH, st.Ascent = lines, float64(met.Height)/64, float64(met.Ascent)/64
	glyphH := float64(met.Ascent+met.Descent) / 64
	for _, l := range lines {
		wd := measure(l)
		st.Widths = append(st.Widths, wd)
		st.W = math.Max(st.W, wd)
	}
	// Block height: every line's advance except the last, which only
	// needs its glyphs (no trailing line gap), so text centres optically.
	st.H = st.LineH*float64(len(lines)-1) + glyphH
	return st
}

type textRun struct {
	text string
	face font.Face
}

// runs splits s into maximal runs drawable by one face: the text's font
// where it has the glyph, the fallback where it does not (e.g. '·' or
// '→' in Arial Rounded Bold), so a text rarely shows a missing-glyph box.
func (st Text) runs(s string) []textRun {
	var out []textRun
	var buf sfnt.Buffer
	for _, r := range s {
		f := st.face
		if r != ' ' {
			switch n, _ := glyphSource(st.font, r, &buf); n {
			case fromFont:
			case fromFallback:
				f = st.fallback
			default:
				f = st.symbols[n-fromSymbols]
			}
		}
		if n := len(out); n > 0 && out[n-1].face == f {
			out[n-1].text += string(r)
		} else {
			out = append(out, textRun{string(r), f})
		}
	}
	return out
}

// Text draws st's lines inside box, centred both ways.
func (cv *Canvas) Text(st Text, box Rect, c Color) {
	d := &font.Drawer{Dst: cv.Img, Src: image.NewUniform(rgba(c)), Face: st.face}
	top := box.Y*cv.Px + (box.H*cv.Px-st.H)/2
	for i, l := range st.Lines {
		x := box.X*cv.Px + (box.W*cv.Px-st.Widths[i])/2
		y := top + float64(i)*st.LineH + st.Ascent
		d.Dot = fixed.Point26_6{X: fixed.Int26_6(x * 64), Y: fixed.Int26_6(y * 64)}
		for _, r := range st.runs(l) {
			d.Face = r.face
			d.DrawString(r.text)
		}
	}
}

// TextAligned draws st's lines inside box, each aligned left / center /
// right, the block centred vertically.
func (cv *Canvas) TextAligned(st Text, box Rect, align string, c Color) {
	d := &font.Drawer{Dst: cv.Img, Src: image.NewUniform(rgba(c)), Face: st.face}
	top := box.Y*cv.Px + (box.H*cv.Px-st.H)/2
	for i, l := range st.Lines {
		x := box.X * cv.Px
		switch align {
		case "center":
			x += (box.W*cv.Px - st.Widths[i]) / 2
		case "right":
			x += box.W*cv.Px - st.Widths[i]
		}
		y := top + float64(i)*st.LineH + st.Ascent
		d.Dot = fixed.Point26_6{X: fixed.Int26_6(x * 64), Y: fixed.Int26_6(y * 64)}
		for _, r := range st.runs(l) {
			d.Face = r.face
			d.DrawString(r.text)
		}
	}
}
