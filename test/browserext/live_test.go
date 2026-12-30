//go:build !windows

// Package browserext tests `aos browser-ext` with a real browser.
//
//	AOS_BROWSER_EXT_TEST="/Applications/Google Chrome.app/Contents/MacOS/Google Chrome" go test ./test/browserext/ -v
//
// It builds aos and starts the browser headless with throwaway data folders,
// and opens only pages of its own server. Without the variable it is skipped.
package browserext

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func testBrowser(t *testing.T) string {
	exe := os.Getenv("AOS_BROWSER_EXT_TEST")
	if exe == "" {
		t.Skip("AOS_BROWSER_EXT_TEST is not set to a browser program")
	}
	return exe
}

var buildAOS = sync.OnceValues(func() (string, error) {
	// A machine without Go (a container, say) brings its own.
	if exe := os.Getenv("AOS_BROWSER_EXT_PROGRAM"); exe != "" {
		return filepath.Abs(exe)
	}
	dir, err := os.MkdirTemp("", "aos-browser-ext-")
	if err != nil {
		return "", err
	}
	exe := filepath.Join(dir, "aos")
	out, err := exec.Command("go", "build", "-o", exe, "../../cmd/aos").CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%v\n%s", err, out)
	}
	return exe, nil
})

func TestMain(m *testing.M) {
	code := m.Run()
	if os.Getenv("AOS_BROWSER_EXT_TEST") != "" && os.Getenv("AOS_BROWSER_EXT_PROGRAM") == "" {
		if exe, err := buildAOS(); err == nil {
			os.RemoveAll(filepath.Dir(exe))
		}
	}
	os.Exit(code)
}

func program(t *testing.T) string {
	exe, err := buildAOS()
	if err != nil {
		t.Fatal(err)
	}
	return exe
}

// site is the only web site the tests visit.
func site(t *testing.T) string {
	mux := http.NewServeMux()
	page := func(path, csp, body string) {
		mux.HandleFunc(path, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			if csp != "" {
				w.Header().Set("Content-Security-Policy", csp)
			}
			fmt.Fprintf(w, "<!doctype html><title>page %s</title>%s", path, body)
		})
	}
	page("/plain", "", `<button id=b onclick="window.n=(window.n||0)+1">Press</button><p id=status>start</p>
		<table><tr><th>Name<th>Price</tr><tr><td>Tea<td>3</tr></table>
		<form><input id=mail type=email placeholder=Mail><input type=password name=pw value=secret><input type=checkbox id=ok></form>
		<a href="/next">Next page</a>`)
	page("/errors", "", "<script>window.errors=[];addEventListener('error',e=>errors.push(e.message));onerror=(m)=>{errors.push(m)}</script>")
	page("/next", "", "<button id=b>Next</button>")
	page("/none", "default-src 'none'; script-src 'none'", "")
	page("/self", "script-src 'self'; connect-src 'none'", "")
	page("/trusted", "require-trusted-types-for 'script'; trusted-types 'none'; script-src 'self'", "<p id=x>")
	page("/sandbox", "sandbox", "")
	page("/sandbox-scripts", "sandbox allow-scripts", "")
	mux.HandleFunc("/login", func(w http.ResponseWriter, _ *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "session", Value: "test-person", HttpOnly: true, MaxAge: 3600, Path: "/"})
		fmt.Fprint(w, "signed in")
	})
	mux.HandleFunc("/me", func(w http.ResponseWriter, r *http.Request) {
		who := "nobody"
		if c, err := r.Cookie("session"); err == nil {
			who = c.Value
		}
		json.NewEncoder(w).Encode(map[string]string{"user": who})
	})
	s := httptest.NewServer(mux)
	t.Cleanup(s.Close)
	return s.URL
}

// setUp runs `aos browser-ext install` and plays the person's part.
func setUp(t *testing.T, a *aos, b *browser, dataDir, profile string) {
	t.Helper()
	cmd := a.command("browser-ext", "install", "--browser=test", "--exe="+testBrowser(t), "--data-dir="+dataDir,
		"--no-open", "--timeout=40s", "--json")
	var out strings.Builder
	cmd.Stdout = &out
	errs, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var url string
	var told strings.Builder
	scan := bufio.NewScanner(errs)
	for url == "" && scan.Scan() {
		told.WriteString(scan.Text() + "\n")
		url = regexp.MustCompile("http://127[^ ]+").FindString(scan.Text())
	}
	if url == "" {
		t.Fatalf("install gave no page:\n%s", told.String())
	}
	go func() {
		for scan.Scan() {
		}
	}()
	target, run := b.page(url)
	id := b.loadExtension(a.dir("extension"))
	b.allowUserScripts(id, true)
	eventually(t, "the setup page says done", func() bool { return strings.HasPrefix(run("document.querySelector('#state')?.textContent"), "Done") })
	b.call("", "Target.closeTarget", map[string]any{"targetId": target}, nil)
	if err := cmd.Wait(); err != nil {
		t.Fatalf("install: %v\n%s", err, out.String())
	}
	var result struct {
		OK       bool
		Instance struct{ Labels map[string]string }
	}
	if err := json.Unmarshal([]byte(out.String()), &result); err != nil || !result.OK || result.Instance.Labels["profile"] != profile {
		t.Fatalf("install: %v\n%s", err, out.String())
	}
}

func (a *aos) instance() (i struct{ Connected bool }) {
	var st struct{ Instances []struct{ Connected bool } }
	a.json(&st, "status", "--json")
	if len(st.Instances) > 0 {
		i.Connected = st.Instances[0].Connected
	}
	return i
}

func (a *aos) open(url string) string {
	a.t.Helper()
	return a.run("open", url)
}

func TestScripts(t *testing.T) {
	exe, url := testBrowser(t), site(t)
	a := newAOS(t, program(t))
	data := t.TempDir()
	b := startBrowser(t, exe, data)
	t.Logf("browser: %s", b.version())
	setUp(t, a, b, data, "Default")
	tab := a.open(url + "/plain")

	t.Run("values", func(t *testing.T) {
		for script, want := range map[string]string{
			"document.title":                    "page /plain",
			"document.title; // the title":      "page /plain",
			"1 + 1":                             "2",
			"await Promise.resolve([1, 'a'])":   "[\n  1,\n  \"a\"\n]",
			"const a = 2; return a * await 3":   "6",
			"({a: undefined, b: null})":         "{\n  \"b\": null\n}",
			"new Map([[1, new Set([2])]])":      "[\n  [\n    1,\n    [\n      2\n    ]\n  ]\n]",
			"10n ** 20n":                        "100000000000000000000",
			"document.querySelector('#status')": `<p id="status">start</p>`,
			"const o = {}; o.me = o; return o":  "{\n  \"me\": \"[circular]\"\n}",
			"'a;b'.split(/;/).length":           "2",
			"return new Promise(r => setTimeout(() => r('later'), 100))": "later",
			"void 0": "",
		} {
			if got := a.run("exec", script, "--tab="+tab); got != want {
				t.Errorf("%s\n got %s\nwant %s", script, got, want)
			}
		}
		// The page's own world: its variables, and what is left there stays.
		a.run("exec", "window.mine = {n: 5}", "--tab="+tab)
		if got := a.run("exec", "mine.n", "--tab="+tab); got != "5" {
			t.Errorf("page variable: %s", got)
		}
	})

	t.Run("file stdin input json", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "s.js")
		os.WriteFile(path, []byte("// a comment\nconst twice = (n) => n * 2\nreturn twice(input.n)\n"), 0o600)
		if got := a.run("exec", "--file="+path, `--input={"n": 21}`, "--tab="+tab); got != "42" {
			t.Error(got)
		}
		if got, _, _ := a.try("location.pathname\n", "exec", "-", "--tab="+tab); got != "/plain" {
			t.Error(got)
		}
		var out struct {
			OK    bool
			Value string
			Tab   struct{ ID int }
		}
		a.json(&out, "exec", "'<b>&'", "--tab="+tab, "--json")
		if !out.OK || out.Value != "<b>&" || strconv.Itoa(out.Tab.ID) != tab {
			t.Errorf("%+v", out)
		}
	})

	t.Run("errors", func(t *testing.T) {
		a.fails(1, "TypeError: boom", "exec", "throw new TypeError('boom')", "--tab="+tab)
		a.fails(1, "RangeError: late", "exec", "await new Promise((_, no) => setTimeout(() => no(new RangeError('late')), 50))", "--tab="+tab)
		a.fails(1, "SyntaxError", "exec", "let = = 3", "--tab="+tab)
		_, where, _ := a.try("", "exec", "const f = () => {\n  null.x\n}\nf()", "--tab="+tab)
		if !strings.Contains(where, ":2:") || strings.Contains(where, "aos_") {
			t.Errorf("does not say where: %s", where)
		}
		t.Log(where)
		a.fails(3, "no tab", "exec", "1", "--tab=987654321")
		a.fails(3, "no tab", "exec", "1", "--tab=nowhere.example")
		a.fails(3, "no answer in 1s", "exec", "new Promise(() => {})", "--timeout=1s", "--tab="+tab)
		a.fails(1, "chrome://", "exec", "1", "--tab="+a.run("open", "chrome://version"))
		out, _, code := a.try("", "exec", "null.x", "--json", "--tab="+tab)
		if code != 1 || !strings.Contains(out, `"ok": false`) || !strings.Contains(out, "TypeError") {
			t.Errorf("%d %s", code, out)
		}
	})

	t.Run("the page sees no errors of ours", func(t *testing.T) {
		tab := a.open(url + "/errors")
		a.run("exec", "const a = 1; return a", "--tab="+tab)
		a.run("exec", "document.title", "--tab="+tab)
		if got := a.run("exec", "JSON.stringify([errors, Object.getOwnPropertyNames(window).filter(n => n.includes('aos'))])", "--tab="+tab); got != "[[],[]]" {
			t.Errorf("the page saw %s", got)
		}
	})

	t.Run("content security policy", func(t *testing.T) {
		tabs := map[string]string{}
		for _, p := range []string{"/none", "/self", "/trusted", "/sandbox", "/sandbox-scripts"} {
			tabs[p] = a.open(url + p)
		}
		// aos's script runs whatever script-src says...
		for _, p := range []string{"/none", "/self", "/trusted", "/sandbox-scripts"} {
			if got := a.run("exec", "document.title", "--tab="+tabs[p]); got != "page "+p {
				t.Errorf("%s: %s", p, got)
			}
		}
		// ...but what it does in the page is under the page's policy.
		a.fails(1, "unsafe-eval", "exec", "eval('1+1')", "--tab="+tabs["/none"])
		a.fails(1, "Failed to fetch", "exec", "fetch('"+url+"/me')", "--tab="+tabs["/self"])
		a.fails(1, "TrustedHTML", "exec", "document.querySelector('#x').innerHTML = '<b>x</b>'", "--tab="+tabs["/trusted"])
		// A sandboxed document runs no script at all, and aos says so.
		a.fails(1, "does not allow any", "exec", "document.title", "--tab="+tabs["/sandbox"])
	})

	t.Run("many at once", func(t *testing.T) {
		other := a.open(url + "/next")
		var wg sync.WaitGroup
		for i := range 24 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				where, path := tab, "/plain"
				if i%2 == 1 {
					where, path = other, "/next"
				}
				// Later ones finish first, so answers cross on the way back.
				script := fmt.Sprintf("await new Promise(r => setTimeout(r, %d)); return location.pathname + ' %d'", (24-i)*15, i)
				if got := a.run("exec", script, "--tab="+where); got != fmt.Sprintf("%s %d", path, i) {
					t.Errorf("%d got %q", i, got)
				}
			}()
		}
		wg.Wait()
	})

	t.Run("navigation during a script", func(t *testing.T) {
		tab := a.open(url + "/plain")
		a.fails(1, "the tab went to "+url+"/next", "exec", "setTimeout(() => { location.href = '/next' }, 100); await new Promise(() => {})", "--tab="+tab)
		if got := a.run("exec", "location.pathname", "--tab="+tab); got != "/next" {
			t.Error(got)
		}
	})

	t.Run("recipes", func(t *testing.T) {
		if got := a.run("exec", "--recipe=tables", "--tab="+tab); !strings.Contains(got, `"Name": "Tea"`) {
			t.Error(got)
		}
		if got := a.run("exec", "--recipe=links", "--tab="+tab); !strings.Contains(got, url+"/next") {
			t.Error(got)
		}
		a.run("exec", "--recipe=fill", `--input={"#mail": "a@example.com", "#ok": true}`, "--tab="+tab)
		fields := a.run("exec", "--recipe=form-fields", "--tab="+tab)
		if !strings.Contains(fields, "a@example.com") || strings.Contains(fields, "secret") {
			t.Error(fields)
		}
		if got := a.run("exec", "--recipe=text", "--tab="+tab); !strings.Contains(got, "start") {
			t.Error(got)
		}
		a.run("exec", "setTimeout(() => document.body.append(Object.assign(document.createElement('i'), {className: 'late', textContent: 'here'})), 300)", "--tab="+tab)
		if got := a.run("exec", "--recipe=wait-for", `--input={"selector": ".late"}`, "--tab="+tab); got != "here" {
			t.Error(got)
		}
		os.MkdirAll(a.dir("recipes"), 0o700)
		os.WriteFile(a.dir("recipes", "own.js"), []byte("// aos:summary=Mine\nreturn 'own ' + location.pathname"), 0o600)
		if got := a.run("exec", "--recipe=own", "--tab="+tab); got != "own /plain" {
			t.Error(got)
		}
	})

	t.Run("scripts not allowed", func(t *testing.T) {
		b.allowUserScripts("meklcbamophjdgjcdkafekjdmhkgiegk", false)
		eventually(t, "aos notices", func() bool { return strings.Contains(a.run("status"), "is off") })
		a.fails(6, "Allow user scripts", "exec", "1", "--tab="+tab)
		a.run("tabs") // still works
		b.allowUserScripts("meklcbamophjdgjcdkafekjdmhkgiegk", true)
		eventually(t, "ready again", func() bool { return strings.Contains(a.run("status"), "ready") })
		a.run("exec", "1", "--tab="+tab)
	})
}

// stream is a running `aos browser-ext listen`.
type stream struct {
	t     *testing.T
	cmd   *exec.Cmd
	lines chan map[string]any
}

func (a *aos) listen(args ...string) *stream {
	a.t.Helper()
	s := &stream{t: a.t, cmd: a.command(append([]string{"browser-ext", "listen"}, args...)...), lines: make(chan map[string]any, 100)}
	out, err := s.cmd.StdoutPipe()
	if err != nil {
		a.t.Fatal(err)
	}
	s.cmd.Stderr = os.Stderr
	if err := s.cmd.Start(); err != nil {
		a.t.Fatal(err)
	}
	a.t.Cleanup(func() { s.cmd.Process.Kill() })
	go func() {
		scan := bufio.NewScanner(out)
		for scan.Scan() {
			var m map[string]any
			json.Unmarshal(scan.Bytes(), &m)
			s.lines <- m
		}
		close(s.lines)
	}()
	s.want("listening", "")
	return s
}

// want reads the next line and checks its type and that its JSON holds text.
func (s *stream) want(kind, text string) map[string]any {
	s.t.Helper()
	select {
	case m, ok := <-s.lines:
		data, _ := json.Marshal(m)
		if !ok || m["type"] != kind || !strings.Contains(string(data), text) {
			s.t.Fatalf("got %s, want %s with %q", data, kind, text)
		}
		return m
	case <-time.After(15 * time.Second):
		s.t.Fatalf("no line, want %s with %q", kind, text)
	}
	return nil
}

func TestListeners(t *testing.T) {
	exe, url := testBrowser(t), site(t)
	a := newAOS(t, program(t))
	data := t.TempDir()
	b := startBrowser(t, exe, data)
	setUp(t, a, b, data, "Default")

	// A listener that shows from outside whether it was cleaned up.
	const counting = `window.open = (window.open|0) + 1
		document.addEventListener("ping", (e) => emit(e.detail), { signal })
		return () => { window.open-- }`
	ping := func(tab, what string) {
		a.run("exec", fmt.Sprintf("document.dispatchEvent(new CustomEvent('ping', {detail: %q}))", what), "--tab="+tab)
	}
	clean := func(t *testing.T, tab string) {
		t.Helper()
		eventually(t, "the page is cleaned up", func() bool { return a.run("exec", "window.open", "--tab="+tab) == "0" })
		eventually(t, "the server forgets it", func() bool { return !strings.Contains(a.run("status"), "listener") })
	}

	t.Run("events until count", func(t *testing.T) {
		tab := a.open(url + "/plain")
		s := a.listen(counting, "--tab="+tab, "--count=2")
		ping(tab, "one")
		s.want("event", "one")
		ping(tab, "two")
		s.want("event", "two")
		if err := s.cmd.Wait(); err != nil {
			t.Error(err)
		}
		clean(t, tab)
	})
	t.Run("errors and timeout", func(t *testing.T) {
		tab := a.open(url + "/plain")
		s := a.listen("setTimeout(() => emit.error(new Error('went wrong')), 100)", "--tab="+tab, "--timeout=2s")
		s.want("error", "went wrong")
		if err := s.cmd.Wait(); err != nil {
			t.Error(err)
		}
		a.fails(1, "Error: no start", "listen", "throw new Error('no start')", "--tab="+tab)
		a.fails(3, "0 of 1 events", "listen", "void 0", "--count=1", "--timeout=1s", "--tab="+tab)
	})
	t.Run("two at once, unlisten one", func(t *testing.T) {
		tab := a.open(url + "/plain")
		one, two := a.listen(counting, "--tab="+tab), a.listen(counting, "--tab="+tab)
		ping(tab, "both")
		id, _ := one.want("event", "both")["sub"].(string)
		two.want("event", "both")
		if got := a.run("unlisten", id); got != id {
			t.Errorf("unlisten said %q, want %q", got, id)
		}
		one.want("end", "unlisten")
		eventually(t, "one left", func() bool { return a.run("exec", "window.open", "--tab="+tab) == "1" })
		ping(tab, "second")
		two.want("event", "second")
		a.run("unlisten", "--all")
		two.want("end", "unlisten")
		clean(t, tab)
	})
	t.Run("the listening command dies", func(t *testing.T) {
		tab := a.open(url + "/plain")
		s := a.listen(counting, "--tab="+tab)
		s.cmd.Process.Kill()
		clean(t, tab)
	})
	t.Run("navigation ends it", func(t *testing.T) {
		tab := a.open(url + "/plain")
		s := a.listen(counting, "--tab="+tab)
		a.run("exec", "location.href = '/next'", "--tab="+tab)
		s.want("end", "navigated")
		// Back may bring the old page back as it was: nothing may listen there.
		a.run("exec", "setTimeout(() => history.back(), 50); 1", "--tab="+tab)
		eventually(t, "back", func() bool { got, _, _ := a.try("", "exec", "location.pathname", "--tab="+tab); return got == "/plain" })
		if got := a.run("exec", "window.open|0", "--tab="+tab); got != "0" {
			t.Errorf("%s listeners left in the old page", got)
		}
	})
	t.Run("follow goes along", func(t *testing.T) {
		tab := a.open(url + "/plain")
		s := a.listen(counting, "--tab="+tab, "--follow")
		a.run("exec", "location.href = '/next'", "--tab="+tab)
		s.want("listening", "/next")
		ping(tab, "over here")
		s.want("event", "over here")
		a.run("unlisten", "--all")
		s.want("end", "unlisten")
		clean(t, tab)
	})
	t.Run("the tab is closed", func(t *testing.T) {
		target, _ := b.page(url + "/next?closing")
		s := a.listen(counting, "--tab=/next?closing", "--follow")
		b.call("", "Target.closeTarget", map[string]any{"targetId": target}, nil)
		s.want("end", "tab_closed")
	})
	t.Run("a real click", func(t *testing.T) {
		_, run := b.page(url + "/plain?click")
		s := a.listen("--recipe=clicks", "--tab=/plain?click", "--count=1")
		run("document.querySelector('#b').click()")
		s.want("event", "Press")
	})
	t.Run("a flood", func(t *testing.T) {
		tab := a.open(url + "/plain")
		s := a.listen("setTimeout(() => { for (let i = 0; i < 20000; i++) emit(i) }, 100)", "--tab="+tab)
		seen, dropped := 0, 0.0
		for seen+int(dropped) < 20000 {
			select {
			case m := <-s.lines:
				if m["type"] == "event" {
					seen++
				} else if m["type"] == "dropped" {
					dropped += m["count"].(float64)
				}
			case <-time.After(5 * time.Second):
				t.Fatalf("%d seen and %v dropped of 20000", seen, dropped)
			}
		}
		a.run("exec", "1", "--tab="+tab) // still answers
		a.run("unlisten", "--all")
	})
	t.Run("the browser goes away", func(t *testing.T) {
		s := a.listen(counting, "--tab="+a.open(url+"/plain"))
		b.stop()
		s.want("end", "")
		a.fails(6, "no connected browser", "exec", "1")
	})
}

type serverStatus struct {
	Running   bool
	Server    struct{ PID, Port int }
	Instances []struct {
		Connected bool
		Build     string
		Labels    map[string]string
	}
}

// build is what the connected instance runs.
func (s serverStatus) build() string {
	for _, i := range s.Instances {
		if i.Connected {
			return i.Build
		}
	}
	return ""
}

func connects(status func() serverStatus, wait time.Duration) bool {
	for end := time.Now().Add(wait); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
		if status().build() != "" {
			return true
		}
	}
	return false
}

func TestServerLifeAndSession(t *testing.T) {
	exe, url := testBrowser(t), site(t)
	a := newAOS(t, program(t), "AOS_BROWSER_EXT_IDLE=4")
	data := t.TempDir()
	b := startBrowser(t, exe, data)
	setUp(t, a, b, data, "Default")
	status := func() (s serverStatus) { a.json(&s, "status", "--json"); return s }

	tab := a.open(url + "/plain")
	first := status()
	if !first.Running {
		t.Fatal("not running after a command")
	}
	a.run("exec", "1", "--tab="+tab)
	if again := status(); again.Server.PID != first.Server.PID {
		t.Error("a second command started a second server")
	}

	// The connected browser, its heartbeat and these status calls are no work.
	started := time.Now()
	eventually(t, "the server stops by itself", func() bool { return !status().Running })
	if d := time.Since(started); d < 3*time.Second || d > 8*time.Second {
		t.Errorf("stopped after %s, want about 4s", d)
	}

	// The next command starts it and the browser comes back by itself.
	started = time.Now()
	if got := a.run("exec", "document.title", "--tab="+tab); got != "page /plain" {
		t.Error(got)
	}
	t.Logf("first answer after a stop: %s", time.Since(started).Round(time.Millisecond))

	// A request and a listener hold it up for longer than the limit.
	if got := a.run("exec", "await new Promise(r => setTimeout(() => r('slow'), 6000))", "--tab="+tab); got != "slow" {
		t.Error(got)
	}
	s := a.listen("document.addEventListener('ping', () => emit('still here'), {signal})", "--tab="+tab)
	pid := status().Server.PID
	time.Sleep(7 * time.Second)
	if now := status(); !now.Running || now.Server.PID != pid {
		t.Error("the server stopped under an open listener")
	}
	a.run("exec", "document.dispatchEvent(new Event('ping'))", "--tab="+tab)
	s.want("event", "still here")
	a.run("unlisten", "--all")

	// Two first commands at once still make one server.
	eventually(t, "stopped", func() bool { return !status().Running })
	var wg sync.WaitGroup
	for range 6 {
		wg.Add(1)
		go func() { defer wg.Done(); a.run("exec", "1", "--tab="+tab) }()
	}
	wg.Wait()

	// Signed in earlier: the session is the profile's, so it is still there
	// after the browser was closed, and scripts use it.
	a.open(url + "/login")
	tab = a.open(url + "/plain")
	const me = "const r = await fetch('/me'); return (await r.json()).user"
	if got := a.run("exec", me, "--tab="+tab); got != "test-person" {
		t.Errorf("signed in as %s", got)
	}
	b.stop()
	a.fails(6, "no connected browser", "exec", "1")
	b = startBrowser(t, exe, data)
	if !connects(status, 12*time.Second) {
		// Newer browsers drop an extension that came through the debugging
		// pipe when they close (installed_via_cdp in Chromium), unlike one a
		// person loaded. The profile and its session are what matters here.
		t.Log("this browser forgot the test's extension; setting it up again")
		setUp(t, a, b, data, "Default")
	}
	tab = a.open(url + "/plain")
	if got := a.run("exec", me+" + (document.cookie || ' (cookie not readable)')", "--tab="+tab); got != "test-person (cookie not readable)" {
		t.Errorf("after the restart: %s", got)
	}

	// An extension of another aos is replaced in place when the server starts.
	build := status().build()
	manifest := a.dir("extension", "manifest.json")
	text, _ := os.ReadFile(manifest)
	os.WriteFile(manifest, []byte(strings.Replace(string(text), build, "0.0.1+old", 1)), 0o600)
	b.loadExtension(a.dir("extension"))
	eventually(t, "the server stops", func() bool { return !status().Running })
	a.run("exec", "1", "--tab="+tab)
	if got := status().build(); got != build {
		t.Errorf("build %s, want %s", got, build)
	}

	if got := a.run("uninstall"); !strings.Contains(got, "removed the extension from test / ") {
		t.Error(got)
	}
	eventually(t, "it is gone", func() bool { return status().build() == "" })
}

// The browser stops the extension's worker after 30 s without work. However
// long the pause was, the first command after it must not have to wait for
// more than it is willing to.
func TestLongPause(t *testing.T) {
	if os.Getenv("AOS_BROWSER_EXT_LONG") == "" {
		t.Skip("AOS_BROWSER_EXT_LONG is not set (takes 5 minutes)")
	}
	exe, url := testBrowser(t), site(t)
	a := newAOS(t, program(t), "AOS_BROWSER_EXT_IDLE=1")
	data := t.TempDir()
	setUp(t, a, startBrowser(t, exe, data), data, "Default")
	tab := a.open(url + "/plain")
	for _, pause := range []time.Duration{35, 47, 61, 78, 93} {
		time.Sleep(pause * time.Second)
		started := time.Now()
		a.run("exec", "1", "--tab="+tab)
		t.Logf("after %ds: %s", pause, time.Since(started).Round(time.Millisecond))
	}
}

// The popup of the toolbar icon, opened as a page: connect only by hand, the
// name, and that a browser without a server lets the worker go.
func TestPopup(t *testing.T) {
	exe, url := testBrowser(t), site(t)
	a := newAOS(t, program(t), "AOS_BROWSER_EXT_IDLE=4")
	data := t.TempDir()
	b := startBrowser(t, exe, data)
	setUp(t, a, b, data, "Default")
	status := func() (s serverStatus) { a.json(&s, "status", "--json"); return s }
	stopped := func() { t.Helper(); eventually(t, "the server stops", func() bool { return !status().Running }) }
	tab := a.open(url + "/plain")

	popup, run := b.page("chrome-extension://meklcbamophjdgjcdkafekjdmhkgiegk/popup.html")
	says := func(want string) {
		t.Helper()
		eventually(t, want, func() bool { return strings.Contains(run("document.body.innerText"), want) })
	}
	shot := func(name string) {
		if dir := os.Getenv("AOS_BROWSER_EXT_SHOTS"); dir != "" {
			b.shot(popup, filepath.Join(dir, name+".png"))
		}
	}
	says("Connected to aos")
	eventually(t, "the name", func() bool { return strings.HasPrefix(run("document.querySelector('#name').value"), "test-") })
	run("const n = document.querySelector('#name'); n.value = 'My Shop!'; n.dispatchEvent(new Event('input')); 1")
	time.Sleep(1500 * time.Millisecond) // the popup refreshes every second and must keep what is typed
	if got := run("document.querySelector('#name').value"); got != "My Shop!" {
		t.Errorf("typed name became %q", got)
	}
	run("document.querySelector('#save').click(); 1")
	says("Saved as my-shop.")
	eventually(t, "the new name", func() bool { return strings.Contains(a.run("status"), "my-shop") })
	if got := a.run("exec", "document.title", "--tab="+tab, "--instance=my-shop"); got != "page /plain" {
		t.Error(got)
	}
	shot("connected")
	run("const e = document.querySelector('#name'); e.value = ''; e.dispatchEvent(new Event('input')); document.querySelector('#save').click(); 1")
	says("Saved as test-") // empty: the browser and profile again

	stopped()
	says("Looking for aos")
	shot("looking")

	// "Connect now" while aos is away tries at once; the next command brings it back.
	run("document.querySelector('#go').click(); 1")
	if got := a.run("exec", "document.title", "--tab="+tab); got != "page /plain" {
		t.Error(got)
	}

	run("document.querySelector('#manual').click(); 1")
	eventually(t, "aos knows", func() bool {
		var st struct {
			Instances []struct{ Labels map[string]string }
		}
		a.json(&st, "status", "--json")
		return st.Instances[0].Labels["connect"] == "manual"
	})
	a.run("exec", "1", "--tab="+tab) // it stays connected
	stopped()
	says("Not connected")
	shot("manual")
	started := time.Now()
	a.fails(6, "Connect now", "exec", "1", "--tab="+tab)
	if d := time.Since(started); d > 5*time.Second {
		t.Errorf("said so after %s", d)
	}
	run("document.querySelector('#go').click(); 1") // the server that command started still runs
	eventually(t, "connected by hand", func() bool { return a.instance().Connected })
	if got := a.run("exec", "document.title", "--tab="+tab); got != "page /plain" {
		t.Error(got)
	}
	run("document.querySelector('#go').click(); 1")
	says("Not connected")
	run("document.querySelector('#manual').click(); 1")
	says("Connected to aos")
}

// Without a server the worker must not run all the time, and the first command
// after a pause still gets its answer. AOS_BROWSER_EXT_LONG, takes 8 minutes.
func TestWorkerRests(t *testing.T) {
	if os.Getenv("AOS_BROWSER_EXT_LONG") == "" {
		t.Skip("AOS_BROWSER_EXT_LONG is not set")
	}
	exe, url := testBrowser(t), site(t)
	a := newAOS(t, program(t), "AOS_BROWSER_EXT_IDLE=1")
	data := t.TempDir()
	b := startBrowser(t, exe, data)
	setUp(t, a, b, data, "Default")
	tab := a.open(url + "/plain")
	time.Sleep(90 * time.Second)
	ran := 0
	for range 240 {
		if b.workerRuns() {
			ran++
		}
		time.Sleep(time.Second)
	}
	t.Logf("the worker ran for %d of 240 s", ran)
	if ran > 180 {
		t.Error("the browser cannot let the worker go")
	}
	for range 2 {
		started := time.Now()
		a.run("exec", "1", "--tab="+tab)
		t.Logf("first answer after a long pause: %s", time.Since(started).Round(time.Millisecond))
		time.Sleep(80 * time.Second)
	}
}

func TestTwoProfiles(t *testing.T) {
	exe, url := testBrowser(t), site(t)
	a := newAOS(t, program(t))
	work, home := t.TempDir(), t.TempDir()
	one, two := startBrowser(t, exe, work), startBrowser(t, exe, home)
	setUp(t, a, one, work, "Default")
	setUp(t, a, two, home, "Default")

	var st serverStatus
	var ids []string
	var list struct {
		Instances []struct {
			ID     string
			Labels map[string]string
		}
	}
	a.json(&st, "status", "--json")
	a.json(&list, "status", "--json")
	if len(list.Instances) != 2 {
		t.Fatalf("%+v", list)
	}
	byDir := map[string]string{}
	for _, i := range list.Instances {
		ids = append(ids, i.ID)
		byDir[i.Labels["data_dir"]] = i.ID
	}
	if out := a.run("tabs"); !strings.Contains(out, ids[0][:8]) || !strings.Contains(out, ids[1][:8]) {
		t.Errorf("tabs of both browsers: %s", out)
	}
	a.fails(4, "--instance", "exec", "1")
	a.run("open", url+"/plain", "--instance="+byDir[work])
	a.run("open", url+"/next", "--instance="+byDir[home][:8])

	var wg sync.WaitGroup
	for i := range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			id, want := byDir[work], "/plain"
			if i%2 == 1 {
				id, want = byDir[home], "/next"
			}
			if got := a.run("exec", "location.pathname", "--tab="+want, "--instance="+id); got != want {
				t.Errorf("%s: %s", want, got)
			}
		}()
	}
	wg.Wait()
	a.fails(3, "no tab", "exec", "1", "--tab=/next", "--instance="+byDir[work])
	// Without a browser named, aos finds the one that has the tab.
	for _, want := range []string{"/plain", "/next"} {
		if got := a.run("exec", "location.pathname", "--tab="+want); got != want {
			t.Errorf("%s: %s", want, got)
		}
	}

	// The skill's scenario for all profiles, and the one that opens and closes tabs.
	program := func(name, input string) string {
		t.Helper()
		out, err := a.command("code", "run", "../../internal/skill/assets/aos/assets/scenarios/"+name, "--input", input, "--json").Output()
		if err != nil {
			t.Fatalf("%s: %v\n%s", name, err, out)
		}
		return string(out)
	}
	if out := program("browser-all-profiles.js", `{"tab": "127.0.0.1", "script": "location.pathname"}`); !strings.Contains(out, `"value": "/plain"`) || !strings.Contains(out, `"value": "/next"`) {
		t.Error(out)
	}
	before := strings.Count(a.run("tabs"), "http")
	if out := program("browser-scrape.js", `{"urls": ["`+url+`/plain?1", "`+url+`/plain?2"], "script": "location.search", "waitFor": "body", "profile": "Default", "instance": "x"}`); !strings.Contains(out, "error") {
		t.Error("the same profile name in two browsers must not be guessed", out)
	}
	eventually(t, "nothing was left open", func() bool { return strings.Count(a.run("tabs"), "http") == before })

	// One goes away; the other is then the only one that can be meant.
	one.stop()
	if got := a.run("exec", "location.pathname", "--tab=/next"); got != "/next" {
		t.Error(got)
	}
	before = strings.Count(a.run("tabs"), "http")
	if out := program("browser-scrape.js", `{"urls": ["`+url+`/plain?1", "`+url+`/plain?2"], "script": "location.search", "waitFor": "body"}`); !strings.Contains(out, `"?1"`) || !strings.Contains(out, `"?2"`) {
		t.Error(out)
	}
	eventually(t, "its tabs are closed again", func() bool { return strings.Count(a.run("tabs"), "http") == before })
}
