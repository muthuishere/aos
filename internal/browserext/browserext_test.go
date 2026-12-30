package browserext

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/muthuishere/aos/internal/appbridge"
)

func TestParseScript(t *testing.T) {
	for code, want := range map[string]Script{
		"document.title":                         {"document.title", ""},
		"document.title;":                        {"document.title ", ""},
		"document.title ;; // why; not":          {"document.title    // why  not", ""},
		"// first\n/* const */ document.title":   {"// first\n/* const */ document.title", ""},
		"const a = 1; return a":                  {"const a = 1; return a", "body"},
		"return 1":                               {"return 1", "body"},
		"returned":                               {"returned", ""},
		"a(); b()":                               {"a(); b()", "body"},
		"a()\nb()":                               {"a()\nb()", ""}, // the page decides
		"[1, 2].map(function (x) { f(); g(x) })": {"[1, 2].map(function (x) { f(); g(x) })", ""},
		"'a;b' + \"c;d\" + `e;f`":                {"'a;b' + \"c;d\" + `e;f`", ""},
		"'it\\'s; fine'":                         {"'it\\'s; fine'", ""},
		"`${a ? `x;${b};` : '}'};`":              {"`${a ? `x;${b};` : '}'};`", ""},
		"/[/;]/.test(x)":                         {"/[/;]/.test(x)", ""},
		"a / 2 / 3; b":                           {"a / 2 / 3; b", "body"},
		"x.split(/;/)[0]":                        {"x.split(/;/)[0]", ""},
		"":                                       {"", ""},
		"/* never closed":                        {"/* never closed", ""},
		"'never closed":                          {"'never closed", ""},
		"`never closed ${":                       {"`never closed ${", ""},
	} {
		if got := ParseScript(code); got != want {
			t.Errorf("%q\n got %q\nwant %q", code, got, want)
		}
	}
}

func FuzzParseScript(f *testing.F) {
	f.Add("a; `${b}` /x/ // c")
	f.Fuzz(func(t *testing.T, code string) {
		if got := ParseScript(code); len(got.Code) != len(code) {
			t.Errorf("%q became %q", code, got.Code)
		}
	})
}

func TestTheExtensionIsWhatTheServerExpects(t *testing.T) {
	var m struct {
		Key             string
		Permissions     []string
		HostPermissions []string `json:"host_permissions"`
		Accessible      any      `json:"web_accessible_resources"`
		Connectable     any      `json:"externally_connectable"`
	}
	if err := json.Unmarshal(extensionFiles()["manifest.json"], &m); err != nil {
		t.Fatal(err)
	}
	der, err := base64.StdEncoding.DecodeString(m.Key)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(der)
	var id strings.Builder
	for _, b := range sum[:16] {
		id.WriteByte('a' + b>>4)
		id.WriteByte('a' + b&15)
	}
	if id.String() != ExtensionID {
		t.Errorf("the key makes the id %s, not %s", id.String(), ExtensionID)
	}
	// Its token must not be readable by pages, and no page or other extension
	// may talk to it.
	if m.Accessible != nil || m.Connectable != nil {
		t.Error("the extension opens itself to pages")
	}
	want := []string{"tabs", "scripting", "userScripts", "webNavigation", "storage", "alarms"}
	if !reflect.DeepEqual(m.Permissions, want) {
		t.Errorf("permissions %q, want %q: a person has to be told about a new one", m.Permissions, want)
	}
}

func TestUnpack(t *testing.T) {
	state := t.TempDir()
	if Unpacked(state) {
		t.Fatal("unpacked already")
	}
	if err := Unpack(state); err != nil {
		t.Fatal(err)
	}
	if err := WriteConfig(state, 4711, "secret"); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(Dir(state), "background.js")
	os.WriteFile(script, []byte("old"), 0o600)
	if err := Unpack(state); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(script); !strings.Contains(string(data), "chrome.userScripts") {
		t.Error("an old file was kept")
	}
	if data, _ := os.ReadFile(filepath.Join(Dir(state), "config.json")); !strings.Contains(string(data), "4711") {
		t.Error("the address was lost")
	}
	if data, _ := os.ReadFile(filepath.Join(Dir(state), "manifest.json")); !strings.Contains(string(data), Build()) {
		t.Error("the manifest does not name its build")
	}
}

func TestRunning(t *testing.T) {
	home := t.TempDir()
	env := func(k string) string {
		return map[string]string{"HOME": home, "LOCALAPPDATA": filepath.Join(home, "local")}[k]
	}
	is := func(goos, browser string, want bool) {
		t.Helper()
		if got := Running(goos, env, appbridge.Instance{Labels: map[string]string{"browser": browser}}); got != want {
			t.Errorf("%s %s: %t", goos, browser, got)
		}
	}
	none := func(string) string { return "" }
	for _, goos := range []string{"darwin", "windows", "linux"} {
		is(goos, "chrome", false)
		is(goos, "unknown", true) // a browser in an unknown folder may be running
		if !Running(goos, none, appbridge.Instance{Labels: map[string]string{"browser": "chrome"}}) {
			t.Error("a folder that cannot be named says nothing", goos)
		}
	}
	put := func(dir string, lock func(dir string)) {
		os.MkdirAll(filepath.Join(home, dir), 0o755)
		lock(filepath.Join(home, dir))
	}
	put("local/Google/Chrome/User Data", func(dir string) { os.WriteFile(filepath.Join(dir, "lockfile"), nil, 0o600) })
	is("windows", "chrome", true)
	if runtime.GOOS == "windows" {
		return
	}
	put("Library/Application Support/Google/Chrome", func(dir string) {
		os.Symlink(fmt.Sprintf("my-host.local-%d", os.Getpid()), filepath.Join(dir, "SingletonLock"))
	})
	is("darwin", "chrome", true)
	ended := exec.Command("true")
	if err := ended.Run(); err != nil {
		t.Fatal(err)
	}
	put(".config/google-chrome", func(dir string) {
		os.Symlink(fmt.Sprintf("host-%d", ended.Process.Pid), filepath.Join(dir, "SingletonLock"))
	})
	is("linux", "chrome", false)
}

func TestRecipes(t *testing.T) {
	state := t.TempDir()
	os.MkdirAll(RecipeDir(state), 0o755)
	own := func(name, text string) { os.WriteFile(filepath.Join(RecipeDir(state), name), []byte(text), 0o600) }
	own("mine.js", "// aos:summary=Mine\n// aos:kind=listen\nemit(1)")
	own("links.js", "'not the shipped one'")
	own("notes.txt", "")
	for _, r := range Recipes(state) {
		if r.Summary == "(no summary)" {
			t.Errorf("%s has no summary", r.Name)
		}
		if r.Input != "" && !json.Valid([]byte(r.Input)) {
			t.Errorf("%s: the example input is not JSON: %s", r.Name, r.Input)
		}
		if r.Name == "notes" || r.Name == "notes.txt" || r.Name == "links" && r.Source != "builtin" {
			t.Errorf("%+v", r)
		}
	}
	if r, err := FindRecipe(state, "mine", "listen"); err != nil || r.Summary != "Mine" {
		t.Errorf("%+v %v", r, err)
	}
	if _, err := FindRecipe(state, "mine", "exec"); err == nil || !strings.Contains(err.Error(), "browser-ext listen") {
		t.Error(err)
	}
	if _, err := FindRecipe(state, "none", "exec"); err == nil || !strings.Contains(err.Error(), "links") {
		t.Error(err)
	}
}
