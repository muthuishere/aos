package events

import (
	"errors"
	"strings"
)

// Locked reads the lock state from the I/O registry, which mirrors the login session: IOConsoleLocked
// and, while the screen is locked, CGSSessionScreenIsLocked. It needs no cgo; `aos watch lock` reads
// the same state through CoreGraphics.
func Locked() (bool, error) {
	out, err := output("ioreg", "-n", "Root", "-d1", "-w0")
	if err != nil {
		return false, err
	}
	return parseLocked(out)
}

func parseLocked(out string) (bool, error) {
	if strings.Contains(out, `"CGSSessionScreenIsLocked"=Yes`) || strings.Contains(out, `"IOConsoleLocked" = Yes`) {
		return true, nil
	}
	if strings.Contains(out, `"IOConsoleLocked" = No`) {
		return false, nil
	}
	return false, errors.New("the I/O registry does not say whether the screen is locked")
}
