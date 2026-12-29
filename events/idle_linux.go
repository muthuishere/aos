//go:build linux

package events

import (
	"strconv"
	"time"
)

// Idle: xprintidle (XScreenSaver extension) on X11. Without it (or
// on Wayland) the idle time is unknown and the polite guard lets input
// through; `aos doctor` says so.
func Idle() (time.Duration, bool) {
	out, err := output("xprintidle")
	if err != nil {
		return 0, false
	}
	ms, err := strconv.ParseInt(out, 10, 64)
	if err != nil {
		return 0, false
	}
	return time.Duration(ms) * time.Millisecond, true
}
