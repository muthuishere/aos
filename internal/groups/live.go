package groups

// live.go — `aos live`: an opt-in session that watches the screen, runs
// cancellable actions under a control lease and gives control back the
// moment the person uses the mouse or keyboard. Design: docs/adr/0008.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/muthuishere/aos/internal/cli"
	"github.com/muthuishere/aos/internal/engine"
	"github.com/muthuishere/aos/internal/engine/core"
	"github.com/muthuishere/aos/internal/live"
)

const liveLeaseEnv = "AOS_LIVE_LEASE"

func init() {
	register(func(r *cli.Registry) {
		r.Describe("live", "An opt-in session that watches the screen, runs actions you can cancel, and yields to the person")
		r.Add(
			&cli.Command{Group: "live", Name: "start", NeedsDisplay: true,
				Summary: "Start a live session (opt-in): watch the screen, show an on-screen notice, print the session id and control lease",
				Args:    "--observe [--ax] [--fps=<10>] [--min-fps=<1>] [--monitor=<n> | --region=<x,y,w,h>] [--ttl=<30m>] [--lease-ttl=<10m>] [--no-lease] [--no-notice]",
				Examples: []string{
					"aos live start --observe",
					"aos live start --observe --ax --fps=15 --monitor=2",
					"# prints {id, lease, pid, ...}; pass the lease to `live act` / `live resume` (or set AOS_LIVE_LEASE)",
					"# refuses when no on-screen notice can be shown; --no-notice allows that on a headless machine only",
				},
				Run: runLiveStart},
			&cli.Command{Group: "live", Name: "serve", Hidden: true, Blocking: true, NeedsDisplay: true,
				Summary:  "Run a live session in the foreground (what `live start` runs in the background)",
				Args:     "--id=<id> --observe [start's flags]",
				Examples: []string{"aos live serve --id=dev --observe --no-lease"},
				Run:      runLiveServe},
			&cli.Command{Group: "live", Name: "events",
				Summary: "Print the session's events after a sequence number, waiting a bounded time for the first one",
				Args:    "[--since=<seq>] [--wait=<2s>] [--max=<200>] [--session=<id>]",
				Examples: []string{
					"aos live events --wait=2s",
					"aos live events --since=42 --wait=5s --max=50",
					"# {events:[{seq,kind,t,...}], next, dropped}; ask again with --since=<next>",
				},
				Run: runLiveEvents},
			&cli.Command{Group: "live", Name: "watch", Blocking: true,
				Summary:  "Print the session's events as JSON lines until interrupted",
				Args:     "[--since=<seq>] [--session=<id>]",
				Examples: []string{"aos live watch", "aos live watch | grep '\"kind\":\"lease\"'"},
				Run:      runLiveWatch},
			&cli.Command{Group: "live", Name: "frame",
				Summary: "Write the latest frame, or part of it, to a file you name (the only way frames reach disk)",
				Args:    "--out=<file.png|file.jpg> [--region=<x,y,w,h>] [--quality=<70>] [--session=<id>]",
				Examples: []string{
					"aos live frame --out=/tmp/now.png",
					"aos live frame --region=0,0,800,600 --out=/tmp/part.jpg --quality=60",
				},
				Run: runLiveFrame},
			&cli.Command{Group: "live", Name: "act",
				Summary: "Queue an action in the session and return its id at once (--wait: until it ran and the screen answered)",
				Args:    "(click <x> <y> [--right|--middle] [--double] | move <x> <y> | type <text> [--app=<a>] | key <chord> [--app=<a>] | click-text <text> (--app=<a>|--title=<t>) | wait <ms>) [--lease=<l>] [--wait] [--timeout=<30s>] [--session=<id>]",
				Examples: []string{
					"aos live act click 640 400 --lease=$AOS_LIVE_LEASE --wait",
					"aos live act type \"hello world\" --app=TextEdit",
					"aos live act key cmd+s",
					"aos live act click-text \"Save\" --app=TextEdit --wait",
					"# exit 5 when the person has control (they moved the mouse or typed); exit 2 for a wrong lease",
				},
				Run: runLiveAct},
			&cli.Command{Group: "live", Name: "cancel",
				Summary:  "Cancel an action by id, or the running action and the queue",
				Args:     "[<action-id>] [--session=<id>]",
				Examples: []string{"aos live cancel", "aos live cancel a3"},
				Run:      runLiveCancel},
			&cli.Command{Group: "live", Name: "pause",
				Summary:  "Hand control to the person: cancel actions and refuse new ones until resume",
				Args:     "[--session=<id>]",
				Examples: []string{"aos live pause"},
				Run:      runLivePause},
			&cli.Command{Group: "live", Name: "resume",
				Summary:  "Take control back for the agent (refused while the person is still using the machine)",
				Args:     "[--lease=<l>] [--force] [--session=<id>]",
				Examples: []string{"aos live resume --lease=$AOS_LIVE_LEASE", "# exit 5 while the person used the mouse or keyboard in the last 2 s"},
				Run:      runLiveResume},
			&cli.Command{Group: "live", Name: "status",
				Summary:  "Show who has control, the capture rate, counters and latency percentiles",
				Args:     "[--session=<id>]",
				Examples: []string{"aos live status", "aos live status | jq .latency_ms"},
				Run:      runLiveStatus},
			&cli.Command{Group: "live", Name: "stop",
				Summary:  "End the session: remove the notice and forget every frame",
				Args:     "[--session=<id>]",
				Examples: []string{"aos live stop"},
				Run:      runLiveStop},
			&cli.Command{Group: "live", Name: "estop",
				Summary:  "Emergency stop: end every live session (killing any that does not answer) and every aos drawing",
				Args:     "",
				Examples: []string{"aos live estop", "# exits 0 even when nothing was running"},
				Run:      runLiveEStop},
		)
	})
}

var liveStartValues = []string{"fps", "min-fps", "monitor", "region", "ttl", "lease-ttl", "id", "ax-every"}

func liveDuration(set *argSet, name string, fallback time.Duration) (time.Duration, error) {
	v := set.String(name, "")
	if v == "" {
		return fallback, nil
	}
	if n, err := strconv.Atoi(v); err == nil {
		return time.Duration(n) * time.Millisecond, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return 0, fmt.Errorf("--%s must be a duration like 2s or 500ms, got %q", name, v)
	}
	return d, nil
}

func liveFloat(set *argSet, name string, fallback float64) (float64, error) {
	v := set.String(name, "")
	if v == "" {
		return fallback, nil
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil || f <= 0 {
		return 0, fmt.Errorf("--%s must be a positive number, got %q", name, v)
	}
	return f, nil
}

func liveOptions(set *argSet) (live.Options, *live.EnginePlatform, error) {
	var o live.Options
	p := &live.EnginePlatform{}
	var err error
	if o.FPS, err = liveFloat(set, "fps", 10); err != nil {
		return o, nil, err
	}
	if o.FPS > 30 {
		return o, nil, errors.New("--fps is at most 30")
	}
	if o.MinFPS, err = liveFloat(set, "min-fps", 1); err != nil {
		return o, nil, err
	}
	if o.TTL, err = liveDuration(set, "ttl", 30*time.Minute); err != nil {
		return o, nil, err
	}
	if o.LeaseTTL, err = liveDuration(set, "lease-ttl", 10*time.Minute); err != nil {
		return o, nil, err
	}
	if o.AXEvery, err = liveDuration(set, "ax-every", time.Second); err != nil {
		return o, nil, err
	}
	o.AX = set.Has("ax")
	o.NoLease = set.Has("no-lease")
	o.NoNotice = set.Has("no-notice")
	if p.Monitor, err = set.Int("monitor", 0); err != nil {
		return o, nil, err
	}
	if reg := set.String("region", ""); reg != "" {
		var r core.Rect
		if _, err := fmt.Sscanf(reg, "%d,%d,%d,%d", &r.X, &r.Y, &r.W, &r.H); err != nil || r.W <= 0 || r.H <= 0 {
			return o, nil, fmt.Errorf("--region must be x,y,w,h, got %q", reg)
		}
		p.Region = &r
	}
	return o, p, nil
}

func liveStartFlags(set *argSet) error {
	return set.Reject(append([]string{"observe", "ax", "no-lease", "no-notice", "json"}, liveStartValues...)...)
}

func runLiveStart(c *cli.Ctx, args []string) error {
	set, err := parseArgs(args, liveStartValues...)
	if err != nil {
		return err
	}
	if err := liveStartFlags(set); err != nil {
		return err
	}
	if !set.Has("observe") {
		return &cli.ExitError{Code: 2, Message: "live start watches the screen only when you ask: add --observe (an on-screen notice shows while it runs)"}
	}
	if _, _, err := liveOptions(set); err != nil {
		return err
	}
	dir, err := live.Dir()
	if err != nil {
		return err
	}
	id := live.RandomToken(4)
	lease := live.RandomToken(12)
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	child := []string{"live", "serve", "--id=" + id}
	for _, a := range args {
		if !strings.HasPrefix(a, "--id") && a != "--json" {
			child = append(child, a)
		}
	}
	logPath := filepath.Join(dir, id+".log")
	logf, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, child...)
	cmd.Env = append(os.Environ(), "AOS_LIVE_LEASE_INIT="+lease, "AOS_NO_SKILL_AUTOINSTALL=1")
	cmd.Stdout, cmd.Stderr = logf, logf
	live.Detach(cmd)
	if err := cmd.Start(); err != nil {
		logf.Close()
		return err
	}
	logf.Close()
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	deadline := time.After(10 * time.Second)
	for {
		select {
		case <-exited:
			msg, _ := os.ReadFile(logPath)
			_ = os.Remove(logPath)
			return fmt.Errorf("the live session did not start: %s", strings.TrimSpace(string(msg)))
		case <-deadline:
			_ = cmd.Process.Kill()
			return errors.New("the live session did not start within 10s")
		case <-time.After(100 * time.Millisecond):
		}
		e, err := live.Find(id)
		if err != nil {
			continue
		}
		time.Sleep(400 * time.Millisecond) // let the first frame land
		raw, _, _ := live.Call(e, "GET", "/status", nil, 2*time.Second)
		var st map[string]any
		_ = json.Unmarshal(raw, &st)
		out := map[string]any{"ok": true, "id": id, "lease": lease, "pid": e.PID,
			"capture": st["capture"], "human_watch": st["human_watch"], "rect": st["rect"],
			"warnings": st["warnings"],
			"next":     "aos live events --wait=2s | aos live act ... --lease=<lease> | aos live stop"}
		writeJSONLine(c, out)
		return nil
	}
}

func writeJSONLine(c *cli.Ctx, v any) {
	raw, _ := json.Marshal(v)
	c.Printf("%s\n", raw)
}

func runLiveServe(c *cli.Ctx, args []string) error {
	set, err := parseArgs(args, liveStartValues...)
	if err != nil {
		return err
	}
	if err := liveStartFlags(set); err != nil {
		return err
	}
	if !set.Has("observe") {
		return &cli.ExitError{Code: 2, Message: "live serve needs --observe"}
	}
	o, p, err := liveOptions(set)
	if err != nil {
		return err
	}
	o.ID = set.String("id", "")
	if o.ID == "" {
		o.ID = live.RandomToken(4)
	}
	p.ID = o.ID
	lease := os.Getenv("AOS_LIVE_LEASE_INIT")
	if lease == "" {
		lease = live.RandomToken(12)
	}
	// The session gives way to the person itself; the polite wait would only stall an action.
	engine.BeforeFocus = nil
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	reason, err := live.Serve(ctx, o, p, lease, func(e live.Entry) {
		fmt.Fprintf(c.Stderr, "aos live: session %s on %s\n", e.ID, e.Addr)
	})
	if err != nil {
		return err
	}
	if dir, err := live.Dir(); err == nil {
		_ = os.Remove(filepath.Join(dir, o.ID+".log"))
	}
	fmt.Fprintf(c.Stderr, "aos live: stopped (%s)\n", reason)
	return nil
}

// liveCall finds the session and runs one request, mapping refusals to
// exit codes: 5 the person has control, 2 a wrong lease or bad input,
// 3 no session.
func liveCall(set *argSet, method, path string, body any, timeout time.Duration) ([]byte, map[string][]string, error) {
	e, err := live.Find(set.String("session", ""))
	if err != nil {
		code := 1
		if errors.Is(err, live.ErrNoSession) {
			code = exitNotFound
		}
		return nil, nil, &cli.ExitError{Code: code, Message: err.Error()}
	}
	raw, hdr, err := live.Call(e, method, path, body, timeout)
	var api *live.APIError
	if errors.As(err, &api) {
		code := 1
		switch api.Status {
		case 409:
			code = exitUserActive
		case 400, 403:
			code = 2
		case 404:
			code = exitNotFound
		}
		return raw, hdr, &cli.ExitError{Code: code, Message: api.Message}
	}
	return raw, hdr, err
}

func printRaw(c *cli.Ctx, raw []byte) {
	c.Printf("%s\n", strings.TrimSpace(string(raw)))
}

func runLiveEvents(c *cli.Ctx, args []string) error {
	set, err := parseArgs(args, "since", "wait", "max", "session")
	if err != nil {
		return err
	}
	if err := set.Reject("since", "wait", "max", "session", "json"); err != nil {
		return err
	}
	wait, err := liveDuration(set, "wait", 2*time.Second)
	if err != nil {
		return err
	}
	q := url.Values{}
	q.Set("since", set.String("since", "0"))
	q.Set("wait", strconv.FormatInt(wait.Milliseconds(), 10))
	q.Set("max", set.String("max", "200"))
	raw, _, err := liveCall(set, "GET", "/events?"+q.Encode(), nil, wait+5*time.Second)
	if err != nil {
		return err
	}
	printRaw(c, raw)
	return nil
}

func runLiveWatch(c *cli.Ctx, args []string) error {
	set, err := parseArgs(args, "since", "session")
	if err != nil {
		return err
	}
	if err := set.Reject("since", "session"); err != nil {
		return err
	}
	since, _ := strconv.ParseUint(set.String("since", "0"), 10, 64)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	for ctx.Err() == nil {
		raw, _, err := liveCall(set, "GET", fmt.Sprintf("/events?since=%d&wait=5000&max=500", since), nil, 10*time.Second)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		var page struct {
			Events  []json.RawMessage `json:"events"`
			Next    uint64            `json:"next"`
			Dropped uint64            `json:"dropped"`
			Stopped bool              `json:"stopped"`
		}
		if err := json.Unmarshal(raw, &page); err != nil {
			return err
		}
		if page.Dropped > 0 {
			c.Printf("{\"kind\":\"dropped\",\"count\":%d}\n", page.Dropped)
		}
		for _, ev := range page.Events {
			c.Printf("%s\n", ev)
		}
		since = page.Next
		if page.Stopped {
			return nil
		}
	}
	return nil
}

func runLiveFrame(c *cli.Ctx, args []string) error {
	set, err := parseArgs(args, "out", "region", "quality", "session")
	if err != nil {
		return err
	}
	if err := set.Reject("out", "region", "quality", "session", "json"); err != nil {
		return err
	}
	out := set.String("out", "")
	if out == "" {
		return &cli.ExitError{Code: 2, Message: "live frame needs --out=<file.png|file.jpg>"}
	}
	q := url.Values{}
	ext := strings.ToLower(filepath.Ext(out))
	if ext == ".jpg" || ext == ".jpeg" {
		q.Set("format", "jpeg")
		q.Set("quality", set.String("quality", "70"))
	}
	if r := set.String("region", ""); r != "" {
		q.Set("region", r)
	}
	raw, hdr, err := liveCall(set, "GET", "/frame?"+q.Encode(), nil, 10*time.Second)
	if err != nil {
		return err
	}
	if err := os.WriteFile(out, raw, 0o600); err != nil {
		return err
	}
	get := func(k string) string {
		if v := hdr[k]; len(v) > 0 {
			return v[0]
		}
		return ""
	}
	seq, _ := strconv.Atoi(get("X-Frame-Seq"))
	ox, _ := strconv.Atoi(get("X-Origin-X"))
	oy, _ := strconv.Atoi(get("X-Origin-Y"))
	writeJSONLine(c, map[string]any{"ok": true, "path": out, "seq": seq, "origin": map[string]int{"x": ox, "y": oy}, "bytes": len(raw)})
	return nil
}

func liveLease(set *argSet) string {
	if l := set.String("lease", ""); l != "" {
		return l
	}
	return os.Getenv(liveLeaseEnv)
}

func runLiveAct(c *cli.Ctx, args []string) error {
	set, err := parseArgs(args, "lease", "timeout", "session", "app", "title")
	if err != nil {
		return err
	}
	if err := set.Reject("lease", "timeout", "session", "app", "title", "wait", "right", "middle", "double", "json"); err != nil {
		return err
	}
	if len(set.Rest) == 0 {
		return &cli.ExitError{Code: 2, Message: "live act needs an action: click, move, type, key, click-text or wait"}
	}
	spec := live.ActionSpec{Kind: set.Rest[0], App: set.String("app", ""), Title: set.String("title", "")}
	rest := set.Rest[1:]
	num := func(i int) (*int, error) {
		if i >= len(rest) {
			return nil, fmt.Errorf("%s needs x and y", spec.Kind)
		}
		n, err := strconv.Atoi(rest[i])
		if err != nil {
			return nil, fmt.Errorf("%q is not a number", rest[i])
		}
		return &n, nil
	}
	switch spec.Kind {
	case "click", "move":
		if spec.X, err = num(0); err != nil {
			return &cli.ExitError{Code: 2, Message: err.Error()}
		}
		if spec.Y, err = num(1); err != nil {
			return &cli.ExitError{Code: 2, Message: err.Error()}
		}
		if set.Has("right") {
			spec.Button = "right"
		} else if set.Has("middle") {
			spec.Button = "middle"
		}
		spec.Double = set.Has("double")
	case "type", "click-text":
		spec.Text = strings.Join(rest, " ")
	case "key":
		spec.Keys = strings.Join(rest, " ")
	case "wait":
		if len(rest) > 0 {
			spec.Ms, _ = strconv.Atoi(rest[0])
		}
	}
	if err := spec.Validate(); err != nil {
		return &cli.ExitError{Code: 2, Message: err.Error()}
	}
	timeout, err := liveDuration(set, "timeout", 30*time.Second)
	if err != nil {
		return err
	}
	body := map[string]any{"lease": liveLease(set), "action": spec, "wait": set.Has("wait"), "timeout_ms": timeout.Milliseconds()}
	raw, _, err := liveCall(set, "POST", "/act", body, timeout+5*time.Second)
	if err != nil {
		return err
	}
	printRaw(c, raw)
	var a live.Action
	if json.Unmarshal(raw, &a) == nil && set.Has("wait") {
		switch a.State {
		case "failed":
			return &cli.ExitError{Code: 1, Message: a.Error}
		case "cancelled":
			if a.Reason == "human-input" {
				return &cli.ExitError{Code: exitUserActive, Message: "cancelled: the person took control"}
			}
			return &cli.ExitError{Code: 1, Message: "cancelled: " + a.Reason}
		}
	}
	return nil
}

func liveSimple(path string, needLease bool) func(c *cli.Ctx, args []string) error {
	return func(c *cli.Ctx, args []string) error {
		set, err := parseArgs(args, "session", "lease")
		if err != nil {
			return err
		}
		if err := set.Reject("session", "lease", "force", "json"); err != nil {
			return err
		}
		body := map[string]any{}
		if len(set.Rest) > 0 {
			body["id"] = set.Rest[0]
		}
		if needLease {
			body["lease"] = liveLease(set)
			body["force"] = set.Has("force")
		}
		method := "POST"
		if path == "/status" {
			method = "GET"
			body = nil
		}
		raw, _, err := liveCall(set, method, path, body, 5*time.Second)
		if err != nil {
			return err
		}
		printRaw(c, raw)
		return nil
	}
}

var (
	runLiveCancel = liveSimple("/cancel", false)
	runLivePause  = liveSimple("/pause", false)
	runLiveResume = liveSimple("/resume", true)
	runLiveStatus = liveSimple("/status", false)
	runLiveStop   = liveSimple("/stop", false)
)

func runLiveEStop(c *cli.Ctx, args []string) error {
	if _, err := jsonOnly("live estop", args); err != nil {
		return err
	}
	n, err := live.EStop()
	if err != nil {
		return err
	}
	drawings := engine.StopDrawings()
	writeJSONLine(c, map[string]any{"ok": true, "sessions": n, "drawings": drawings})
	return nil
}
