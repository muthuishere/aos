package paint

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/font/sfnt"
)

// boldCandidates are heavy, rounded-ish system fonts that read well
// on a sign, tried in order when no font is configured; the embedded Go
// Bold is the last resort, so rendering never fails on a bare system.
func boldCandidates() []string {
	switch runtime.GOOS {
	case "darwin":
		return []string{"Arial Rounded Bold", "Arial Black", "Arial Bold"}
	case "windows":
		return []string{"seguibl", "ariblk", "segoeuib", "arialbd"}
	}
	return []string{"DejaVuSans-Bold"}
}

func regularCandidates() []string {
	switch runtime.GOOS {
	case "darwin":
		return []string{"Arial", "Helvetica"}
	case "windows":
		return []string{"segoeui", "arial"}
	}
	return []string{"DejaVuSans"}
}

var (
	fontMu      sync.Mutex
	fontCache   = map[string]*opentype.Font{}
	collections = map[string]*opentype.Collection{}
	openFonts   []*os.File // of collections; tests close them, or Windows cannot delete the files
)

func parseFontFile(path string) *opentype.Font {
	r, err := os.Open(path) // stays open: glyphs are read when they are needed, the file is not kept in memory
	if err != nil {
		return nil
	}
	if f, err := opentype.ParseReaderAt(r); err == nil {
		return f
	}
	if c, err := opentype.ParseCollectionReaderAt(r); err == nil && c.NumFonts() > 0 {
		f, _ := c.Font(0)
		return f
	}
	r.Close()
	return nil
}

var (
	fallbackOnce sync.Once
	fallbackFnt  *opentype.Font
)

var (
	symbolOnce sync.Once
	symbolFnts []*opentype.Font
)

// symbolFonts are the OS's symbol fonts, tried in order per rune.
func symbolFonts() []*opentype.Font {
	symbolOnce.Do(func() {
		var names []string
		switch runtime.GOOS {
		case "darwin":
			names = []string{"ZapfDingbats", "Apple Symbols", "Menlo"}
		case "windows":
			names = []string{"seguisym"}
		default:
			names = []string{"DejaVuSans"}
		}
		for _, n := range names {
			if p, err := FindFont(n); err == nil {
				if f := parseFontFile(p); f != nil {
					symbolFnts = append(symbolFnts, f)
				}
			}
		}
	})
	return symbolFnts
}

// fallbackFont is the embedded Go Bold.
func fallbackFont() *opentype.Font {
	fallbackOnce.Do(func() { fallbackFnt, _ = opentype.Parse(gobold.TTF) })
	return fallbackFnt
}

// fontDirs are the system font directories searched for a font name.
func fontDirs() []string {
	home, _ := os.UserHomeDir()
	switch runtime.GOOS {
	case "darwin":
		return []string{"/System/Library/Fonts", "/System/Library/Fonts/Supplemental", "/Library/Fonts", filepath.Join(home, "Library/Fonts")}
	case "windows":
		win := os.Getenv("WINDIR")
		if win == "" {
			win = `C:\Windows`
		}
		return []string{filepath.Join(win, "Fonts"), filepath.Join(os.Getenv("LOCALAPPDATA"), `Microsoft\Windows\Fonts`)}
	}
	return []string{"/usr/share/fonts", "/usr/local/share/fonts", filepath.Join(home, ".local/share/fonts")}
}

func normFontName(s string) string {
	s = strings.ToLower(strings.TrimSuffix(s, filepath.Ext(s)))
	return strings.NewReplacer(" ", "", "-", "", "_", "").Replace(s)
}

// FindFont maps a font path or name to a file: a path is used as-is; a name is matched against font file names (exact, then
// prefix) in the system font directories.
func FindFont(name string) (string, error) {
	if name == "" {
		return "", nil
	}
	if strings.ContainsAny(name, `/\`) || filepath.Ext(name) != "" {
		if _, err := os.Stat(name); err != nil {
			return "", fmt.Errorf("font file %s: %w", name, err)
		}
		return name, nil
	}
	want := normFontName(name)
	var prefix string
	for _, dir := range fontDirs() {
		_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			switch strings.ToLower(filepath.Ext(p)) {
			case ".ttf", ".otf", ".ttc":
			default:
				return nil
			}
			got := normFontName(d.Name())
			if got == want {
				prefix = p
				return filepath.SkipAll
			}
			if prefix == "" && strings.HasPrefix(got, want) {
				prefix = p
			}
			return nil
		})
		if prefix != "" && normFontName(filepath.Base(prefix)) == want {
			break
		}
	}
	if prefix == "" {
		return "", fmt.Errorf("font %q not found in %s — give a file path, or run `aos draw fonts` to list names", name, strings.Join(fontDirs(), ", "))
	}
	return prefix, nil
}

// ListFonts returns the font names (file names without extension) that
// FindFont and LoadFont take.
func ListFonts() []string {
	seen := map[string]bool{}
	var out []string
	for _, dir := range fontDirs() {
		_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			switch strings.ToLower(filepath.Ext(p)) {
			case ".ttf", ".otf", ".ttc":
				n := strings.TrimSuffix(d.Name(), filepath.Ext(d.Name()))
				if !seen[n] {
					seen[n] = true
					out = append(out, n)
				}
			}
			return nil
		})
	}
	return out
}

// LoadFont resolves name (path or system font name; "" = automatic, a
// regular or a bold one by weight) to a parsed font. An explicitly named
// font that cannot be loaded is an error, never silently replaced.
func LoadFont(name, weight string) (*opentype.Font, error) {
	key, candidates, last := name, boldCandidates(), gobold.TTF
	if name == "" && weight == "regular" {
		key, candidates, last = "\x00regular", regularCandidates(), goregular.TTF
	}
	fontMu.Lock()
	defer fontMu.Unlock()
	if f, ok := fontCache[key]; ok {
		return f, nil
	}
	var f *opentype.Font
	if name != "" {
		p, err := FindFont(name)
		if err != nil {
			return nil, err
		}
		if f = parseFontFile(p); f == nil {
			return nil, fmt.Errorf("%s is not a readable TrueType/OpenType font", p)
		}
	} else {
		for _, c := range candidates {
			if p, err := FindFont(c); err == nil {
				if f = parseFontFile(p); f != nil {
					break
				}
			}
		}
		if f == nil {
			f, _ = opentype.Parse(last)
		}
	}
	fontCache[key] = f
	return f, nil
}

// LoadFontFile loads one font of a file, for a caller that wants a certain
// face of a collection (.ttc). name is what FindFont takes; index counts
// from 0 and is 0 for a file with a single font.
func LoadFontFile(name string, index int) (*opentype.Font, error) {
	p, err := FindFont(name)
	if err != nil {
		return nil, err
	}
	fontMu.Lock()
	defer fontMu.Unlock()
	c := collections[p]
	if c == nil {
		r, err := os.Open(p) // stays open, as in parseFontFile
		if err != nil {
			return nil, err
		}
		if c, err = opentype.ParseCollectionReaderAt(r); err != nil { // takes a single font as well
			r.Close()
			return nil, fmt.Errorf("%s is not a readable TrueType/OpenType font: %w", p, err)
		}
		collections[p] = c
		openFonts = append(openFonts, r)
	}
	if index < 0 || index >= c.NumFonts() {
		return nil, fmt.Errorf("%s has %d font(s), there is no index %d", p, c.NumFonts(), index)
	}
	return c.Font(index)
}

// HasGlyph says whether text in f can show r, with a glyph of f or of the
// fonts LayoutText falls back to. When false, a missing-glyph box is drawn.
func HasGlyph(f *opentype.Font, r rune) bool {
	_, ok := glyphSource(f, r, &sfnt.Buffer{})
	return ok
}

// Where the glyph of a rune comes from: the font itself, the fallback font,
// or symbolFonts()[n-fromSymbols].
const (
	fromFont = iota
	fromFallback
	fromSymbols
)

// glyphSource finds the first font with a glyph for r. With none it is
// fromFallback and false.
func glyphSource(f *opentype.Font, r rune, buf *sfnt.Buffer) (int, bool) {
	has := func(f *opentype.Font) bool {
		idx, err := f.GlyphIndex(buf, r)
		return err == nil && idx != 0
	}
	if has(f) {
		return fromFont, true
	}
	if has(fallbackFont()) {
		return fromFallback, true
	}
	for i, sf := range symbolFonts() {
		if has(sf) {
			return fromSymbols + i, true
		}
	}
	return fromFallback, false
}
