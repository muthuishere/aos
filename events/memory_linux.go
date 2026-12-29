package events

import (
	"errors"
	"os"
	"strconv"
	"strings"
)

// ReadMemory reads MemTotal and MemAvailable.
func ReadMemory() (Memory, error) {
	b, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return Memory{}, err
	}
	var m Memory
	known := false // zero available is a reading too
	for _, l := range strings.Split(string(b), "\n") {
		f := strings.Fields(l)
		if len(f) < 2 {
			continue
		}
		n, _ := strconv.ParseUint(f[1], 10, 64)
		switch f[0] {
		case "MemTotal:":
			m.Total = n << 10
		case "MemAvailable:":
			m.Available, known = n<<10, true
		}
	}
	if m.Total == 0 || !known {
		return m, errors.New("/proc/meminfo does not say how much memory is available")
	}
	return m, nil
}
