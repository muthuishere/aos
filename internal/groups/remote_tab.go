package groups

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/muthuishere/aos/internal/cli"
	"github.com/muthuishere/aos/internal/engine"
)

// `aos remote tab` shares ONE browser tab, not the desktop: the link shows
// only the page area of that tab (no tab strip, no address bar, no other
// window), and input from the link lands only inside that page.
//
// What makes it a tab share and not a cropped screen share:
//
//   - Pixels come from the browser window alone (CGWindowListCreateImage
//     with the window's id on macOS, PrintWindow on Windows), so a window
//     dragged over the browser is never streamed.
//   - The tab must be the one its window shows. A watcher checks every
//     second; each frame is also checked against the window's title, taken
//     before the frame is kept. When the person switches to another tab, the
//     share pauses and holds the last frame of the shared tab instead.
//   - Input is mapped from the page's own top-left and refused outside it.
//     Only left clicks, text, and a short list of editing keys pass: no
//     shortcut that opens, closes or switches tabs, or reaches the address
//     bar, is ever sent.

func init() {
	register(func(r *cli.Registry) {
		r.Add(&cli.Command{
			Group: "remote", Name: "tab",
			Summary: "Share one browser tab (its page only) and its clicks/keys over the LAN until interrupted",
			// Blocking for the same reason as `remote share`: a person
			// starts it at a terminal and Ctrl-C revokes it; MCP agents
			// cannot open it quietly.
			Blocking:     true,
			NeedsDisplay: true,
			Platforms:    []string{"darwin", "windows"},
			Args:         "(--id=<tab id> | --url=<substring> | --title=<substring>) [--app=<name>] [--view-only] [--port=<n>] [--fps=<n>] [--key=<k>]",
			Examples: []string{
				"aos remote tab --url=docs.google.com",
				"aos remote tab --id=chrome:1658108662:1658109078 --view-only",
				"aos remote tab --title=Dashboard --app=Edge --fps=5",
				"# the tab must be the one its window shows; switch away and the share pauses",
			},
			Run: runRemoteTab,
		})
	})
}

// tabShareTick is how often the watcher re-checks that the tab is still the
// one its window shows, and where its page is.
var tabShareTick = time.Second

// maxRemoteText bounds one text action from a viewer.
const maxRemoteText = 512

// tabShare is the engine.RemoteView of one browser tab.
type tabShare struct {
	id      string
	control bool
	goos    string
	warn    func(format string, a ...any)

	// Seams: the real ones are set by newTabShare.
	resolve func(id string) (Tab, engine.Window, error)
	webArea func(engine.Window) (engine.Rect, error)
	capture func(engine.Window, engine.Rect, string) error
	titleOf func(id string) (string, bool)
	front   func() string
	focus   func(id string) error
	click   func(x, y int, double bool) error
	typeIn  func(string) error
	press   func(string) error

	mu     sync.Mutex
	win    engine.Window
	rect   engine.Rect
	title  string // the window title the shared tab gives its window
	label  string // the tab's own title, shown to the viewer
	paused bool
	reason string // shown to the viewer: never names another tab
	detail string // logged on the host only
}

func newTabShare(id string, control bool, warn func(string, ...any)) *tabShare {
	return &tabShare{
		id: id, control: control, goos: runtime.GOOS, warn: warn,
		resolve: func(id string) (Tab, engine.Window, error) { return resolvePageTab(tabFilter{ID: id}) },
		webArea: engine.WebAreaBounds,
		capture: engine.CaptureWindowRect,
		titleOf: engine.WindowTitle,
		front:   frontWindowID,
		focus:   engine.FocusWindowNoInput,
		click: func(x, y int, double bool) error {
			return engine.MouseClick(engine.ClickOptions{X: &x, Y: &y, Double: double})
		},
		typeIn: engine.TypeText,
		press:  engine.PressKey,
		paused: true, reason: "starting",
	}
}

// pause stops frames and input; reason goes to the viewer, detail to the
// host's terminal (once per change, so a long pause is not a log flood).
func (s *tabShare) pause(reason, detail string) {
	s.mu.Lock()
	changed := !s.paused || s.detail != detail
	s.paused, s.reason, s.detail = true, reason, detail
	s.mu.Unlock()
	if changed && s.warn != nil && detail != "" {
		s.warn("aos: share paused: %s\n", detail)
	}
}

// refresh re-resolves the tab, its window and its page area. Any doubt
// pauses: a share must never show a page it was not asked to.
func (s *tabShare) refresh() {
	t, w, err := s.resolve(s.id)
	if err != nil {
		reason := "the shared tab is not showing"
		if strings.Contains(err.Error(), "not the tab its window is showing") {
			reason = "another tab is showing in that window"
		}
		s.pause(reason, err.Error())
		return
	}
	if w.ID == "" {
		s.pause("the tab's window is not on this screen", "the window is on another Space or off screen")
		return
	}
	r, err := s.webArea(w)
	if err != nil {
		s.pause("the page cannot be located", err.Error())
		return
	}
	if w.Bounds.W > 0 && w.Bounds.H > 0 {
		r = intersectRect(r, w.Bounds)
	}
	if r.W <= 0 || r.H <= 0 {
		s.pause("the page has no visible area", fmt.Sprintf("page area %+v", r))
		return
	}
	s.mu.Lock()
	was := s.paused
	s.win, s.rect, s.title, s.label = w, r, w.Title, t.Title
	s.paused, s.reason, s.detail = false, "", ""
	s.mu.Unlock()
	if was && s.warn != nil {
		s.warn("aos: sharing %s (%dx%d)\n", t.ID, r.W, r.H)
	}
}

// watch refreshes every tick until ctx ends.
func (s *tabShare) watch(ctx context.Context) {
	tick := time.NewTicker(tabShareTick)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			s.refresh()
		}
	}
}

// live returns the shared window, page rect and expected window title, or
// ErrRemotePaused.
func (s *tabShare) live() (engine.Window, engine.Rect, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.paused {
		return engine.Window{}, engine.Rect{}, "", engine.ErrRemotePaused
	}
	return s.win, s.rect, s.title, nil
}

// sameTitle reports whether the window still carries the shared tab's
// title. A tab switch retitles the window at once, which is quicker than the
// watcher's next tick; on a mismatch the share pauses until the watcher has
// checked which tab is showing.
func (s *tabShare) sameTitle(w engine.Window, title string) bool {
	cur, ok := s.titleOf(w.ID)
	if ok && cur == title {
		return true
	}
	s.pause("checking which tab is showing", "")
	return false
}

// Capture implements engine.RemoteView.
func (s *tabShare) Capture(outPath string) (int, int, error) {
	w, r, title, err := s.live()
	if err != nil {
		return 0, 0, err
	}
	if !s.sameTitle(w, title) {
		return 0, 0, engine.ErrRemotePaused
	}
	if err := s.capture(w, r, outPath); err != nil {
		return 0, 0, err
	}
	// Checked again after: a switch during the capture discards the frame.
	if !s.sameTitle(w, title) {
		_ = os.Remove(outPath)
		return 0, 0, engine.ErrRemotePaused
	}
	return r.W, r.H, nil
}

// State implements engine.RemoteView.
func (s *tabShare) State() engine.RemoteViewState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return engine.RemoteViewState{
		Paused: s.paused, Reason: s.reason, Label: s.label,
		Width: s.rect.W, Height: s.rect.H, Control: s.control,
	}
}

// Input implements engine.RemoteView. Everything is checked before the
// window is raised, and the raise is checked before anything is sent.
func (s *tabShare) Input(a engine.RemoteInput) error {
	if !s.control {
		return engine.ErrRemoteViewOnly
	}
	w, r, title, err := s.live()
	if err != nil {
		return err
	}
	var do func() error
	switch a.Type {
	case "click":
		if a.Button != "" && a.Button != "left" {
			return fmt.Errorf("a tab share takes left clicks only (a context menu could open other tabs)")
		}
		if a.X < 0 || a.Y < 0 || a.X >= r.W || a.Y >= r.H {
			return fmt.Errorf("click at %d,%d is outside the shared page (%dx%d)", a.X, a.Y, r.W, r.H)
		}
		x, y, double := r.X+a.X, r.Y+a.Y, a.Double
		do = func() error { return s.click(x, y, double) }
	case "text":
		if a.Text == "" {
			return nil
		}
		if utf8.RuneCountInString(a.Text) > maxRemoteText {
			return fmt.Errorf("text is longer than %d characters", maxRemoteText)
		}
		text := a.Text
		do = func() error { return s.typeIn(text) }
	case "key":
		combo, ok := allowTabKey(a.Combo, s.goos)
		if !ok {
			return fmt.Errorf("key %q is not allowed in a tab share (only typing and editing keys)", a.Combo)
		}
		do = func() error { return s.press(combo) }
	default:
		return fmt.Errorf("%q is not supported in a tab share", a.Type)
	}
	if err := s.raise(w); err != nil {
		return err
	}
	if !s.sameTitle(w, title) {
		return engine.ErrRemotePaused
	}
	return do()
}

// raise brings the tab's window to the front, so real input reaches it and
// nothing else, and confirms that it got there.
func (s *tabShare) raise(w engine.Window) error {
	if s.front() == w.ID {
		return nil
	}
	if err := s.focus(w.ID); err != nil {
		return fmt.Errorf("could not bring the tab's window forward: %w; nothing sent", err)
	}
	for end := time.Now().Add(800 * time.Millisecond); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if s.front() == w.ID {
			return nil
		}
	}
	return errors.New("the tab's window did not come to the front; nothing sent")
}

// tabNamedKeys may be pressed alone or with shift.
var tabNamedKeys = map[string]bool{
	"enter": true, "tab": true, "esc": true, "backspace": true, "delete": true,
	"up": true, "down": true, "left": true, "right": true,
	"home": true, "end": true, "pageup": true, "pagedown": true, "space": true,
}

// tabEditKeys may be pressed with the platform's command key: select all,
// copy, paste, cut, undo, redo.
var tabEditKeys = map[string]bool{"a": true, "c": true, "v": true, "x": true, "z": true, "y": true}

// allowTabKey decides whether a viewer's key combo may reach the shared tab
// and rewrites it for the host. Allowed: a named key or one character, alone
// or with shift; and cmd/ctrl (+shift) with an editing letter, sent with the
// host's own command key (cmd on macOS, ctrl on Windows) so a Mac viewer's
// cmd+c is a copy on a Windows host, not the Windows key. Everything else —
// alt, function keys, cmd+l / ctrl+t / ctrl+w / ctrl+tab and the rest — is
// refused: those reach the address bar, other tabs, or other apps.
func allowTabKey(combo, goos string) (string, bool) {
	parts := strings.Split(strings.ToLower(strings.TrimSpace(combo)), "+")
	key := parts[len(parts)-1]
	if key == "" {
		return "", false
	}
	var cmd, ctrl, shift bool
	for _, m := range parts[:len(parts)-1] {
		switch m {
		case "cmd", "command", "meta", "super", "win":
			cmd = true
		case "ctrl", "control":
			ctrl = true
		case "shift":
			shift = true
		default: // alt, option, or anything unknown
			return "", false
		}
	}
	single := utf8.RuneCountInString(key) == 1
	pre := ""
	if shift {
		pre = "shift+"
	}
	if !cmd && !ctrl {
		if tabNamedKeys[key] || single {
			return pre + key, true
		}
		return "", false
	}
	if cmd && ctrl || !tabEditKeys[key] {
		return "", false
	}
	primary := "ctrl"
	if goos == "darwin" {
		primary = "cmd"
	}
	return primary + "+" + pre + key, true
}

func runRemoteTab(c *cli.Ctx, args []string) error {
	set, err := parseArgs(args, "id", "url", "title", "app", "port", "fps", "key")
	if err != nil {
		return err
	}
	if err := set.Reject("id", "url", "title", "app", "port", "fps", "key", "view-only"); err != nil {
		return err
	}
	cfg, err := loadRemoteConfig(remoteConfigPath(c.Env))
	if err != nil {
		return err
	}
	cfg.Monitor = nil // a tab share has no monitor
	opts, generated, err := resolveRemoteOptions(set, cfg, c.Env)
	if err != nil {
		return err
	}

	f := tabFilter{ID: set.String("id", ""), URL: set.String("url", ""), Title: set.String("title", ""), App: set.String("app", ""), Kind: "browser"}
	t, w, err := resolvePageTab(f)
	if err != nil {
		return err
	}
	// Chromium on macOS shows its page to accessibility only when asked;
	// the page area is how the share knows where the tab's content is.
	restore, err := engine.WebPrepare(w)
	defer restore()
	if err != nil {
		return err
	}
	defer engine.ReleaseWindowCapture(w)

	control := !set.Has("view-only")
	share := newTabShare(t.ID, control, c.Warnf)
	share.refresh()
	if st := share.State(); st.Paused {
		share.mu.Lock()
		detail := share.detail
		share.mu.Unlock()
		return &cli.ExitError{Code: exitNotFound, Message: fmt.Sprintf("cannot share %s: %s (%s)", t.ID, st.Reason, detail)}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	go share.watch(ctx)

	opts.View = share
	opts.Title = "aos remote · tab"
	handle, err := engine.Remote(opts)
	if err != nil {
		return &cli.ExitError{Code: 1, Message: err.Error()}
	}
	defer handle.Stop()

	state := remoteState{
		URL: handle.URL, LoopbackURL: handle.LoopbackURL, Port: handle.Port,
		PID: os.Getpid(), StartedAt: time.Now().Format(time.RFC3339), Tab: t.ID,
	}
	if err := writeRemoteStateAt(remoteTabStatePath(c.Env), state); err != nil {
		c.Warnf("aos: could not record the share for `remote url`: %v\n", err)
	}
	defer os.Remove(remoteTabStatePath(c.Env))

	if control {
		c.Println("ONE browser tab is shared, with CONTROL of that tab.")
	} else {
		c.Println("ONE browser tab is shared, view-only.")
	}
	c.Printf("  Tab       %s  %s\n", t.ID, t.Title)
	if t.URL != "" {
		c.Printf("  Page      %s\n", t.URL)
	}
	c.Println("Only the page area is sent: no tab strip, no address bar, no other window.")
	c.Println("Switch that window to another tab and the share pauses until you switch back.")
	if control {
		c.Println("A viewer's click or key brings this browser window to the front.")
	}
	c.Println("The link carries the access key, so the link IS the key — share it like one.")
	c.Printf("\n  LAN       %s\n", handle.URL)
	c.Printf("  Local     %s\n\n", handle.LoopbackURL)
	if generated {
		c.Println("This run minted a fresh key, so this link dies with this process.")
		c.Printf("For a link that survives a restart, set a key in %s or AOS_REMOTE_KEY.\n\n", remoteConfigPath(c.Env))
	}
	c.Println("Press Ctrl-C to revoke the link and stop.")
	<-ctx.Done()
	c.Println("\naos: link revoked.")
	return nil
}
