package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseTesseractTSV(t *testing.T) {
	tsv := "level\tpage_num\tblock_num\tpar_num\tline_num\tword_num\tleft\ttop\twidth\theight\tconf\ttext\n" +
		"4\t1\t1\t1\t1\t0\t10\t20\t100\t15\t-1\t\n" +
		"5\t1\t1\t1\t1\t1\t10\t20\t40\t15\t95\tHello\n" +
		"5\t1\t1\t1\t1\t2\t60\t21\t50\t14\t95\tworld\n" +
		"5\t1\t1\t1\t2\t1\t10\t50\t30\t15\t90\tnext\n"
	got := ParseTesseractTSV(tsv, 100, 200)
	if len(got) != 2 || got[0].Text != "Hello world" || got[1].Text != "next" {
		t.Fatalf("lines = %+v", got)
	}
	if b := got[0].Bounds; b.X != 110 || b.Y != 220 || b.W != 100 || b.H != 15 {
		t.Fatalf("bounds = %+v", b)
	}
	if len(got[0].Words) != 2 {
		t.Fatalf("words = %d", len(got[0].Words))
	}
}

func TestOCRDefaultsPerOS(t *testing.T) {
	c := OCRDefaults()
	for goos, want := range map[string]string{"darwin": "vision", "windows": "windows", "linux": "tesseract"} {
		name, e, err := c.Resolve(goos)
		if err != nil || name != want {
			t.Errorf("%s: default = %q, %v; want %q", goos, name, err, want)
		}
		if goos != "linux" && !e.Builtin {
			t.Errorf("%s: %s should be built in", goos, name)
		}
	}
	// tesseract is installable by every manager aos can drive on Linux.
	for _, pm := range []string{"apt", "dnf", "pacman", "yay"} {
		if len(c.Engines["tesseract"].Install[pm]) == 0 {
			t.Errorf("tesseract has no install recipe for %s", pm)
		}
	}
}

func TestOCREngineChecksOS(t *testing.T) {
	c := OCRDefaults()
	if _, err := c.EngineFor("vision", "linux"); err == nil || !strings.Contains(err.Error(), "tesseract") {
		t.Errorf("vision on linux should fail and list tesseract, got %v", err)
	}
	if _, err := c.EngineFor("nope", "linux"); err == nil {
		t.Error("an unknown engine must be an error")
	}
	if got := c.EngineNames("darwin"); strings.Join(got, ",") != "tesseract,vision" {
		t.Errorf("darwin engines = %v", got)
	}
}

func TestOCRConfigMerge(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	if err := os.MkdirAll(filepath.Join(dir, "aos"), 0o755); err != nil {
		t.Fatal(err)
	}
	user := `{"engine":{"linux":"mine"},"lang":"deu","engines":{"mine":{"bin":"my-ocr","args":["{image}"],"output":"tsv"}}}`
	if err := os.WriteFile(OCRConfigPath(), []byte(user), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := LoadOCRConfig()
	if err != nil {
		t.Fatal(err)
	}
	if name, _, err := c.Resolve("linux"); err != nil || name != "mine" {
		t.Errorf("linux default = %q, %v", name, err)
	}
	if c.Engine["darwin"] != "vision" || c.Lang != "deu" {
		t.Errorf("defaults not kept: %+v", c)
	}
	if _, ok := c.Engines["tesseract"]; !ok {
		t.Error("built-in tesseract engine was dropped")
	}
	// A broken file is an error that names the file, not a silent default.
	if err := os.WriteFile(OCRConfigPath(), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOCRConfig(); err == nil || !strings.Contains(err.Error(), "ocr.json") {
		t.Errorf("bad json error = %v", err)
	}
}
