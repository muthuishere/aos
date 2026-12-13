//go:build windows

package windows

// Driving a Chromium page (Chrome, Edge) without the browser ever becoming
// the foreground window. Measured on Windows 11 with Chrome 159 and Edge,
// 2026-12-13, with real key presses streaming into the front window:
//
//   - By default UIA Invoke, Toggle and ValuePattern.SetValue focus the element
//     first, which brings the browser to the front (the person's next keys land
//     in the page). newQuietUIA turns that off. LegacyIAccessible leaves the
//     foreground alone either way, and also presses elements with no Invoke
//     pattern.
//   - UIA SetFocus always takes the front; LegacyIAccessible's
//     Select(TAKEFOCUS) gives the element the focus without that.
//   - Chromium drops keys posted to a window it thinks is inactive. Telling
//     the window it is active (WM_NCACTIVATE, WM_ACTIVATE, WM_SETFOCUS sent to
//     it alone) makes it take posted keys as real ones; the system's
//     foreground window does not change and no key of the person's is lost.
//   - Chromium freezes the page of a window that is completely covered: its
//     tree goes stale and actions fail. It treats a window that is being
//     dragged as visible, so announcing a drag of the browser window (an
//     accessibility event; nothing moves) wakes the page.

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/muthuishere/aos/internal/engine/core"
	"golang.org/x/sys/windows"
)

var (
	procNotifyWinEvent  = user32.NewProc("NotifyWinEvent")
	procCreateRectRgn   = gdi32.NewProc("CreateRectRgn")
	procCombineRgn      = gdi32.NewProc("CombineRgn")
	procGetTopWindow    = user32.NewProc("GetTopWindow")
	procIsWindowEnabled = user32.NewProc("IsWindowEnabled")
	procGetWindow       = user32.NewProc("GetWindow")
)

const (
	chromiumClass = "Chrome_WidgetWin_1"

	eventMoveSizeStart = 0x000A
	eventMoveSizeEnd   = 0x000B

	wmActivate   = 0x0006
	wmSetFocus   = 0x0007
	wmKillFocus  = 0x0008
	wmNCActivate = 0x0086
	wmCommand    = 0x0111

	// Chromium's command ids (chrome/app/chrome_command_ids.h), the same in
	// Chrome and Edge and in every UI language.
	idcNewTab   = 34014
	idcCloseTab = 34015

	legacySelect        = 3
	legacyTakeFocus     = 1 // SELFLAG_TAKEFOCUS
	elCurrentIsEnabled  = 28
	elCurrentClassName  = 30
	uiaENotEnabled      = 0x80040200
	gwHwndNext          = 2
	rgnDiff             = 4
	nullRegion          = 1
	pageWake            = 700 * time.Millisecond
	actionRetry         = 2 * time.Second
	focusLandsWithin    = 800 * time.Millisecond
	valueSettlesWithin  = 600 * time.Millisecond
	keysDrain           = 120 * time.Millisecond
	propAriaProperties  = 30102
	vtBSTR              = 8
	omniboxClass        = "OmniboxViewViews"
	omniboxReadyTimeout = 3 * time.Second
	ctTabItem           = 50019
)

func isChromium(hwnd uintptr) bool { return className(hwnd) == chromiumClass }

func windowPID(hwnd uintptr) uint32 {
	var pid uint32
	procGetWindowThreadPID.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	return pid
}

func foregroundHwnd() uintptr {
	h, _, _ := procGetForegroundWnd.Call()
	return h
}

// fullyCovered reports whether opaque windows above hwnd hide all of it,
// which is when Chromium stops updating its page.
func fullyCovered(hwnd uintptr) bool {
	if isMinimised(hwnd) || foregroundHwnd() == hwnd {
		return false
	}
	region := func(h uintptr) uintptr {
		b := frameBounds(h)
		r, _, _ := procCreateRectRgn.Call(uintptr(b.X), uintptr(b.Y), uintptr(b.X+b.W), uintptr(b.Y+b.H))
		return r
	}
	left := region(hwnd)
	if left == 0 {
		return false
	}
	defer procDeleteObject.Call(left)
	// From the top of the z-order down to hwnd. Not EnumWindows: its Go
	// callback is never freed, and `watch tab` asks every second for hours.
	h, _, _ := procGetTopWindow.Call(0)
	for i := 0; h != 0 && h != hwnd && i < 5000; i++ {
		if hidesWhatIsBelow(h) {
			if r := region(h); r != 0 {
				kind, _, _ := procCombineRgn.Call(left, left, r, rgnDiff)
				procDeleteObject.Call(r)
				if kind == nullRegion {
					return true
				}
			}
		}
		h, _, _ = procGetWindow.Call(h, gwHwndNext)
	}
	return false
}

// hidesWhatIsBelow: a visible, opaque window. See-through ones (overlays,
// aos captions) hide nothing.
func hidesWhatIsBelow(h uintptr) bool {
	if v, _, _ := procIsWindowVisible.Call(h); v == 0 || isMinimised(h) || isCloaked(h) {
		return false
	}
	ex, _, _ := procGetWindowLongPtrW.Call(h, gwlExStyle)
	return ex&(wsExLayered|wsExTransparent) == 0
}

var (
	wokenMu sync.Mutex
	woken   = map[uintptr]bool{}
)

// wakePage makes Chromium update the page of a completely covered window
// until sleepPage. Nothing changes on screen. It is called before every
// read, because a window the person really drags ends it and a window can get
// covered during a long watch; only the first call waits. If aos dies before
// sleepPage, the next real drag resets it.
func wakePage(hwnd uintptr) {
	if !isChromium(hwnd) || !fullyCovered(hwnd) {
		return
	}
	procNotifyWinEvent.Call(eventMoveSizeStart, hwnd, 0, 0)
	wokenMu.Lock()
	first := !woken[hwnd]
	woken[hwnd] = true
	wokenMu.Unlock()
	if first {
		time.Sleep(pageWake)
	}
}

func sleepPage(hwnd uintptr) {
	wokenMu.Lock()
	was := woken[hwnd]
	delete(woken, hwnd)
	wokenMu.Unlock()
	if was {
		procNotifyWinEvent.Call(eventMoveSizeEnd, hwnd, 0, 0)
	}
}

// legacyDo runs one LegacyIAccessible action on el. A page that is still
// waking up answers "not enabled" for a moment, so that is retried; an
// element that is really disabled fails at once.
func legacyDo(el uintptr, act func(p uintptr) uintptr) error {
	p := pattern(el, legacyPatternID)
	if p == 0 {
		return errors.New("the element has no LegacyIAccessible pattern")
	}
	defer release(p)
	for end := time.Now().Add(actionRetry); ; time.Sleep(50 * time.Millisecond) {
		hr := act(p)
		if !failed(hr) {
			return nil
		}
		if uint32(hr) != uiaENotEnabled {
			return hrErr("LegacyIAccessible", hr)
		}
		if time.Now().After(end) {
			return errNotEnabled
		}
		var enabled int32
		vcall(el, elCurrentIsEnabled, uintptr(unsafe.Pointer(&enabled)))
		if enabled == 0 {
			return errNotEnabled
		}
	}
}

var errNotEnabled = errors.New("the element is disabled")

func legacyPress(el uintptr) error {
	return legacyDo(el, func(p uintptr) uintptr { return vcall(p, legacyDoDefault) })
}

func legacyFocus(el uintptr) error {
	return legacyDo(el, func(p uintptr) uintptr { return vcall(p, legacySelect, legacyTakeFocus) })
}

func legacyValue(el uintptr) string {
	p := pattern(el, legacyPatternID)
	if p == 0 {
		return ""
	}
	defer release(p)
	return getBSTR(p, legacyGetValue)
}

// takesOnlyKeys reports a rich editor (contenteditable: chat boxes, Lexical,
// ProseMirror). Setting its value replaces the text behind the page's back (no
// input event), so the page never learns of it. Chromium calls it multiline,
// like a textarea; only the editor has elements inside. When both are empty
// they look the same, and keys are right for either.
func (u *uiaWeb) takesOnlyKeys(el uintptr) bool {
	var v variant
	if hr := vcall(el, elGetCurPropValue, propAriaProperties, uintptr(unsafe.Pointer(&v))); failed(hr) {
		return false
	}
	props := ""
	if v.VT == vtBSTR {
		props = bstrToString(v.Val)
	}
	procVariantClear.Call(uintptr(unsafe.Pointer(&v)))
	if !strings.Contains(props, "multiline=true") {
		return false
	}
	inside := false
	u.children(el, func(uintptr) bool { inside = true; return false })
	return inside || legacyValue(el) == ""
}

// legacySet sets el's value and reads it back: core.ErrWebValueIgnored when
// the field says yes and changes nothing.
func legacySet(el uintptr, value string) error {
	before := legacyValue(el)
	err := legacyDo(el, func(p uintptr) uintptr {
		b := bstr(value)
		defer freeBSTR(b)
		return vcall(p, legacySetValue, b)
	})
	if err != nil {
		return err
	}
	if before == value {
		return nil
	}
	// Any change counts: pages reformat what they are given, and a password
	// field reads back as dots.
	for end := time.Now().Add(valueSettlesWithin); time.Now().Before(end); time.Sleep(30 * time.Millisecond) {
		if legacyValue(el) != before {
			return nil
		}
	}
	return core.ErrWebValueIgnored
}

func hasKeyboardFocus(el uintptr) bool {
	var f int32
	hr := vcall(el, elHasKeyboardFocus, uintptr(unsafe.Pointer(&f)))
	return !failed(hr) && f != 0
}

func tell(hwnd uintptr, msg uint32, w, l uintptr) {
	var res uintptr
	procSendMessageTimeout.Call(hwnd, uintptr(msg), w, l, smtoAbortIfHung, 1000, uintptr(unsafe.Pointer(&res)))
}

// pretendActive tells a background Chromium window that it is active, so it
// accepts posted keys; the foreground window stays what it was. The returned
// func takes it back. It refuses where the trick would really move focus: a
// minimised window, or another window of the same browser in front (both
// share one input queue).
func pretendActive(hwnd uintptr) (func(), error) {
	fg := foregroundHwnd()
	if fg == hwnd {
		return func() {}, nil // it is active
	}
	if isMinimised(hwnd) {
		return nil, core.ErrBrowserMinimised
	}
	if fg != 0 && windowPID(fg) == windowPID(hwnd) {
		return nil, errors.New("another window of this browser is in front; typing would switch to the tab's window")
	}
	tell(hwnd, wmNCActivate, 1, 0)
	tell(hwnd, wmActivate, 1, 0)
	tell(hwnd, wmSetFocus, 0, 0)
	return func() {
		time.Sleep(keysDrain) // posted keys first: a sent message overtakes them
		if foregroundHwnd() == hwnd {
			return // the person switched to it meanwhile; it is active for real
		}
		tell(hwnd, wmKillFocus, 0, 0)
		tell(hwnd, wmActivate, 0, 0)
		tell(hwnd, wmNCActivate, 0, 0)
	}, nil
}

// WebTypeText posts text to the field WebFocus focused, as key input the
// page sees as real.
func (a *Adapter) WebTypeText(w core.Window, text string) error {
	top, err := parseHwnd(w.ID)
	if err != nil {
		return err
	}
	for _, line := range strings.SplitAfter(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		for _, u := range windows.StringToUTF16(strings.TrimSuffix(line, "\n")) {
			if u == 0 {
				break
			}
			if err := post(top, wmChar, uintptr(u), 1); err != nil {
				return err
			}
			time.Sleep(postKeyDelay)
		}
		if strings.HasSuffix(line, "\n") {
			if err := postEnter(top); err != nil {
				return err
			}
		}
	}
	return nil
}

// WebPressEnter posts Enter to the field WebFocus focused.
func (a *Adapter) WebPressEnter(w core.Window) error {
	top, err := parseHwnd(w.ID)
	if err != nil {
		return err
	}
	return postEnter(top)
}

func postEnter(top uintptr) error {
	const l = 1 | 0x1c<<16 // repeat 1, Enter's scan code
	if err := post(top, wmKeyDown, 0x0D, l); err != nil {
		return err
	}
	time.Sleep(20 * time.Millisecond)
	return post(top, wmKeyUp, 0x0D, l|1<<30|1<<31)
}

// browserWindow checks that w is a Chromium window aos can drive from
// behind.
func (a *Adapter) browserWindow(w core.Window) (uintptr, error) {
	top, err := parseHwnd(w.ID)
	if err != nil {
		return 0, err
	}
	if !isChromium(top) {
		return 0, fmt.Errorf("%s is not a Chromium browser window", w.App)
	}
	if on, _, _ := procIsWindowEnabled.Call(top); on == 0 {
		return 0, fmt.Errorf("the browser window is waiting for an answer to a dialog%s; answer it first", a.dialogOver(top))
	}
	return top, nil
}

// dialogOver quotes the dialog that blocks window top (": \"…\""), or is empty.
func (a *Adapter) dialogOver(top uintptr) string {
	h, _, _ := procGetTopWindow.Call(0)
	for i := 0; h != 0 && i < 5000; i++ {
		visible, _, _ := procIsWindowVisible.Call(h)
		if owner, _, _ := procGetWindow.Call(h, gwOwner); owner == top && visible != 0 {
			items, _ := a.AccessibleTexts(fmt.Sprint(h))
			for _, it := range items {
				if it.Role == "text" {
					return fmt.Sprintf(": %q", it.Text)
				}
			}
		}
		h, _, _ = procGetWindow.Call(h, gwHwndNext)
	}
	return ""
}

// BrowserPressClose presses the close button of one tab: the nth (from 1) of
// those whose name matches. The window may be behind, minimised or in front, and
// the tab it shows stays the same. False when that tab has no close button to
// press (narrow and pinned tabs hide it).
func (a *Adapter) BrowserPressClose(w core.Window, matches func(name string) bool, nth int) (bool, error) {
	top, err := a.browserWindow(w)
	if err != nil {
		return false, err
	}
	s, done, err := openUIA()
	if err != nil {
		return false, err
	}
	defer done()
	wakePage(top)
	defer sleepPage(top)
	tab := s.browserUI(top, func(el uintptr, ct int32) bool {
		if ct != ctTabItem || !matches(getBSTR(el, elCurrentName)) {
			return false
		}
		nth--
		return nth == 0
	})
	if tab == 0 {
		return false, errors.New("the tab is gone from the browser's tab strip")
	}
	defer release(tab)
	button := s.browserUnder(tab, func(el uintptr, ct int32) bool {
		return strings.Contains(getBSTR(el, elCurrentClassName), "CloseButton")
	})
	if button == 0 {
		return false, nil
	}
	defer release(button)
	if err := legacyPress(button); errors.Is(err, errNotEnabled) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	return true, nil
}

// BrowserCloseTab closes the selected tab of browser window w with the
// browser's own command: no key, no focus.
func (a *Adapter) BrowserCloseTab(w core.Window) error {
	top, err := a.browserWindow(w)
	if err != nil {
		return err
	}
	return post(top, wmCommand, idcCloseTab, 0)
}

// BrowserOpenTab opens url in a new tab of background browser window w: the
// browser's own new-tab command, then its address bar through accessibility.
// The window stays where it is.
func (a *Adapter) BrowserOpenTab(w core.Window, url string) error {
	top, err := a.browserWindow(w)
	if err != nil {
		return err
	}
	if foregroundHwnd() == top {
		return errors.New("the browser window is in front; a new tab would cover what the person is looking at")
	}
	defer holdFront()()
	s, done, err := openUIA()
	if err != nil {
		return err
	}
	defer done()
	// Pretend first: it refuses the cases where a new tab would take focus.
	back, err := pretendActive(top)
	if err != nil {
		return err
	}
	defer back()
	tell(top, wmCommand, idcNewTab, 0)
	if url == "" {
		return nil
	}
	abandon := func(err error) error {
		_ = post(top, wmCommand, idcCloseTab, 0)
		return err
	}
	var bar uintptr
	for end := time.Now().Add(omniboxReadyTimeout); ; time.Sleep(60 * time.Millisecond) {
		// A new tab starts with an empty, focused address bar.
		if bar = s.omnibox(top); bar != 0 {
			if hasKeyboardFocus(bar) && legacyValue(bar) == "" {
				break
			}
			release(bar)
		}
		if time.Now().After(end) {
			return abandon(errors.New("the new tab's address bar did not show up"))
		}
	}
	defer release(bar)
	// The space at the end stops the address bar from completing the URL to
	// a longer one from history; the browser trims it.
	if err := legacyDo(bar, func(p uintptr) uintptr {
		b := bstr(url + " ")
		defer freeBSTR(b)
		return vcall(p, legacySetValue, b)
	}); err != nil {
		return abandon(err)
	}
	time.Sleep(150 * time.Millisecond)
	if got := strings.TrimSpace(legacyValue(bar)); got != url {
		return abandon(fmt.Errorf("the address bar shows %q instead of the URL; not opening it", got))
	}
	if !hasKeyboardFocus(bar) {
		return abandon(errors.New("the address bar lost focus; not opening the URL"))
	}
	return postEnter(top)
}

// BrowserUITexts is AccessibleTexts without the page: a browser window's own
// tabs and buttons. A long page takes longer to read than tab commands may
// wait, and its role=tab elements are not browser tabs.
func (a *Adapter) BrowserUITexts(id string) ([]core.TextItem, error) {
	hwnd, err := parseHwnd(id)
	if err != nil || !isChromium(hwnd) {
		return a.AccessibleTexts(id)
	}
	items, tabs, err := browserUITexts(hwnd)
	if err != nil {
		return nil, err
	}
	if !tabs { // an app drawn as one page (VS Code), or a window without a tab strip
		return a.AccessibleTexts(id)
	}
	return items, nil
}

func browserUITexts(hwnd uintptr) (items []core.TextItem, tabs bool, err error) {
	s, done, err := openUIA()
	if err != nil {
		return nil, false, err
	}
	defer done()
	s.browserUI(hwnd, func(el uintptr, ct int32) bool {
		var off int32
		vcall(el, elCurrentIsOffscreen, uintptr(unsafe.Pointer(&off)))
		text := strings.TrimSpace(getBSTR(el, elCurrentName))
		var r rect
		vcall(el, elCurrentBoundingRect, uintptr(unsafe.Pointer(&r)))
		if off != 0 || text == "" || r.Right <= r.Left || r.Bottom <= r.Top {
			return false
		}
		tabs = tabs || ct == ctTabItem
		items = append(items, core.TextItem{
			Text: text, Role: uiaRole(ct), Source: "accessibility",
			Bounds: core.Rect{X: int(r.Left), Y: int(r.Top), W: int(r.Right - r.Left), H: int(r.Bottom - r.Top)},
		})
		return false
	})
	return items, tabs, nil
}

// omnibox finds the address bar (AddRef'd).
func (s *uiaSession) omnibox(top uintptr) uintptr {
	return s.browserUI(top, func(el uintptr, _ int32) bool { return getBSTR(el, elCurrentClassName) == omniboxClass })
}

// browserUI finds the first element of a browser window (AddRef'd) that match
// accepts, skipping web content: a page can hold thousands of nodes.
func (s *uiaSession) browserUI(top uintptr, match func(el uintptr, controlType int32) bool) uintptr {
	var root uintptr
	if hr := vcall(s.uia, uiaElementFromHandle, top, uintptr(unsafe.Pointer(&root))); failed(hr) || root == 0 {
		return 0
	}
	defer release(root)
	return s.browserUnder(root, match)
}

func (s *uiaSession) browserUnder(root uintptr, match func(el uintptr, controlType int32) bool) uintptr {
	u := &uiaWeb{uia: s.uia}
	if hr := vcall(s.uia, uiaControlViewWalker, uintptr(unsafe.Pointer(&u.walker))); failed(hr) || u.walker == 0 {
		return 0
	}
	defer release(u.walker)
	budget := 3000
	var find func(el uintptr, depth int) uintptr
	find = func(el uintptr, depth int) (hit uintptr) {
		u.children(el, func(c uintptr) bool {
			if budget--; budget <= 0 || depth > 30 {
				return false
			}
			var ct int32
			vcall(c, elCurrentControlType, uintptr(unsafe.Pointer(&ct)))
			if ct == ctDocument {
				return true
			}
			if match(c, ct) {
				vcall(c, 1) // AddRef: children() releases c
				hit = c
				return false
			}
			hit = find(c, depth+1)
			return hit == 0
		})
		return hit
	}
	return find(root, 0)
}
