package groups

/*
#include <libproc.h>
*/
import "C"

import (
	"os"
	"unsafe"

	"golang.org/x/sys/unix"
)

// currentPermissionApp is the app macOS holds responsible for this process.
func currentPermissionApp() (permissionApp, bool) {
	return responsibleApp(os.Getpid(), parentPID, executablePath)
}

// parentPID uses sysctl because it also answers for processes of other users:
// Terminal starts its shells through login, which runs as root.
func parentPID(pid int) int {
	info, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		return 0
	}
	return int(info.Eproc.Ppid)
}

// executablePath asks the kernel, since `ps` reports what a process calls
// itself ("claude", "-zsh") and not where it is.
func executablePath(pid int) string {
	buf := make([]byte, C.PROC_PIDPATHINFO_MAXSIZE)
	n := C.proc_pidpath(C.int(pid), unsafe.Pointer(&buf[0]), C.uint32_t(len(buf)))
	if n <= 0 {
		return ""
	}
	return string(buf[:n])
}
