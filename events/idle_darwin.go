//go:build darwin

package events

import (
	"regexp"
	"strconv"
	"time"
)

var hidIdleRe = regexp.MustCompile(`"HIDIdleTime" = (\d+)`)

// Idle reads IOHIDSystem's HIDIdleTime (nanoseconds since the last
// keyboard / mouse event).
func Idle() (time.Duration, bool) {
	out, err := output("ioreg", "-c", "IOHIDSystem", "-d", "4", "-r", "-k", "HIDIdleTime")
	if err != nil {
		return 0, false
	}
	m := hidIdleRe.FindStringSubmatch(out)
	if m == nil {
		return 0, false
	}
	n, err := strconv.ParseInt(m[1], 10, 64)
	if err != nil {
		return 0, false
	}
	return time.Duration(n), true
}
