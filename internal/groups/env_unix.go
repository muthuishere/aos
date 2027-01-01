//go:build darwin || linux

package groups

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/muthuishere/aos/internal/cli"
)

// envRoot is put before /etc and /Library; tests point it at a temp folder.
var envRoot = ""

// envEuid is the effective user; tests replace it.
var envEuid = os.Geteuid

// envFile is the scope's file: its real path, and how a startup file names it.
func envFile(global bool) (path, inShell string, err error) {
	if global {
		p := envRoot + "/etc/aos/env.sh"
		return p, p, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", "", err
	}
	return filepath.Join(home, ".config", "aos", "env.sh"), "$HOME/.config/aos/env.sh", nil
}

func envReadFile(global bool) (shellEnv, error) {
	path, _, err := envFile(global)
	if err != nil {
		return shellEnv{}, err
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return shellEnv{}, nil
	}
	if err != nil {
		return shellEnv{}, err
	}
	e, err := parseShellEnv(string(raw))
	if err != nil {
		return e, fmt.Errorf("%s: %w", path, err)
	}
	return e, nil
}

func envStoreLoad(global bool) ([]envVar, error) {
	e, err := envReadFile(global)
	if err != nil {
		return nil, err
	}
	vars := e.Vars
	if len(e.Paths) > 0 {
		vars = append(vars, envVar{"PATH", strings.Join(e.Paths, ":")})
	}
	return vars, nil
}

func envStoreSet(global bool, name, value string) ([]string, error) {
	_, notes, err := envChange(global, func(e *shellEnv) bool { e.set(name, value); return true }, name)
	return notes, err
}

func envStoreUnset(global bool, name string) (bool, []string, error) {
	return envChange(global, func(e *shellEnv) bool { return e.unset(name) }, name)
}

func envStorePath(global bool, dir string, add bool) (bool, []string, error) {
	return envChange(global, func(e *shellEnv) bool { return e.path(dir, add) }, "")
}

// envChange is every write: check the rights, change the scope's file, keep
// the startup files in step, then let the desktop know. name is the variable
// that changed, "" for PATH.
func envChange(global bool, change func(*shellEnv) bool, name string) (bool, []string, error) {
	if err := envMayWrite(global); err != nil {
		return false, nil, err
	}
	path, inShell, err := envFile(global)
	if err != nil {
		return false, nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return false, nil, err
	}
	// Two changes at once must not lose one of them.
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return false, nil, err
	}
	defer dir.Close()
	if err := syscall.Flock(int(dir.Fd()), syscall.LOCK_EX); err != nil {
		return false, nil, err
	}

	e, err := envReadFile(global)
	if err != nil {
		return false, nil, err
	}
	if !change(&e) {
		return false, nil, nil
	}
	line := envLoadLine(inShell)
	if e.empty() {
		for _, f := range envStartupFiles(global, false) {
			if err := editStartupFile(f, line, false); err != nil {
				return false, nil, err
			}
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return false, nil, err
		}
	} else {
		mode := os.FileMode(0o600)
		if global {
			mode = 0o644
		}
		if err := replaceFile(path, e.render(global), mode); err != nil {
			return false, nil, err
		}
		for _, f := range envStartupFiles(global, true) {
			if err := editStartupFile(f, line, true); err != nil {
				return false, nil, err
			}
		}
	}
	return true, envDesktop(global, e, name), nil
}

// envMayWrite stops a global change without root, and a user change with
// `sudo`, which would set it for root, or leave files in the person's home that
// they cannot change.
func envMayWrite(global bool) error {
	if global {
		if envEuid() != 0 {
			return envNeedsAdmin("run the same command with sudo")
		}
		return nil
	}
	if uid := os.Getenv("SUDO_UID"); envEuid() == 0 && uid != "" && uid != "0" {
		return &cli.ExitError{Code: 1, Message: "sudo is only for --global: run this without sudo to set it for yourself (nothing was changed)"}
	}
	return nil
}

// envExpand is for Windows, whose PATH may hold %NAME% parts.
func envExpand(dir string) string { return dir }

func envExists(path string) bool { _, err := os.Stat(path); return err == nil }

// loginFiles are the files login shells read: sh and desktop sessions read only
// .profile, and bash reads the first of its own two instead when there is one.
func loginFiles(home string) []string {
	files := []string{filepath.Join(home, ".profile")}
	for _, name := range []string{".bash_profile", ".bash_login"} {
		if p := filepath.Join(home, name); envExists(p) {
			return append(files, p)
		}
	}
	return files
}

// allLoginFiles are all of them, for taking the line out again.
func allLoginFiles(home string) []string {
	return []string{filepath.Join(home, ".bash_profile"), filepath.Join(home, ".bash_login"), filepath.Join(home, ".profile")}
}
