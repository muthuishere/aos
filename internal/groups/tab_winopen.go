package groups

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/muthuishere/aos/internal/engine"
)

// Building the Windows `tab open` command lines. Kept free of build tags so
// the argument handling is tested on every platform.
//
// Nothing here goes through cmd.exe: a URL or folder handed to `cmd /c` is
// parsed by cmd, and `x" & calc & "` runs calc. Browsers are started by their
// full exe path (from App Paths) with the URL as one argv entry; Windows
// Terminal is started as wt.exe with argv. Only --command is a shell command,
// by design, and it is documented as one.

// checkTabURL refuses what a browser would read as something other than a
// page: control characters (a newline splits a command line) and a leading
// "-" (Chromium takes it as a switch, e.g. --gpu-launcher).
func checkTabURL(u string) error {
	for _, r := range u {
		if unicode.IsControl(r) {
			return fmt.Errorf("the URL contains a control character (%U); refusing it", r)
		}
	}
	if strings.HasPrefix(strings.TrimSpace(u), "-") {
		return fmt.Errorf("the URL %q starts with '-', which a browser would read as a switch; refusing it", u)
	}
	return nil
}

// windowsBrowserExe names the exe a browser registers under App Paths.
func windowsBrowserExe(app string) (string, bool) {
	a := strings.ToLower(strings.TrimSuffix(app, ".exe"))
	switch {
	case strings.Contains(a, "edge"):
		return "msedge.exe", true
	case strings.Contains(a, "chrome"):
		return "chrome.exe", true
	case strings.Contains(a, "brave"):
		return "brave.exe", true
	}
	return "", false
}

func isWindowsTerminal(app string) bool {
	a := strings.ToLower(strings.TrimSuffix(app, ".exe"))
	return a == "wt" || strings.Contains(a, "windowsterminal") || strings.Contains(a, "windows terminal")
}

// wtEscape escapes ';', which wt.exe treats as "next subcommand" even inside
// one argv entry, so a folder or command cannot add wt subcommands.
func wtEscape(s string) string { return strings.ReplaceAll(s, ";", `\;`) }

// windowsBackgroundWindows are the browser windows a background tab can go
// into, topmost first: those of req.App, or only req.Window. None means it needs
// a new window. A browser in front is refused: whatever it opens takes over.
func windowsBackgroundWindows(req tabOpenRequest, ws []engine.Window) ([]engine.Window, error) {
	var none []engine.Window
	if err := checkTabURL(req.URL); err != nil {
		return none, err
	}
	exe, ok := windowsBrowserExe(req.App)
	if !ok {
		return none, errTabUnsupported{req.App + " cannot open a tab in the background on Windows: it comes forward when it opens one. Pass --focus to open it and bring it forward"}
	}
	if req.CWD != "" || req.Command != "" {
		return none, fmt.Errorf("--cwd and --command are for terminals, not %s", req.App)
	}
	var behind []engine.Window
	for _, w := range ws {
		// A window's App is its exe name. Not windowsBrowserExe, which takes
		// any name with "edge" in it.
		if !strings.EqualFold(strings.TrimSuffix(w.App, ".exe")+".exe", exe) {
			continue
		}
		if w.Focused {
			return none, errTabUnsupported{w.App + " is in front: a new tab or window would replace what the person is looking at. Retry when it is not in front, or pass --focus"}
		}
		if !req.NewWindow && (req.Window == "" || req.Window == w.ID) {
			behind = append(behind, w)
		}
	}
	if req.Window != "" && len(behind) == 0 {
		return none, fmt.Errorf("%s has no window %s (see `aos window list`)", req.App, req.Window)
	}
	return behind, nil
}

// windowsOpenCommand returns the program and argv that open the tab.
// browserPath resolves a browser exe name to its full path.
func windowsOpenCommand(req tabOpenRequest, browserPath func(exe string) (string, error)) (string, []string, error) {
	if err := checkTabURL(req.URL); err != nil {
		return "", nil, err
	}
	if exe, ok := windowsBrowserExe(req.App); ok {
		if req.CWD != "" || req.Command != "" {
			return "", nil, fmt.Errorf("--cwd and --command are for terminals, not %s", req.App)
		}
		path, err := browserPath(exe)
		if err != nil {
			return "", nil, err
		}
		var args []string
		if req.NewWindow {
			args = append(args, "--new-window")
		}
		if req.URL != "" {
			// "--" ends the switches: whatever follows is a URL.
			args = append(args, "--", req.URL)
		}
		return path, args, nil
	}
	if isWindowsTerminal(req.App) {
		if req.URL != "" {
			return "", nil, fmt.Errorf("Windows Terminal opens folders, not URLs; use --cwd")
		}
		for _, v := range []string{req.CWD, req.Command} {
			for _, r := range v {
				if r == '\n' || r == '\r' || r == 0 {
					return "", nil, fmt.Errorf("--cwd and --command must be one line")
				}
			}
		}
		args := []string{"-w", "0"}
		switch {
		case req.WTWindow != "":
			// A named window: wt creates it on first use, then reuses it.
			args = []string{"-w", wtEscape(req.WTWindow)}
		case req.NewWindow:
			args = []string{"-w", "new"}
		}
		args = append(args, "new-tab")
		if req.CWD != "" {
			args = append(args, "-d", wtEscape(req.CWD))
		}
		if req.Title != "" {
			if strings.ContainsAny(req.Title, "&|<>^\"\r\n") {
				return "", nil, fmt.Errorf("--title must not contain & | < > ^ or quotes")
			}
			args = append(args, "--title", wtEscape(req.Title))
		}
		switch {
		case req.Command != "" && req.Title != "":
			// The shell sets its console title too, so aos can tell which
			// shell is behind the tab (see tab_wt.go).
			args = append(args, "cmd", "/k", wtEscape("title "+req.Title+" & "+req.Command))
		case req.Command != "":
			// --command is a shell command by design: cmd /k runs it and
			// keeps the tab open.
			args = append(args, "cmd", "/k", wtEscape(req.Command))
		case req.Title != "":
			args = append(args, "cmd", "/k", wtEscape("title "+req.Title))
		}
		return "wt.exe", args, nil
	}
	return "", nil, errTabUnsupported{fmt.Sprintf("aos opens tabs on Windows in Edge, Chrome, Brave and Windows Terminal, not %q", req.App)}
}

// windowsCloseChord is the close-one-tab shortcut of an app on Windows. ""
// means aos does not know it, and close is refused rather than guessed: in
// a terminal, ctrl+w reaches the shell instead of closing the tab.
func windowsCloseChord(app string) string {
	a := strings.ToLower(strings.TrimSuffix(app, ".exe"))
	switch {
	case isWindowsTerminal(a):
		return "ctrl+shift+w"
	case strings.Contains(a, "edge"), strings.Contains(a, "chrome"), strings.Contains(a, "brave"),
		strings.Contains(a, "firefox"), strings.Contains(a, "notepad"):
		return "ctrl+w"
	}
	return ""
}

// macCloseChord: cmd+w closes the front tab in every macOS app with tabs;
// apps that do not usually have tabs are refused.
func macCloseChord(app string) string {
	if windowKind(app) == "other" {
		return ""
	}
	return "cmd+w"
}
