//go:build !windows

package browserext

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// browser is a real browser with its own data folder, driven over a debugging
// pipe. The pipe does only what a person does by hand when they set aos up:
// load the unpacked extension, flip "Allow user scripts", click on a page.
type browser struct {
	t    *testing.T
	cmd  *exec.Cmd
	in   *os.File
	mu   sync.Mutex
	next int
	wait map[int]chan json.RawMessage
	fail map[int]chan string
}

func startBrowser(t *testing.T, exe, dataDir string) *browser {
	t.Helper()
	theirIn, ourIn, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	ourOut, theirOut, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "--user-data-dir="+dataDir, "--headless=new", "--remote-debugging-pipe",
		"--enable-unsafe-extension-debugging", "--no-first-run", "--no-default-browser-check",
		"--use-mock-keychain", "--password-store=basic", "about:blank")
	cmd.ExtraFiles = []*os.File{theirIn, theirOut} // 3 and 4
	if os.Geteuid() == 0 {
		cmd.Args = append(cmd.Args, "--no-sandbox") // a container
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	theirIn.Close()
	theirOut.Close()
	b := &browser{t: t, cmd: cmd, in: ourIn, wait: map[int]chan json.RawMessage{}, fail: map[int]chan string{}}
	go b.read(ourOut)
	t.Cleanup(b.stop)
	return b
}

func (b *browser) read(out *os.File) {
	dec := make([]byte, 0, 1<<20)
	buf := make([]byte, 1<<16)
	for {
		n, err := out.Read(buf)
		if err != nil {
			return
		}
		dec = append(dec, buf[:n]...)
		for {
			i := strings.IndexByte(string(dec), 0)
			if i < 0 {
				break
			}
			var m struct {
				ID     int             `json:"id"`
				Result json.RawMessage `json:"result"`
				Error  *struct {
					Message string `json:"message"`
				} `json:"error"`
			}
			_ = json.Unmarshal(dec[:i], &m)
			dec = append([]byte{}, dec[i+1:]...)
			b.mu.Lock()
			if ok, bad := b.wait[m.ID], b.fail[m.ID]; ok != nil {
				if m.Error != nil {
					bad <- m.Error.Message
				} else {
					ok <- m.Result
				}
				delete(b.wait, m.ID)
				delete(b.fail, m.ID)
			}
			b.mu.Unlock()
		}
	}
}

func (b *browser) call(session, method string, params, out any) {
	b.t.Helper()
	b.mu.Lock()
	b.next++
	id := b.next
	ok, bad := make(chan json.RawMessage, 1), make(chan string, 1)
	b.wait[id], b.fail[id] = ok, bad
	b.mu.Unlock()
	m := map[string]any{"id": id, "method": method, "params": params}
	if session != "" {
		m["sessionId"] = session
	}
	data, _ := json.Marshal(m)
	if _, err := b.in.Write(append(data, 0)); err != nil {
		b.t.Fatalf("%s: %v", method, err)
	}
	select {
	case raw := <-ok:
		if out != nil {
			if err := json.Unmarshal(raw, out); err != nil {
				b.t.Fatal(err)
			}
		}
	case message := <-bad:
		b.t.Fatalf("%s: %s", method, message)
	case <-time.After(20 * time.Second):
		b.t.Fatalf("%s: no answer", method)
	}
}

// stop closes the browser as a person would, so cookies are written.
func (b *browser) stop() {
	if b.cmd.ProcessState != nil {
		return
	}
	_, _ = b.in.Write([]byte(`{"id":999999,"method":"Browser.close"}` + "\x00"))
	done := make(chan struct{})
	go func() { _ = b.cmd.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		_ = b.cmd.Process.Kill()
		<-done
	}
}

func (b *browser) version() string {
	var v struct {
		Product string `json:"product"`
	}
	b.call("", "Browser.getVersion", map[string]any{}, &v)
	return v.Product
}

func (b *browser) loadExtension(dir string) string {
	b.t.Helper()
	var out struct {
		ID string `json:"id"`
	}
	b.call("", "Extensions.loadUnpacked", map[string]any{"path": dir}, &out)
	return out.ID
}

// page opens a tab the way a person does and returns a function that runs
// code in it as the page itself.
func (b *browser) page(url string) (id string, run func(js string) string) {
	b.t.Helper()
	var target struct {
		ID string `json:"targetId"`
	}
	b.call("", "Target.createTarget", map[string]any{"url": url}, &target)
	return target.ID, b.attach(target.ID)
}

// workerRuns reports whether the extension's worker is running now.
func (b *browser) workerRuns() bool {
	b.t.Helper()
	var out struct {
		Infos []struct{ Type string } `json:"targetInfos"`
	}
	b.call("", "Target.getTargets", map[string]any{}, &out)
	for _, i := range out.Infos {
		if i.Type == "service_worker" {
			return true
		}
	}
	return false
}

// shot saves a picture of a page, in the popup's size.
func (b *browser) shot(target, path string) {
	b.t.Helper()
	var session struct {
		ID string `json:"sessionId"`
	}
	b.call("", "Target.attachToTarget", map[string]any{"targetId": target, "flatten": true}, &session)
	b.call(session.ID, "Emulation.setDeviceMetricsOverride", map[string]any{"width": 280, "height": 250, "deviceScaleFactor": 2, "mobile": false}, nil)
	var out struct{ Data []byte }
	b.call(session.ID, "Page.captureScreenshot", map[string]any{"format": "png"}, &out)
	if err := os.WriteFile(path, out.Data, 0o600); err != nil {
		b.t.Fatal(err)
	}
}

func (b *browser) attach(target string) func(js string) string {
	b.t.Helper()
	var session struct {
		ID string `json:"sessionId"`
	}
	b.call("", "Target.attachToTarget", map[string]any{"targetId": target, "flatten": true}, &session)
	return func(js string) string {
		b.t.Helper()
		var out struct {
			Result struct {
				Value any `json:"value"`
			} `json:"result"`
			Exception *struct {
				Text      string `json:"text"`
				Exception struct {
					Description string `json:"description"`
				} `json:"exception"`
			} `json:"exceptionDetails"`
		}
		b.call(session.ID, "Runtime.evaluate", map[string]any{"expression": js, "awaitPromise": true, "returnByValue": true, "userGesture": true}, &out)
		if out.Exception != nil {
			b.t.Fatalf("in page: %s %s", out.Exception.Text, out.Exception.Exception.Description)
		}
		return fmt.Sprint(out.Result.Value)
	}
}

// allowUserScripts is the switch on the extension's page. Only the test's own
// throwaway profile is ever touched.
func (b *browser) allowUserScripts(extension string, on bool) {
	b.t.Helper()
	target, run := b.page("chrome://extensions/")
	eventually(b.t, "chrome://extensions", func() bool { return run("typeof chrome.developerPrivate") == "object" })
	run("chrome.developerPrivate.updateProfileConfiguration({inDeveloperMode: true})")
	run(fmt.Sprintf("chrome.developerPrivate.updateExtensionConfiguration({extensionId: %q, userScriptsAccess: %t})", extension, on))
	b.call("", "Target.closeTarget", map[string]any{"targetId": target}, nil)
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("never happened: %s", what)
}

// aos is the real program with its own config folder and home.
type aos struct {
	t    *testing.T
	exe  string
	home string
	env  []string
}

func newAOS(t *testing.T, exe string, extra ...string) *aos {
	home := t.TempDir()
	a := &aos{t: t, exe: exe, home: home, env: append([]string{
		"HOME=" + home, "PATH=" + os.Getenv("PATH"), "AOS_CONFIG_DIR=" + filepath.Join(home, "config"),
		"AOS_NO_SKILL_AUTOINSTALL=1", "AOS_HOST=local", "AOS_BROWSER_EXT_PORT=0",
	}, extra...)}
	t.Cleanup(func() { _ = a.command("browser-ext", "uninstall", "--all").Run() })
	return a
}

func (a *aos) dir(parts ...string) string {
	return filepath.Join(append([]string{a.home, "config", "browser-ext"}, parts...)...)
}

func (a *aos) command(args ...string) *exec.Cmd {
	cmd := exec.Command(a.exe, args...)
	cmd.Env = a.env
	return cmd
}

func (a *aos) try(stdin string, args ...string) (stdout, stderr string, code int) {
	a.t.Helper()
	cmd := a.command(append([]string{"browser-ext"}, args...)...)
	var out, errs strings.Builder
	cmd.Stdin, cmd.Stdout, cmd.Stderr = strings.NewReader(stdin), &out, &errs
	err := cmd.Run()
	if _, exited := err.(*exec.ExitError); err != nil && !exited {
		a.t.Fatal(err)
	}
	return strings.TrimSpace(out.String()), strings.TrimSpace(errs.String()), cmd.ProcessState.ExitCode()
}

func (a *aos) run(args ...string) string {
	a.t.Helper()
	out, errs, code := a.try("", args...)
	if code != 0 {
		a.t.Fatalf("aos browser-ext %q: exit %d\n%s\n%s", args, code, out, errs)
	}
	return out
}

func (a *aos) fails(code int, message string, args ...string) {
	a.t.Helper()
	out, errs, got := a.try("", args...)
	if got != code || !strings.Contains(errs, message) {
		a.t.Errorf("aos browser-ext %q: exit %d (want %d), stderr %q (want %q), stdout %q", args, got, code, errs, message, out)
	}
}

func (a *aos) json(out any, args ...string) {
	a.t.Helper()
	text := a.run(args...)
	if err := json.Unmarshal([]byte(text), out); err != nil {
		a.t.Fatalf("%q: %v\n%s", args, err, text)
	}
}
