package show

import (
	"fmt"
	"image"
	"image/draw"
	"math"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"golang.org/x/image/font/opentype"

	"github.com/muthuishere/aos/internal/paint"
)

// The card, in points.
const (
	cardMinW   = 380
	cardMaxW   = 600
	cardMaxH   = 640
	cardRadius = 20
	cardPad    = 18
	cardGap    = 14

	titleSize = 15
	textSize  = 13.5
	noteSize  = 12.5
	codeSize  = 13
	codeLine  = 20
	codePadX  = 14
	codePadY  = 10
	codeRound = 10
	badgeSide = 34

	pillH    = 34
	pillPad  = 16
	pillGap  = 8
	pillSize = 13.5
)

// margin is the room around the card for its shadow.
var margin = struct{ side, top, bottom float64 }{42, 34, 52}

const needsAllArm = time.Second

type theme struct {
	card, edge, text, muted, code, pill, warn, strong, onStrong paint.Color
	edgeAlpha, shadow                                           float64
}

func rgb(s string) paint.Color {
	c, err := paint.ParseColor(s)
	if err != nil {
		panic(err)
	}
	return c
}

func themeOf(dark bool) theme {
	if dark {
		return theme{card: rgb("242428"), edge: rgb("56565e"), edgeAlpha: 1, text: rgb("f5f5f7"), muted: rgb("a6a6ae"), code: rgb("151518"),
			pill: rgb("3b3b42"), warn: rgb("ff9a85"), strong: rgb("f5f5f7"), onStrong: rgb("17171a"), shadow: 0.5}
	}
	return theme{card: rgb("ffffff"), edge: rgb("000000"), edgeAlpha: 0.07, text: rgb("17171a"), muted: rgb("66666e"), code: rgb("f3f3f5"),
		pill: rgb("ececef"), warn: rgb("b8301a"), strong: rgb("17171a"), onStrong: rgb("ffffff"), shadow: 0.3}
}

type fonts struct{ regular, medium, bold, mono *opentype.Font }

// loadFonts takes the fonts of the system. A missing one is replaced: a notice has to come up.
var loadFonts = sync.OnceValue(func() fonts {
	pick := func(weight string, names ...any) *opentype.Font { // name, index, name, index ...
		for i := 0; i < len(names); i += 2 {
			if f, err := paint.LoadFontFile(names[i].(string), names[i+1].(int)); err == nil {
				return f
			}
		}
		f, _ := paint.LoadFont("", weight)
		return f
	}
	switch runtime.GOOS {
	case "darwin":
		return fonts{
			regular: pick("regular", "HelveticaNeue", 0),
			medium:  pick("bold", "HelveticaNeue", 10, "Arial Bold", 0),
			bold:    pick("bold", "HelveticaNeue", 1, "Arial Bold", 0),
			mono:    pick("regular", "Menlo", 0, "Courier New", 0),
		}
	case "windows":
		return fonts{
			regular: pick("regular", "segoeui", 0),
			medium:  pick("bold", "seguisb", 0, "segoeuib", 0),
			bold:    pick("bold", "segoeuib", 0),
			mono:    pick("regular", "consola", 0, "cour", 0),
		}
	}
	return fonts{pick("regular"), pick("bold"), pick("bold"), pick("regular", "DejaVuSansMono", 0)}
})

// visible writes out every character that would not be seen, or not as what it is: control characters,
// marks that turn the text direction, joiners, odd spaces, and what no font here can draw.
func visible(s string, f *opentype.Font) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '\n' || r == ' ':
			b.WriteRune(r)
		case r == '\t':
			b.WriteString("    ")
		case r == unicode.ReplacementChar || !unicode.IsGraphic(r) || unicode.In(r, unicode.Z, unicode.M, unicode.Cf) || blank(r) || !paint.HasGlyph(f, r):
			fmt.Fprintf(&b, "\\u{%X}", r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// blank are letters and symbols that look like a space.
func blank(r rune) bool {
	return r == 0x115F || r == 0x1160 || r == 0x3164 || r == 0xFFA0 || r == 0x2800
}

func width(f *opentype.Font, s string, size float64) float64 {
	// At 16 times the size, for a width that does not depend on the screen.
	return paint.LayoutText(f, s, size*16, math.Inf(1)).W / 16
}

// wrap breaks s at spaces, and inside a word that is wider than maxW.
func wrap(f *opentype.Font, s string, size, maxW float64) []string {
	var out []string
	for _, para := range strings.Split(visible(s, f), "\n") {
		cur := ""
		for _, w := range strings.Fields(para) {
			if try := strings.TrimSpace(cur + " " + w); width(f, try, size) <= maxW {
				cur = try
				continue
			}
			if cur != "" {
				out = append(out, cur)
			}
			cur = ""
			for _, r := range w {
				if cur != "" && width(f, cur+string(r), size) > maxW {
					out = append(out, cur)
					cur = ""
				}
				cur += string(r)
			}
		}
		out = append(out, cur)
	}
	return out
}

type cell struct {
	r rune
	x float64
}

type codeRow struct {
	cells []cell
	more  bool // goes on from the row above
}

// codeRows keeps every space and line break of s and breaks rows that are wider than maxW.
func codeRows(f *opentype.Font, s string, cw, maxW float64) []codeRow {
	var out []codeRow
	wide := map[rune]float64{' ': cw}
	for _, line := range strings.Split(visible(s, f), "\n") {
		row, x := codeRow{}, 0.0
		for _, r := range line {
			w, ok := wide[r]
			if !ok {
				w = max(cw, width(f, string(r), codeSize))
				wide[r] = w
			}
			if x+w > maxW+0.01 && len(row.cells) > 0 {
				// After the last space, when there is one.
				cut := len(row.cells)
				for i := cut - 1; i > 0; i-- {
					if row.cells[i-1].r == ' ' {
						cut = i
						break
					}
				}
				next := codeRow{more: true}
				x = 0
				for _, g := range row.cells[cut:] {
					next.cells = append(next.cells, cell{g.r, x})
					x += wide[g.r]
				}
				row.cells = row.cells[:cut]
				out = append(out, row)
				row = next
			}
			row.cells = append(row.cells, cell{r, x})
			x += w
		}
		out = append(out, row)
	}
	return out
}

func (r codeRow) width(cw float64) float64 {
	if len(r.cells) == 0 {
		return 0
	}
	return r.cells[len(r.cells)-1].x + cw
}

// textLine is one line of proportional text.
type textLine struct {
	s     string
	font  *opentype.Font
	size  float64
	color paint.Color
	x, y  float64 // y is the top of a line of height h
	w, h  float64
	align string
}

type card struct {
	th     theme
	f      fonts
	rect   paint.Rect
	lines  []textLine
	badge  string
	code   []codeRow
	box    paint.Rect // of the code; W 0 for none
	cw     float64
	pills  []drawnPill
	w, h   float64
	mu     sync.Mutex
	base   *image.RGBA // everything but the pills
	baseAt float64
}

type drawnPill struct {
	rect     paint.Rect
	text     string
	fill, fg paint.Color
}

// layoutNotice makes the card. It grows with the text up to a limit; past that the text is cut, says so,
// and the NeedsAll button is left out.
func layoutNotice(n Notice, s screen) (view, error) {
	c := &card{th: themeOf(s.Dark), f: loadFonts(), badge: n.Badge}
	c.cw = width(c.f.mono, "0", codeSize)
	maxW := min(cardMaxW, s.W-2*screenEdge)
	maxH := min(cardMaxH, s.H-2*screenEdge)
	if maxW < 280 || maxH < 200 {
		return view{}, fmt.Errorf("the screen is too small for a notice (%.0f by %.0f points)", s.W, s.H)
	}

	// As wide as the longest line of code wants.
	w := min(cardMinW, maxW)
	if n.Code != "" {
		for _, r := range codeRows(c.f.mono, n.Code, c.cw, math.Inf(1)) {
			w = max(w, math.Ceil(r.width(c.cw))+2*codePadX+2*cardPad)
		}
		w = min(w, maxW)
	}
	in := w - 2*cardPad
	head := in
	if c.badge != "" {
		head -= badgeSide + 12
	}
	const titleH, textH, noteH = 20.0, 18.0, 17.0
	title := wrap(c.f.bold, n.Title, titleSize, head)
	var text []string
	if n.Text != "" {
		text = wrap(c.f.regular, n.Text, textSize, head)
	}
	if n.Code != "" {
		c.code = codeRows(c.f.mono, n.Code, c.cw, in-2*codePadX)
	}

	buttons := n.Buttons
	height := func(note []string) float64 {
		hd := float64(len(title))*titleH + float64(len(text))*textH
		if len(text) > 0 {
			hd += 2
		}
		if c.badge != "" {
			hd = max(hd, badgeSide)
		}
		h := cardPad + hd + cardPad
		if len(c.code) > 0 {
			h += cardGap + 2*codePadY + float64(len(c.code))*codeLine
		}
		if len(note) > 0 {
			h += cardGap - 4 + float64(len(note))*noteH
		}
		if rows := c.placePills(buttons, w, 0, n); rows > 0 {
			h += cardGap + float64(rows)*pillH + float64(rows-1)*pillGap
		}
		return h
	}
	var note []string
	if height(nil) > maxH {
		say := "The text is too long to show whole."
		if n.NeedsAll != "" {
			i := slices.IndexFunc(n.Buttons, func(b Button) bool { return b.ID == n.NeedsAll })
			say = fmt.Sprintf("Too long to show whole, so “%s” is not offered.", n.Buttons[i].Text)
			buttons = slices.Delete(slices.Clone(n.Buttons), i, i+1)
		}
		note = wrap(c.f.medium, say, noteSize, in)
		for height(note) > maxH && len(c.code) > 1 {
			c.code = c.code[:len(c.code)-1]
		}
		for height(note) > maxH && len(text) > 0 {
			text = text[:len(text)-1]
		}
		for height(note) > maxH && len(title) > 1 {
			title = title[:len(title)-1]
		}
	}
	h := height(note)
	c.w, c.h = w+2*margin.side, h+margin.top+margin.bottom
	c.rect = paint.Rect{X: margin.side, Y: margin.top, W: w, H: h}

	x, y := c.rect.X+cardPad, c.rect.Y+cardPad
	hx, hy := x, y
	hd := float64(len(title))*titleH + float64(len(text))*textH
	if len(text) > 0 {
		hd += 2
	}
	if c.badge != "" {
		hx += badgeSide + 12
		hy += max(0, (badgeSide-hd)/2)
		hd = max(hd, badgeSide)
	}
	put := func(f *opentype.Font, ls []string, size, lh float64, col paint.Color, x, y float64) {
		for i, s := range ls {
			c.lines = append(c.lines, textLine{s: s, font: f, size: size, color: col, x: x, y: y + float64(i)*lh, w: in, h: lh, align: "left"})
		}
	}
	put(c.f.bold, title, titleSize, titleH, c.th.text, hx, hy)
	put(c.f.regular, text, textSize, textH, c.th.muted, hx, hy+float64(len(title))*titleH+2)
	y += hd
	if len(c.code) > 0 {
		y += cardGap
		c.box = paint.Rect{X: x, Y: y, W: in, H: 2*codePadY + float64(len(c.code))*codeLine}
		y += c.box.H
	}
	if len(note) > 0 {
		y += cardGap - 4
		put(c.f.medium, note, noteSize, noteH, c.th.warn, x, y)
		y += float64(len(note)) * noteH
	}
	c.placePills(buttons, w, y+cardGap, n)

	v := view{W: c.w, H: c.h, Position: n.Position, Timeout: n.Timeout, Draw: c.draw}
	for _, p := range paint.RoundRect(c.rect, cardRadius) {
		v.Outline = append(v.Outline, point{p.X, p.Y})
	}
	for i, p := range c.pills {
		b := viewButton{ID: buttons[i].ID, Label: buttons[i].Text, At: point(p.rect.Center()), W: p.rect.W, H: p.rect.H}
		if b.ID == n.NeedsAll {
			b.Arm = needsAllArm
		}
		v.Buttons = append(v.Buttons, b)
	}
	label := []string{n.Title}
	for _, s := range []string{n.Text, n.Code, strings.Join(note, " ")} {
		if s != "" {
			label = append(label, visible(s, c.f.mono))
		}
	}
	v.Label = strings.Join(label, "\n")
	return v, nil
}

// placePills puts the buttons right-aligned in as many rows as they need, from y down, and returns the rows.
func (c *card) placePills(buttons []Button, w, y float64, n Notice) int {
	c.pills = nil
	in := w - 2*cardPad
	var rows [][]drawnPill
	used := 0.0
	for _, b := range buttons {
		s := visible(b.Text, c.f.medium)
		p := drawnPill{text: s, fill: c.th.pill, fg: c.th.text}
		if b.Warn {
			p.fg = c.th.warn
		}
		if b.ID == n.Default {
			p.fill, p.fg = c.th.strong, c.th.onStrong
			if b.Warn {
				p.fill, p.fg = c.th.warn, c.th.card
			}
		}
		p.rect.W, p.rect.H = min(in, math.Ceil(width(c.f.medium, s, pillSize))+2*pillPad), pillH
		if len(rows) == 0 || used+pillGap+p.rect.W > in {
			rows, used = append(rows, nil), -pillGap
		}
		rows[len(rows)-1] = append(rows[len(rows)-1], p)
		used += pillGap + p.rect.W
	}
	for i, row := range rows {
		x := c.rect.X + w - cardPad
		for _, p := range row {
			x -= p.rect.W
		}
		x -= pillGap * float64(len(row)-1)
		for _, p := range row {
			p.rect.X, p.rect.Y = x, y+float64(i)*(pillH+pillGap)
			c.pills = append(c.pills, p)
			x += p.rect.W + pillGap
		}
	}
	return len(rows)
}

func mix(a, b paint.Color, t float64) paint.Color {
	return paint.Color{R: a.R + (b.R-a.R)*t, G: a.G + (b.G-a.G)*t, B: a.B + (b.B-a.B)*t}
}

// snap moves a rectangle to whole pixels, so that its straight edges are sharp.
func snap(r paint.Rect, k float64) paint.Rect {
	x0, y0 := math.Round(r.X*k)/k, math.Round(r.Y*k)/k
	return paint.Rect{X: x0, Y: y0, W: math.Round(r.MaxX()*k)/k - x0, H: math.Round(r.MaxY()*k)/k - y0}
}

func (c *card) draw(k float64, hot, down int) *image.RGBA {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.base == nil || c.baseAt != k {
		c.base, c.baseAt = c.drawBase(k), k
	}
	cv := paint.NewCanvas(c.base.Rect.Dx(), c.base.Rect.Dy(), k)
	draw.Draw(cv.Img, cv.Img.Rect, c.base, image.Point{}, draw.Src)
	for i, p := range c.pills {
		fill := p.fill
		switch i {
		case down:
			fill = mix(fill, p.fg, 0.24)
		case hot:
			fill = mix(fill, p.fg, 0.12)
		}
		r := snap(p.rect, k)
		cv.Fill(paint.RoundRect(r, r.H/2), fill)
		t := paint.LayoutText(c.f.medium, p.text, pillSize*k, math.Inf(1))
		cv.Text(t, r, p.fg)
	}
	return cv.Img
}

func (c *card) drawBase(k float64) *image.RGBA {
	w, h := int(math.Ceil(c.w*k)), int(math.Ceil(c.h*k))
	cv, art := paint.NewCanvas(w, h, k), paint.NewCanvas(w, h, k)
	r := snap(c.rect, k)
	line := max(1, math.Round(k*0.75)) / k // a hairline of whole pixels
	body := paint.RoundRect(r, cardRadius)
	art.Fill(body, c.th.card)
	cv.Shadow(art, 26, 9, c.th.shadow)
	cv.Shadow(art, 4, 1, c.th.shadow*0.4)
	cv.FillAlpha(paint.RoundRect(paint.Rect{X: r.X - line, Y: r.Y - line, W: r.W + 2*line, H: r.H + 2*line}, cardRadius+line), c.th.edge, c.th.edgeAlpha)
	cv.Fill(body, c.th.card)

	if c.badge != "" {
		b := snap(paint.Rect{X: c.rect.X + cardPad, Y: c.rect.Y + cardPad, W: badgeSide, H: badgeSide}, k)
		cv.Fill(paint.RoundRect(b, 10), rgb("5654e8"))
		size := 17.0
		if len([]rune(c.badge)) > 1 {
			size = 14
		}
		cv.Text(paint.LayoutText(c.f.bold, visible(c.badge, c.f.bold), size*k, math.Inf(1)), b, rgb("ffffff"))
	}
	for _, l := range c.lines {
		cv.TextAligned(paint.LayoutText(l.font, l.s, l.size*k, math.Inf(1)), paint.Rect{X: l.x, Y: l.y, W: l.w, H: l.h}, l.align, l.color)
	}
	if len(c.code) == 0 {
		return cv.Img
	}
	box := snap(c.box, k)
	cv.Fill(paint.RoundRect(box, codeRound), c.th.code)
	glyphs := map[rune]paint.Text{}
	for i, row := range c.code {
		y := c.box.Y + codePadY + float64(i)*codeLine
		if row.more { // a small hook: this is not a new line of the text
			x := c.box.X + 5
			cv.Stroke([]paint.Vec{{X: x, Y: y + 5}, {X: x, Y: y + 10}, {X: x + 4, Y: y + 10}}, 1.2, c.th.muted)
		}
		for _, g := range row.cells {
			if g.r == ' ' {
				continue
			}
			t, ok := glyphs[g.r]
			if !ok {
				t = paint.LayoutText(c.f.mono, string(g.r), codeSize*k, math.Inf(1))
				glyphs[g.r] = t
			}
			cv.TextAligned(t, paint.Rect{X: c.box.X + codePadX + g.x, Y: y, W: c.cw, H: codeLine}, "left", c.th.text)
		}
	}
	return cv.Img
}
