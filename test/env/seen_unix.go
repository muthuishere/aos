//go:build !windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const tricky = `a b $HOME 'q' "d" \back $(id) ; # é`

// userScope: under sudo the home belongs to somebody else and aos refuses.
func userScope() bool { return os.Getenv("SUDO_UID") == "" }

// seen is the variable in every kind of shell a person opens, each started
// with an empty environment, and on macOS in an app.
func seen(name string) map[string]string {
	got := map[string]string{}
	home, _ := os.UserHomeDir()
	env := []string{"HOME=" + home, "PATH=/usr/bin:/bin", "TERM=dumb"}
	for label, args := range map[string][]string{
		"zsh script":     {"zsh", "-c"},
		"zsh terminal":   {"zsh", "-lic"},
		"bash login":     {"bash", "-lc"},
		"bash terminal":  {"bash", "-ic"},
		"sh login shell": {"sh", "-lc"},
	} {
		if runtime.GOOS == "darwin" && label == "bash terminal" {
			args = []string{"bash", "-lic"} // terminal windows are login shells
		}
		bin, err := exec.LookPath(args[0])
		if err != nil {
			continue
		}
		cmd := exec.Command(bin, args[1], `printf '<<%s>>' "$`+name+`"`)
		cmd.Env = env
		out, _ := cmd.Output()
		_, rest, _ := strings.Cut(string(out), "<<")
		value, _, _ := strings.Cut(rest, ">>")
		got[label] = value
	}
	if runtime.GOOS == "darwin" && os.Getenv("SUDO_UID") == "" {
		if value, ok := app(name); ok {
			got["apps"] = value
		}
	}
	return got
}

// app opens a small app through the system and returns what it saw.
func app(name string) (string, bool) {
	dir, err := os.MkdirTemp("", "aos-env-app")
	if err != nil {
		return "", false
	}
	defer os.RemoveAll(dir)
	bundle := filepath.Join(dir, "Check.app")
	out := filepath.Join(dir, "out")
	_ = os.MkdirAll(filepath.Join(bundle, "Contents", "MacOS"), 0o755)
	_ = os.WriteFile(filepath.Join(bundle, "Contents", "Info.plist"), []byte(`<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict><key>CFBundleExecutable</key><string>run</string><key>CFBundleIdentifier</key><string>local.aos.envcheck</string><key>LSUIElement</key><true/></dict></plist>`), 0o644)
	_ = os.WriteFile(filepath.Join(bundle, "Contents", "MacOS", "run"), []byte("#!/bin/sh\nprintf %s \"$"+name+"\" > '"+out+".part'; mv '"+out+".part' '"+out+"'\n"), 0o755)
	cmd := exec.Command("/usr/bin/open", "-g", "-n", bundle)
	cmd.Env = []string{} // open hands its own environment to the app
	if cmd.Run() != nil {
		return "", false // no desktop session
	}
	for range 50 {
		if raw, err := os.ReadFile(out); err == nil {
			return string(raw), true
		}
		time.Sleep(100 * time.Millisecond)
	}
	return "the app did not answer", true
}

// leftovers is the content of every file aos may touch. A final line break does
// not count: aos adds the one that is missing, so that the next line somebody
// appends does not end up behind its own.
func leftovers() map[string]string {
	home, _ := os.UserHomeDir()
	got := map[string]string{}
	for _, f := range []string{home + "/.zshenv", home + "/.bashrc", home + "/.bash_profile", home + "/.bash_login", home + "/.profile",
		home + "/.config/aos/env.sh", home + "/Library/LaunchAgents/com.muthuishere.aos.env.plist",
		"/Library/LaunchAgents/com.muthuishere.aos.env.global.plist", "/etc/aos/env.sh", "/etc/zshenv", "/etc/zsh/zshenv",
		"/etc/profile", "/etc/profile.d/aos-env.sh", "/etc/bash.bashrc", "/etc/bashrc"} {
		raw, _ := os.ReadFile(f)
		got[f] = strings.TrimSuffix(string(raw), "\n")
	}
	return got
}

// reloaded starts shells that are older than a change and lets them reload:
// the value has to come, and go again after a remove. It returns "" or what
// went wrong. The variable is removed afterwards.
func reloaded(name, want string, flags []string) map[string]string {
	got := map[string]string{}
	home, _ := os.UserHomeDir()
	flag := strings.Join(flags, " ")
	for _, shell := range []string{"bash", "zsh", "sh"} {
		bin, err := exec.LookPath(shell)
		if err != nil {
			continue
		}
		script := `unset ` + name + ` AOS_ENV_USER AOS_ENV_GLOBAL
MINE=kept; export MINE
"$AOS" env set ` + name + `="$WANT" ` + flag + ` >/dev/null
eval "$("$AOS" shell reload 2>/dev/null)"
[ "$` + name + `" = "$WANT" ] || echo "value not loaded: $` + name + `"
"$AOS" env remove ` + name + ` ` + flag + ` >/dev/null
eval "$("$AOS" shell reload 2>/dev/null)"
[ -z "${` + name + `+x}" ] || echo "value still there after remove"
[ "$MINE" = kept ] || echo "the shell lost a variable of its own"`
		cmd := exec.Command(bin, "-c", script)
		cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin", "AOS=" + aos, "WANT=" + want, "AOS_NO_SKILL_AUTOINSTALL=1"}
		out, err := cmd.CombinedOutput()
		got[shell] = strings.TrimSpace(string(out))
		if err != nil && got[shell] == "" {
			got[shell] = err.Error()
		}
	}
	return got
}
