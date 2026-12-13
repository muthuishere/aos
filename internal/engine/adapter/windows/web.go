//go:build windows

package windows

// The web content of a browser window through UI Automation, for
// `aos tab read/type/click` and `aos watch tab`. Chrome and Edge put the
// selected tab's page under a Document element; Chromium builds its
// accessibility tree on demand when a UIA client asks, so the first walk can
// find an empty document and is retried briefly.
//
// Every action goes through LegacyIAccessible, which leaves the foreground
// window alone; Invoke and SetValue do not (see webquiet.go).
//
// Roles are mapped onto the macOS AX names so the tab group renders both
// platforms the same way.

import (
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/muthuishere/aos/internal/engine/core"
)

const (
	uiaControlViewWalker  = 14
	walkerFirstChild      = 4
	walkerNextSibling     = 6
	elGetCurPropValue     = 10
	elHasKeyboardFocus    = 26
	elCurrentHelpText     = 31
	elCurrentAutomationID = 29
	propValueValue        = 30045
	propHeadingLevel      = 30173
	ctDocument            = 50030
)

var procVariantClear = oleaut32.NewProc("VariantClear")

type variant struct {
	VT       uint16
	_, _, _  uint16
	Val, Pad uintptr
}

func uiaWebRole(ct int32, level int) string {
	switch ct {
	case 50000, 50031:
		return "AXButton"
	case 50005:
		return "AXLink"
	case 50004:
		return "AXTextField"
	case 50003:
		return "AXComboBox"
	case 50002:
		return "AXCheckBox"
	case 50013:
		return "AXRadioButton"
	case 50008:
		return "AXList"
	case 50006:
		return "AXImage"
	case 50030:
		return "AXWebArea"
	case 50020:
		if level > 0 {
			return "AXHeading"
		}
		return "AXStaticText"
	}
	return "AXGroup"
}

type uiaWeb struct {
	uia, walker uintptr
}

func (u *uiaWeb) str(el uintptr, slot int) string {
	var b uintptr
	vcall(el, slot, uintptr(unsafe.Pointer(&b)))
	s := strings.TrimSpace(bstrToString(b))
	if b != 0 {
		procSysFreeString.Call(b)
	}
	return s
}

func (u *uiaWeb) prop(el uintptr, id int) variant {
	var v variant
	vcall(el, elGetCurPropValue, uintptr(id), uintptr(unsafe.Pointer(&v)))
	return v
}

func (u *uiaWeb) node(el uintptr, depth int) (core.WebNode, int32) {
	var ct int32
	vcall(el, elCurrentControlType, uintptr(unsafe.Pointer(&ct)))
	n := core.WebNode{Depth: depth, Title: u.str(el, elCurrentName), Placeholder: u.str(el, elCurrentHelpText),
		DOMID: u.str(el, elCurrentAutomationID)}
	if v := u.prop(el, propHeadingLevel); v.VT == 3 /* VT_I4 */ {
		if l := int(int32(v.Val)) - 80050; l > 0 && l < 10 {
			n.Level = l
		}
	}
	if v := u.prop(el, propValueValue); v.VT == 8 /* VT_BSTR */ {
		n.Value = strings.TrimSpace(bstrToString(v.Val))
		procVariantClear.Call(uintptr(unsafe.Pointer(&v)))
	}
	var focus int32
	vcall(el, elHasKeyboardFocus, uintptr(unsafe.Pointer(&focus)))
	n.Focused = focus != 0
	var r rect
	vcall(el, elCurrentBoundingRect, uintptr(unsafe.Pointer(&r)))
	n.Bounds = core.Rect{X: int(r.Left), Y: int(r.Top), W: int(r.Right - r.Left), H: int(r.Bottom - r.Top)}
	n.Role = uiaWebRole(ct, n.Level)
	return n, ct
}

func (u *uiaWeb) children(el uintptr, each func(uintptr) bool) {
	var c uintptr
	vcall(u.walker, walkerFirstChild, el, uintptr(unsafe.Pointer(&c)))
	for c != 0 {
		if !each(c) {
			release(c)
			return
		}
		var next uintptr
		vcall(u.walker, walkerNextSibling, c, uintptr(unsafe.Pointer(&next)))
		release(c)
		c = next
	}
}

// shownDocument returns the Document element of the tab hwnd is showing
// (AddRef'd), or 0.
func (u *uiaWeb) shownDocument(root, hwnd uintptr) uintptr {
	budget := 4000
	docs := u.documents(root, 0, &budget, nil)
	if len(docs) == 0 {
		return 0
	}
	shown := 0
	if len(docs) > 1 {
		pages := make([]core.WebPage, len(docs))
		for i, d := range docs {
			var r rect
			vcall(d, elCurrentBoundingRect, uintptr(unsafe.Pointer(&r)))
			pages[i] = core.WebPage{Title: getBSTR(d, elCurrentName), Top: int(r.Top)}
		}
		shown = core.ShownPage(windowTitle(hwnd), frameBounds(hwnd).Y, pages)
	}
	for i, d := range docs {
		if i != shown {
			release(d)
		}
	}
	return docs[shown]
}

// documents collects the Document elements under el (AddRef'd), not looking
// inside them: those are frames of the page.
func (u *uiaWeb) documents(el uintptr, depth int, budget *int, docs []uintptr) []uintptr {
	if depth > 40 || *budget <= 0 {
		return docs
	}
	*budget--
	u.children(el, func(c uintptr) bool {
		var ct int32
		vcall(c, elCurrentControlType, uintptr(unsafe.Pointer(&ct)))
		if ct == ctDocument {
			vcall(c, 1) // AddRef: children() releases c
			docs = append(docs, c)
		} else {
			docs = u.documents(c, depth+1, budget, docs)
		}
		return true
	})
	return docs
}

type webWalk struct {
	nodes              []core.WebNode
	maxNodes, maxDepth int
	act, action        int
	role, label        string
	rc                 int     // 1 not reached, 0 done, -1 failed, 2 stale, 3 focus did not land
	err                error   // why, when rc is -1
	held               uintptr // the focused target (AddRef'd), for WebFocus
	value              string  // for WebSetValue
}

func (u *uiaWeb) walk(el uintptr, depth int, w *webWalk) {
	u.children(el, func(c uintptr) bool {
		if len(w.nodes) >= w.maxNodes || depth > w.maxDepth || (w.act >= 0 && w.rc != 1) {
			return false
		}
		n, _ := u.node(c, depth)
		w.nodes = append(w.nodes, n)
		if len(w.nodes)-1 == w.act {
			w.rc = u.perform(c, n, w)
			return false
		}
		if n.Role != "AXStaticText" && n.Role != "AXImage" {
			u.walk(c, depth+1, w)
		}
		return true
	})
}

func (u *uiaWeb) perform(el uintptr, n core.WebNode, w *webWalk) int {
	if n.Role != w.role || n.WebLabel() != w.label {
		return 2
	}
	switch w.action {
	case core.WebFocus:
		// Focus, then prove it; never a press instead.
		if w.err = legacyFocus(el); w.err != nil {
			return 3
		}
		for end := time.Now().Add(focusLandsWithin); time.Now().Before(end); time.Sleep(30 * time.Millisecond) {
			if hasKeyboardFocus(el) {
				vcall(el, 1) // AddRef: held past the walk
				w.held = el
				return 0
			}
		}
		return 3
	case webSetValue:
		if u.takesOnlyKeys(el) {
			w.err = core.ErrWebValueIgnored
		} else {
			w.err = legacySet(el, w.value)
		}
	default:
		w.err = legacyPress(el)
	}
	if w.err != nil {
		return -1
	}
	return 0
}

func (a *Adapter) webWalk(win core.Window, w *webWalk) error {
	err := a.webWalkThen(win, w, nil)
	if w.held != 0 {
		release(w.held)
		w.held = 0
	}
	return err
}

// webWalkThen walks, then (on success) runs then on the same COM thread
// before anything is released, so held elements stay usable inside it.
func (a *Adapter) webWalkThen(win core.Window, w *webWalk, then func(u *uiaWeb)) error {
	hwnd, err := parseHwnd(win.ID)
	if err != nil {
		return err
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if hr, _, _ := procCoInitializeEx.Call(0, 2); hr == 0 || hr == 1 {
		defer procCoUninitialize.Call()
	}
	u := &uiaWeb{}
	if u.uia, err = newQuietUIA(); err != nil {
		return err
	}
	defer release(u.uia)
	var root uintptr
	if hr := vcall(u.uia, uiaElementFromHandle, hwnd, uintptr(unsafe.Pointer(&root))); failed(hr) || root == 0 {
		return fmt.Errorf("%w: window %s is not in the UI Automation tree", core.ErrNoMatch, win.ID)
	}
	defer release(root)
	if hr := vcall(u.uia, uiaControlViewWalker, uintptr(unsafe.Pointer(&u.walker))); failed(hr) || u.walker == 0 {
		return hrErr("ControlViewWalker", hr)
	}
	defer release(u.walker)
	wakePage(hwnd)
	// Chromium fills its tree in after the first UIA query: poll up to ~1.5s
	// for a document with content.
	for i := 0; ; i++ {
		doc := u.shownDocument(root, hwnd)
		if doc != 0 {
			w.nodes = w.nodes[:0]
			u.walk(doc, 0, w)
			release(doc)
			if len(w.nodes) > 0 || i >= 10 {
				if then != nil {
					then(u)
				}
				return nil
			}
		} else if i >= 10 {
			return errors.New(win.App + " shows no web content to UI Automation for this window (is the tab still loading?)")
		}
		time.Sleep(150 * time.Millisecond)
	}
}

// WebTree reads the selected tab's web content of window w.
func (a *Adapter) WebTree(w core.Window, maxNodes, maxDepth int) ([]core.WebNode, string, error) {
	ww := &webWalk{maxNodes: maxNodes, maxDepth: maxDepth, act: -1, rc: 1}
	err := a.webWalk(w, ww)
	return ww.nodes, w.ID, err
}

// WebAct focuses or presses the node at preorder index, only when it still
// has role and label.
func (a *Adapter) WebAct(w core.Window, maxNodes, maxDepth, index, action int, role, label string) error {
	ww := &webWalk{maxNodes: maxNodes, maxDepth: maxDepth, act: index, action: action, role: role, label: label, rc: 1}
	if err := a.webWalk(w, ww); err != nil {
		return err
	}
	switch ww.rc {
	case 0:
		return nil
	case 1, 2:
		return core.ErrWebStale
	case 3:
		return core.ErrWebFocus
	}
	return ww.err
}

// webSetValue is a Windows-only web action: set a field's value.
const webSetValue = 100

// WebSetValue sets the value of the field at preorder index (if it still
// has role and label) through LegacyIAccessible.SetValue. The
// browser's window is not activated and no key is sent; Chromium updates the
// DOM value and fires the input event. core.ErrWebValueIgnored: the field is
// a rich editor, which takes keys only.
func (a *Adapter) WebSetValue(w core.Window, maxNodes, maxDepth, index int, role, label, value string) error {
	ww := &webWalk{maxNodes: maxNodes, maxDepth: maxDepth, act: index, action: webSetValue, role: role, label: label, value: value, rc: 1}
	if err := a.webWalk(w, ww); err != nil {
		return err
	}
	switch ww.rc {
	case 0:
		return nil
	case 1, 2:
		return core.ErrWebStale
	}
	return ww.err
}

// FrontmostPID is the process that owns the foreground window.
func (a *Adapter) FrontmostPID() (int, error) {
	h, _, _ := procGetForegroundWnd.Call()
	if h == 0 {
		return 0, errors.New("no foreground window")
	}
	var pid uint32
	procGetWindowThreadPID.Call(h, uintptr(unsafe.Pointer(&pid)))
	if pid == 0 {
		return 0, errors.New("the foreground window has no process")
	}
	return int(pid), nil
}

type winTarget struct {
	reqs    chan chan bool
	done    chan struct{}
	stopped chan struct{} // closed once the element and the window are let go
	once    sync.Once
}

func (t *winTarget) StillFocused() (bool, error) {
	r := make(chan bool, 1)
	select {
	case t.reqs <- r:
		return <-r, nil
	case <-t.done:
		return false, nil
	}
}

func (t *winTarget) Release() {
	t.once.Do(func() { close(t.done) })
	<-t.stopped
}

// WebFocus gives the node at index the page's keyboard focus and keeps it on
// its COM thread, so later checks ask the very same element. The browser's
// window is told it is active (see webquiet.go) until Release; the
// foreground window does not change.
func (a *Adapter) WebFocus(win core.Window, maxNodes, maxDepth, index int, role, label string) (core.WebTarget, error) {
	top, err := parseHwnd(win.ID)
	if err != nil {
		return nil, err
	}
	back := func() {}
	if isChromium(top) {
		if back, err = pretendActive(top); err != nil {
			return nil, err
		}
	}
	ww := &webWalk{maxNodes: maxNodes, maxDepth: maxDepth, act: index, action: core.WebFocus, role: role, label: label, rc: 1}
	t := &winTarget{reqs: make(chan chan bool), done: make(chan struct{}), stopped: make(chan struct{})}
	ready := make(chan error, 1)
	go func() {
		defer close(t.stopped)
		defer back()
		err := a.webWalkThen(win, ww, func(u *uiaWeb) {
			if ww.rc != 0 || ww.held == 0 {
				return
			}
			defer release(ww.held)
			ready <- nil
			for {
				select {
				case r := <-t.reqs:
					r <- hasKeyboardFocus(ww.held)
				case <-t.done:
					return
				}
			}
		})
		if ww.rc == 0 && err == nil {
			return // served above
		}
		switch {
		case err != nil:
			ready <- err
		case ww.rc == 1 || ww.rc == 2:
			ready <- core.ErrWebStale
		default:
			ready <- core.ErrWebFocus
		}
	}()
	if err := <-ready; err != nil {
		<-t.stopped // the window is told it is inactive again
		return nil, err
	}
	return t, nil
}

// WebPrepare wakes the page of a completely covered Chromium window;
// restore lets it sleep again. UI Automation itself needs nothing turned on:
// Chromium builds its tree when asked, which webWalk waits for.
func (a *Adapter) WebPrepare(w core.Window) (func(), error) {
	top, err := parseHwnd(w.ID)
	if err != nil {
		return func() {}, nil // the read reports it
	}
	wakePage(top)
	return func() { sleepPage(top) }, nil
}
