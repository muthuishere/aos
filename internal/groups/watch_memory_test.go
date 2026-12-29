package groups

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	machine "github.com/muthuishere/aos/events"
	"github.com/muthuishere/aos/internal/cli"
)

func TestWatchMemory(t *testing.T) {
	old := memoryFn
	t.Cleanup(func() { memoryFn = old })
	memoryFn = func() (machine.Memory, error) {
		return machine.Memory{Total: 16 << 30, Available: 4 << 30}, nil
	}
	var out bytes.Buffer
	c := &cli.Ctx{Stdout: &out, Stderr: &out}
	if err := runWatchMemory(c, []string{"--below=8GB", "--json"}); err != nil {
		t.Fatal(err)
	}
	var e memoryEvent
	if err := json.Unmarshal(out.Bytes(), &e); err != nil || e.Available != 4<<30 || e.Total != 16<<30 || e.Condition != "below=8GB" {
		t.Errorf("%+v %v", e, err)
	}
	out.Reset()
	if err := runWatchMemory(c, []string{"--below=50%"}); err != nil || strings.TrimSpace(out.String()) != "4.0 GB of 16.0 GB available" {
		t.Errorf("%q %v", out.String(), err)
	}
	var ee *cli.ExitError
	if err := runWatchMemory(c, []string{"--below=2GB", "--timeout=10ms"}); !errors.As(err, &ee) || ee.Code != exitNotFound {
		t.Errorf("a timeout should exit %d: %v", exitNotFound, err)
	}
	if err := runWatchMemory(c, nil); err == nil {
		t.Error("--below is required")
	}
}

func TestMemoryLimit(t *testing.T) {
	for in, want := range map[string]uint64{"10GB": 10 << 30, "512mb": 512 << 20, "50%": 50 << 30} {
		if got, err := memoryLimit(in, 100<<30); err != nil || got != want {
			t.Errorf("%s: %d %v", in, got, err)
		}
	}
	for _, in := range []string{"10", "0%", "100%", "x%", "-1GB"} {
		if _, err := memoryLimit(in, 100<<30); err == nil {
			t.Errorf("%q was taken", in)
		}
	}
}
