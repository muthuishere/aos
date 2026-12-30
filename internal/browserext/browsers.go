package browserext

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/muthuishere/aos/internal/appbridge"
)

// dataFolder is where a browser keeps its profiles unless it was started with
// another folder; "" when aos does not know.
func dataFolder(goos string, env func(string) string, browser string) string {
	home := env("HOME")
	switch goos {
	case "darwin":
		if dir := map[string]string{
			"chrome": "Google/Chrome", "edge": "Microsoft Edge", "brave": "BraveSoftware/Brave-Browser",
			"vivaldi": "Vivaldi", "chromium": "Chromium",
		}[browser]; dir != "" && home != "" {
			return filepath.Join(home, "Library", "Application Support", dir)
		}
	case "windows":
		if dir := map[string]string{
			"chrome": "Google/Chrome", "edge": "Microsoft/Edge", "brave": "BraveSoftware/Brave-Browser",
			"vivaldi": "Vivaldi", "chromium": "Chromium",
		}[browser]; dir != "" && env("LOCALAPPDATA") != "" {
			return filepath.Join(env("LOCALAPPDATA"), filepath.FromSlash(dir), "User Data")
		}
	default:
		config := env("XDG_CONFIG_HOME")
		if config == "" && home != "" {
			config = filepath.Join(home, ".config")
		}
		if dir := map[string]string{
			"chrome": "google-chrome", "edge": "microsoft-edge", "brave": "BraveSoftware/Brave-Browser",
			"vivaldi": "vivaldi", "chromium": "chromium",
		}[browser]; dir != "" && config != "" {
			return filepath.Join(config, dir)
		}
	}
	return ""
}

// Running reports whether the browser of an instance is running, by the lock
// that a Chromium browser holds on its data folder. It is true when aos does
// not know the folder. A browser with a folder of its own looks closed here;
// the server notices that (Instance.Unwatched).
func Running(goos string, env func(string) string, i appbridge.Instance) bool {
	dir := dataFolder(goos, env, i.Labels["browser"])
	return dir == "" || locked(goos, dir)
}

func locked(goos, dir string) bool {
	if goos == "windows" { // removed when the browser ends, however it ends
		_, err := os.Lstat(filepath.Join(dir, "lockfile"))
		return err == nil
	}
	owner, err := os.Readlink(filepath.Join(dir, "SingletonLock")) // host-pid
	if err != nil {
		return false
	}
	pid, err := strconv.Atoi(owner[strings.LastIndex(owner, "-")+1:])
	if err != nil {
		return true
	}
	p, err := os.FindProcess(pid)
	return err == nil && !errors.Is(p.Signal(syscall.Signal(0)), os.ErrProcessDone) // left over from a crash
}
