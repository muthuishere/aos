package groups

import (
	"os"
	"path/filepath"

	"github.com/muthuishere/aos/internal/sys"
)

// envStartupFiles lists the files that load a scope. add false lists every
// file that may hold the line.
//
// Login shells and desktop sessions read the profile files; a terminal window
// starts a plain interactive bash, which reads only bashrc; zsh always reads
// zshenv.
func envStartupFiles(global, add bool) []string {
	zsh := !add || sys.Has("zsh")
	if global {
		files := []string{envRoot + "/etc/profile.d/aos-env.sh"}
		for _, f := range []string{"/etc/bash.bashrc", "/etc/bashrc"} { // Debian, Fedora
			if envExists(envRoot + f) {
				files = append(files, envRoot+f)
			}
		}
		if envExists(envRoot + "/etc/zsh") { // Debian, Arch
			return append(files, envRoot+"/etc/zsh/zshenv")
		}
		if zsh {
			files = append(files, envRoot+"/etc/zshenv")
		}
		return files
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	files := []string{filepath.Join(home, ".bashrc")}
	if add {
		files = append(files, bashLoginFile(home))
	} else {
		files = append(files, bashLoginFiles(home)...)
	}
	if zshenv := filepath.Join(home, ".zshenv"); zsh || envExists(zshenv) {
		files = append(files, zshenv)
	}
	return files
}

// envDesktop has nothing to do: desktop apps get the values from the login
// shell that starts the session.
func envDesktop(bool, shellEnv, string) []string {
	return []string{"apps started from the desktop see it after you log out and in"}
}
