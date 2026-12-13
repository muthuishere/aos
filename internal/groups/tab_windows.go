//go:build windows

package groups

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/muthuishere/aos/internal/engine"
	"golang.org/x/sys/windows/registry"
)

// Windows: every app's tabs come from UI Automation (Edge, Chrome, Windows
// Terminal, Notepad all expose TabItem elements). Opening goes through each
// app's own command line (see tab_winopen.go), then the new tab is found by
// listing again. A background tab in a running browser and closing a browser
// tab go through the browser's own commands, which take no focus.
func init() {
	tabProviders = func() []tabProvider {
		ax := newAXTabs("uia", windowsCloseChord, nil)
		ax.annotate = func(tabs []Tab) []Tab {
			ws, err := ax.windows()
			if err != nil {
				return tabs
			}
			return annotateTerminalTabs(tabs, ws)
		}
		ax.texts = engine.BrowserUITexts
		ax.closeQuiet = engine.CloseBrowserTab
		ax.pressClose = engine.PressBrowserTabClose
		ax.opener = func(ctx context.Context, req tabOpenRequest) (string, error) {
			return openWindowsTab(ctx, ax, req)
		}
		return []tabProvider{ax}
	}
}

// browserExePath finds a browser through App Paths, where browsers register
// instead of on PATH, then the usual install folders.
func browserExePath(exe string) (string, error) {
	key := `SOFTWARE\Microsoft\Windows\CurrentVersion\App Paths\` + exe
	for _, root := range []registry.Key{registry.CURRENT_USER, registry.LOCAL_MACHINE} {
		k, err := registry.OpenKey(root, key, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		p, _, err := k.GetStringValue("")
		k.Close()
		if p = strings.Trim(p, `"`); err == nil && p != "" {
			if _, err := os.Stat(p); err == nil {
				return p, nil
			}
		}
	}
	sub := map[string]string{
		"msedge.exe": `Microsoft\Edge\Application`,
		"chrome.exe": `Google\Chrome\Application`,
		"brave.exe":  `BraveSoftware\Brave-Browser\Application`,
	}[exe]
	for _, env := range []string{"ProgramFiles", "ProgramFiles(x86)", "LOCALAPPDATA"} {
		if base := os.Getenv(env); base != "" && sub != "" {
			p := filepath.Join(base, sub, exe)
			if _, err := os.Stat(p); err == nil {
				return p, nil
			}
		}
	}
	return "", fmt.Errorf("%s is not installed (not in App Paths or Program Files)", exe)
}

func openWindowsTab(ctx context.Context, ax *axTabs, req tabOpenRequest) (string, error) {
	if !req.Focus {
		return openBehind(ax, req)
	}
	if req.Window != "" {
		return "", errTabUnsupported{"--window with --focus is not supported on Windows: the browser opens the tab in its last active window"}
	}
	name, args, err := windowsOpenCommand(req, browserExePath)
	if err != nil {
		return "", err
	}
	before := map[string]bool{}
	for _, t := range appTabs(ax, req.App) {
		before[t.Title] = true
	}
	// No context: a browser started here must outlive this command.
	cmd := exec.Command(name, args...)
	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("%s: %v", req.App, err)
	}
	go func() { _ = cmd.Wait() }()
	// The tab appears asynchronously; report the active tab of the app once
	// it shows up, which is the one just opened.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		time.Sleep(400 * time.Millisecond)
		for _, t := range appTabs(ax, req.App) {
			if t.Active && !before[t.Title] {
				return t.ID, nil
			}
		}
	}
	return "opened (run `aos tab list --app=" + req.App + "` for its id)", nil
}

// openBehind opens the URL in a browser window that is behind other windows
// and leaves it there. Without such a window it opens a new one, also behind.
func openBehind(ax *axTabs, req tabOpenRequest) (string, error) {
	ws, err := ax.windows()
	if err != nil {
		return "", err
	}
	behind, err := windowsBackgroundWindows(req, ws)
	if err != nil {
		return "", err
	}
	for _, w := range behind {
		err := engine.OpenBrowserTab(w, req.URL)
		if errors.Is(err, engine.ErrBrowserMinimised) && req.Window == "" {
			continue // a new tab would restore it on top of the person's windows
		}
		if errors.Is(err, engine.ErrBrowserMinimised) { // the one --window named
			return "", fmt.Errorf("%s: %w. Or leave out --window: the tab then opens in another window, behind", w.App, err)
		}
		if err != nil {
			return "", fmt.Errorf("%s: %w. Pass --focus to open it and bring the browser forward", w.App, err)
		}
		return openedTab(ax, req, w.ID), nil
	}
	req.NewWindow = true
	name, args, err := windowsOpenCommand(req, browserExePath)
	if err != nil {
		return "", err
	}
	ids, err := engine.StartBrowserBehind(name, args)
	if errors.Is(err, engine.ErrCameForward) {
		fmt.Fprintf(os.Stderr, "aos: %s: %v; the window that was in front is back in front\n", req.App, err)
	} else if err != nil {
		return "", err
	}
	if len(ids) != 1 { // a browser that starts can bring back older windows too
		return openedTab(ax, req, ""), nil
	}
	return openedTab(ax, req, ids[0]), nil
}

// openedTab is the id of the tab a window shows: the one just opened in it.
func openedTab(ax *axTabs, req tabOpenRequest, window string) string {
	for i := 0; i < 8 && window != ""; i++ {
		for _, t := range windowTabs(ax, window) {
			if t.Active {
				return t.ID
			}
		}
		time.Sleep(250 * time.Millisecond)
	}
	return "opened (run `aos tab list --app=" + req.App + "` for its id)"
}

func windowTabs(ax *axTabs, window string) []Tab {
	w, err := ax.windowOf(Tab{Window: window})
	if err != nil {
		return nil
	}
	items, err := ax.texts(window)
	if err != nil {
		return nil
	}
	return axTabsOf(ax.source, w, items)
}

func appTabs(ax *axTabs, app string) []Tab {
	ws, err := ax.windows()
	if err != nil {
		return nil
	}
	tabs, _ := collectTabs(tabFilter{App: app}, ws)
	return tabs
}
