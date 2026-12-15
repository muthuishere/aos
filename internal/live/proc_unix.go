//go:build !windows

package live

import (
	"os"
	"os/exec"
	"runtime"
	"syscall"
)

// Detach puts the session in its own session so it outlives the shell
// that started it.
func Detach(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }

func pidAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	p, err := os.FindProcess(pid)
	return err == nil && p.Signal(syscall.Signal(0)) == nil
}

// usage returns CPU time used (ms) and peak resident memory (MB).
func usage() (int64, float64) {
	var ru syscall.Rusage
	if syscall.Getrusage(syscall.RUSAGE_SELF, &ru) != nil {
		return 0, 0
	}
	cpu := (ru.Utime.Sec+ru.Stime.Sec)*1000 + int64(ru.Utime.Usec+ru.Stime.Usec)/1000
	rss := float64(ru.Maxrss) / 1024 // Linux: KB
	if runtime.GOOS == "darwin" {
		rss = float64(ru.Maxrss) / (1 << 20) // macOS: bytes
	}
	return cpu, rss
}
