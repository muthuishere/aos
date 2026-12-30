package show

import (
	"math"
	"strings"
	"testing"
)

var desk = screen{W: 1440, H: 860, Scale: 2}

func has(v view, id string) bool {
	for _, b := range v.Buttons {
		if b.ID == id {
			return true
		}
	}
	return false
}

func TestHiddenCharactersAreWrittenOut(t *testing.T) {
	f := loadFonts().mono
	for in, want := range map[string]string{
		"ls  -l\n":          "ls  -l\n",
		"a\r\nb":            "a\nb",
		"safe\rrm":          `safe\u{D}rm`,
		"a\u202Eb":          `a\u{202E}b`,
		"a\u200Bb\u00A0c":   `a\u{200B}b\u{A0}c`,
		"a\u3164b\x1b[2K":   `a\u{3164}b\u{1B}[2K`,
		"e\u0301":           `e\u{301}`,
		"a\xffb":            `a\u{FFFD}b`,
		"\U000E0041":        `\u{E0041}`,
		"naïve → grün, жук": "naïve → grün, жук",
	} {
		if got := visible(in, f); got != want {
			t.Errorf("%q: %q, not %q", in, got, want)
		}
	}
}

// Every character of the code is in the rows, in order, and no row is wider than the box.
func TestCodeRowsLoseNothing(t *testing.T) {
	f := loadFonts().mono
	cw := width(f, "0", codeSize)
	for _, s := range []string{
		"a  b\n\n   c ", strings.Repeat("x", 500), strings.Repeat("word and   more ", 40),
		strings.Repeat(" ", 300) + "rm -rf /", "漢字 " + strings.Repeat("ab ", 100),
	} {
		var b strings.Builder
		for i, r := range codeRows(f, s, cw, 200) {
			if i > 0 && !r.more {
				b.WriteByte('\n')
			}
			for _, g := range r.cells {
				b.WriteRune(g.r)
			}
			if n := len(r.cells); n > 0 && r.cells[n-1].x+cw > 200.1 {
				t.Errorf("a row is %.0f wide", r.cells[n-1].x+cw)
			}
		}
		if want := visible(s, f); b.String() != want {
			t.Errorf("%q became %q", want, b.String())
		}
	}
}

func TestNeedsAll(t *testing.T) {
	n := ask
	v, err := layoutNotice(n, desk)
	if err != nil || !has(v, "yes") || v.Buttons[1].Arm != needsAllArm || v.Buttons[0].Arm != 0 {
		t.Fatalf("%v %+v", err, v.Buttons)
	}
	for name, change := range map[string]func(*Notice){
		"code":        func(n *Notice) { n.Code = strings.Repeat("ls\n", 200) },
		"one word":    func(n *Notice) { n.Code = strings.Repeat("x", 20000) },
		"blank lines": func(n *Notice) { n.Code = "ls" + strings.Repeat("\n", 100) + "rm -rf /" },
		"text":        func(n *Notice) { n.Text = strings.Repeat("words and words ", 400) },
		"title":       func(n *Notice) { n.Title = strings.Repeat("words and words ", 400) },
	} {
		n := ask
		change(&n)
		v, err := layoutNotice(n, desk)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if has(v, "yes") || !has(v, "no") || !strings.Contains(v.Label, "not offered") {
			t.Errorf("%s: cut, and still offered", name)
		}
		if h := v.H - margin.top - margin.bottom; h > cardMaxH {
			t.Errorf("%s: %.0f high", name, h)
		}
	}
	// The same text needs less room than a small screen has, or the button goes there too.
	n.Code = strings.Repeat("ls\n", 15)
	if v, _ := layoutNotice(n, desk); !has(v, "yes") {
		t.Error("16 lines are not too many")
	}
	if v, _ := layoutNotice(n, screen{W: 800, H: 300, Scale: 1}); has(v, "yes") {
		t.Error("offered on a screen that cannot show it")
	}
}

func TestLayout(t *testing.T) {
	n := Notice{Title: strings.Repeat("W", 100), Text: "x", Badge: "AB", Buttons: []Button{
		{ID: "a", Text: strings.Repeat("W", 30)}, {ID: "b", Text: "B"}, {ID: "c", Text: strings.Repeat("W", 20)}, {ID: "d", Text: "D"}}}
	for _, k := range []float64{1, 1.25, 2} {
		v, err := layoutNotice(n, screen{W: 1000, H: 800, Scale: k})
		if err != nil {
			t.Fatal(err)
		}
		img := v.Draw(k, 1, -1)
		if img.Rect.Dx() != int(math.Ceil(v.W*k)) || img.Rect.Dy() != int(math.Ceil(v.H*k)) {
			t.Errorf("%v for %v by %v at %v", img.Rect, v.W, v.H, k)
		}
		for i, b := range v.Buttons {
			if b.At.X-b.W/2 < margin.side || b.At.X+b.W/2 > v.W-margin.side || b.At.Y+b.H/2 > v.H-margin.bottom {
				t.Errorf("button %d is outside the card: %+v", i, b)
			}
			for _, o := range v.Buttons[:i] {
				if math.Abs(o.At.X-b.At.X) < (o.W+b.W)/2 && math.Abs(o.At.Y-b.At.Y) < (o.H+b.H)/2 {
					t.Errorf("buttons lie on each other: %+v %+v", o, b)
				}
			}
		}
		// The picture ends clear: nothing of the shadow is cut off.
		for x := range img.Rect.Dx() {
			if a := img.RGBAAt(x, 0).A + img.RGBAAt(x, img.Rect.Dy()-1).A; a > 4 {
				t.Fatalf("the shadow is cut at %d: %d", x, a)
			}
		}
	}
}

// The card is placed, not its shadow.
func TestOrigin(t *testing.T) {
	v := view{Outline: []point{{40, 30}, {440, 30}, {440, 230}, {40, 230}}}
	for position, want := range map[string]point{
		"top-left": {-24, -14}, "top-right": {544, -14}, "bottom-left": {-24, 554}, "bottom-right": {544, 554}, "center": {260, 270},
	} {
		v.Position = position
		if got := v.origin(screen{W: 1000, H: 800}); got != want {
			t.Errorf("%s: %v, want %v", position, got, want)
		}
	}
}
