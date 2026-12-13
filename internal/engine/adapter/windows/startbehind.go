//go:build windows

package windows

// Opening a browser window that stays behind the person's windows. Measured on
// Windows 11 with Chrome 159 and Edge, 2026-12-13: a browser that opens a
// window, or starts, asks for the front. Windows refuses that while the person
// is typing, and allows it when nobody is.
// LockSetForegroundWindow closes that gap: it is refused only when Windows
// already protects the front window. It does not help when a window of the same
// browser is in front, because a program in front may always switch between its
// own windows.

import (
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/muthuishere/aos/internal/engine/core"
)

var procLockSetForegroundWnd = user32.NewProc("LockSetForegroundWindow")

const (
	lsfwLock     = 1
	lsfwUnlock   = 2
	hwndBottom   = 1
	gwOwner      = 4
	windowShows  = 15 * time.Second // a browser that was not running can be slow
	windowRaises = time.Second      // a starting browser puts its window on top more than once
)

// holdFront keeps other programs from taking the front until the returned func
// is called. Windows drops the lock itself if aos dies. A refused lock needs no
// handling: see above.
func holdFront() func() {
	if ok, _, _ := procLockSetForegroundWnd.Call(lsfwLock); ok == 0 {
		return func() {}
	}
	return func() { procLockSetForegroundWnd.Call(lsfwUnlock) }
}

// browserWindows are the open windows of a browser, without its bubbles and
// menus (those have an owner).
func browserWindows(exe string) map[uintptr]bool {
	out := map[uintptr]bool{}
	h, _, _ := procGetTopWindow.Call(0)
	for i := 0; h != 0 && i < 5000; i++ {
		visible, _, _ := procIsWindowVisible.Call(h)
		owner, _, _ := procGetWindow.Call(h, gwOwner)
		if visible != 0 && owner == 0 && isChromium(h) && strings.EqualFold(appName(windowPID(h))+".exe", exe) {
			out[h] = true
		}
		h, _, _ = procGetWindow.Call(h, gwHwndNext)
	}
	return out
}

// BrowserStartBehind runs a browser with args that make it open a window, and
// puts every window it opens below all others. It returns the ids of those
// windows. core.ErrCameForward, with the ids: one of them was in front for a
// moment, and the front was handed back.
func (a *Adapter) BrowserStartBehind(path string, args []string) ([]string, error) {
	exe := filepath.Base(path)
	before := browserWindows(exe)
	front := foregroundHwnd()
	if before[front] {
		return nil, errors.New("the browser is in front, and a new window of it would take over")
	}
	defer holdFront()()
	// No context: a browser started here must outlive this command.
	cmd := exec.Command(path, args...)
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("%s: %v", exe, err)
	}
	go func() { _ = cmd.Wait() }()

	var ids []string
	seen, raised := map[uintptr]bool{}, false
	var first time.Time
	for start := time.Now(); ; time.Sleep(10 * time.Millisecond) {
		for h := range browserWindows(exe) {
			if before[h] {
				continue
			}
			if !seen[h] {
				seen[h] = true
				ids = append(ids, fmt.Sprint(h))
				if first.IsZero() {
					first = time.Now()
				}
			}
			procSetWindowPos.Call(h, hwndBottom, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoActivate)
		}
		if now := foregroundHwnd(); seen[now] && !raised {
			raised = true
			_ = foregroundWith(front, false)
		}
		if !first.IsZero() && time.Since(first) > windowRaises {
			break
		}
		if time.Since(start) > windowShows {
			return nil, fmt.Errorf("%s started, but no new window showed up in %s", exe, windowShows)
		}
	}
	if raised {
		return ids, core.ErrCameForward
	}
	return ids, nil
}
