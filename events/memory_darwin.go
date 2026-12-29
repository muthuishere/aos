package events

import (
	"errors"
	"regexp"
	"strconv"

	"golang.org/x/sys/unix"
)

var (
	vmPage = regexp.MustCompile(`page size of (\d+) bytes`)
	vmLine = regexp.MustCompile(`(?m)^Pages (free|inactive|speculative):\s+(\d+)\.`)
)

// ReadMemory counts the free, speculative and inactive pages of vm_stat as available.
func ReadMemory() (Memory, error) {
	total, err := unix.SysctlUint64("hw.memsize")
	if err != nil {
		return Memory{}, err
	}
	out, err := output("vm_stat")
	if err != nil {
		return Memory{}, err
	}
	a, err := parseVMStat(out)
	return Memory{Total: total, Available: a}, err
}

func parseVMStat(out string) (uint64, error) {
	pg, lines := vmPage.FindStringSubmatch(out), vmLine.FindAllStringSubmatch(out, -1)
	if pg == nil || len(lines) != 3 {
		return 0, errors.New("vm_stat did not say how much memory is free")
	}
	size, _ := strconv.ParseUint(pg[1], 10, 64)
	var pages uint64
	for _, l := range lines {
		n, _ := strconv.ParseUint(l[2], 10, 64)
		pages += n
	}
	return pages * size, nil
}
