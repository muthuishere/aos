package groups

import (
	"path"
	"strings"
)

// permissionApp is the program macOS checks when aos asks for a privacy
// permission. Path is what the + button in System Settings wants.
type permissionApp struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// String names the app with its full path, for the terminal.
func (a permissionApp) String() string { return a.Name + " (" + a.Path + ")" }

// responsibleApp walks from pid up to the process launchd started, and names
// it: its .app bundle if it runs from one, otherwise the binary itself.
//
// Only that top process counts. A .app further down the chain is not the
// answer: Claude Code runs from a claude.app of its own, and inside a klark
// pane macOS still checks klark. ok is false when the chain cannot be read to
// the top, since naming the wrong app is worse than naming none.
func responsibleApp(pid int, parentOf func(int) int, pathOf func(int) string) (app permissionApp, ok bool) {
	seen := map[int]bool{}
	for !seen[pid] {
		seen[pid] = true
		parent := parentOf(pid)
		if parent <= 0 {
			return permissionApp{}, false
		}
		if parent == 1 {
			return appFromPath(pathOf(pid))
		}
		pid = parent
	}
	return permissionApp{}, false
}

// appFromPath turns an executable's path into the app a person would add. The
// outermost bundle wins: VS Code's helpers live in .apps inside its own.
func appFromPath(exe string) (permissionApp, bool) {
	if !strings.HasPrefix(exe, "/") {
		return permissionApp{}, false
	}
	if i := strings.Index(exe, ".app/"); i > 0 {
		bundle := exe[:i+len(".app")]
		return permissionApp{Name: strings.TrimSuffix(path.Base(bundle), ".app"), Path: bundle}, true
	}
	return permissionApp{Name: path.Base(exe), Path: exe}, true
}
