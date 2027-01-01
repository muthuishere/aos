//go:build darwin || linux

package groups

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	"github.com/muthuishere/aos/internal/cli"
)

func loadReload() (envReload, []envVar, error) {
	user, err := envReadFile(false)
	if err != nil {
		return envReload{}, nil, err
	}
	global, err := envReadFile(true)
	if err != nil {
		return envReload{}, nil, err
	}
	return reloadShell(os.Getenv, user, global), reloadMarks(user, global), nil
}

func reloadCode() (code string, set, unset int, err error) {
	r, marks, err := loadReload()
	if err != nil {
		return "", 0, 0, err
	}
	return r.shellCode(marks), len(r.Set), len(r.Unset), nil
}

// freshShell turns this process into the person's shell, with the stored
// values in its environment. Any shell works, fish too.
func freshShell(c *cli.Ctx) error {
	r, marks, err := loadReload()
	if err != nil {
		return err
	}
	for _, name := range r.Unset {
		os.Unsetenv(name)
	}
	for _, v := range append(r.Set, marks...) {
		if v.Value == "" && v.Name[:min(len(v.Name), len(envMarkPrefix))] == envMarkPrefix {
			os.Unsetenv(v.Name)
			continue
		}
		os.Setenv(v.Name, v.Value)
	}
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "sh"
	}
	bin, err := exec.LookPath(shell)
	if err != nil {
		return err
	}
	c.Warnf("aos: a fresh %s with the stored variables; `exit` goes back to the old one\n", filepath.Base(bin))
	return syscall.Exec(bin, []string{filepath.Base(bin)}, os.Environ())
}
