package groups

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const scenarios = "../skill/assets/aos/assets/scenarios"

// scenario runs one of the skill's programs against stand-in commands.
func scenario(t *testing.T, name, input string, s *stubs) map[string]any {
	t.Helper()
	src, err := os.ReadFile(filepath.Join(scenarios, name))
	if err != nil {
		t.Fatal(err)
	}
	r := newCodeEngine(newStubbedCtx(t, s)).Run(context.Background(), "const input = "+input+";\n"+string(src), name)
	if !r.OK {
		t.Fatalf("%s: %s %v", name, r.Error, r.Diagnostics)
	}
	b, _ := json.Marshal(map[string]any{"value": r.Value})
	var v map[string]any
	json.Unmarshal(b, &v)
	return v
}

func (s *stubs) ran(route string) bool {
	for _, c := range s.calls {
		if strings.HasPrefix(c, route+" ") {
			return true
		}
	}
	return false
}

func TestScenarioApproveRunsOnlyOnAllow(t *testing.T) {
	const input = `{"command": ["rm", "x"]}`
	for answer, runs := range map[string]bool{`{"answer":"yes"}`: true, `{"answer":"no"}`: false, "": false} {
		s := &stubs{out: map[string]string{"show notice": answer, "exec capture": `{"exit":0,"stdout":"","stderr":""}`},
			fail: map[string]bool{"show notice": answer == ""}}
		v := scenario(t, "approve-and-run.js", input, s)["value"].(map[string]any)
		if s.ran("exec capture") != runs || v["allowed"] != runs {
			t.Errorf("answer %q: ran %v, value %v", answer, s.calls, v)
		}
		s.has(t, "--needs-all=yes")
		s.has(t, "--button=no=Block --button=yes=Allow once")
	}
}

func TestScenarioFillFormSubmitsOnlyWhenAsked(t *testing.T) {
	s := &stubs{}
	scenario(t, "fill-form.js", `{"app": "Contacts", "fields": {"Name": "Jane"}}`, s)
	s.has(t, "mouse click --app=Contacts --find=Name")
	s.has(t, "key type Jane --app=Contacts --verify")
	if len(s.calls) != 2 {
		t.Errorf("%v", s.calls)
	}
	scenario(t, "fill-form.js", `{"app": "Contacts", "fields": {}, "submit": "Save"}`, s)
	s.has(t, "--find=Save")
}

func TestScenarioRecordDemoAlwaysStops(t *testing.T) {
	s := &stubs{fail: map[string]bool{"mouse click": true}}
	v := scenario(t, "record-demo.js", `{"app": "Calculator", "monitor": 2, "out": "/tmp/d.mp4", "steps": [{"say": "seven", "click": "7"}]}`, s)
	if !s.ran("capture video stop") || v["value"].(map[string]any)["failed"] == nil {
		t.Errorf("%v %v", s.calls, v)
	}
	s.has(t, "--monitor=2")
}

func TestScenariosRun(t *testing.T) {
	tabs := `[{"id":1,"title":"A","url":"https://git.example/","instance":"aa","profile":"Work"},{"id":1,"title":"B","url":"https://git.example/","instance":"bb","profile":"Home"},{"id":2,"title":"C","url":"https://other.example/","instance":"bb"}]`
	for name, c := range map[string]struct {
		input string
		want  []string
	}{
		"tell-when-done.js":       {`{"command": ["npm", "test"], "name": "Tests", "speak": true}`, []string{"exec capture -- npm test", "notify Tests failed", "say Tests failed"}},
		"guided-tour.js":          {`{"app": "Calculator", "steps": [{"find": "7", "say": "digits"}]}`, []string{"draw bubble digits --app=Calculator", "draw stop"}},
		"call-setup.js":           {`{"left": "Chrome", "right": "Notes", "save": "/tmp/b.json"}`, []string{"window save /tmp/b.json", "window move Chrome --monitor=1 --zone=1A", "audio volume 40"}},
		"machine-health.js":       {`{"top": 3}`, []string{"battery status", "process list --sort=mem --top=3"}},
		"browser-all-profiles.js": {`{"tab": "git.example", "script": "1"}`, []string{"--instance=aa", "--instance=bb"}},
		"browser-scrape.js":       {`{"urls": ["https://a.example"], "script": "1", "waitFor": "main"}`, []string{"browser-ext open https://a.example", "--recipe=wait-for", "window.close"}},
	} {
		s := &stubs{out: map[string]string{
			"exec capture": `{"exit":1,"stdout":"","stderr":"boom","duration_ms":10}`, "browser-ext tabs": tabs,
			"browser-ext open": `{"id":5}`, "browser-ext exec": `{"ok":true,"value":1}`,
		}}
		scenario(t, name, c.input, s)
		for _, w := range c.want {
			s.has(t, w)
		}
	}
}

// Every program is in the index, and passes the check an agent would run.
func TestScenariosAreListedAndValid(t *testing.T) {
	index, err := os.ReadFile(filepath.Join(scenarios, "index.md"))
	if err != nil {
		t.Fatal(err)
	}
	files, _ := filepath.Glob(filepath.Join(scenarios, "*.js"))
	if len(files) < 9 {
		t.Errorf("only %d programs", len(files))
	}
	for _, f := range files {
		if !strings.Contains(string(index), "("+filepath.Base(f)+")") {
			t.Errorf("%s is not in index.md", filepath.Base(f))
		}
		c := newStubbedCtx(t, &stubs{})
		if err := runCode(c, []string{"check", f}); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
}

func TestCodeRunHelp(t *testing.T) {
	c, _ := registeredCtx("darwin", nil)
	var out strings.Builder
	c.Stdout = &out
	if err := runCode(c, []string{"run", "--help"}); err != nil || !strings.Contains(out.String(), "--input") {
		t.Errorf("%v %q", err, out.String())
	}
}

// The command lines in the index are run as they are, so every command and flag
// in them exists.
func TestScenarioCommandsExist(t *testing.T) {
	index, err := os.ReadFile(filepath.Join(scenarios, "index.md"))
	if err != nil {
		t.Fatal(err)
	}
	c, _ := registeredCtx("darwin", nil)
	usage := map[string]string{}
	for _, cmd := range c.Registry.Commands() {
		usage[cmd.Route()] = cmd.Args
	}
	flag := regexp.MustCompile(` --[a-z-]+`)
	n := 0
	for _, m := range regexp.MustCompile("aos ([a-z][^`&\n]*)").FindAllStringSubmatch(string(index), -1) {
		words := strings.Fields(m[1])
		route := words[0]
		args, ok := usage[route]
		if len(words) > 1 {
			if a, two := usage[route+" "+words[1]]; two {
				route, args, ok = route+" "+words[1], a, true
			}
		}
		if route == "code" { // its flags belong to the engine; the programs are checked above
			continue
		}
		if !ok {
			if route == "extension," || route == "extension" { // "the aos extension"
				continue
			}
			t.Errorf("no such command: %s", m[0])
			continue
		}
		n++
		for _, f := range flag.FindAllString(m[1], -1) {
			if !strings.Contains(args, strings.TrimSpace(f)) {
				t.Errorf("%s has no %s: %s", route, f, args)
			}
		}
	}
	if n < 20 {
		t.Errorf("only %d commands checked", n)
	}
}
