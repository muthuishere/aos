package groups

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/muthuishere/aos/internal/cli"
)

func TestResponsibleAppIsTheOneUnderLaunchd(t *testing.T) {
	type proc struct {
		parent int
		path   string
	}
	cases := []struct {
		name  string
		procs map[int]proc
		want  permissionApp
		ok    bool
	}{
		{"klark pane, with claude running from its own .app", map[int]proc{
			10: {9, "/usr/local/bin/aos"}, 9: {8, "/bin/zsh"},
			8: {7, "/Users/me/.local/share/claude/versions/claude.app/Contents/MacOS/claude"},
			7: {6, "/bin/zsh"}, 6: {1, "/Users/me/.local/bin/klark"},
		}, permissionApp{"klark", "/Users/me/.local/bin/klark"}, true},
		{"terminal app, through root's login", map[int]proc{
			10: {9, "/usr/local/bin/aos"}, 9: {8, "/bin/zsh"}, 8: {7, "/usr/bin/login"},
			7: {1, "/Applications/Ghostty.app/Contents/MacOS/ghostty"},
		}, permissionApp{"Ghostty", "/Applications/Ghostty.app"}, true},
		{"a helper .app inside the app", map[int]proc{
			10: {1, "/Applications/Visual Studio Code.app/Contents/Frameworks/Code Helper.app/Contents/MacOS/Code Helper"},
		}, permissionApp{"Visual Studio Code", "/Applications/Visual Studio Code.app"}, true},
		{"aos started by launchd", map[int]proc{10: {1, "/usr/local/bin/aos"}},
			permissionApp{"aos", "/usr/local/bin/aos"}, true},
		{"chain cannot be read to the top", map[int]proc{10: {9, "/usr/local/bin/aos"}}, permissionApp{}, false},
		{"no path for the top process", map[int]proc{10: {1, ""}}, permissionApp{}, false},
		{"loop", map[int]proc{10: {9, "/a"}, 9: {10, "/b"}}, permissionApp{}, false},
	}
	for _, tc := range cases {
		got, ok := responsibleApp(10,
			func(pid int) int { return tc.procs[pid].parent },
			func(pid int) string { return tc.procs[pid].path })
		if got != tc.want || ok != tc.ok {
			t.Errorf("%s: got %+v %v, want %+v %v", tc.name, got, ok, tc.want, tc.ok)
		}
	}
}

func TestDoctorSummaryIsOneLine(t *testing.T) {
	ok := checkResult{Name: "host", Status: statusOK}
	if got := doctorSummary([]checkResult{ok, ok}); got != "aos doctor: all good (2 checks)" {
		t.Errorf("summary = %q", got)
	}
	got := doctorSummary([]checkResult{ok, {Name: "video", Status: statusWarn}})
	if !strings.Contains(got, "video") || strings.Contains(got, "\n") || strings.Contains(got, "all good") {
		t.Errorf("a warning should be named, on the same line: %q", got)
	}
}

func TestDoctorOnlyPicksChecks(t *testing.T) {
	c := doctorCtx("linux", nil)
	if err := runDoctor(c, []string{"--only=display, registry", "--json"}); err != nil {
		t.Fatal(err)
	}
	var got []checkResult
	if err := json.Unmarshal(c.Stdout.(*bytes.Buffer).Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Name != "display" || got[1].Name != "registry" {
		t.Fatalf("results = %+v", got)
	}
	if err := runDoctor(c, []string{"--only=nope"}); err == nil {
		t.Fatal("want an error for an unknown check")
	}
}

// Each check must report the name it is listed under: the page matches a
// re-check to its card by that name.
func TestDoctorChecksReportTheirListedName(t *testing.T) {
	for _, check := range append(append([]doctorCheck{}, doctorChecks...), grantChecks...) {
		c := doctorCtx("linux", map[string]string{"AOS_TELEMETRY": "off", "AOS_HOST": "local"})
		if got := check.run(c); got.Name != check.name {
			t.Errorf("check %q reports as %q", check.name, got.Name)
		}
	}
}

// Without a screen to put the page on, a failure must stay text and return.
func TestDoctorPageNeedsAPersonAtAScreen(t *testing.T) {
	display := map[string]string{"DISPLAY": ":0", "AOS_HOST": "local"}
	cases := []struct {
		name, goos, source string
		env                map[string]string
		want               bool
	}{
		{"mac terminal", "darwin", "cli", map[string]string{"AOS_HOST": "local"}, true},
		{"linux desktop", "linux", "cli", display, true},
		{"linux server", "linux", "cli", map[string]string{"AOS_HOST": "local"}, false},
		{"over SSH", "darwin", "cli", map[string]string{"AOS_HOST": "local", "SSH_CONNECTION": "x"}, false},
		{"over MCP", "darwin", "mcp", map[string]string{"AOS_HOST": "local"}, false},
	}
	for _, tc := range cases {
		c := doctorCtx(tc.goos, tc.env)
		c.Source = tc.source
		if got := doctorOpener(c) != nil; got != tc.want {
			t.Errorf("%s: page = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestDoctorNoBrowserKeepsTheTable(t *testing.T) {
	c := doctorCtx("linux", map[string]string{"DISPLAY": ":0"})
	c.Source = "cli"
	c.Registry.Add(&cli.Command{Group: "file", Name: "read", Summary: "Duplicate"})
	err := runDoctor(c, []string{"--only=registry", "--no-browser"})
	var exit *cli.ExitError
	if !errors.As(err, &exit) || exit.Code != 1 {
		t.Fatalf("err = %v, want exit 1", err)
	}
	if out := c.Stdout.(*bytes.Buffer).String(); !strings.Contains(out, "fail registry") || !strings.Contains(out, "To fix:") {
		t.Fatalf("output = %q", out)
	}
}

func TestDoctorButtonsOpenTheRightPane(t *testing.T) {
	c := doctorCtx("darwin", nil)
	for check, want := range map[string]string{
		"accessibility":    "x-apple.systempreferences:com.apple.preference.security?Privacy_Accessibility",
		"screen recording": "x-apple.systempreferences:com.apple.preference.security?Privacy_ScreenCapture",
		"video":            "x-apple.systempreferences:com.apple.preference.security?Privacy_ScreenCapture",
	} {
		if got := fixActionFor(c, check); got.target != want || got.request == nil {
			t.Errorf("%s: %+v", check, got)
		}
	}
	for _, goos := range []string{"darwin", "linux", "windows"} {
		for _, check := range doctorChecks {
			if got := fixActionFor(doctorCtx(goos, nil), check.name); got.target == "" || got.button == "" {
				t.Errorf("%s/%s has no button", goos, check.name)
			}
			if fixAbout[check.name] == "" {
				t.Errorf("%s has no plain explanation", check.name)
			}
		}
	}
}

// fixHarness is a fix page whose checks, opener and clock are the test's.
type fixHarness struct {
	*fixServer
	t      *testing.T
	url    string
	mu     sync.Mutex
	status map[string]checkStatus
	asked  [][]string
	opened []string
	failed error
	done   chan struct{}
	got    fixOutcome
	err    error
}

func startFix(t *testing.T, idle time.Duration, checks ...string) *fixHarness {
	t.Helper()
	h := &fixHarness{t: t, status: map[string]checkStatus{}, done: make(chan struct{})}
	h.fixServer = &fixServer{
		interval: 5 * time.Millisecond, idle: idle, grace: 200 * time.Millisecond,
		open: func(target string) error {
			h.mu.Lock()
			defer h.mu.Unlock()
			h.opened = append(h.opened, target)
			return nil
		},
		recheck: func(_ context.Context, names []string) ([]checkResult, error) {
			h.mu.Lock()
			defer h.mu.Unlock()
			h.asked = append(h.asked, names)
			var out []checkResult
			for _, name := range names {
				out = append(out, checkResult{Name: name, Status: h.status[name]})
			}
			return out, h.failed
		},
	}
	for _, name := range checks {
		h.status[name] = statusFail
		h.cards = append(h.cards, &fixCard{Check: name, fix: fixAction{target: "pane:" + name}})
	}
	listener, url, err := h.start()
	if err != nil {
		t.Fatal(err)
	}
	h.url = url
	go func() {
		defer close(h.done)
		h.got, h.err = h.run(context.Background(), listener)
	}()
	return h
}

func (h *fixHarness) set(name string, status checkStatus) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.status[name] = status
}

func (h *fixHarness) at(path string) string { return strings.Replace(h.url, "/?", path+"?", 1) }

type fixState struct {
	Cards   []fixCard
	Outcome fixOutcome
}

func (h *fixHarness) state() (fixState, error) {
	var s fixState
	resp, err := http.Get(h.at("/state"))
	if err != nil {
		return s, err
	}
	defer resp.Body.Close()
	return s, json.NewDecoder(resp.Body).Decode(&s)
}

func (h *fixHarness) wait(want fixOutcome) {
	h.t.Helper()
	select {
	case <-h.done:
	case <-time.After(10 * time.Second):
		h.t.Fatal("the server was left running")
	}
	if h.got != want {
		h.t.Fatalf("outcome = %q (%v), want %q", h.got, h.err, want)
	}
	if _, err := http.Get(h.url); err == nil {
		h.t.Fatal("the port still answers after the server ended")
	}
}

func TestFixPageTurnsACardGreenThenStopsWhenAllPass(t *testing.T) {
	h := startFix(t, time.Minute, "one", "two")
	h.set("one", statusOK)
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		s, err := h.state()
		if err != nil {
			t.Fatal(err)
		}
		if s.Cards[0].Fixed && !s.Cards[1].Fixed && s.Outcome == fixRunning {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("card did not turn green: %+v", s)
		}
	}
	h.set("two", statusWarn) // a warning is usable, so it counts as fixed

	// The page must get to see the end, not a dead port.
	for {
		s, err := h.state()
		if err != nil {
			t.Fatalf("the server stopped before the page saw the outcome: %v", err)
		}
		if s.Outcome == fixDone {
			break
		}
	}
	h.wait(fixDone)

	if last := h.asked[len(h.asked)-1]; len(last) != 1 || last[0] != "two" {
		t.Errorf("last re-check ran %v; a fixed check must not run again", last)
	}
}

// An open tab polls for ever. That must not count as activity.
func TestFixPageStopsWhenIdleEvenWhileATabPolls(t *testing.T) {
	const idle = 300 * time.Millisecond
	started := time.Now()
	h := startFix(t, idle, "one")
	go func() {
		for {
			if _, err := h.state(); err != nil {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	h.wait(fixIdled)
	if took := time.Since(started); took < idle {
		t.Errorf("stopped after %v, before the idle time", took)
	}
}

func TestFixPageButtonRestartsTheIdleClock(t *testing.T) {
	h := startFix(t, time.Minute, "one")
	h.fixServer.mu.Lock()
	h.lastActive = time.Now().Add(-30 * time.Second)
	h.fixServer.mu.Unlock()
	if _, err := h.state(); err != nil {
		t.Fatal(err)
	}
	if h.idleFor() < 30*time.Second {
		t.Error("polling restarted the idle clock")
	}
	resp, err := http.Post(h.at("/fix/0"), "", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if h.idleFor() > 10*time.Second {
		t.Error("a click did not restart the idle clock")
	}
	h.set("one", statusOK)
	h.wait(fixDone)
}

func TestFixPageStopsWhenChecksCannotRun(t *testing.T) {
	h := startFix(t, time.Minute, "one")
	h.mu.Lock()
	h.failed = errors.New("no such program")
	h.mu.Unlock()
	h.wait(fixBroken)
	if h.err == nil || !strings.Contains(h.err.Error(), "no such program") {
		t.Errorf("err = %v, want the cause", h.err)
	}
}

func TestFixPageButtonAsksThenOpensOnlyItsOwnTarget(t *testing.T) {
	h := startFix(t, time.Minute, "one")
	asked := make(chan int, 1)
	h.cards[0].fix.request = func() error {
		h.mu.Lock()
		defer h.mu.Unlock()
		asked <- len(h.opened)
		return errors.New("denied") // the usual answer: the person has not decided yet
	}
	post := func(url, host string) int {
		req, _ := http.NewRequest("POST", url, nil)
		if host != "" {
			req.Host = host
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, resp.Body)
		return resp.StatusCode
	}
	if got := post(h.at("/fix/0"), "evil.example:80"); got != http.StatusForbidden {
		t.Errorf("foreign Host: %d", got)
	}
	if got := post(strings.Split(h.at("/fix/0"), "?")[0], ""); got != http.StatusForbidden {
		t.Errorf("no token: %d", got)
	}
	if got := post(h.at("/fix/7"), ""); got != http.StatusNotFound {
		t.Errorf("unknown card: %d", got)
	}
	if got := post(h.at("/fix/0"), ""); got != http.StatusNoContent {
		t.Errorf("click: %d", got)
	}
	if before := <-asked; before != 0 {
		t.Error("the pane opened before macOS was asked")
	}
	h.mu.Lock()
	if len(h.opened) != 1 || h.opened[0] != "pane:one" {
		t.Errorf("opened %v", h.opened)
	}
	h.mu.Unlock()
	h.set("one", statusOK)
	h.wait(fixDone)
}

// No browser to open means nobody will see the page: print the fixes instead.
func TestFixPageFallsBackToTextWhenNothingOpens(t *testing.T) {
	c := doctorCtx("linux", nil)
	server := &fixServer{
		cards: []*fixCard{{Check: "windows", Remedy: "install wmctrl"}},
		open:  func(string) error { return errUnsupported },
	}
	err := serveFixPage(c, server)
	var exit *cli.ExitError
	if !errors.As(err, &exit) || exit.Code != 1 {
		t.Fatalf("err = %v, want exit 1", err)
	}
	if out := c.Stdout.(*bytes.Buffer).String(); !strings.Contains(out, "install wmctrl") {
		t.Fatalf("output = %q", out)
	}
}
