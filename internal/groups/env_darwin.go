package groups

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/muthuishere/aos/internal/sys"
)

// envStartupFiles lists the files that load a scope. add false lists every
// file that may hold the line. Terminal windows are login shells on macOS, so
// bash needs only its login file.
func envStartupFiles(global, add bool) []string {
	if global {
		return []string{envRoot + "/etc/zshenv", envRoot + "/etc/profile"}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	files := []string{filepath.Join(home, ".zshenv")}
	if add {
		return append(files, bashLoginFile(home))
	}
	return append(files, bashLoginFiles(home)...)
}

// envLaunchctl runs a program for the desktop part; tests replace it.
var envLaunchctl = func(name string, args ...string) error {
	_, err := sys.Output(name, args...)
	return err
}

// envLoginScript gives the stored variables to launchd, which starts every app
// opened from Finder, the Dock or Spotlight. It always reads both scopes,
// global first, so it does not matter which of the two agents runs last. PATH
// is left out: launchd has none of its own, so setting it would replace the
// system default for every app.
func envLoginScript() string {
	global, _, _ := envFile(true)
	return `for _aos_f in "` + global + `" "$HOME/.config/aos/env.sh"; do
[ -r "$_aos_f" ] || continue
. "$_aos_f"
for _aos_n in $(/usr/bin/sed -n 's/^export \([A-Za-z_][A-Za-z0-9_]*\)=.*/\1/p' "$_aos_f"); do
case "$_aos_n" in ` + envMarkPrefix + `*) continue ;; esac
eval "_aos_v=\$$_aos_n"
/bin/launchctl setenv "$_aos_n" "$_aos_v"
done
done`
}

// passwdHome reads the home folder out of an `id -P` line.
func passwdHome(line string) string {
	if f := strings.Split(line, ":"); len(f) == 10 {
		return f[8]
	}
	return ""
}

func envAgent(global bool) (path, label string, err error) {
	label = "com.muthuishere.aos.env"
	if global {
		label += ".global"
		return envRoot + "/Library/LaunchAgents/" + label + ".plist", label, nil
	}
	dir, err := launchAgentsDir()
	return filepath.Join(dir, label+".plist"), label, err
}

func renderEnvAgent(label string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>` + xmlText(label) + `</string>
	<key>ProgramArguments</key>
	<array>
		<string>/bin/sh</string>
		<string>-c</string>
		<string>` + xmlText(envLoginScript()) + `</string>
	</array>
	<key>RunAtLoad</key>
	<true/>
</dict>
</plist>
`
}

// envDesktop keeps the login agent in step with the file and applies a changed
// variable to the running session. The stored value is already saved, so a
// failure here is a note, not an error.
func envDesktop(global bool, e shellEnv, name string) []string {
	if name == "" {
		return []string{"on macOS the PATH change is for terminals; apps opened from the Dock keep the system PATH"}
	}
	later := func(err error) []string {
		return []string{fmt.Sprintf("apps opened from the Dock could not be told now (%v)", err)}
	}
	path, label, err := envAgent(global)
	if err != nil {
		return later(err)
	}
	if len(e.Vars) == 0 {
		err = os.Remove(path)
		if errors.Is(err, os.ErrNotExist) {
			err = nil
		}
	} else {
		err = replaceFile(path, renderEnvAgent(label), 0o644)
	}
	if err != nil {
		return later(err)
	}

	// Remove the old value first: an unset must go, and the script then puts
	// back what the other scope still has.
	var prefix []string
	var notes []string
	home, _ := os.UserHomeDir()
	if global {
		uid := os.Getenv("SUDO_UID")
		if uid == "" || uid == "0" {
			return []string{"apps opened from the Dock see it after the next login"}
		}
		// launchd keeps one environment per logged-in user, so reach into the
		// session of the person who ran sudo.
		if home, err = sys.Output("/usr/bin/id", "-P", uid); err != nil {
			return later(err)
		}
		home = passwdHome(home)
		prefix = []string{"/bin/launchctl", "asuser", uid, "/usr/bin/sudo", "-u", "#" + uid}
		notes = append(notes, "other people who are logged in see it in apps after their next login")
	}
	run := func(args ...string) error {
		all := append(append([]string{}, prefix...), args...)
		return envLaunchctl(all[0], all[1:]...)
	}
	err = run("/bin/launchctl", "unsetenv", name)
	if err == nil {
		err = run("/usr/bin/env", "-i", "HOME="+home, "/bin/sh", "-c", envLoginScript())
	}
	if err != nil {
		return append(notes, later(err)...)
	}
	return notes
}
