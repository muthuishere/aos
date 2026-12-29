package groups

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	machine "github.com/muthuishere/aos/events"
	"github.com/muthuishere/aos/internal/cli"
)

func init() {
	register(func(r *cli.Registry) {
		r.Add(&cli.Command{
			Group: "watch", Name: "memory",
			Summary:  "Wait until the memory that programs can still take falls below a size or a percentage",
			Blocking: true,
			Args:     "--below=<size|pct%> [--interval=<15s>] [--timeout=<dur>] [--json]",
			Examples: []string{
				"aos watch memory --below=10GB && aos notify \"Memory is low\"",
				"aos watch memory --below=15% --timeout=1h --json",
				"# available memory: macOS free, speculative and inactive pages; Linux MemAvailable; Windows AvailPhys",
				"# read where aos runs: inside WSL the memory of WSL, over SSH the server's",
				"# exit 0 when it is below (at once if it already is), 3 on --timeout",
			},
			Run: runWatchMemory,
		})
	})
}

// memoryEvent is the line --json prints.
type memoryEvent struct {
	Event     string `json:"event"`
	At        string `json:"at"`
	Seq       int    `json:"seq"`
	Available uint64 `json:"available"`
	Total     uint64 `json:"total"`
	Condition string `json:"condition"`
}

// memoryFn is a seam for tests.
var memoryFn = machine.ReadMemory

// memoryLimit reads --below against a machine of total bytes.
func memoryLimit(below string, total uint64) (uint64, error) {
	if p, ok := strings.CutSuffix(below, "%"); ok {
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 || n > 99 {
			return 0, fmt.Errorf("--below takes a percentage from 1 to 99, got %q", below)
		}
		return total / 100 * uint64(n), nil
	}
	n, err := machine.ParseBytes(below)
	if err != nil {
		return 0, fmt.Errorf("--below: %v", err)
	}
	return n, nil
}

func runWatchMemory(c *cli.Ctx, args []string) error {
	set, err := parseArgs(args, "below", "interval", "timeout")
	if err != nil {
		return err
	}
	if err := set.Reject("below", "interval", "timeout", "json"); err != nil {
		return err
	}
	below := set.String("below", "")
	if below == "" {
		return fmt.Errorf("`watch memory` needs --below=<size>, such as --below=10GB or --below=15%%")
	}
	m, err := memoryFn()
	if err != nil {
		return err
	}
	limit, err := memoryLimit(below, m.Total)
	if err != nil {
		return err
	}
	interval, err := parseInterval(set.String("interval", ""), 15*time.Second)
	if err != nil {
		return err
	}
	if interval < time.Second {
		return fmt.Errorf("--interval must be at least 1s")
	}
	timeout, err := wbatTimeout(set.String("timeout", ""))
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var deadline <-chan time.Time
	if timeout > 0 {
		t := time.NewTimer(timeout)
		defer t.Stop()
		deadline = t.C
	}
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for {
		if m, err := memoryFn(); err != nil {
			c.Warnf("aos: %v\n", err)
		} else if m.Available < limit {
			if set.Has("json") {
				line, err := json.Marshal(memoryEvent{Event: "memory", At: time.Now().Format(time.RFC3339), Seq: 1, Available: m.Available, Total: m.Total, Condition: "below=" + below})
				if err != nil {
					return err
				}
				c.Printf("%s\n", line)
				return nil
			}
			c.Printf("%s of %s available\n", machine.GB(m.Available), machine.GB(m.Total))
			return nil
		}
		select {
		case <-ctx.Done():
			return &cli.ExitError{Code: 130}
		case <-deadline:
			return &cli.ExitError{Code: exitNotFound, Message: fmt.Sprintf("memory did not fall below %s within %s", below, timeout)}
		case <-tick.C:
		}
	}
}
