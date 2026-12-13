package engine

import (
	"errors"
	"fmt"

	"github.com/muthuishere/aos/internal/engine/core"
)

// The tab group reads tab strips out of the accessibility tree when an app
// has no scripting interface. These are thin, ID-based doors onto the
// adapter for it; everything else in this package matches windows by
// app/title, which a tab switch changes under your feet.

// WindowTexts returns every named accessibility element of one window
// (AX on macOS, UI Automation on Windows), with normalized roles.
func WindowTexts(windowID string) ([]TextItem, error) {
	return defaultAdapter.AccessibleTexts(windowID)
}

// BrowserUITexts is WindowTexts without the web page, where the platform can
// tell them apart (Windows).
func BrowserUITexts(windowID string) ([]TextItem, error) {
	if b, ok := defaultAdapter.(interface {
		BrowserUITexts(id string) ([]core.TextItem, error)
	}); ok {
		return b.BrowserUITexts(windowID)
	}
	return WindowTexts(windowID)
}

// AccessibilityBusOK reports whether the platform's accessibility bus
// answers. Only Linux has one to be missing (AT-SPI); elsewhere nil.
func AccessibilityBusOK() error {
	if b, ok := defaultAdapter.(interface{ AccessibleBusOK() error }); ok {
		return b.AccessibleBusOK()
	}
	return nil
}

// FocusWindowID raises one window by its ID.
func FocusWindowID(windowID string) error { return defaultAdapter.Focus(windowID) }

// PressElement activates the element at (x, y) inside w through
// accessibility (AXPress / UIA Invoke or Select), without moving the pointer.
func PressElement(w Window, x, y int) error {
	p, ok := defaultAdapter.(core.ElementPresser)
	if !ok {
		return errors.New("this platform has no accessibility press")
	}
	return p.PressElementAt(w, x, y)
}

// ClickAt clicks the left button once at a global point.
func ClickAt(x, y int) error { return defaultAdapter.MouseClick(x, y, MouseLeft, 1) }

// WebNode is one element of a browser tab's web content.
type WebNode = core.WebNode

// ErrWebStale: the element at a ref is not the one that was read.
var ErrWebStale = core.ErrWebStale

// ErrWebFocus: focusing a field did not make it the focused element.
var ErrWebFocus = core.ErrWebFocus

// ErrWebValueIgnored: a rich editor took no value; it needs keys.
var ErrWebValueIgnored = core.ErrWebValueIgnored

// WebPrepare makes window w's page visible to accessibility; call restore
// when done (it undoes AXEnhancedUserInterface when this turned it on).
func WebPrepare(w Window) (func(), error) {
	r, err := webReader()
	if err != nil {
		return func() {}, err
	}
	return r.WebPrepare(w)
}

// FrontmostPID is the process of the app with keyboard focus (the one
// typed keys go to).
func FrontmostPID() (int, error) {
	f, ok := defaultAdapter.(interface{ FrontmostPID() (int, error) })
	if !ok {
		return 0, errors.New("this platform cannot tell the frontmost app")
	}
	return f.FrontmostPID()
}

// WebTarget is a focused web element held for identity checks.
type WebTarget = core.WebTarget

// FocusWebElement focuses the element at index and returns a handle that checks
// later that the very same element still has focus.
func FocusWebElement(w Window, maxNodes, maxDepth, index int, role, label string) (WebTarget, error) {
	r, err := webReader()
	if err != nil {
		return nil, err
	}
	return r.WebFocus(w, maxNodes, maxDepth, index, role, label)
}

// Web actions for WebAct.
const (
	WebPress = core.WebPress
	WebFocus = core.WebFocus
)

func webReader() (core.WebReader, error) {
	r, ok := defaultAdapter.(core.WebReader)
	if !ok {
		return nil, errors.New("reading web content is not supported on this platform yet")
	}
	return r, nil
}

// WebTree reads the web content of window w's selected tab. When w has no
// ID (it is on another Space, so not in the on-screen list), the ID found
// through accessibility is filled in.
func WebTree(w *Window, maxNodes, maxDepth int) ([]WebNode, error) {
	r, err := webReader()
	if err != nil {
		return nil, err
	}
	nodes, id, err := r.WebTree(*w, maxNodes, maxDepth)
	if w.ID == "" {
		w.ID = id
	}
	return nodes, err
}

// WebAct presses or focuses the web element at preorder index, only when
// it still has role and label; ErrWebStale otherwise.
func WebAct(w Window, maxNodes, maxDepth, index, action int, role, label string) error {
	r, err := webReader()
	if err != nil {
		return err
	}
	return r.WebAct(w, maxNodes, maxDepth, index, action, role, label)
}

func targeted() (core.TargetedInput, error) {
	t, ok := defaultAdapter.(core.TargetedInput)
	if !ok {
		return nil, errors.New("this platform cannot send keys to a background window")
	}
	return t, nil
}

// PostTextTo types text into window w's process without focusing or
// raising it (macOS CGEventPostToPid, Windows PostMessage). Unlike TypeTo it
// never falls back to the focus route, which is what a browser page needs
// once its field has accessibility focus.
func PostTextTo(w Window, text string) error {
	t, err := targeted()
	if err != nil {
		return err
	}
	return t.TypeTextTo(w, text)
}

// PostKeyTo presses combo in window w's process without focusing it.
func PostKeyTo(w Window, combo string) error {
	chord, err := ParseChord(combo)
	if err != nil {
		return err
	}
	t, err := targeted()
	if err != nil {
		return err
	}
	return t.PressChordTo(w, chord)
}

// webTyper is an adapter with its own way to send keys to a web field that
// FocusWebElement focused (Windows).
type webTyper interface {
	WebTypeText(w core.Window, text string) error
	WebPressEnter(w core.Window) error
}

// TypeWebText types text into the web field FocusWebElement focused, without
// focusing or raising the browser.
func TypeWebText(w Window, text string) error {
	if t, ok := defaultAdapter.(webTyper); ok {
		return t.WebTypeText(w, text)
	}
	return PostTextTo(w, text)
}

// PressWebKey presses combo in the web field FocusWebElement focused.
func PressWebKey(w Window, combo string) error {
	if t, ok := defaultAdapter.(webTyper); ok {
		if combo != "enter" {
			return fmt.Errorf("only enter can be pressed in a background browser page, not %q", combo)
		}
		return t.WebPressEnter(w)
	}
	return PostKeyTo(w, combo)
}

// browserTabber opens and closes tabs of a background browser window
// without focusing it (Windows).
type browserTabber interface {
	BrowserOpenTab(w core.Window, url string) error
	BrowserCloseTab(w core.Window) error
	BrowserPressClose(w core.Window, matches func(name string) bool, nth int) (bool, error)
	BrowserStartBehind(path string, args []string) ([]string, error)
}

// ErrBrowserMinimised and ErrCameForward re-export the core errors.
var (
	ErrBrowserMinimised = core.ErrBrowserMinimised
	ErrCameForward      = core.ErrCameForward
)

// StartBrowserBehind runs a browser with args that open a window and keeps that
// window behind all others. It returns the new windows' ids.
func StartBrowserBehind(path string, args []string) ([]string, error) {
	b, ok := defaultAdapter.(browserTabber)
	if !ok {
		return nil, ErrNotImplemented
	}
	return b.BrowserStartBehind(path, args)
}

// PressBrowserTabClose presses the close button of the nth tab (from 1) whose
// name matches, whichever tab window w shows. False: it has no such button.
func PressBrowserTabClose(w Window, matches func(name string) bool, nth int) (bool, error) {
	b, ok := defaultAdapter.(browserTabber)
	if !ok {
		return false, ErrNotImplemented
	}
	return b.BrowserPressClose(w, matches, nth)
}

// OpenBrowserTab opens url in a new tab of background browser window w.
func OpenBrowserTab(w Window, url string) error {
	b, ok := defaultAdapter.(browserTabber)
	if !ok {
		return ErrNotImplemented
	}
	return b.BrowserOpenTab(w, url)
}

// CloseBrowserTab closes the selected tab of browser window w.
func CloseBrowserTab(w Window) error {
	b, ok := defaultAdapter.(browserTabber)
	if !ok {
		return ErrNotImplemented
	}
	return b.BrowserCloseTab(w)
}

// ShellInfo re-exports core.ShellInfo.
type ShellInfo = core.ShellInfo

func consoleDriver() (core.ConsoleDriver, error) {
	d, ok := defaultAdapter.(core.ConsoleDriver)
	if !ok {
		return nil, ErrNotImplemented
	}
	return d, nil
}

// TerminalShells lists the shells behind terminal window w (Windows).
func TerminalShells(w Window) ([]ShellInfo, error) {
	d, err := consoleDriver()
	if err != nil {
		return nil, err
	}
	return d.TerminalShells(w)
}

// ConsoleType types text into shell pid's console, focus-free (Windows).
func ConsoleType(pid int, text string) error {
	d, err := consoleDriver()
	if err != nil {
		return err
	}
	return d.ConsoleType(pid, text)
}

// ConsoleKey presses combo in shell pid's console (Windows).
func ConsoleKey(pid int, combo string) error {
	d, err := consoleDriver()
	if err != nil {
		return err
	}
	chord, err := ParseChord(combo)
	if err != nil {
		return err
	}
	return d.ConsoleKey(pid, chord)
}

// ConsoleRead returns the visible screen of shell pid's console (Windows).
func ConsoleRead(pid int) (string, error) {
	d, err := consoleDriver()
	if err != nil {
		return "", err
	}
	return d.ConsoleRead(pid)
}

// ConsoleClose ends shell pid with exit code 0 (Windows Terminal then
// closes its tab).
func ConsoleClose(pid int) error {
	d, err := consoleDriver()
	if err != nil {
		return err
	}
	return d.ConsoleClose(pid)
}

// FocusWindowNoInput raises a window without injecting input to get past
// the foreground lock (Windows); elsewhere it is FocusWindowID.
func FocusWindowNoInput(id string) error {
	if f, ok := defaultAdapter.(interface{ FocusNoInput(string) error }); ok {
		return f.FocusNoInput(id)
	}
	return defaultAdapter.Focus(id)
}

// WebSetValue sets a web field's value without focus or keys (Windows
// LegacyIAccessible). ErrNotImplemented where the platform has no such route,
// ErrWebValueIgnored when the field only takes keys.
func WebSetValue(w Window, maxNodes, maxDepth, index int, role, label, value string) error {
	s, ok := defaultAdapter.(interface {
		WebSetValue(core.Window, int, int, int, string, string, string) error
	})
	if !ok {
		return ErrNotImplemented
	}
	return s.WebSetValue(w, maxNodes, maxDepth, index, role, label, value)
}
