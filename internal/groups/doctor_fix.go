package groups

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/muthuishere/aos/internal/cli"
	"github.com/muthuishere/aos/internal/engine"
	"github.com/muthuishere/aos/internal/obs"
	"github.com/muthuishere/aos/internal/sys"
)

// The fix page: a short-lived server on 127.0.0.1 with one card per failing
// check. Its lifetime is the point. It ends when every check passes, when
// nobody has touched the page for fixIdle, or when it cannot do its job.

const (
	fixInterval = 2 * time.Second
	fixIdle     = 4 * time.Minute
	// fixGrace is how long the server stays up so an open page can show how it
	// ended. A page asks every fixInterval.
	fixGrace = 5 * time.Second
	// fixMaxErrors is how many re-checks in a row may fail to run at all.
	fixMaxErrors = 3

	docsURL      = "https://muthuishere.github.io/aos/"
	settingsPane = "x-apple.systempreferences:com.apple.preference.security?"
)

//go:embed doctor_fix.html
var fixPageHTML []byte

type fixOutcome string

const (
	fixRunning fixOutcome = ""
	fixDone    fixOutcome = "done"
	fixIdled   fixOutcome = "idle"
	fixBroken  fixOutcome = "error"
)

// fixCard is one failing check as the page shows it.
type fixCard struct {
	Check  string         `json:"check"`
	About  string         `json:"about"`
	Detail string         `json:"detail"`
	Remedy string         `json:"remedy"`
	App    *permissionApp `json:"app,omitempty"`
	Button string         `json:"button"`
	Fixed  bool           `json:"fixed"`

	fix fixAction
}

// fixAction is what a card's button does: ask the OS where it can be asked,
// then open the place where the person can fix it.
type fixAction struct {
	button  string
	target  string
	request func() error
	grant   bool // a macOS privacy permission, so the app matters
}

// fixAbout says what each check is for, to someone who has never heard of it.
var fixAbout = map[string]string{
	"registry":         "The list of commands aos offers. Two of them clash, so one may not run.",
	"host":             "The computer whose screen aos acts on. aos cannot reach it.",
	"telemetry":        "The log aos keeps, on this computer only, of the commands it ran. It cannot be written, so nothing is being recorded. Everything else works.",
	"display":          "The screen aos works on.",
	"permissions":      "What macOS lets aos see and control.",
	"accessibility":    "Lets aos move windows, click and type. Until it is allowed, those commands fail.",
	"screen recording": "Lets aos see the screen. Until it is allowed, screenshots and recordings fail.",
	"windows":          "Finding and moving the windows on your screen.",
	"screenshot":       "Taking pictures of the screen.",
	"window text":      "Reading the text inside a window.",
	"video":            "Recording the screen as a video.",
	"clipboard":        "Copying and pasting through aos.",
	"packages":         "Installing programs through aos.",
	"plugins":          "Extra commands added to aos.",
}

func fixActionFor(c *cli.Ctx, check string) fixAction {
	docs := func(page string) fixAction {
		return fixAction{button: "Open the guide", target: docsURL + page}
	}
	if c.GOOS == "darwin" {
		switch check {
		case "accessibility":
			return fixAction{"Open Accessibility settings", settingsPane + "Privacy_Accessibility", engine.RequestAccessibility, true}
		case "screen recording", "screenshot", "video":
			return fixAction{"Open Screen Recording settings", settingsPane + "Privacy_ScreenCapture", engine.RequestScreenCapture, true}
		}
	}
	switch check {
	case "telemetry":
		// Under WSL the opener is on the Windows side, where this path means nothing.
		if !cli.IsWSL(c.Env, fileExists) {
			return fixAction{button: "Open the folder", target: existingDir(obs.Dir(c.Env))}
		}
		return docs("observability/")
	case "clipboard":
		if c.GOOS == "windows" {
			return fixAction{button: "Open Clipboard settings", target: "ms-settings:clipboard"}
		}
		return docs("reference/clipboard/")
	case "host":
		return docs("host/")
	case "registry":
		return docs("extending/")
	case "windows":
		return docs("reference/window/")
	case "screenshot", "video":
		return docs("reference/capture/")
	}
	return docs("reference/doctor/")
}

// existingDir is the closest folder to path that is really there.
func existingDir(path string) string {
	for {
		if info, err := os.Stat(path); err == nil && info.IsDir() {
			return path
		}
		parent := filepath.Dir(path)
		if parent == path {
			return path
		}
		path = parent
	}
}

// fixCards makes the cards, splitting "permissions" into the grants that are
// missing so each has its own button.
func fixCards(c *cli.Ctx, failed []checkResult) []*fixCard {
	var results []checkResult
	for _, result := range failed {
		if result.Name != "permissions" {
			results = append(results, result)
			continue
		}
		for _, check := range grantChecks {
			if grant := check.run(c); grant.Status == statusFail {
				results = append(results, grant)
			}
		}
	}
	app, known := currentPermissionApp()
	cards := make([]*fixCard, 0, len(results))
	for _, result := range results {
		action := fixActionFor(c, result.Name)
		card := &fixCard{Check: result.Name, About: fixAbout[result.Name], Detail: result.Detail, Remedy: result.Remedy, Button: action.button, fix: action}
		if action.grant && known {
			card.App = &app
		}
		cards = append(cards, card)
	}
	return cards
}

// doctorOpener returns how to open something on the screen of the person at
// this machine, or nil when there is no such screen: a server, an SSH session,
// or a call that came over MCP, where nobody waits at the page.
func doctorOpener(c *cli.Ctx) func(string) error {
	if c.Source != "cli" || c.Env("SSH_CONNECTION") != "" {
		return nil
	}
	if host, err := c.ResolveHost(""); err == nil && host.Kind == cli.HostWindowsHost {
		// WSL: the browser is on Windows, which forwards 127.0.0.1 to WSL.
		return func(target string) error { return sys.Spawn(host.Exe, "open", target) }
	}
	if !cli.HasDisplay(c.Env, c.GOOS) {
		return nil
	}
	return openTarget
}

// fixServer serves the page and re-checks. Everything it touches outside
// itself is a field, and so is every duration.
type fixServer struct {
	cards    []*fixCard
	recheck  func(ctx context.Context, names []string) ([]checkResult, error)
	open     func(string) error
	interval time.Duration
	idle     time.Duration
	grace    time.Duration

	token string
	host  string

	mu         sync.Mutex
	lastActive time.Time // the person did something, or a check got fixed
	lastPoll   time.Time // the page asked for state; says only that it is open
	outcome    fixOutcome
	told       chan struct{} // closed once the page has seen the outcome
}

// start binds a free port on 127.0.0.1 and returns the page's address.
func (s *fixServer) start() (net.Listener, string, error) {
	secret := make([]byte, 16)
	if _, err := rand.Read(secret); err != nil {
		return nil, "", err
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, "", err
	}
	s.token = hex.EncodeToString(secret)
	s.host = "127.0.0.1:" + strconv.Itoa(listener.Addr().(*net.TCPAddr).Port)
	s.told = make(chan struct{})
	s.lastActive = time.Now()
	return listener, "http://" + s.host + "/?t=" + s.token, nil
}

// run serves until the page has done its job or cannot, and always closes the
// listener before it returns.
func (s *fixServer) run(ctx context.Context, listener net.Listener) (fixOutcome, error) {
	server := &http.Server{Handler: s.handler(), ReadHeaderTimeout: 5 * time.Second}
	defer server.Close()
	serveErr := make(chan error, 1)
	go func() { serveErr <- server.Serve(listener) }()

	outcome, err := s.watch(ctx, serveErr)

	s.mu.Lock()
	s.outcome = outcome
	watching := time.Since(s.lastPoll) < s.interval+s.grace
	s.mu.Unlock()
	if watching {
		select {
		case <-s.told:
		case <-serveErr:
		case <-time.After(s.grace):
		}
	}
	// Let the response that carried the outcome finish.
	stop, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_ = server.Shutdown(stop)
	return outcome, err
}

// watch re-checks one pass at a time until there is an outcome.
func (s *fixServer) watch(ctx context.Context, serveErr <-chan error) (fixOutcome, error) {
	tick := time.NewTicker(s.interval)
	defer tick.Stop()
	broken := 0
	for {
		select {
		case <-ctx.Done():
			return fixBroken, ctx.Err()
		case err := <-serveErr:
			return fixBroken, fmt.Errorf("the fix page stopped: %w", err)
		case <-tick.C:
		}
		if s.idleFor() >= s.idle {
			return fixIdled, nil
		}
		results, err := s.recheck(ctx, s.pending())
		if err != nil {
			if broken++; broken >= fixMaxErrors {
				return fixBroken, fmt.Errorf("cannot re-run the checks: %w", err)
			}
			continue
		}
		broken = 0
		if s.apply(results) {
			return fixDone, nil
		}
	}
}

func (s *fixServer) idleFor() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return time.Since(s.lastActive)
}

func (s *fixServer) touch() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastActive = time.Now()
}

// pending names the checks that still fail. Only those run again: a passing
// clipboard check has no reason to overwrite the clipboard every two seconds.
func (s *fixServer) pending() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var names []string
	for _, card := range s.cards {
		if !card.Fixed {
			names = append(names, card.Check)
		}
	}
	return names
}

// apply records a pass and reports whether every card is fixed.
func (s *fixServer) apply(results []checkResult) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	all := true
	for _, card := range s.cards {
		for _, result := range results {
			if result.Name != card.Check || card.Fixed {
				continue
			}
			card.Detail, card.Remedy = result.Detail, result.Remedy
			if result.Status != statusFail {
				card.Fixed = true
				s.lastActive = time.Now()
			}
		}
		all = all && card.Fixed
	}
	return all
}

func (s *fixServer) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		s.touch()
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy",
			"default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; connect-src 'self'; frame-ancestors 'none'")
		_, _ = w.Write(fixPageHTML)
	})
	mux.HandleFunc("GET /state", s.handleState)
	mux.HandleFunc("POST /fix/{card}", s.handleFix)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The Host check stops a site that points its own name at 127.0.0.1;
		// the token stops everything else that can reach the port.
		if r.Host != s.host || subtle.ConstantTimeCompare([]byte(r.URL.Query().Get("t")), []byte(s.token)) != 1 {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		mux.ServeHTTP(w, r)
	})
}

// handleState answers the page's poll. Polling is not activity: a forgotten
// tab polls for ever, and the server must not stay up for it.
func (s *fixServer) handleState(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastPoll = time.Now()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"cards": s.cards, "outcome": s.outcome, "interval_ms": s.interval.Milliseconds(),
	})
	if s.outcome != fixRunning {
		select {
		case <-s.told:
		default:
			close(s.told)
		}
	}
}

// handleFix does a card's action. The page names a card, never a target, so
// it cannot make aos open anything else.
func (s *fixServer) handleFix(w http.ResponseWriter, r *http.Request) {
	s.touch()
	i, err := strconv.Atoi(r.PathValue("card"))
	if err != nil || i < 0 || i >= len(s.cards) {
		http.Error(w, "no such card", http.StatusNotFound)
		return
	}
	action := s.cards[i].fix
	if action.request != nil {
		// The prompt also lists the app in the settings pane. Its answer is
		// not the verdict, the next re-check is, and it must not hold up the pane.
		asked := make(chan struct{})
		go func() { defer close(asked); _ = action.request() }()
		select {
		case <-asked:
		case <-time.After(2 * time.Second):
		}
	}
	if err := s.open(action.target); err != nil {
		http.Error(w, "could not open "+action.target+": "+err.Error(), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// recheckInChild runs the checks in a new aos process. macOS answers a running
// process's Screen Recording question from a cache, so this one could wait for
// ever for a grant it already has. A child has the same responsible app.
func recheckInChild(c *cli.Ctx) func(context.Context, []string) ([]checkResult, error) {
	return func(ctx context.Context, names []string) ([]checkResult, error) {
		exe, err := os.Executable()
		if err != nil {
			return nil, err
		}
		ctx, cancel := context.WithTimeout(ctx, sys.DefaultTimeout)
		defer cancel()
		cmd := exec.CommandContext(ctx, exe, "doctor", "--json", "--only="+strings.Join(names, ","))
		cmd.WaitDelay = 2 * time.Second
		cmd.Env = append(os.Environ(), "AOS_NO_SKILL_AUTOINSTALL=1")
		if !strings.Contains(strings.Join(names, ","), "telemetry") {
			// A pass every two seconds would bury the audit trail.
			cmd.Env = append(cmd.Env, "AOS_TELEMETRY=off")
		}
		out, runErr := cmd.Output()
		var results []checkResult
		if err := json.Unmarshal(out, &results); err != nil {
			// Exit 1 only says a check still fails, and then there is JSON.
			return nil, errors.Join(runErr, err)
		}
		return results, nil
	}
}

// runFixPage prints what fails, serves the page until it ends, and says how
// it ended.
func runFixPage(c *cli.Ctx, failed []checkResult, open func(string) error) error {
	server := &fixServer{
		cards: fixCards(c, failed), recheck: recheckInChild(c), open: open,
		interval: fixInterval, idle: fixIdle, grace: fixGrace,
	}
	for _, card := range server.cards {
		c.Printf("fail %s: %s\n", card.Check, card.Detail)
	}
	if len(server.cards) == 0 {
		// A grant arrived between the check and the page.
		c.Println("aos doctor: all good now")
		return nil
	}
	return serveFixPage(c, server)
}

func serveFixPage(c *cli.Ctx, server *fixServer) error {
	listener, url, err := server.start()
	if err == nil {
		if err = server.open(url); err != nil {
			listener.Close()
		}
	}
	if err != nil {
		c.Warnf("aos doctor: no fix page (%v)\n", err)
		printRemedies(c, server.cards)
		return &cli.ExitError{Code: 1}
	}
	c.Printf("\nFix page: %s\nIt checks again by itself, and stops when everything passes or after %s without activity. Ctrl-C stops it now.\n",
		url, shortDuration(server.idle))

	outcome, err := server.run(context.Background(), listener)
	c.Println()
	switch outcome {
	case fixDone:
		c.Printf("aos doctor: all good now (%d fixed)\n", len(server.cards))
		return nil
	case fixIdled:
		c.Printf("aos doctor: stopped after %s without activity. Still failing:\n", shortDuration(server.idle))
	default:
		c.Printf("aos doctor: stopped: %v. Still failing:\n", err)
	}
	printRemedies(c, server.cards)
	return &cli.ExitError{Code: 1}
}

func printRemedies(c *cli.Ctx, cards []*fixCard) {
	for _, card := range cards {
		switch {
		case card.Fixed:
		case card.Remedy == "":
			c.Printf("  %s: %s\n", card.Check, card.Detail)
		default:
			c.Printf("  %s: %s\n", card.Check, card.Remedy)
		}
	}
}

// shortDuration prints whole minutes as "4 min" and anything else as Go does.
func shortDuration(d time.Duration) string {
	if d >= time.Minute && d%time.Minute == 0 {
		return fmt.Sprintf("%d min", d/time.Minute)
	}
	return d.String()
}
