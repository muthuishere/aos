package engine

import (
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/muthuishere/aos/internal/engine/core"
)

func writeBlankPNG(t *testing.T, path string, w, h int) {
	t.Helper()
	img := image.NewGray(image.Rect(0, 0, w, h))
	for i := range img.Pix {
		img.Pix[i] = 255
	}
	img.SetGray(1, 1, color.Gray{0})
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
}

func writeOCRConfigFile(t *testing.T, json string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(core.OCRConfigPath()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(core.OCRConfigPath(), []byte(json), 0o644); err != nil {
		t.Fatal(err)
	}
}

// A command engine named in ocr.json is run over the file: this is the path
// every Linux machine takes, tested with a stand-in that prints tesseract's TSV.
func TestReadImageTextUsesTheConfiguredEngine(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in engine is a shell script")
	}
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	script := filepath.Join(dir, "fake-ocr")
	tsv := "5\t1\t1\t1\t1\t1\t40\t10\t60\t20\t90\tSecond\n" +
		"5\t1\t1\t1\t2\t1\t10\t60\t50\t20\t90\tlast\n"
	sh := "#!/bin/sh\n[ -f \"$1\" ] || exit 3\n[ \"$2\" = deu ] || exit 4\nprintf '" + strings.ReplaceAll(tsv, "\n", "\\n") + "'\n"
	if err := os.WriteFile(script, []byte(sh), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := "{\"engine\":{\"" + runtime.GOOS + "\":\"fake\"},\"lang\":\"deu\",\"engines\":{\"fake\":{\"bin\":\"" +
		script + "\",\"args\":[\"{image}\",\"{lang}\"],\"output\":\"tsv\"}}}"
	writeOCRConfigFile(t, cfg)
	img := filepath.Join(dir, "in.png")
	writeBlankPNG(t, img, 200, 100)

	got, rect, err := readImageTextWith(&mockAdapter{}, runtime.GOOS, img, 0)
	if err != nil {
		t.Fatal(err)
	}
	if rect.W != 200 || rect.H != 100 {
		t.Errorf("rect = %+v, want the image's 200x100", rect)
	}
	if got.Text != "Second\nlast" || got.Source != "ocr" {
		t.Errorf("text = %q source = %q", got.Text, got.Source)
	}

	// A missing engine program says how to install it.
	writeOCRConfigFile(t, strings.Replace(cfg, script, filepath.Join(dir, "does-not-exist"), 1))
	_, _, err = readImageTextWith(&mockAdapter{}, runtime.GOOS, img, 0)
	if err == nil || !strings.Contains(err.Error(), "aos ocr install") {
		t.Errorf("missing engine error = %v", err)
	}
}

// A built-in engine goes through the adapter; one that cannot read files is
// reported as not implemented, not silently empty.
func TestReadImageTextBuiltinNeedsAnImageRecognizer(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	img := filepath.Join(t.TempDir(), "in.png")
	writeBlankPNG(t, img, 20, 20)
	_, _, err := readImageTextWith(&mockAdapter{}, "darwin", img, 0)
	if err == nil || !strings.Contains(err.Error(), "not implemented") {
		t.Errorf("err = %v", err)
	}
}
