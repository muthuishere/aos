package groups

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/muthuishere/aos/internal/cli"
	"github.com/muthuishere/aos/internal/engine/core"
	"github.com/muthuishere/aos/ocr"
)

func pmFor(name string) *packageManager {
	switch name {
	case "apt":
		return &packageManager{Name: "apt", Bin: "apt", Install: []string{"install", "-y"}, Refresh: []string{"update"}}
	case "dnf":
		return &packageManager{Name: "dnf", Bin: "dnf", Install: []string{"install", "-y"}}
	case "pacman":
		return &packageManager{Name: "pacman", Bin: "pacman", Install: []string{"-S", "--noconfirm"}}
	case "yay":
		return &packageManager{Name: "yay", Bin: "yay", Install: []string{"-S", "--noconfirm"}}
	}
	return &packageManager{Name: name, Bin: name, Install: []string{"install"}}
}

func join(steps [][]string) string {
	var out []string
	for _, s := range steps {
		out = append(out, strings.Join(s, " "))
	}
	return strings.Join(out, " && ")
}

func TestPlanOCRInstall(t *testing.T) {
	tess := core.OCRDefaults().Engines["tesseract"]
	cases := []struct {
		name, goos, pm string
		root, sudo     bool
		want           string
		wantErr        error
	}{
		{"apt as root refreshes first", "linux", "apt", true, false, "apt update && apt install -y tesseract-ocr", nil},
		{"apt as user uses sudo for both steps", "linux", "apt", false, true, "sudo apt update && sudo apt install -y tesseract-ocr", nil},
		{"dnf", "linux", "dnf", true, false, "dnf install -y tesseract", nil},
		{"pacman installs the language data too", "linux", "pacman", true, false, "pacman -S --noconfirm --needed tesseract tesseract-data-eng", nil},
		{"yay is never run as root or under sudo", "linux", "yay", false, true, "yay -S --noconfirm --needed tesseract tesseract-data-eng", nil},
		{"homebrew never needs sudo", "darwin", "homebrew", false, true, "homebrew install tesseract", nil},
		{"non-root without sudo returns the commands and says why", "linux", "apt", false, false, "apt update && apt install -y tesseract-ocr", errNeedsRoot},
	}
	for _, tc := range cases {
		steps, err := planOCRInstall(tc.goos, pmFor(tc.pm), tess, tc.root, tc.sudo)
		if !errors.Is(err, tc.wantErr) {
			t.Errorf("%s: err = %v, want %v", tc.name, err, tc.wantErr)
		}
		if got := join(steps); got != tc.want {
			t.Errorf("%s: commands = %q, want %q", tc.name, got, tc.want)
		}
	}
	if _, err := planOCRInstall("linux", pmFor("zypper"), tess, true, false); err == nil ||
		!strings.Contains(err.Error(), "install.zypper") {
		t.Errorf("a manager with no recipe should say where to add one, got %v", err)
	}
}

func ocrCtx(goos string) (*cli.Ctx, *bytes.Buffer) {
	var out bytes.Buffer
	return &cli.Ctx{
		Registry: cli.NewRegistry(),
		Stdin:    io.NopCloser(strings.NewReader("")),
		Stdout:   &out,
		Stderr:   &out,
		Env:      os.Getenv,
		GOOS:     goos,
		Version:  "test",
	}, &out
}

func TestOCRConfigSetAndShow(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	c, out := ocrCtx("linux")

	if err := runOCRConfig(c, []string{"set", "engine=vision"}); err == nil {
		t.Fatal("vision does not run on linux; set must refuse it")
	}
	if _, err := os.Stat(core.OCRConfigPath()); err == nil {
		t.Fatal("a refused set must not create the file")
	}
	if err := runOCRConfig(c, []string{"set", "lang=deu"}); err != nil {
		t.Fatal(err)
	}
	if err := runOCRConfig(c, []string{"set", "engine=tesseract"}); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(core.OCRConfigPath())
	// The file holds only what was set, so new defaults still reach the user.
	if strings.Contains(string(raw), "engines") || !strings.Contains(string(raw), "deu") {
		t.Errorf("user file = %s", raw)
	}
	out.Reset()
	if err := runOCRConfig(c, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "\"lang\": \"deu\"") || !strings.Contains(out.String(), "tesseract") {
		t.Errorf("effective config = %s", out.String())
	}
	if err := runOCRConfig(c, []string{"set", "colour=red"}); err == nil {
		t.Error("an unknown key must be refused")
	}
	if err := runOCRConfig(c, []string{"init"}); err == nil {
		t.Error("init must not overwrite an existing file without --force")
	}
	if err := runOCRConfig(c, []string{"init", "--force"}); err != nil {
		t.Fatal(err)
	}
	full, _ := os.ReadFile(core.OCRConfigPath())
	if !strings.Contains(string(full), "install") || !strings.Contains(string(full), "deu") {
		t.Errorf("init --force should write the full effective config, got %s", full)
	}
}

func TestOCRConfigSetBinPointsAtAnExistingInstall(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	bin := filepath.Join(t.TempDir(), "my-tesseract")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	c, _ := ocrCtx("linux")
	if err := runOCRConfig(c, []string{"set", "bin=" + filepath.Join(t.TempDir(), "missing")}); err == nil {
		t.Fatal("a path that is not a file must be refused")
	}
	if err := runOCRConfig(c, []string{"set", "bin=" + bin}); err != nil {
		t.Fatal(err)
	}
	cfg, err := core.LoadOCRConfig()
	if err != nil {
		t.Fatal(err)
	}
	_, eng, err := cfg.Resolve("linux")
	if err != nil || eng.Bin != bin {
		t.Fatalf("bin = %q, %v", eng.Bin, err)
	}
	// The rest of the engine (args, install recipes) came along.
	if len(eng.Args) == 0 || len(eng.Install["apt"]) == 0 || !eng.Installed() {
		t.Errorf("engine lost its definition: %+v", eng)
	}
	// A built-in default engine has no program to point at.
	dc, _ := ocrCtx("darwin")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := runOCRConfig(dc, []string{"set", "bin=" + bin}); err == nil || !strings.Contains(err.Error(), "engine=tesseract") {
		t.Errorf("bin on a built-in engine: %v", err)
	}
}

func TestOCRStatusNamesTheNextStep(t *testing.T) {
	cfgDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgDir)
	// An engine whose program cannot exist: status must say what to run.
	if err := os.MkdirAll(filepath.Join(cfgDir, "aos"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := "{\"engine\":{\"linux\":\"ghost\"},\"engines\":{\"ghost\":{\"bin\":\"aos-test-no-such-ocr\",\"args\":[\"{image}\"]}}}"
	if err := os.WriteFile(core.OCRConfigPath(), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := ocrStatusFor("linux")
	if err != nil {
		t.Fatal(err)
	}
	if st.Engine != "ghost" || st.Installed || st.Next != "aos ocr install" {
		t.Errorf("status = %+v", st)
	}
	if !st.ConfigFile {
		t.Error("ConfigFile should be true when the file exists")
	}
}

// writeFakeEngine configures a command engine that prints tesseract TSV, so the
// Linux path (the OS engine says unsupported, the command engine reads) runs
// anywhere with a shell.
func writeFakeEngine(t *testing.T, goos string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in engine is a shell script")
	}
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	script := filepath.Join(dir, "fake-ocr")
	tsv := "5\t1\t1\t1\t2\t1\t10\t60\t50\t20\t90\tlast\n" +
		"5\t1\t1\t1\t1\t1\t10\t10\t90\t20\t90\tHello\n" +
		"5\t1\t1\t1\t1\t2\t110\t10\t30\t20\t90\tworld\n"
	sh := "#!/bin/sh\n[ -f \"$1\" ] || exit 3\nprintf '" + strings.ReplaceAll(tsv, "\n", "\\n") + "'\n"
	if err := os.WriteFile(script, []byte(sh), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := fmt.Sprintf(`{"engine":{%q:"fake"},"engines":{"fake":{"bin":%q,"args":["{image}"],"output":"tsv"}}}`, goos, script)
	if err := os.MkdirAll(filepath.Dir(core.OCRConfigPath()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(core.OCRConfigPath(), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	img := filepath.Join(dir, "in.png")
	if err := os.WriteFile(img, []byte("not read by the stand-in"), 0o644); err != nil {
		t.Fatal(err)
	}
	return img
}

func unsupported(string, ocr.Options) ([]ocr.Line, error) { return nil, ocr.ErrUnsupported }

func TestLinuxFallsBackToTheCommandEngineWhenTheOSEngineIsUnsupported(t *testing.T) {
	img := writeFakeEngine(t, "linux")
	lines, err := recognizeFile(img, ocr.Options{}, "linux", unsupported)
	if err != nil {
		t.Fatal(err)
	}
	// Reading order: the row at y=10 left to right (the TSV groups it as one line),
	// then the row at y=60. Boxes are image pixels.
	if len(lines) != 2 || lines[0].Text != "Hello world" || lines[1].Text != "last" {
		t.Fatalf("lines = %+v", lines)
	}
	if lines[0].X != 10 || lines[0].Y != 10 || lines[0].W != 130 || len(lines[0].Words) != 2 {
		t.Errorf("first line box/words = %+v", lines[0])
	}
}

func TestLinuxKeepsTheOSEngineWhenItWorks(t *testing.T) {
	img := writeFakeEngine(t, "linux")
	want := []ocr.Line{{Text: "from the OS engine"}}
	got, err := recognizeFile(img, ocr.Options{}, "linux", func(string, ocr.Options) ([]ocr.Line, error) { return want, nil })
	if err != nil || len(got) != 1 || got[0].Text != "from the OS engine" {
		t.Fatalf("got %+v, %v (WSL's Windows engine must win over tesseract)", got, err)
	}
	// Any other error is the OS engine's to report: no silent second opinion.
	boom := errors.New("bad image")
	if _, err := recognizeFile(img, ocr.Options{}, "linux", func(string, ocr.Options) ([]ocr.Line, error) { return nil, boom }); !errors.Is(err, boom) {
		t.Errorf("err = %v", err)
	}
}

func TestMissingEngineErrorKeepsBothReasons(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	cfgDir := filepath.Dir(core.OCRConfigPath())
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := "{\"engine\":{\"linux\":\"ghost\"},\"engines\":{\"ghost\":{\"bin\":\"aos-test-no-such-ocr\",\"args\":[\"{image}\"]}}}"
	if err := os.WriteFile(core.OCRConfigPath(), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := recognizeFile("x.png", ocr.Options{}, "linux", unsupported)
	if err == nil || !errors.Is(err, core.ErrOCRNotInstalled) ||
		!strings.Contains(err.Error(), "aos ocr install") || !strings.Contains(err.Error(), "OS engine said") {
		t.Errorf("err = %v", err)
	}
}

func TestChosenCommandEngineIsUsedDirectlyOnMacAndWindows(t *testing.T) {
	img := writeFakeEngine(t, "darwin")
	called := false
	lines, err := recognizeFile(img, ocr.Options{}, "darwin", func(string, ocr.Options) ([]ocr.Line, error) {
		called = true
		return nil, nil
	})
	if err != nil || called || len(lines) != 2 {
		t.Fatalf("lines = %+v err = %v (OS engine called: %v)", lines, err, called)
	}
	// With the default (built-in) engine the OS engine is used.
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	called = false
	if _, err := recognizeFile(img, ocr.Options{}, "darwin", func(string, ocr.Options) ([]ocr.Line, error) {
		called = true
		return nil, nil
	}); err != nil || !called {
		t.Errorf("default darwin engine must be the OS engine: called=%v err=%v", called, err)
	}
}
