package groups

import (
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/muthuishere/aos/internal/cli"
	"github.com/muthuishere/aos/internal/engine/core"
	"github.com/muthuishere/aos/internal/sys"
	"github.com/muthuishere/aos/ocr"
)

func init() {
	register(func(r *cli.Registry) {
		r.Describe("ocr", "Read the text in an image file; choose, configure and install the OCR engine")
		r.Add(
			&cli.Command{
				Group:   "ocr",
				Summary: "Read the text in a PNG, JPEG or GIF file (or - for stdin): lines in reading order with boxes in image pixels",
				Args:    "<image|-> [--lang=en-US,de-DE] [--fast] [--json]",
				Examples: []string{
					"aos ocr receipt.png",
					"aos ocr shot.png --json",
					"aos capture screenshot --out=- | aos ocr -",
					"# Linux without WSL reads with tesseract: aos ocr install",
				},
				Run: runOCR,
			},
			&cli.Command{
				Group: "ocr", Name: "status",
				Summary: "Show the OCR engine this machine uses, whether it is installed, and what to do next",
				Args:    "[--json]",
				Examples: []string{
					"aos ocr status",
					"aos ocr status --json",
				},
				Run: runOCRStatus,
			},
			&cli.Command{
				Group: "ocr", Name: "install",
				Summary: "Install the OCR engine with the machine's package manager (one line, no arguments)",
				Args:    "[<engine>] [--use] [--dry-run]",
				Examples: []string{
					"aos ocr install              # the default engine for this OS (tesseract on Linux)",
					"aos ocr install tesseract --use   # also make it the default here",
					"aos ocr install --dry-run    # print the commands, change nothing",
					"# macOS and Windows have OCR built in: nothing to install",
				},
				Run: runOCRInstall,
			},
			&cli.Command{
				Group: "ocr", Name: "config",
				Summary: "Show or change the global OCR config (~/.config/aos/ocr.json)",
				Args:    "[path | init [--force] | set engine=<name> | set lang=<code> | set bin=<path>]",
				Examples: []string{
					"aos ocr config                       # path and the effective settings",
					"aos ocr config set engine=tesseract  # default engine on this OS",
					"aos ocr config set lang=deu          # tesseract language",
					"aos ocr config set bin=/opt/tesseract/bin/tesseract   # tesseract is installed somewhere off PATH",
					"aos ocr config init                  # write the full config to edit: add engines and install recipes",
				},
				Run: runOCRConfig,
			},
		)
	})
}

func runOCR(c *cli.Ctx, args []string) error {
	set, err := parseArgs(args, "lang")
	if err != nil {
		return err
	}
	if err := set.Reject("lang", "fast", "json"); err != nil {
		return err
	}
	if len(set.Rest) != 1 {
		return fmt.Errorf("`aos ocr` needs one image: a file, or - for stdin")
	}
	opts := ocr.Options{Fast: set.Has("fast")}
	for _, l := range strings.Split(set.String("lang", ""), ",") {
		if l = strings.TrimSpace(l); l != "" {
			opts.Languages = append(opts.Languages, l)
		}
	}
	var lines []ocr.Line
	if src := set.Rest[0]; src == "-" {
		img, _, derr := image.Decode(c.Stdin)
		if derr != nil {
			return fmt.Errorf("ocr: stdin is not a PNG, JPEG or GIF: %w", derr)
		}
		lines, err = recognizeStdin(img, opts, c.GOOS)
	} else {
		if _, serr := os.Stat(expandHome(src)); serr != nil {
			return serr
		}
		lines, err = recognizeFile(expandHome(src), opts, c.GOOS, ocr.RecognizeFile)
	}
	if err != nil {
		return err
	}
	if set.Has("json") {
		if lines == nil {
			lines = []ocr.Line{}
		}
		enc := json.NewEncoder(c.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(lines)
	}
	for _, l := range lines {
		c.Println(strings.TrimRight(l.Text, " "))
	}
	return nil
}

// recognizeFile reads an image with the OS engine (the ocr package: Vision,
// Windows.Media.Ocr, or Windows OCR through aos.exe inside WSL) or with the
// command engine in the OCR config (tesseract). A command engine the user
// chose for macOS or Windows is used directly. On Linux the OS engine goes
// first, so WSL keeps its Windows hop, and the command engine takes over only
// when the package says ErrUnsupported (Linux without WSL, or no usable
// aos.exe). pkg is ocr.RecognizeFile; tests pass a stand-in.
func recognizeFile(path string, opts ocr.Options, goos string, pkg func(string, ocr.Options) ([]ocr.Line, error)) ([]ocr.Line, error) {
	if goos != "linux" {
		if cfg, err := core.LoadOCRConfig(); err == nil {
			if _, eng, err := cfg.Resolve(goos); err == nil && !eng.Builtin {
				return commandLines(path, goos)
			}
		}
	}
	lines, err := pkg(path, opts)
	if err == nil || goos != "linux" || !errors.Is(err, ocr.ErrUnsupported) {
		return lines, err
	}
	lines, cerr := commandLines(path, goos)
	if errors.Is(cerr, core.ErrOCRNotInstalled) {
		return nil, fmt.Errorf("%w (the OS engine said: %v)", cerr, err)
	}
	return lines, cerr
}

// recognizeStdin is recognizeFile for a decoded image: the command engine
// reads files, so the image goes to a temporary PNG first.
func recognizeStdin(img image.Image, opts ocr.Options, goos string) ([]ocr.Line, error) {
	f, err := os.CreateTemp("", "aos-ocr-*.png")
	if err != nil {
		return nil, fmt.Errorf("ocr: %w", err)
	}
	defer os.Remove(f.Name())
	err = png.Encode(f, img)
	f.Close()
	if err != nil {
		return nil, fmt.Errorf("ocr: encode image: %w", err)
	}
	return recognizeFile(f.Name(), opts, goos, func(_ string, o ocr.Options) ([]ocr.Line, error) {
		return ocr.RecognizeImage(img, o)
	})
}

// commandLines runs the configured command engine over a file and returns
// its lines in the ocr package's shape: boxes in image pixels, reading order.
func commandLines(path, goos string) ([]ocr.Line, error) {
	items, handled, err := core.RecognizeFile(path, goos)
	if err != nil {
		return nil, err
	}
	if !handled {
		return nil, ocr.ErrUnsupported
	}
	lines := make([]ocr.Line, 0, len(items))
	for _, it := range items {
		l := ocr.Line{Text: it.Text, X: float64(it.Bounds.X), Y: float64(it.Bounds.Y), W: float64(it.Bounds.W), H: float64(it.Bounds.H)}
		for _, w := range it.Words {
			l.Words = append(l.Words, ocr.Word{Text: w.Text, X: float64(w.Bounds.X), Y: float64(w.Bounds.Y), W: float64(w.Bounds.W), H: float64(w.Bounds.H)})
		}
		lines = append(lines, l)
	}
	readingOrder(lines)
	return lines, nil
}

// readingOrder sorts lines top to bottom; lines whose vertical centres sit
// within half a line height of each other form a row, read left to right
// (the same rule as the ocr package).
func readingOrder(lines []ocr.Line) {
	sort.SliceStable(lines, func(i, j int) bool { return lines[i].Y < lines[j].Y })
	for start := 0; start < len(lines); {
		end := start + 1
		cy := lines[start].Y + lines[start].H/2
		for end < len(lines) {
			h := min(lines[start].H, lines[end].H)
			if d := lines[end].Y + lines[end].H/2 - cy; d > h/2 || d < -h/2 {
				break
			}
			end++
		}
		row := lines[start:end]
		sort.SliceStable(row, func(i, j int) bool { return row[i].X < row[j].X })
		start = end
	}
}

// ---- status ----------------------------------------------------------

type ocrEngineStatus struct {
	Name      string `json:"name"`
	Default   bool   `json:"default"`
	Builtin   bool   `json:"builtin"`
	Installed bool   `json:"installed"`
	Path      string `json:"path,omitempty"`
	Note      string `json:"note,omitempty"`
}

type ocrStatus struct {
	OS         string            `json:"os"`
	Engine     string            `json:"engine"`
	Installed  bool              `json:"installed"`
	Lang       string            `json:"lang"`
	ConfigPath string            `json:"configPath"`
	ConfigFile bool              `json:"configFile"`
	Engines    []ocrEngineStatus `json:"engines"`
	Next       string            `json:"next,omitempty"`
}

func ocrStatusFor(goos string) (ocrStatus, error) {
	cfg, err := core.LoadOCRConfig()
	if err != nil {
		return ocrStatus{}, err
	}
	st := ocrStatus{OS: goos, Lang: cfg.Lang, ConfigPath: core.OCRConfigPath()}
	_, statErr := os.Stat(st.ConfigPath)
	st.ConfigFile = statErr == nil
	name, def, resolveErr := cfg.Resolve(goos)
	st.Engine = name
	for _, n := range cfg.EngineNames(goos) {
		e := cfg.Engines[n]
		es := ocrEngineStatus{Name: n, Default: n == name, Builtin: e.Builtin, Installed: e.Installed(), Note: e.Note}
		if !e.Builtin {
			if p, err := exec.LookPath(e.Bin); err == nil {
				es.Path = p
			}
		}
		st.Engines = append(st.Engines, es)
	}
	switch {
	case resolveErr != nil:
		st.Next = "fix the engine in " + st.ConfigPath + ": aos ocr config set engine=<name>"
		return st, nil
	case def.Installed():
		st.Installed = true
	default:
		st.Next = "aos ocr install"
	}
	return st, nil
}

func runOCRStatus(c *cli.Ctx, args []string) error {
	asJSON, err := jsonOnly("ocr status", args)
	if err != nil {
		return err
	}
	st, err := ocrStatusFor(c.GOOS)
	if err != nil {
		return err
	}
	if asJSON {
		return writeJSON(c, st)
	}
	state := "installed"
	if !st.Installed {
		state = "NOT installed"
	}
	cfgNote := "built-in defaults (no file yet)"
	if st.ConfigFile {
		cfgNote = "read from " + st.ConfigPath
	}
	c.Printf("OCR on %s: %s, %s\n", st.OS, st.Engine, state)
	c.Printf("language:  %s\n", st.Lang)
	c.Printf("config:    %s; %s\n", st.ConfigPath, cfgNote)
	c.Println("engines for this OS:")
	for _, e := range st.Engines {
		mark := " "
		if e.Default {
			mark = "*"
		}
		how := "installed"
		switch {
		case e.Builtin:
			how = "built in"
		case !e.Installed:
			how = "not installed"
		}
		if e.Path != "" {
			how += " (" + e.Path + ")"
		}
		c.Printf("  %s %-10s %s\n", mark, e.Name, how)
	}
	if st.Next != "" {
		c.Printf("next:      %s\n", st.Next)
	} else {
		c.Println("ready:     aos ocr file <image> | aos ocr screen --region=x,y,w,h")
	}
	return nil
}

// ---- install ---------------------------------------------------------

var errNeedsRoot = errors.New("installing needs root and sudo is not available")

// planOCRInstall returns the commands that install an engine's packages
// with pm. Package managers that need root on Linux (apt, dnf, pacman) get
// sudo in front unless the process is already root; with neither it returns
// the plain commands and errNeedsRoot. apt refreshes its index first: a
// fresh machine has none and the install would fail.
func planOCRInstall(goos string, pm *packageManager, e core.OCREngine, root, hasSudo bool) ([][]string, error) {
	pkgs := e.Install[pm.Name]
	if len(pkgs) == 0 {
		var known []string
		for name := range e.Install {
			known = append(known, name)
		}
		return nil, fmt.Errorf("no install recipe for %s; add engines.<name>.install.%s to %s (recipes exist for: %s)",
			pm.Name, pm.Name, core.OCRConfigPath(), strings.Join(sorted(known), ", "))
	}
	var steps [][]string
	if pm.Name == "apt" {
		steps = append(steps, append([]string{pm.Bin}, pm.Refresh...))
	}
	install := append([]string{pm.Bin}, pm.Install...)
	if pm.Name == "pacman" || pm.Name == "yay" {
		install = append(install, "--needed") // do not reinstall what is there
	}
	steps = append(steps, append(install, pkgs...))
	if goos == "linux" && !root && (pm.Name == "apt" || pm.Name == "dnf" || pm.Name == "pacman") {
		if !hasSudo {
			return steps, errNeedsRoot
		}
		for i := range steps {
			steps[i] = append([]string{"sudo"}, steps[i]...)
		}
	}
	return steps, nil
}

func runOCRInstall(c *cli.Ctx, args []string) error {
	set, err := parseArgs(args)
	if err != nil {
		return err
	}
	if err := set.Reject("use", "dry-run"); err != nil {
		return err
	}
	if len(set.Rest) > 1 {
		return fmt.Errorf("`ocr install` takes at most one engine name")
	}
	cfg, err := core.LoadOCRConfig()
	if err != nil {
		return err
	}
	var name string
	var eng core.OCREngine
	if len(set.Rest) == 1 {
		name = set.Rest[0]
		if eng, err = cfg.EngineFor(name, c.GOOS); err != nil {
			return err
		}
	} else if name, eng, err = cfg.Resolve(c.GOOS); err != nil {
		return err
	}
	if eng.Builtin {
		c.Printf("%s is built into %s: nothing to install\n", name, c.GOOS)
		return useOCREngine(c, set, name)
	}
	if p, err := exec.LookPath(eng.Bin); err == nil {
		c.Printf("%s is already installed (%s)\n", name, p)
		return useOCREngine(c, set, name)
	}
	pm := detectPackageManager()
	if pm == nil {
		return &cli.ExitError{Code: 1, Message: fmt.Sprintf("no supported package manager found; install %q yourself and put it on PATH", eng.Bin)}
	}
	steps, err := planOCRInstall(c.GOOS, pm, eng, os.Geteuid() == 0, sys.Has("sudo"))
	dry := set.Has("dry-run")
	if err != nil && !(dry && errors.Is(err, errNeedsRoot)) {
		if errors.Is(err, errNeedsRoot) {
			c.Println("run these as root:")
			for _, s := range steps {
				c.Println("  " + strings.Join(s, " "))
			}
			return &cli.ExitError{Code: 1, Message: err.Error()}
		}
		return err
	}
	for _, s := range steps {
		c.Println("+ " + strings.Join(s, " "))
		if dry {
			continue
		}
		if err := passthroughExit(sys.Passthrough(s[0], s[1:]...)); err != nil {
			if pm.Name == "pacman" || pm.Name == "yay" {
				c.Println("if pacman says \"target not found\", its package database is out of date: run `aos pkg upgrade`, then `aos ocr install` again")
			}
			return err
		}
	}
	if dry {
		return nil
	}
	if _, err := exec.LookPath(eng.Bin); err != nil {
		return &cli.ExitError{Code: 1, Message: fmt.Sprintf("installed, but %q is not on PATH yet; open a new terminal and run `aos ocr status`", eng.Bin)}
	}
	c.Printf("%s installed\n", name)
	return useOCREngine(c, set, name)
}

// useOCREngine implements --use: make name the default engine on this OS.
func useOCREngine(c *cli.Ctx, set *argSet, name string) error {
	if !set.Has("use") || set.Has("dry-run") {
		return nil
	}
	return setOCRConfig(c, "engine", name)
}

// ---- config ----------------------------------------------------------

func runOCRConfig(c *cli.Ctx, args []string) error {
	set, err := parseArgs(args)
	if err != nil {
		return err
	}
	if err := set.Reject("force"); err != nil {
		return err
	}
	path := core.OCRConfigPath()
	sub := ""
	if len(set.Rest) > 0 {
		sub = set.Rest[0]
	}
	switch sub {
	case "":
		cfg, err := core.LoadOCRConfig()
		if err != nil {
			return err
		}
		c.Println("# " + path)
		if _, err := os.Stat(path); err != nil {
			c.Println("# no file yet: these are the built-in defaults; `aos ocr config init` writes them")
		}
		return writeJSON(c, cfg)
	case "path":
		c.Println(path)
		return nil
	case "init":
		if _, err := os.Stat(path); err == nil && !set.Has("force") {
			return fmt.Errorf("%s exists; edit it, or pass --force to overwrite it with the defaults", path)
		}
		cfg, err := core.LoadOCRConfig()
		if err != nil && set.Has("force") {
			cfg, err = core.OCRDefaults(), nil
		}
		if err != nil {
			return err
		}
		if err := writeOCRConfig(path, cfg); err != nil {
			return err
		}
		c.Println("wrote " + path)
		return nil
	case "set":
		if len(set.Rest) != 2 {
			return fmt.Errorf("usage: aos ocr config set engine=<name> | lang=<code> | bin=<path>")
		}
		key, value, ok := strings.Cut(set.Rest[1], "=")
		if !ok || value == "" {
			return fmt.Errorf("usage: aos ocr config set engine=<name> | lang=<code> | bin=<path>")
		}
		return setOCRConfig(c, key, value)
	}
	return fmt.Errorf("unknown `ocr config` argument %q: use path, init or set", sub)
}

// setOCRConfig changes one key of the user's file, leaving everything else
// in it as it was.
func setOCRConfig(c *cli.Ctx, key, value string) error {
	user, err := core.ReadOCRUserConfig()
	if err != nil {
		return err
	}
	switch key {
	case "engine":
		cfg := core.MergeOCRConfig(core.OCRDefaults(), user)
		if _, err := cfg.EngineFor(value, c.GOOS); err != nil {
			return err
		}
		if user.Engine == nil {
			user.Engine = map[string]string{}
		}
		user.Engine[c.GOOS] = value
	case "lang":
		user.Lang = value
	case "bin":
		// Point the default engine at an existing install in a custom place.
		cfg := core.MergeOCRConfig(core.OCRDefaults(), user)
		name, eng, err := cfg.Resolve(c.GOOS)
		if err != nil {
			return err
		}
		if eng.Builtin {
			return fmt.Errorf("the default engine %s is built into %s and has no program to point at; use `aos ocr config set engine=tesseract` first", name, c.GOOS)
		}
		if strings.ContainsAny(value, "/\\") {
			if st, err := os.Stat(value); err != nil || st.IsDir() {
				return fmt.Errorf("%s is not a file", value)
			}
		} else if _, err := exec.LookPath(value); err != nil {
			return fmt.Errorf("%q is not on PATH; give the full path", value)
		}
		eng.Bin = value
		if user.Engines == nil {
			user.Engines = map[string]core.OCREngine{}
		}
		user.Engines[name] = eng
		key = "bin (" + name + ")"
	default:
		return fmt.Errorf("unknown key %q: engine, lang and bin can be set; edit the file for the rest", key)
	}
	path := core.OCRConfigPath()
	if err := writeOCRConfig(path, user); err != nil {
		return err
	}
	c.Printf("%s = %s (%s)\n", key, value, path)
	return nil
}

func writeOCRConfig(path string, cfg core.OCRConfig) error {
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o644)
}

func sorted(s []string) []string {
	sort.Strings(s)
	return s
}
