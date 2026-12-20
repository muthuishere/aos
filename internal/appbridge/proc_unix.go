//go:build !windows

package appbridge

import (
	"os"
	"os/exec"
	"syscall"
)

func lockFile(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
}

// Detach lets cmd outlive the command and the terminal that started it. Its
// stdio must not be the caller's, or a pipe would stay open.
func Detach(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }
