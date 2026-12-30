package groups

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/muthuishere/aos/internal/appbridge"
	"github.com/muthuishere/aos/internal/browserext"
	"github.com/muthuishere/aos/internal/cli"
)

// The commands run here against the real server, inside the test process, and
// a stand-in for the extension. test/browserext does it with real browsers.

type browserExtLab struct {
	t       *testing.T
	dir     string // AOS_CONFIG_DIR
	started int
	mu      sync.Mutex
}

func newBrowserExtLab(t *testing.T) *browserExtLab {
	lab := &browserExtLab{t: t, dir: t.TempDir()}
	ctx, stop := context.WithCancel(context.Background())
	var servers sync.WaitGroup
	oldStart, oldWait := startBrowserServer, browserExtWait
	browserExtWait = 300 * time.Millisecond
	startBrowserServer = func(c *cli.Ctx) error {
		lab.mu.Lock()
		lab.started++
		lab.mu.Unlock()
		servers.Add(1)
		go func() {
			defer servers.Done()
			if err := serveBrowserExt(ctx, c, time.Minute); err != nil {
				t.Error(err)
			}
		}()
		return nil
	}
	t.Cleanup(func() {
		stop()
		servers.Wait()
		startBrowserServer, browserExtWait = oldStart, oldWait
	})
	return lab
}

func (lab *browserExtLab) ctx(stdin string) (*cli.Ctx, *bytes.Buffer, *bytes.Buffer) {
	r := cli.NewRegistry()
	Register(r)
	var out, errs bytes.Buffer
	env := map[string]string{"AOS_CONFIG_DIR": lab.dir, "HOME": lab.dir, "AOS_BROWSER_EXT_PORT": "0"}
	return &cli.Ctx{
		Registry: r, Stdin: strings.NewReader(stdin), Stdout: &out, Stderr: &errs, Local: true,
		Env: func(k string) string { return env[k] }, GOOS: "darwin", Version: "test",
	}, &out, &errs
}

func (lab *browserExtLab) run(stdin string, args ...string) (stdout, stderr string, code int) {
	c, out, errs := lab.ctx(stdin)
	code = cli.Run(c, append([]string{"browser-ext"}, args...))
	return out.String(), errs.String(), code
}

func (lab *browserExtLab) want(code int, stdout, stderr string, args ...string) {
	lab.t.Helper()
	out, errs, got := lab.run("", args...)
	if got != code || out != stdout && stdout != "*" || !strings.Contains(errs, stderr) {
		lab.t.Errorf("%q: exit %d, stdout %q, stderr %q; want %d, %q, %q", args, got, out, errs, code, stdout, stderr)
	}
}

// join connects a stand-in for the extension, the way the real one does.
func (lab *browserExtLab) join(id, name string, capabilities []string, answer func(method string, params map[string]any) (any, *appbridge.Error)) {
	lab.t.Helper()
	c, _, _ := lab.ctx("")
	state := browserExtDir(c)
	if err := browserext.Unpack(state); err != nil {
		lab.t.Fatal(err)
	}
	client, err := browserServer(lab.t.Context(), c)
	if err != nil {
		lab.t.Fatal(err)
	}
	var port int
	var token string
	client.WriteConfig(func(p int, t string) error { port, token = p, t; return nil })
	ws, _, err := websocket.Dial(lab.t.Context(), fmt.Sprintf("ws://127.0.0.1:%d/v1/connect", port),
		&websocket.DialOptions{HTTPHeader: http.Header{"Origin": {browserext.Origin}}})
	if err != nil {
		lab.t.Fatal(err)
	}
	lab.t.Cleanup(func() { ws.CloseNow() })
	write := func(m map[string]any) {
		data, _ := json.Marshal(m)
		ws.Write(context.Background(), websocket.MessageText, data)
	}
	read := func() (m map[string]any, ok bool) {
		_, data, err := ws.Read(context.Background())
		json.Unmarshal(data, &m)
		return m, err == nil
	}
	challenge, _ := read()
	nonce := appbridge.NewID()
	mac := hmac.New(sha256.New, []byte(token))
	fmt.Fprintf(mac, "client:%s:%s", challenge["nonce"], nonce)
	write(map[string]any{"type": "auth", "nonce": nonce, "proof": hex.EncodeToString(mac.Sum(nil))})
	if m, _ := read(); m["type"] != "welcome" {
		lab.t.Fatalf("not let in: %v", m)
	}
	write(map[string]any{"type": "hello", "instance": appbridge.Instance{
		ID: id, App: browserext.App, Build: browserext.Build(), Capabilities: capabilities,
		Labels: map[string]string{"browser": "chrome", "browser_version": "145", "name": name},
	}})
	go func() {
		for {
			m, ok := read()
			if !ok {
				return
			}
			if m["type"] != "request" {
				continue
			}
			go func() {
				method, _ := m["method"].(string)
				params, _ := m["params"].(map[string]any)
				result, e := answer(method, params)
				reply := map[string]any{"type": "response", "id": m["id"], "result": result}
				if e != nil {
					reply["error"] = e
				}
				write(reply)
				if method == "listen" {
					for i := range 3 {
						write(map[string]any{"type": "event", "sub": params["sub"], "data": i})
					}
				}
			}()
		}
	}()
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		st, _ := client.Status(lab.t.Context())
		for _, i := range st.Instances {
			if i.ID == id && i.Connected {
				return
			}
		}
		if time.Now().After(end) {
			lab.t.Fatal("the stand-in did not connect")
		}
	}
}

var allCapabilities = []string{"tabs", "open", "exec", "listen", "uninstall"}

func TestBrowserExtBeforeSetup(t *testing.T) {
	lab := newBrowserExtLab(t)
	for _, args := range [][]string{{"exec", "1"}, {"tabs"}, {"open", "example.com"}, {"listen", "1"}} {
		lab.want(6, "", "aos browser-ext install", args...)
	}
	lab.want(0, "*", "", "status", "--json")
	lab.want(0, "", "", "unlisten", "--all")
	lab.want(0, "*", "", "recipes")
	lab.want(0, "nothing to remove: the extension was never set up here\n", "", "uninstall", "--all")
	if lab.started != 0 {
		t.Errorf("%d servers for commands that need none", lab.started)
	}
}

func TestBrowserExtExec(t *testing.T) {
	lab := newBrowserExtLab(t)
	var got map[string]any
	lab.join("aaaaaaaabbbb", "chrome-aaaa", allCapabilities, func(method string, params map[string]any) (any, *appbridge.Error) {
		got = params
		code, _ := params["code"].(string)
		switch {
		case method == "uninstall":
			return nil, nil
		case strings.Contains(code, "throw"):
			return nil, &appbridge.Error{Code: "script", Message: "Error: no", Stack: "Error: no\n  at line 1"}
		case strings.Contains(code, "ambiguous"):
			return nil, &appbridge.Error{Code: "ambiguous_tab", Message: "2 tabs match"}
		case strings.Contains(code, "missing"):
			return nil, &appbridge.Error{Code: "no_tab", Message: "no tab matches"}
		case strings.Contains(code, "nothing"):
			return map[string]any{"none": true, "tab": map[string]any{"id": 7}}, nil
		case strings.Contains(code, "text"):
			return map[string]any{"value": "a <b> & c", "tab": map[string]any{"id": 7}}, nil
		}
		return map[string]any{"value": map[string]any{"n": 1}, "tab": map[string]any{"id": 7}}, nil
	})

	lab.want(0, "a <b> & c\n", "", "exec", "text")
	lab.want(0, "{\n  \"n\": 1\n}\n", "", "exec", "object;", "--tab=7", `--input={"a": 1}`)
	if got["code"] != "object " || got["tab"] != "7" || fmt.Sprint(got["input"]) != "map[a:1]" || got["form"] != "" {
		t.Errorf("sent %v", got)
	}
	lab.want(0, "", "use `return`", "exec", "const nothing = 1")
	lab.want(1, "", "at line 1", "exec", "throw 1")
	lab.want(3, "", "no tab matches", "exec", "missing")
	lab.want(4, "", "--tab", "exec", "ambiguous")
	lab.want(1, "*", "", "exec", "throw 1", "--json")
	lab.want(0, "*", "", "exec", "text", "--json")

	file := filepath.Join(t.TempDir(), "s.js")
	os.WriteFile(file, []byte("\xef\xbb\xbffrom file"), 0o600)
	lab.want(0, "*", "", "exec", "--file", file)
	if got["code"] != "from file" {
		t.Errorf("file sent %q", got["code"])
	}
	lab.run("from stdin", "exec", "-")
	if got["code"] != "from stdin" {
		t.Errorf("stdin sent %q", got["code"])
	}
	lab.want(0, "*", "", "exec", "--recipe=tables")
	if got["form"] != "body" || !strings.Contains(got["code"].(string), "table.rows") {
		t.Errorf("recipe sent %v", got)
	}
	for _, args := range [][]string{{}, {""}, {"a", "b"}, {"a", "--recipe=links"}, {"--recipe=clicks"}, {"--file=/none"}, {"a", "--input={"}, {"a", "--timeout=x"}, {"a", "--isolated"}} {
		lab.want(1, "", "aos: ", append([]string{"exec"}, args...)...)
	}

	out, errs, code := lab.run("", "listen", "1", "--count=2")
	if lines := strings.Split(strings.TrimSpace(out), "\n"); code != 0 || len(lines) != 3 || !strings.Contains(lines[2], `"data":1`) {
		t.Errorf("exit %d\n%s%s", code, out, errs)
	}
	lab.want(3, "*", "3 of 9 events", "listen", "1", "--count=9", "--timeout=300ms")

	lab.want(0, "removed the extension from chrome-aaaa\n", "", "uninstall")
	if lab.started != 1 {
		t.Errorf("%d servers", lab.started)
	}
}

func TestBrowserExtPicksTheBrowser(t *testing.T) {
	lab := newBrowserExtLab(t)
	answer := func(name string) func(string, map[string]any) (any, *appbridge.Error) {
		return func(string, map[string]any) (any, *appbridge.Error) { return map[string]any{"value": name}, nil }
	}
	lab.join("aaaaaaaa1", "work", allCapabilities, answer("work"))
	lab.join("bbbbbbbb2", "home", allCapabilities, answer("home"))
	lab.join("cccccccc3", "my-locked", []string{"tabs", "open"}, answer("never"))
	lab.want(4, "", "home  (bbbbbbbb)", "exec", "1")
	lab.want(0, "home\n", "", "exec", "1", "--name=Home")
	lab.want(0, "work\n", "", "exec", "1", "--name=aaaaaaaa")
	lab.want(0, "work\n", "", "exec", "1", "--instance=aaaaaaaa") // as before v0.26.0
	lab.want(6, "", "Allow user scripts", "exec", "1", "--name=my locked")
	lab.want(6, "", `no connected browser is named "other"`, "exec", "1", "--name=other")
	lab.want(1, "", "--name=<name>", "exec", "1", "--profile=Work")

	out, _, _ := lab.run("", "status")
	if strings.Count(out, "  ready\n") != 2 || strings.Count(out, "is off") != 1 || !strings.Contains(out, "browser   home  (bbbbbbbb)") {
		t.Error(out)
	}
	// What is gone with --all, and what is not.
	recipe := filepath.Join(lab.dir, "browser-ext", "recipes", "mine.js")
	os.MkdirAll(filepath.Dir(recipe), 0o755)
	os.WriteFile(recipe, []byte("1"), 0o600)
	lab.want(0, "*", "", "uninstall", "--all")
	entries, _ := os.ReadDir(filepath.Join(lab.dir, "browser-ext"))
	if len(entries) != 1 || entries[0].Name() != "recipes" {
		t.Errorf("left: %v", entries)
	}
}

func TestBrowserExtFindsTheBrowserWithTheTab(t *testing.T) {
	lab := newBrowserExtLab(t)
	join := func(id, name string, tabs ...map[string]any) {
		lab.join(id, name, allCapabilities, func(method string, params map[string]any) (any, *appbridge.Error) {
			if method == "tabs" {
				return tabs, nil
			}
			return map[string]any{"value": fmt.Sprintf("%s:%v", name, params["tab"])}, nil
		})
	}
	tab := func(id int, title, url string) map[string]any {
		return map[string]any{"id": id, "title": title, "url": url}
	}
	join("aaaaaaaa1", "work", tab(1, "Mail", "https://mail.example/"), tab(2, "Pulls", "https://git.example/pulls"))
	join("bbbbbbbb2", "home", tab(1, "Shop", "https://shop.example/"), tab(9, "Mail help", "https://help.example/mail"))

	lab.want(0, "work:2\n", "", "exec", "1", "--tab=git.example")
	lab.want(0, "home:1\n", "", "exec", "1", "--tab=shop")
	lab.want(0, "home:9\n", "", "exec", "1", "--tab=9")
	lab.want(0, "work:1\n", "", "exec", "1", "--tab=https://mail.example/")
	lab.want(0, "work:mail\n", "", "exec", "1", "--tab=mail", "--name=work") // the browser is named: it looks itself
	lab.want(4, "", "--name=home", "exec", "1", "--tab=mail")
	lab.want(4, "", "2 tabs match", "exec", "1", "--tab=1")
	lab.want(0, "home:1\n", "", "exec", "1", "--tab=1", "--name=Home")
	lab.want(3, "", "in any connected browser", "exec", "1", "--tab=nowhere")
	lab.want(4, "", "Pick one with", "exec", "1") // "the tab I see" does not say which browser
	lab.want(0, "*", "", "listen", "1", "--tab=shop", "--count=1")

	out, _, _ := lab.run("", "tabs")
	if !strings.HasPrefix(out, "home  (bbbbbbbb)\n") || strings.Count(out, "work  (") != 1 || strings.Count(out, "https://") != 4 {
		t.Error(out)
	}
	out, _, _ = lab.run("", "tabs", "--json", "--name=work")
	if strings.Count(out, `"name": "work"`) != 2 || strings.Contains(out, "home") {
		t.Error(out)
	}
}

func TestBrowserExtInstall(t *testing.T) {
	lab := newBrowserExtLab(t)
	folder := filepath.Join(lab.dir, "browser-ext", "extension")
	lab.want(0, "*", folder, "install", "--no-wait", "--json")
	lab.want(3, "*", "no new browser connected", "install", "--timeout=50ms")
	lab.want(1, "", "unknown flag --profile", "install", "--profile=Work")
	never := func(string, map[string]any) (any, *appbridge.Error) { return nil, nil }
	lab.join("aaaaaaaa1", "work", allCapabilities, never)
	out, _, code := lab.run("", "install", "--timeout=50ms") // one that is there already is no new one
	if code != 3 || !strings.Contains(out, "Already set up: work\n") {
		t.Errorf("exit %d\n%s", code, out)
	}
	joined := make(chan struct{})
	time.AfterFunc(200*time.Millisecond, func() {
		defer close(joined)
		lab.join("bbbbbbbb2", "chrome-bbbb", allCapabilities, never)
	})
	if out, errs, code := lab.run("", "install", "--timeout=5s"); code != 0 || !strings.Contains(out, "Done: chrome-bbbb") {
		t.Errorf("exit %d\n%s%s", code, out, errs)
	}
	<-joined
}

func TestBrowserExtOverMCP(t *testing.T) {
	lab := newBrowserExtLab(t)
	c, _, _ := lab.ctx("")
	names := map[string]bool{}
	for _, tool := range buildTools(c, map[string]bool{"browser-ext": true, "tab": true}, guiOn) {
		names[tool.Name] = true
	}
	for name, want := range map[string]bool{
		"browser-ext_exec": true, "browser-ext_tabs": true, "browser-ext_open": true, "browser-ext_recipes": true,
		"browser-ext_listen": false, "browser-ext_server": false, // they do not return
		"tab_list": true, "tab_read": true, // what was there stays
	} {
		if names[name] != want {
			t.Errorf("tool %s: %t, want %t", name, names[name], want)
		}
	}
}

func TestBrowserExtSeconds(t *testing.T) {
	for in, want := range map[string]time.Duration{"": time.Hour, "300": 5 * time.Minute, "90s": 90 * time.Second, "0": 0} {
		if got, err := seconds("idle", in, time.Hour); err != nil || got != want {
			t.Errorf("%q: %s %v", in, got, err)
		}
	}
	for _, in := range []string{"-1", "soon", "-5s"} {
		if _, err := seconds("idle", in, 0); err == nil {
			t.Errorf("%q was accepted", in)
		}
	}
}
