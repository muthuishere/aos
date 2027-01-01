package groups

import (
	"os"

	"golang.org/x/sys/windows"
)

// stdinIsTerminal reports whether stdin is a console a person can answer on.
func stdinIsTerminal() bool { return isTerminal(os.Stdin) }

func isTerminal(f *os.File) bool {
	var mode uint32
	return windows.GetConsoleMode(windows.Handle(f.Fd()), &mode) == nil
}
