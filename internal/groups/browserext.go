package groups

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/muthuishere/aos/internal/appbridge"
	"github.com/muthuishere/aos/internal/browserext"
	"github.com/muthuishere/aos/internal/cli"
)

// browser-ext runs scripts in, and opens tabs of, a browser the person uses,
// through the aos extension they loaded into it once (ADR 0009). `aos tab`
// stays what it is: accessibility only, nothing to install.

const (
	browserExtPort = 14330 // tried first; another free one is used when taken

	exitNoTab        = 3 // no such tab, or a --timeout was reached
	exitNeedsPerson  = 6 // the extension is not there, or may not run scripts
	browserTarget    = "[--name=<name>]"
	browserScriptArg = "<js | - | --file=<f.js> | --recipe=<name>> [--input=<json>] [--tab=<id|text>]"
)

// browserExtWait is how long a command waits for a browser to notice that the
// server is up again.
var browserExtWait = 8 * time.Second

// browserExtTell is when a command says that it is waiting for a browser.
var browserExtTell = 4 * time.Second

func init() {
	register(func(r *cli.Registry) {
		r.Describe("browser-ext", "Run scripts in the pages of your own browser, through the aos extension")
		r.Add(
			&cli.Command{
				Group: "browser-ext", Name: "install",
				Summary:  "Show a person how to load the extension, into any browser and as many as they like",
				Args:     "[--no-wait] [--timeout=5m] [--json]",
				Examples: []string{"aos browser-ext install", "aos browser-ext install --no-wait   # only print the folder and the steps"},
				Run:      runBrowserInstall,
			},
			&cli.Command{
				Group: "browser-ext", Name: "uninstall",
				Summary:  "Remove the extension from a browser, or everything with --all",
				Args:     browserTarget + " [--all]",
				Examples: []string{"aos browser-ext uninstall --name=work", "aos browser-ext uninstall --all"},
				Run:      runBrowserUninstall,
			},
			&cli.Command{
				Group: "browser-ext", Name: "status",
				Summary:  "Show the browsers by name, the server and the open listeners (starts nothing)",
				Args:     "[--json]",
				Examples: []string{"aos browser-ext status --json"},
				Run:      runBrowserStatus,
			},
			&cli.Command{
				Group: "browser-ext", Name: "tabs",
				Summary:  "List the tabs of every connected browser: id, title, URL",
				Args:     browserTarget + " [--json]",
				Examples: []string{"aos browser-ext tabs --json"},
				Run:      runBrowserTabs,
			},
			&cli.Command{
				Group: "browser-ext", Name: "open",
				Summary:  "Open a URL in a new tab, in the background, and print the tab's id once it loaded",
				Args:     "<url> [--focus] [--no-wait] " + browserTarget + " [--json]",
				Examples: []string{"aos browser-ext open https://example.com", "aos browser-ext open https://example.com --name=work --focus"},
				Run:      runBrowserOpen,
			},
			&cli.Command{
				Group: "browser-ext", Name: "exec",
				Summary: "Run JavaScript in a page and print its value",
				Args:    browserScriptArg + " [--timeout=30s] " + browserTarget + " [--json]",
				Examples: []string{
					"aos browser-ext exec 'document.title'",
					"aos browser-ext exec 'const r = await fetch(\"/api/me\"); return r.json()' --tab=example.com",
					"aos browser-ext exec --file=scrape.js --input='{\"page\": 2}' --tab=1234 --json",
					"aos browser-ext exec --recipe=tables --tab=example.com",
				},
				Run: runBrowserExec,
			},
			&cli.Command{
				Group: "browser-ext", Name: "listen",
				Summary:  "Run a script that calls emit(value), and print a JSON line per event until it ends",
				Blocking: true,
				Args:     browserScriptArg + " [--count=<n>] [--timeout=<d>] [--follow] " + browserTarget,
				Examples: []string{
					"aos browser-ext listen --recipe=clicks --tab=example.com --count=1",
					"aos browser-ext listen 'addEventListener(\"hashchange\", () => emit(location.href), {signal})' --timeout=5m",
					"aos browser-ext listen --recipe=console --follow   # also on the pages the tab goes to",
				},
				Run: runBrowserListen,
			},
			&cli.Command{
				Group: "browser-ext", Name: "unlisten",
				Summary:  "End a listener that another command started; its page is cleaned up",
				Args:     "<id> | --all",
				Examples: []string{"aos browser-ext unlisten 3f2a", "aos browser-ext unlisten --all"},
				Run:      runBrowserUnlisten,
			},
			&cli.Command{
				Group: "browser-ext", Name: "recipes",
				Summary:  "List the ready scripts for exec and listen, and where to add your own",
				Args:     "[--json]",
				Examples: []string{"aos browser-ext recipes"},
				Run:      runBrowserRecipes,
			},
			&cli.Command{
				// What every command starts when it needs it; not for people.
				Group: "browser-ext", Name: "server", Hidden: true, Blocking: true,
				Summary:  "The local server between aos and the browsers",
				Args:     "[--idle=300]",
				Examples: []string{"aos browser-ext server"},
				Run:      runBrowserServer,
			},
		)
	})
}

func browserExtDir(c *cli.Ctx) string { return filepath.Join(cli.ConfigDir(c.Env), "browser-ext") }

// ---- server ----

// browserExtSetting reads an option from the environment
// (AOS_BROWSER_EXT_IDLE), then the config file (browser-ext-idle).
func browserExtSetting(c *cli.Ctx, name string) string {
	if v := strings.TrimSpace(c.Env("AOS_BROWSER_EXT_" + strings.ToUpper(name))); v != "" {
		return v
	}
	return cli.ReadConfig(c.Env)["browser-ext-"+name]
}

// seconds reads "300" or "5m". 0 turns the limit off.
func seconds(flag, value string, fallback time.Duration) (time.Duration, error) {
	if value == "" {
		return fallback, nil
	}
	if n, err := strconv.Atoi(value); err == nil && n >= 0 {
		return time.Duration(n) * time.Second, nil
	}
	d, err := time.ParseDuration(value)
	if err != nil || d < 0 {
		return 0, fmt.Errorf("%s must be a duration like 30s or 5m, got %q", flag, value)
	}
	return d, nil
}

func runBrowserServer(c *cli.Ctx, args []string) error {
	set, err := parseArgs(args, "idle")
	if err != nil {
		return err
	}
	if err := set.Reject("idle"); err != nil {
		return err
	}
	idle, err := seconds("idle", set.String("idle", browserExtSetting(c, "idle")), appbridge.DefaultIdle)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	err = serveBrowserExt(ctx, c, idle)
	if err != nil {
		// Nobody reads this process's stderr; the command that started it
		// names this file when it gives up waiting.
		_ = os.WriteFile(filepath.Join(browserExtDir(c), "server.log"), []byte(time.Now().Format(time.RFC3339)+" "+err.Error()+"\n"), 0o600)
	}
	return err
}

func serveBrowserExt(ctx context.Context, c *cli.Ctx, idle time.Duration) error {
	dir := browserExtDir(c)
	if err := appbridge.EnsureDir(dir); err != nil {
		return err
	}
	release, err := appbridge.Lock(ctx, dir)
	if errors.Is(err, appbridge.ErrRunning) {
		return nil // another first command was faster; its server serves both
	}
	if err != nil {
		return err
	}
	defer release()
	token, err := appbridge.Token(dir)
	if err != nil {
		return err
	}
	first := browserExtPort
	if v := browserExtSetting(c, "port"); v != "" {
		if first, err = strconv.Atoi(v); err != nil || first < 0 || first > 65535 {
			return fmt.Errorf("browser-ext-port must be a port number, got %q", v)
		}
	}
	listener, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(first)))
	if err != nil {
		if listener, err = net.Listen("tcp", "127.0.0.1:0"); err != nil {
			return err
		}
	}
	defer listener.Close()
	port := listener.Addr().(*net.TCPAddr).Port

	if browserext.Unpacked(dir) {
		// Also brings an extension from an older aos up to date; browsers that
		// run the old one are told to reload it when they connect.
		if err := browserext.Unpack(dir); err != nil {
			return err
		}
		if err := browserext.WriteConfig(dir, port, token); err != nil {
			return err
		}
	}
	server := appbridge.NewServer(appbridge.Options{
		Dir: dir, Token: token, Version: c.Version, Idle: idle,
		Origins: []string{browserext.Origin},
		Builds:  map[string]string{browserext.App: browserext.Build()},
		Alive:   func(i appbridge.Instance) bool { return browserext.Running(c.GOOS, c.Env, i) },
	})
	if err := appbridge.WriteAddress(dir, appbridge.Address{Port: port, PID: os.Getpid(), Version: c.Version, Started: time.Now()}); err != nil {
		return err
	}
	defer appbridge.RemoveAddress(dir, os.Getpid())
	return server.Serve(ctx, listener)
}

// startBrowserServer runs `aos browser-ext server` on its own, without this
// command's terminal or pipes. Tests replace it.
var startBrowserServer = func(c *cli.Ctx) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	// The server belongs on this machine whatever AOS_HOST says: the command
	// that needs it has already been sent to the right one.
	cmd := exec.Command(exe, "--host=local", "browser-ext", "server")
	dir := browserExtDir(c)
	if err := appbridge.EnsureDir(dir); err != nil {
		return err
	}
	cmd.Dir = dir // not a folder the person may want to delete
	appbridge.Detach(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

func browserServer(ctx context.Context, c *cli.Ctx) (*appbridge.Client, error) {
	dir := browserExtDir(c)
	client, err := appbridge.Ensure(ctx, dir, c.Version, func() error { return startBrowserServer(c) })
	if err != nil {
		if data, e := os.ReadFile(filepath.Join(dir, "server.log")); e == nil {
			err = fmt.Errorf("%w\nlast message of the server: %s", err, strings.TrimSpace(string(data)))
		}
	}
	return client, err
}

// ---- which browser ----

// parseBrowserArgs is parseArgs for a command that acts in a browser.
func parseBrowserArgs(args []string, valueFlags ...string) (*argSet, error) {
	set, err := parseArgs(args, append(valueFlags, "name", "instance", "browser", "profile")...)
	if err == nil && (set.Has("browser") || set.Has("profile")) {
		err = fmt.Errorf("--browser and --profile are gone: a browser goes by the name in the extension's popup, --name=<name> (`aos browser-ext status` lists them)")
	}
	return set, err
}

// browserTargetOf reads --name, a name or an ID. --instance is what it was
// called before v0.26.0.
func browserTargetOf(set *argSet) appbridge.Target {
	name := set.String("name", set.String("instance", ""))
	return appbridge.Target{App: browserext.App, ID: strings.Join(strings.Fields(name), "-")}
}

const browserNotSetUp = "no browser has the aos extension yet; a person sets it up once with `aos browser-ext install`"

// browserRequest asks the browser that the flags name.
func browserRequest(ctx context.Context, c *cli.Ctx, set *argSet, method string, params any, timeout time.Duration) (appbridge.Response, error) {
	req, err := newBrowserRequest(set, method, params, timeout)
	if err != nil {
		return appbridge.Response{}, err
	}
	client, err := browserClient(ctx, c)
	if err != nil {
		return appbridge.Response{}, err
	}
	defer tellWaiting(ctx, c, client, req.Target)()
	if p, ok := params.(map[string]any); ok {
		if err := aimAtTab(ctx, client, &req, p); err != nil {
			return appbridge.Response{}, err
		}
	}
	resp, err := client.Request(ctx, req)
	return resp, browserError(err, resp.Instance, req.Target)
}

func newBrowserRequest(set *argSet, method string, params any, timeout time.Duration) (appbridge.Request, error) {
	raw, err := json.Marshal(params)
	return appbridge.Request{
		Target: browserTargetOf(set), Method: method, Params: raw,
		Timeout: timeout.Milliseconds(), Wait: browserExtWait.Milliseconds(),
	}, err
}

// tellWaiting says, once and on stderr, which browsers a command waits for when
// that takes a while. Call what it returns when the command has its answer.
func tellWaiting(ctx context.Context, c *cli.Ctx, client *appbridge.Client, target appbridge.Target) func() {
	ctx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		select {
		case <-ctx.Done():
			return
		case <-time.After(browserExtTell):
		}
		st, err := client.Status(ctx)
		var names []string
		for _, i := range st.Instances {
			if target.Matches(i) && i.Expected {
				names = append(names, instanceName(i))
			}
		}
		if err == nil && len(names) > 0 {
			sort.Strings(names)
			c.Warnf("aos: waiting for %s to connect, up to a minute; in that browser, a click on the aos icon and \"Connect now\" does it at once\n", strings.Join(names, ", "))
		}
	}()
	return func() { stop(); <-done }
}

// browserClient starts the server unless no browser could possibly answer.
func browserClient(ctx context.Context, c *cli.Ctx) (*appbridge.Client, error) {
	if !browserext.Unpacked(browserExtDir(c)) {
		return nil, &cli.ExitError{Code: exitNeedsPerson, Message: browserNotSetUp}
	}
	return browserServer(ctx, c)
}

// browserError turns a bridge error into a message with the way out, and an
// exit code. The bridge error stays reachable with errors.As.
func browserError(err error, inst *appbridge.Instance, t appbridge.Target) error {
	var e *appbridge.Error
	if !errors.As(err, &e) {
		return err
	}
	out := &browserFailure{err: e, code: 1, message: e.Message}
	switch e.Code {
	case "script":
		// Where it was thrown; aos's own wrapper is not the person's business.
		for _, line := range strings.Split(e.Stack, "\n") {
			line = strings.TrimSpace(line)
			if !strings.HasPrefix(line, "at ") {
				continue
			}
			if _, where, ours := strings.Cut(line, ".__aos_"); ours {
				if _, where, ok := strings.Cut(where, " ("); ok {
					out.message += "\n  at " + strings.TrimSuffix(where, ")")
				}
				break
			}
			out.message += "\n  " + line
		}
	case "no_tab":
		out.code = exitNoTab
	case appbridge.CodeTimeout:
		out.code = exitNoTab
		out.message = e.Message + "; the script may still be running in the page (--timeout gives it longer)"
	case "ambiguous_tab":
		out.code = exitAmbiguous
		out.message = e.Message + "\nPass one id with --tab."
	case appbridge.CodeAmbiguous:
		out.code = exitAmbiguous
		out.message = e.Message + "\nPick one with --name."
	case appbridge.CodeManual:
		out.code = exitNeedsPerson
		out.message = "this browser connects only by hand: a person clicks the aos icon in its toolbar (or in the puzzle menu) and \"Connect now\""
	case appbridge.CodeNoInstance:
		out.code = exitNeedsPerson
		out.message = "no browser is connected"
		if t.ID != "" {
			out.message = fmt.Sprintf("no connected browser is named %q", t.ID)
		}
		out.message += ": it is not running, the extension is not in it, or it was set to connect only by hand (its aos icon, Connect now). `aos browser-ext status` lists the names"
	case appbridge.CodeUnsupported, "scripts_not_allowed":
		out.code = exitNeedsPerson
		out.message = "this browser does not let aos run scripts yet: a person turns on \"Allow user scripts\" at chrome://extensions/?id=" + browserext.ExtensionID
		if inst != nil && inst.Labels["browser_version"] != "" {
			out.message += " (browser version " + inst.Labels["browser_version"] + "; before 138 it is \"Developer mode\")"
		}
	}
	return out
}

// browserFailure is a failed request: how it is shown, and what it was.
type browserFailure struct {
	err     *appbridge.Error
	code    int
	message string
}

func (f *browserFailure) Error() string { return f.message }
func (f *browserFailure) Unwrap() []error {
	return []error{f.err, &cli.ExitError{Code: f.code, Message: f.message}}
}

// printBrowserJSON writes JSON as it is: page text is full of < and &.
func printBrowserJSON(w io.Writer, v any, indent bool) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	if indent {
		enc.SetIndent("", "  ")
	}
	return enc.Encode(v)
}

type browserTab struct {
	ID       int    `json:"id"`
	Title    string `json:"title"`
	URL      string `json:"url"`
	Active   bool   `json:"active"`
	Window   int    `json:"window"`
	Status   string `json:"status"`
	Complete bool   `json:"complete,omitempty"`

	// Which browser has it, when tabs were listed.
	Instance string `json:"instance,omitempty"`
	Browser  string `json:"browser,omitempty"`
	Name     string `json:"name,omitempty"` // for --name
}

func belongTo(tabs []browserTab, i appbridge.Instance) {
	for n := range tabs {
		t := &tabs[n]
		t.Instance, t.Browser, t.Name = i.ID, i.Labels["browser"], instanceName(i)
	}
}

// browserTabs lists the tabs of every connected browser that the target can
// mean, one group per browser.
func browserTabs(ctx context.Context, client *appbridge.Client, target appbridge.Target) ([]browserTab, error) {
	// Browsers come back one by one after the server started; without the late
	// ones the answer would depend on their order.
	if err := client.Settle(ctx, target); err != nil {
		return nil, err
	}
	st, err := client.Status(ctx)
	if err != nil {
		return nil, err
	}
	var from []appbridge.Instance
	for _, i := range st.Instances {
		if target.Matches(i) && i.Connected {
			from = append(from, i)
		}
	}
	sort.SliceStable(from, func(a, b int) bool { return instanceName(from[a]) < instanceName(from[b]) })
	lists, errs := make([][]browserTab, len(from)), make([]error, len(from))
	var wg sync.WaitGroup
	for n, i := range from {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, err := client.Request(ctx, appbridge.Request{
				Target: appbridge.Target{App: browserext.App, ID: i.ID}, Method: "tabs", Timeout: (10 * time.Second).Milliseconds(),
			})
			if err == nil {
				err = json.Unmarshal(resp.Result, &lists[n])
			}
			if err != nil {
				errs[n] = fmt.Errorf("%s: %w", instanceName(i), err)
			}
			belongTo(lists[n], i)
		}()
	}
	wg.Wait()
	return slices.Concat(lists...), errors.Join(errs...)
}

// findBrowserTab finds the one tab that --tab means in all the browsers that
// the target can mean, by the same rules as the extension: an id, a whole
// URL, else a part of a URL or title.
func findBrowserTab(tabs []browserTab, which string) (browserTab, error) {
	var ids, whole, part []browserTab
	text := strings.ToLower(which)
	for _, t := range tabs {
		url := strings.ToLower(t.URL)
		if strconv.Itoa(t.ID) == which {
			ids = append(ids, t)
		}
		if url == text {
			whole = append(whole, t)
		}
		if strings.Contains(url, text) || strings.Contains(strings.ToLower(t.Title), text) {
			part = append(part, t)
		}
	}
	found := part
	if _, err := strconv.Atoi(which); err == nil {
		found = ids
	} else if len(whole) > 0 {
		found = whole
	}
	switch len(found) {
	case 0:
		return browserTab{}, &appbridge.Error{Code: "no_tab", Message: fmt.Sprintf("no tab matches %q in any connected browser", which)}
	case 1:
		return found[0], nil
	}
	var lines []string
	for _, t := range found {
		if slices.ContainsFunc(found, func(o browserTab) bool { return o.Name == t.Name && o.Instance != t.Instance }) {
			t.Name = t.Instance[:min(8, len(t.Instance))] // two browsers with one name
		}
		lines = append(lines, fmt.Sprintf("  %d  %s  --name=%s", t.ID, t.URL, t.Name))
	}
	return browserTab{}, &appbridge.Error{Code: "ambiguous_tab", Message: fmt.Sprintf("%d tabs match %q:\n%s", len(found), which, strings.Join(lines, "\n"))}
}

// aimAtTab makes the request mean the browser that has the tab. Only a named
// tab says which browser is meant; without one the person has to pick.
func aimAtTab(ctx context.Context, client *appbridge.Client, req *appbridge.Request, params map[string]any) error {
	which, _ := params["tab"].(string)
	if which == "" || which == "active" || req.Target.ID != "" {
		return nil
	}
	known := 0
	st, err := client.Status(ctx)
	if err != nil {
		return err
	}
	for _, i := range st.Instances {
		if req.Target.Matches(i) {
			known++
		}
	}
	if known < 2 { // one known browser: it looks for the tab itself
		return nil
	}
	tabs, err := browserTabs(ctx, client, req.Target)
	if err != nil {
		return err
	}
	if len(tabs) == 0 {
		return nil // nothing is connected: the request says so
	}
	tab, err := findBrowserTab(tabs, which)
	if err != nil {
		return browserError(err, nil, req.Target)
	}
	req.Target.ID, params["tab"] = tab.Instance, strconv.Itoa(tab.ID)
	req.Params, err = json.Marshal(params)
	return err
}

// ---- install ----

func runBrowserInstall(c *cli.Ctx, args []string) error {
	set, err := parseArgs(args, "timeout")
	if err != nil {
		return err
	}
	if err := set.Reject("timeout", "no-wait", "json"); err != nil {
		return err
	}
	wait, err := seconds("--timeout", set.String("timeout", ""), 5*time.Minute)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	dir := browserExtDir(c)
	if err := browserext.Unpack(dir); err != nil {
		return err
	}
	client, err := browserServer(ctx, c)
	if err != nil {
		return err
	}
	// A server that was already running has not seen the folder yet.
	if err := client.WriteConfig(func(port int, token string) error { return browserext.WriteConfig(dir, port, token) }); err != nil {
		return err
	}
	st, err := client.Status(ctx)
	if err != nil {
		return err
	}
	known, names := []string{}, []string{}
	for _, i := range st.Instances {
		known, names = append(known, i.ID), append(names, instanceName(i))
	}

	say := c.Printf
	if set.Has("json") {
		say = c.Warnf // keep stdout for the result
	}
	say("One extension for every browser: Chrome, Edge, Brave, Vivaldi, Chromium, and each profile you want. A person does this in each:\n")
	say("  1. Open chrome://extensions and turn on Developer mode (top right).\n")
	say("  2. Choose Load unpacked and pick this folder (on a Mac press Cmd+Shift+G and paste it):\n     %s\n", browserext.Dir(dir))
	say("  3. On the page that opens, give this browser a name and turn on \"Allow user scripts\".\n")
	if len(names) > 0 {
		sort.Strings(names)
		say("Already set up: %s\n", strings.Join(names, ", "))
	}
	if set.Has("no-wait") {
		if set.Has("json") {
			return writeJSON(c, map[string]any{"ok": false, "waiting": true, "folder": browserext.Dir(dir)})
		}
		return nil
	}

	say("Waiting for a new one (up to %s)...\n", wait)
	end := time.Now().Add(wait)
	inst, err := client.WaitNew(ctx, known, "", wait)
	if err != nil {
		return err
	}
	if !inst.Connected {
		return &cli.ExitError{Code: exitNoTab, Message: fmt.Sprintf("no new browser connected in %s; run the command again when someone is at the browser", wait)}
	}
	if !inst.Can("exec") {
		say("Connected. Now turn on \"Allow user scripts\".\n")
		if inst, err = client.WaitNew(ctx, known, "exec", time.Until(end)); err != nil {
			return err
		}
	}
	if !inst.Can("exec") {
		return &cli.ExitError{Code: exitNeedsPerson, Message: "connected, but \"Allow user scripts\" is still off: tabs and open work, exec and listen do not"}
	}
	if set.Has("json") {
		return writeJSON(c, map[string]any{"ok": true, "instance": inst})
	}
	c.Printf("Done: %s (the aos icon in that browser changes the name).\nTry: aos browser-ext tabs --name=%s\n", instanceName(inst), instanceName(inst))
	return nil
}

func runBrowserUninstall(c *cli.Ctx, args []string) error {
	set, err := parseBrowserArgs(args)
	if err != nil {
		return err
	}
	if err := set.Reject("name", "instance", "all"); err != nil {
		return err
	}
	dir := browserExtDir(c)
	if !browserext.Unpacked(dir) && len(appbridge.Known(dir)) == 0 {
		c.Println("nothing to remove: the extension was never set up here")
		return nil
	}
	ctx := context.Background()
	client, err := browserServer(ctx, c)
	if err != nil {
		return err
	}
	if !set.Has("all") {
		resp, err := browserRequest(ctx, c, set, "uninstall", nil, 10*time.Second)
		if err != nil {
			return err
		}
		if err := client.Forget(ctx, resp.Instance.ID); err != nil {
			return err
		}
		c.Printf("removed the extension from %s\n", instanceName(*resp.Instance))
		return nil
	}

	// Give every browser that was set up the time to come back, then take
	// what is there. What is not must be removed by hand.
	var left []string
	for _, known := range appbridge.Known(dir) {
		_, err := client.Request(ctx, appbridge.Request{
			Target: appbridge.Target{App: browserext.App, ID: known.ID}, Method: "uninstall",
			Timeout: 10000, Wait: browserExtWait.Milliseconds(),
		})
		if err != nil {
			left = append(left, instanceName(known))
			continue
		}
		c.Printf("removed the extension from %s\n", instanceName(known))
	}
	if err := client.Shutdown(ctx); err != nil {
		return err
	}
	release, err := appbridge.Lock(ctx, dir) // once it really stopped
	if err != nil {
		return err
	}
	defer func() {
		release()
		_ = os.Remove(filepath.Join(dir, "lock"))
		_ = os.Remove(dir) // only when empty: recipes are the person's own files
	}()
	for _, name := range []string{"token", "instances.json", "server.json", "server.log"} {
		_ = os.Remove(filepath.Join(dir, name))
	}
	if err := browserext.Remove(dir); err != nil {
		return err
	}
	if len(left) > 0 {
		c.Warnf("not running, so remove \"aos browser extension\" there at chrome://extensions (it can do nothing any more):\n  %s\n", strings.Join(left, "\n  "))
	}
	return nil
}

// ---- status ----

// instanceName is the name in the extension's popup, for --name.
func instanceName(i appbridge.Instance) string {
	if n := i.Labels["name"]; n != "" {
		return n
	}
	return i.ID[:min(8, len(i.ID))]
}

// browserStatus asks a running server; it never starts one.
func browserStatus(ctx context.Context, c *cli.Ctx) (appbridge.Status, bool, error) {
	client, err := appbridge.Dial(ctx, browserExtDir(c))
	if errors.Is(err, appbridge.ErrNotRunning) {
		return appbridge.Status{Instances: appbridge.Known(browserExtDir(c))}, false, nil
	}
	if err != nil {
		return appbridge.Status{}, false, err
	}
	st, err := client.Status(ctx)
	return st, err == nil, err
}

func runBrowserStatus(c *cli.Ctx, args []string) error {
	asJSON, err := jsonOnly("browser-ext status", args)
	if err != nil {
		return err
	}
	st, running, err := browserStatus(context.Background(), c)
	if err != nil {
		return err
	}
	if asJSON {
		out := map[string]any{"running": running, "installed": browserext.Unpacked(browserExtDir(c)), "instances": st.Instances}
		if st.Instances == nil {
			out["instances"] = []any{}
		}
		if running {
			out["server"] = map[string]any{
				"pid": st.PID, "port": st.Port, "version": st.Version, "started": st.Started,
				"idle_seconds": st.IdleSeconds, "idle_limit_seconds": st.IdleLimit, "active": st.Active,
			}
			out["listeners"] = st.Subscriptions
		}
		return writeJSON(c, out)
	}
	if running {
		c.Printf("server    running on 127.0.0.1:%d (pid %d), idle %ds, stops after %ds\n", st.Port, st.PID, st.IdleSeconds, st.IdleLimit)
	} else {
		c.Println("server    not running; the next command that needs it starts it")
	}
	if len(st.Instances) == 0 {
		c.Println("browsers  none; set one up with `aos browser-ext install`")
	}
	for _, i := range st.Instances {
		c.Printf("browser   %s  (%s)  %s\n", instanceName(i), i.ID[:min(8, len(i.ID))], instanceState(i, running))
	}
	for _, s := range st.Subscriptions {
		c.Printf("listener  %s  since %s\n", s.ID, s.Since.Format(time.TimeOnly))
	}
	return nil
}

func instanceState(i appbridge.Instance, running bool) string {
	switch {
	case !running && i.Manual():
		return "set up; connects only by hand"
	case !running:
		return "set up"
	case !i.Connected && i.Manual():
		return "not connected; connects only by hand (its aos icon, Connect now)"
	case !i.Connected && i.Expected:
		return "connecting"
	case !i.Connected:
		return "not connected (browser closed?)"
	case !i.Can("exec"):
		return "connected; \"Allow user scripts\" is off"
	}
	return "ready"
}

// ---- tabs and open ----

func runBrowserTabs(c *cli.Ctx, args []string) error {
	set, err := parseBrowserArgs(args)
	if err != nil {
		return err
	}
	if err := set.Reject("name", "instance", "json"); err != nil {
		return err
	}
	ctx := context.Background()
	client, err := browserClient(ctx, c)
	if err != nil {
		return err
	}
	told := tellWaiting(ctx, c, client, browserTargetOf(set))
	tabs, err := browserTabs(ctx, client, browserTargetOf(set))
	told()
	if err != nil {
		if len(tabs) == 0 {
			return err
		}
		c.Warnf("aos: %v\n", err) // the other browsers did answer
	}
	if len(tabs) == 0 { // this one waits for a browser, and says what is wrong
		resp, err := browserRequest(ctx, c, set, "tabs", nil, 10*time.Second)
		if err != nil {
			return err
		}
		tabs = []browserTab{}
		if err := json.Unmarshal(resp.Result, &tabs); err != nil {
			return err
		}
		belongTo(tabs, *resp.Instance)
	}
	if set.Has("json") {
		return printBrowserJSON(c.Stdout, tabs, true)
	}
	several := tabs != nil && slices.ContainsFunc(tabs, func(t browserTab) bool { return t.Instance != tabs[0].Instance })
	group := ""
	for _, t := range tabs {
		if several && t.Instance != group {
			group = t.Instance
			c.Printf("%s  (%s)\n", t.Name, group[:min(8, len(group))])
		}
		mark := " "
		if t.Active {
			mark = "*"
		}
		c.Printf("%s %-11d %-40s %s\n", mark, t.ID, shorten(t.Title, 40), t.URL)
	}
	return nil
}

func shorten(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

func runBrowserOpen(c *cli.Ctx, args []string) error {
	set, err := parseBrowserArgs(args)
	if err != nil {
		return err
	}
	if err := set.Reject("name", "instance", "focus", "no-wait", "json"); err != nil {
		return err
	}
	if len(set.Rest) != 1 {
		return fmt.Errorf("usage: aos browser-ext open <url>")
	}
	url := set.Rest[0]
	if !strings.Contains(url, ":") || strings.HasPrefix(url, "localhost:") {
		scheme := "https://"
		if strings.HasPrefix(url, "localhost") {
			scheme = "http://"
		}
		url = scheme + url
	}
	params := map[string]any{"url": url, "focus": set.Has("focus"), "wait": !set.Has("no-wait")}
	ctx := context.Background()
	resp, err := browserRequest(ctx, c, set, "open", params, 45*time.Second)
	if err != nil {
		return err
	}
	var tab browserTab
	if err := json.Unmarshal(resp.Result, &tab); err != nil {
		return err
	}
	if set.Has("json") {
		return printBrowserJSON(c.Stdout, tab, true)
	}
	if !set.Has("no-wait") && !tab.Complete {
		c.Warnf("aos: the page is still loading\n")
	}
	c.Println(tab.ID)
	return nil
}

// ---- exec and listen ----

// browserScript builds the request for a script from the argument, a file,
// stdin or a recipe.
func browserScript(c *cli.Ctx, set *argSet, kind string) (map[string]any, error) {
	var code string
	given := 0
	if len(set.Rest) > 0 {
		given++
		if len(set.Rest) > 1 {
			return nil, fmt.Errorf("the script must be one argument; put quotes around it")
		}
		code = set.Rest[0]
		if code == "-" {
			data, err := io.ReadAll(c.Stdin)
			if err != nil {
				return nil, err
			}
			code = string(data)
		}
	}
	if path := set.String("file", ""); path != "" {
		given++
		data, err := os.ReadFile(expandHome(path))
		if err != nil {
			return nil, err
		}
		code = string(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")))
	}
	if name := set.String("recipe", ""); name != "" {
		given++
		recipe, err := browserext.FindRecipe(browserExtDir(c), name, kind)
		if err != nil {
			return nil, err
		}
		code = recipe.Code
	}
	if given != 1 || strings.TrimSpace(code) == "" {
		return nil, fmt.Errorf("give one script: inline, - for stdin, --file or --recipe")
	}
	params := map[string]any{"tab": set.String("tab", "")}
	if raw := set.String("input", ""); raw != "" {
		var input any
		if err := json.Unmarshal([]byte(raw), &input); err != nil {
			return nil, fmt.Errorf("--input must be JSON: %v", err)
		}
		params["input"] = json.RawMessage(raw)
	}
	script := browserext.ParseScript(code)
	params["code"], params["form"] = script.Code, script.Form
	return params, nil
}

func runBrowserExec(c *cli.Ctx, args []string) error {
	set, err := parseBrowserArgs(args, "file", "recipe", "input", "tab", "timeout")
	if err != nil {
		return err
	}
	if err := set.Reject("file", "recipe", "input", "tab", "timeout", "name", "instance", "json"); err != nil {
		return err
	}
	timeout, err := seconds("--timeout", set.String("timeout", ""), 30*time.Second)
	if err != nil {
		return err
	}
	if timeout == 0 {
		timeout = 24 * time.Hour
	}
	params, err := browserScript(c, set, "exec")
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	resp, err := browserRequest(ctx, c, set, "exec", params, timeout)
	var failure *browserFailure
	if err != nil {
		if !errors.As(err, &failure) {
			return err
		}
		if set.Has("json") {
			if err := printBrowserJSON(c.Stdout, map[string]any{"ok": false, "error": failure.err}, true); err != nil {
				return err
			}
			return &cli.ExitError{Code: failure.code}
		}
		return failure
	}
	var out struct {
		Value json.RawMessage `json:"value"`
		None  bool            `json:"none"`
		Tab   browserTab      `json:"tab"`
	}
	if err := json.Unmarshal(resp.Result, &out); err != nil {
		return err
	}
	if out.Value == nil {
		out.Value = json.RawMessage("null")
	}
	if set.Has("json") {
		return printBrowserJSON(c.Stdout, map[string]any{"ok": true, "value": out.Value, "tab": out.Tab, "instance": resp.Instance.ID}, true)
	}
	if out.None {
		if params["form"] == "body" && !strings.Contains(params["code"].(string), "return") {
			c.Warnf("aos: the script gave no value; use `return` to give one\n")
		}
		return nil
	}
	var text string
	if json.Unmarshal(out.Value, &text) == nil {
		c.Println(text)
		return nil
	}
	return printBrowserJSON(c.Stdout, out.Value, true)
}

func runBrowserListen(c *cli.Ctx, args []string) error {
	set, err := parseBrowserArgs(args, "file", "recipe", "input", "tab", "timeout", "count")
	if err != nil {
		return err
	}
	if err := set.Reject("file", "recipe", "input", "tab", "timeout", "count", "follow", "name", "instance"); err != nil {
		return err
	}
	timeout, err := seconds("--timeout", set.String("timeout", ""), 0)
	if err != nil {
		return err
	}
	count, err := set.Int("count", 0)
	if err != nil {
		return err
	}
	if count < 0 {
		return fmt.Errorf("--count must be 1 or more")
	}
	params, err := browserScript(c, set, "listen")
	if err != nil {
		return err
	}
	params["follow"] = set.Has("follow")
	req, err := newBrowserRequest(set, "listen", params, 30*time.Second)
	if err != nil {
		return err
	}

	interrupt, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx := interrupt
	client, err := browserClient(ctx, c)
	if err != nil {
		return err
	}
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	told := tellWaiting(ctx, c, client, req.Target)
	err = aimAtTab(ctx, client, &req, params)
	told()
	if err != nil {
		return err
	}
	seen := 0
	var last appbridge.StreamEvent
	err = client.Subscribe(ctx, req, func(ev appbridge.StreamEvent) bool {
		last = ev
		if ev.Type == "end" && ev.Error != nil {
			return true // told as this command's error
		}
		if printBrowserJSON(c.Stdout, ev, false) != nil {
			return false // nobody reads any more
		}
		if ev.Type == "event" {
			seen++
		}
		return count == 0 || seen < count
	})
	switch {
	case interrupt.Err() != nil:
		return nil
	case count > 0 && seen >= count:
		return nil
	case ctx.Err() != nil:
		if count > 0 {
			return &cli.ExitError{Code: exitNoTab, Message: fmt.Sprintf("%d of %d events in %s", seen, count, timeout)}
		}
		return nil
	case err != nil:
		return err
	case last.Type == "end" && last.Error != nil:
		return browserError(last.Error, nil, req.Target)
	case last.Reason == "unlisten" || count == 0 && last.Reason != "disconnected":
		return nil
	}
	return &cli.ExitError{Code: 1, Message: "the listener ended early: " + strings.ReplaceAll(last.Reason, "_", " ")}
}

func runBrowserUnlisten(c *cli.Ctx, args []string) error {
	set, err := parseArgs(args)
	if err != nil {
		return err
	}
	if err := set.Reject("all"); err != nil {
		return err
	}
	if set.Has("all") == (len(set.Rest) == 1) || len(set.Rest) > 1 {
		return fmt.Errorf("usage: aos browser-ext unlisten <id> | --all")
	}
	ctx := context.Background()
	client, err := appbridge.Dial(ctx, browserExtDir(c))
	var ended []string
	if err == nil {
		id := ""
		if len(set.Rest) == 1 {
			id = set.Rest[0]
		}
		ended, err = client.Unsubscribe(ctx, id, set.Has("all"))
	}
	if err != nil && !errors.Is(err, appbridge.ErrNotRunning) {
		return err
	}
	for _, id := range ended {
		c.Println(id)
	}
	if len(ended) == 0 && !set.Has("all") {
		return &cli.ExitError{Code: exitNoTab, Message: "no listener has the id " + set.Rest[0]}
	}
	return nil
}

func runBrowserRecipes(c *cli.Ctx, args []string) error {
	asJSON, err := jsonOnly("browser-ext recipes", args)
	if err != nil {
		return err
	}
	dir := browserExtDir(c)
	recipes := browserext.Recipes(dir)
	if asJSON {
		return printBrowserJSON(c.Stdout, recipes, true)
	}
	for _, r := range recipes {
		c.Printf("%-7s %-12s %s\n", r.Kind, r.Name, r.Summary)
		if r.Input != "" {
			c.Printf("%-20s --input='%s'\n", "", r.Input)
		}
	}
	c.Printf("\nYour own: <name>.js in %s, with // aos:summary=, // aos:kind=exec|listen\n", browserext.RecipeDir(dir))
	return nil
}
