package paint

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/font/sfnt"
)

// Every preset's sign text must be readable: AA (4.5:1) except the two
// hues no text colour reaches it on, which still clear 3:1 (AA large —
// sign text is 30pt+ heavy).
func TestPresetTextContrast(t *testing.T) {
	for _, p := range colorPresets {
		c, _ := ParseColor(p.name)
		ratio := ContrastRatio(c, c.Contrast())
		if ratio < 3 {
			t.Errorf("%s: text contrast %.2f < 3", p.name, ratio)
		}
	}
	r, _ := ParseColor("red")
	if got := ContrastRatio(r, r.Contrast()); got < 4.5 {
		t.Errorf("red (the default) text contrast %.2f < 4.5", got)
	}
}

// Runes the sign font lacks fall back to the embedded font instead of
// rendering as missing-glyph boxes.
func TestTextFallsBackForMissingGlyphs(t *testing.T) {
	primary, _ := opentype.Parse(goregular.TTF)
	st := LayoutText(primary, "a\U0001F600b", 40, 2000)
	runs := st.runs("a\U0001F600b")
	// The middle run comes from whichever font has the glyph: a system symbol
	// font where one is installed (DejaVu Sans on Linux covers this rune), else
	// the embedded fallback. Either way it must not be the sign font.
	if len(runs) != 3 || runs[1].face == st.face || runs[0].face != st.face || runs[2].face != st.face {
		t.Fatalf("runs = %d, want the sign font / another font / the sign font", len(runs))
	}
	if r := st.runs("plain text"); len(r) != 1 {
		t.Errorf("covered text should be one run, got %d", len(r))
	}
}

func TestHasGlyph(t *testing.T) {
	f, _ := opentype.Parse(goregular.TTF)
	if !HasGlyph(f, 'a') || !HasGlyph(f, ' ') {
		t.Error("Go Regular has a and space")
	}
	if HasGlyph(f, '\uFFFF') { // not a character, so no font has it
		t.Error("U+FFFF cannot be drawn")
	}
}

func TestLoadFontFile(t *testing.T) {
	dir := t.TempDir()
	t.Cleanup(func() { // before the directory goes
		for _, f := range openFonts {
			f.Close()
		}
		openFonts = nil
		clear(collections)
	})
	p := filepath.Join(dir, "regular.ttf")
	if err := os.WriteFile(p, goregular.TTF, 0o644); err != nil {
		t.Fatal(err)
	}
	if f, err := LoadFontFile(p, 0); err != nil || !HasGlyph(f, 'a') {
		t.Errorf("a single font: %v", err)
	}
	for _, i := range []int{-1, 1} {
		if _, err := LoadFontFile(p, i); err == nil || !strings.Contains(err.Error(), "index") {
			t.Errorf("index %d: got %v", i, err)
		}
	}
	p = filepath.Join(dir, "both.ttc")
	if err := os.WriteFile(p, collection(goregular.TTF, gobold.TTF), 0o644); err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"Go Regular", "Go Bold"} {
		f, err := LoadFontFile(p, i)
		if err != nil {
			t.Fatalf("font %d of a collection: %v", i, err)
		}
		if got, err := f.Name(nil, sfnt.NameIDFull); err != nil || got != want {
			t.Errorf("font %d of the collection = %q, %v; want %q", i, got, err, want)
		}
	}
	if _, err := LoadFontFile(p, 2); err == nil {
		t.Error("index 2 of 2 fonts should fail")
	}
}

// collection packs fonts into one .ttc file. The table offsets of a font
// count from the start of the file, so they move along with it.
func collection(fonts ...[]byte) []byte {
	be := binary.BigEndian
	out := append([]byte("ttcf"), 0, 1, 0, 0)
	out = be.AppendUint32(out, uint32(len(fonts)))
	at := len(out) + 4*len(fonts)
	for _, f := range fonts {
		out = be.AppendUint32(out, uint32(at))
		at += len(f)
	}
	for _, f := range fonts {
		start := len(out)
		out = append(out, f...)
		for i := range int(be.Uint16(f[4:])) {
			rec := out[start+12+16*i+8:]
			be.PutUint32(rec, be.Uint32(rec)+uint32(start))
		}
	}
	return out
}
