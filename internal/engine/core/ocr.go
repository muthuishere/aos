package core

// OCR configuration and the generic "command" engine.
//
// The default engine per OS, the engines themselves and how to install
// them live in one JSON file, ~/.config/aos/ocr.json ($XDG_CONFIG_HOME
// moves the directory), layered over the built-in ocr_defaults.json. Only
// what the user's file names is overridden; a missing file is not an error.
//
// A "builtin" engine (Vision on macOS, Windows.Media.Ocr on Windows) is
// implemented by the platform adapter. Every other engine is a command:
// aos captures the area to a PNG, runs bin with args ({image} and {lang}
// filled in) and reads tesseract's TSV from its output.

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

//go:embed ocr_defaults.json
var ocrDefaults []byte

// OCREngine describes one OCR engine.
type OCREngine struct {
	// Builtin engines are implemented by the platform adapter.
	Builtin bool `json:"builtin,omitempty"`
	// OS limits the engine to these systems (darwin, windows, linux);
	// empty means it can run anywhere.
	OS []string `json:"os,omitempty"`
	// Bin is the executable, Args its arguments. {image} is the PNG to
	// read and {lang} the configured language.
	Bin  string   `json:"bin,omitempty"`
	Args []string `json:"args,omitempty"`
	// Output is the format the command prints. Only "tsv" (tesseract's
	// word table) is understood.
	Output string `json:"output,omitempty"`
	// Install maps a package manager name (see `aos pkg manager`) to the
	// packages that provide Bin.
	Install map[string][]string `json:"install,omitempty"`
	Note    string              `json:"note,omitempty"`
}

// OCRConfig is the shape of ocr.json and of the built-in defaults.
type OCRConfig struct {
	// Engine is the default engine per OS name.
	Engine  map[string]string    `json:"engine,omitempty"`
	Lang    string               `json:"lang,omitempty"`
	Engines map[string]OCREngine `json:"engines,omitempty"`
}

// ErrOCRNotInstalled is wrapped by the error a command engine returns when
// its program is not on PATH.
var ErrOCRNotInstalled = errors.New("OCR engine is not installed")

// OCRConfigPath is the user's ocr.json.
func OCRConfigPath() string {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "aos", "ocr.json")
}

// OCRDefaults returns the built-in configuration.
func OCRDefaults() OCRConfig {
	var c OCRConfig
	if err := json.Unmarshal(ocrDefaults, &c); err != nil {
		panic("ocr_defaults.json: " + err.Error())
	}
	return c
}

// ReadOCRUserConfig returns only what the user's file says; a missing
// file is an empty config.
func ReadOCRUserConfig() (OCRConfig, error) {
	var c OCRConfig
	b, err := os.ReadFile(OCRConfigPath())
	if os.IsNotExist(err) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return c, fmt.Errorf("ocr: %s is not valid JSON: %w", OCRConfigPath(), err)
	}
	return c, nil
}

// LoadOCRConfig is the effective configuration: the defaults with the
// user's file layered on top. An engine named in the user's file replaces
// the built-in engine of that name as a whole.
func LoadOCRConfig() (OCRConfig, error) {
	user, err := ReadOCRUserConfig()
	return MergeOCRConfig(OCRDefaults(), user), err
}

// MergeOCRConfig layers over onto base.
func MergeOCRConfig(base, over OCRConfig) OCRConfig {
	out := OCRConfig{Engine: map[string]string{}, Lang: base.Lang, Engines: map[string]OCREngine{}}
	for k, v := range base.Engine {
		out.Engine[k] = v
	}
	for k, v := range over.Engine {
		out.Engine[k] = v
	}
	if over.Lang != "" {
		out.Lang = over.Lang
	}
	for k, v := range base.Engines {
		out.Engines[k] = v
	}
	for k, v := range over.Engines {
		out.Engines[k] = v
	}
	return out
}

// EngineNames lists the engines that can run on goos, sorted.
func (c OCRConfig) EngineNames(goos string) []string {
	var names []string
	for name, e := range c.Engines {
		if e.runsOn(goos) {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

func (e OCREngine) runsOn(goos string) bool {
	if len(e.OS) == 0 {
		return !e.Builtin
	}
	for _, o := range e.OS {
		if o == goos {
			return true
		}
	}
	return false
}

// Engine looks a named engine up, checking it can run on goos.
func (c OCRConfig) EngineFor(name, goos string) (OCREngine, error) {
	e, ok := c.Engines[name]
	if !ok {
		return OCREngine{}, fmt.Errorf("ocr: no engine named %q; engines for %s: %s",
			name, goos, strings.Join(c.EngineNames(goos), ", "))
	}
	if !e.runsOn(goos) {
		return OCREngine{}, fmt.Errorf("ocr: engine %q does not run on %s; engines for %s: %s",
			name, goos, goos, strings.Join(c.EngineNames(goos), ", "))
	}
	if !e.Builtin && e.Bin == "" {
		return OCREngine{}, fmt.Errorf("ocr: engine %q has no bin in %s", name, OCRConfigPath())
	}
	return e, nil
}

// Resolve returns the default engine for goos.
func (c OCRConfig) Resolve(goos string) (string, OCREngine, error) {
	name := c.Engine[goos]
	if name == "" {
		return "", OCREngine{}, fmt.Errorf("ocr: no default engine for %s; set one with `aos ocr config set engine=<name>`", goos)
	}
	e, err := c.EngineFor(name, goos)
	return name, e, err
}

// Installed reports whether a command engine's program is on PATH.
func (e OCREngine) Installed() bool {
	if e.Builtin {
		return true
	}
	_, err := exec.LookPath(e.Bin)
	return err == nil
}

// RecognizeExternal runs the configured engine over capture(b) when it is
// a command engine. handled is false when the engine is a builtin one the
// caller's platform adapter implements itself.
func RecognizeExternal(b Rect, goos string, capture func(Rect, string) error) (items []TextItem, handled bool, err error) {
	cfg, err := LoadOCRConfig()
	if err != nil {
		return nil, true, err
	}
	name, eng, err := cfg.Resolve(goos)
	if err != nil {
		return nil, true, err
	}
	if eng.Builtin {
		return nil, false, nil
	}
	if !eng.Installed() {
		return nil, true, notInstalled(name, eng)
	}
	dir, err := os.MkdirTemp("", "aos-ocr-")
	if err != nil {
		return nil, true, err
	}
	defer os.RemoveAll(dir)
	img := filepath.Join(dir, "cap.png")
	if err := capture(b, img); err != nil {
		return nil, true, err
	}
	items, err = runOCRCommand(name, eng, cfg.Lang, img, b.X, b.Y)
	return items, true, err
}

// RecognizeFile runs the configured engine over an image file. handled is
// false for a builtin engine; the caller then asks its adapter.
func RecognizeFile(path, goos string) (items []TextItem, handled bool, err error) {
	cfg, err := LoadOCRConfig()
	if err != nil {
		return nil, true, err
	}
	name, eng, err := cfg.Resolve(goos)
	if err != nil {
		return nil, true, err
	}
	if eng.Builtin {
		return nil, false, nil
	}
	if !eng.Installed() {
		return nil, true, notInstalled(name, eng)
	}
	items, err = runOCRCommand(name, eng, cfg.Lang, path, 0, 0)
	return items, true, err
}

// ImageRecognizer is implemented by adapters whose builtin engine can
// read an image file (Vision, Windows.Media.Ocr).
type ImageRecognizer interface {
	RecognizeImage(path string) ([]TextItem, error)
}

func notInstalled(name string, e OCREngine) error {
	return fmt.Errorf("%w: %s needs %q on PATH; run `aos ocr install` (or `aos ocr status` to see what is set up)",
		ErrOCRNotInstalled, name, e.Bin)
}

func runOCRCommand(name string, e OCREngine, lang, image string, ox, oy int) ([]TextItem, error) {
	if e.Output != "" && e.Output != "tsv" {
		return nil, fmt.Errorf("ocr: engine %q prints %q; only \"tsv\" is supported", name, e.Output)
	}
	if lang == "" {
		lang = "eng"
	}
	args := make([]string, len(e.Args))
	hasImage := false
	for i, a := range e.Args {
		hasImage = hasImage || strings.Contains(a, "{image}")
		args[i] = strings.NewReplacer("{image}", image, "{lang}", lang).Replace(a)
	}
	if !hasImage {
		return nil, fmt.Errorf("ocr: engine %q has no {image} in its args in %s", name, OCRConfigPath())
	}
	var stdout, stderr bytes.Buffer
	cmd := exec.Command(e.Bin, args...)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("ocr: %s failed: %s", name, msg)
	}
	return ParseTesseractTSV(stdout.String(), ox, oy), nil
}

// ParseTesseractTSV groups tesseract's word rows into lines (one per
// block/paragraph/line number), each with its words, offset by (ox, oy)
// into global coordinates.
func ParseTesseractTSV(tsv string, ox, oy int) []TextItem {
	var lines []TextItem
	key := ""
	for _, row := range strings.Split(tsv, "\n") {
		f := strings.Split(strings.TrimRight(row, "\r"), "\t")
		if len(f) < 12 || f[0] != "5" {
			continue // level 5 = word
		}
		text := strings.TrimSpace(f[11])
		if text == "" {
			continue
		}
		var x, y, w, h int
		fmt.Sscanf(f[6]+" "+f[7]+" "+f[8]+" "+f[9], "%d %d %d %d", &x, &y, &w, &h)
		word := TextItem{Text: text, Role: "text", Source: "ocr", Bounds: Rect{X: ox + x, Y: oy + y, W: w, H: h}}
		k := f[2] + "/" + f[3] + "/" + f[4]
		if k != key || len(lines) == 0 {
			lines = append(lines, TextItem{Role: "text", Source: "ocr", Bounds: word.Bounds})
			key = k
		}
		l := &lines[len(lines)-1]
		if l.Text != "" {
			l.Text += " "
		}
		l.Text += text
		l.Words = append(l.Words, word)
		x0, y0 := min(l.Bounds.X, word.Bounds.X), min(l.Bounds.Y, word.Bounds.Y)
		x1 := max(l.Bounds.X+l.Bounds.W, word.Bounds.X+w)
		y1 := max(l.Bounds.Y+l.Bounds.H, word.Bounds.Y+h)
		l.Bounds = Rect{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
	}
	return lines
}
