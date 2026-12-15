package browserext

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// The real aos with its real, detached server, on every system and without a
// browser: started by a first command, shared by the next ones, gone by itself
// or with uninstall.

func realAOS(t *testing.T) string {
	if exe := os.Getenv("AOS_BROWSER_EXT_PROGRAM"); exe != "" {
		path, err := filepath.Abs(exe)
		if err != nil {
			t.Fatal(err)
		}
		return path
	}
	exe := filepath.Join(t.TempDir(), "aos")
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	if out, err := exec.Command("go", "build", "-o", exe, "github.com/muthuishere/aos/cmd/aos").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return exe
}

func TestServerProcess(t *testing.T) {
	if testing.Short() && os.Getenv("AOS_BROWSER_EXT_PROGRAM") == "" {
		t.Skip("builds aos")
	}
	aos, home := realAOS(t), t.TempDir()
	state := filepath.Join(home, "browser-ext")
	run := func(args ...string) (string, int) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, aos, append([]string{"browser-ext"}, args...)...)
		cmd.Env = append(os.Environ(), "AOS_CONFIG_DIR="+home, "AOS_NO_SKILL_AUTOINSTALL=1", "AOS_BROWSER_EXT_IDLE=3", "AOS_BROWSER_EXT_PORT=0")
		// Output reads to the end of the pipe: a server that kept it open would
		// hang here until the timeout.
		out, err := cmd.CombinedOutput()
		if ctx.Err() != nil {
			t.Fatalf("%q did not end\n%s", args, out)
		}
		if err != nil && cmd.ProcessState == nil {
			t.Fatal(err)
		}
		return string(out), cmd.ProcessState.ExitCode()
	}
	running := func() (is bool, pid float64) {
		t.Helper()
		out, code := run("status", "--json")
		var st map[string]any
		if err := json.Unmarshal([]byte(out), &st); err != nil || code != 0 {
			t.Fatalf("status: exit %d, %v\n%s", code, err, out)
		}
		is, _ = st["running"].(bool)
		if server, ok := st["server"].(map[string]any); ok {
			pid, _ = server["pid"].(float64)
		}
		return is, pid
	}
	// Nothing here starts a browser: --no-open, and the program is an empty file.
	exe, data := filepath.Join(home, "browser.exe"), filepath.Join(home, "data")
	if err := os.WriteFile(exe, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	setup := []string{"install", "--exe=" + exe, "--data-dir=" + data, "--no-open", "--no-wait"}

	if is, _ := running(); is {
		t.Fatal("running before anything needed it")
	}
	var all sync.WaitGroup
	for range 4 {
		all.Go(func() {
			if out, code := run(setup...); code != 0 {
				t.Errorf("exit %d\n%s", code, out)
			}
		})
	}
	all.Wait()
	is, pid := running()
	if !is || pid == 0 {
		log, _ := os.ReadFile(filepath.Join(state, "server.log"))
		t.Fatalf("not running after install\n%s", log)
	}
	run(setup...)
	if _, again := running(); again != pid {
		t.Errorf("server %v was replaced by %v", pid, again)
	}

	// Status checks do not keep it up.
	for end := time.Now().Add(15 * time.Second); ; time.Sleep(300 * time.Millisecond) {
		if is, _ := running(); !is {
			break
		}
		if time.Now().After(end) {
			t.Fatal("still running long after its 3 idle seconds")
		}
	}

	// uninstall --all: from a running server, and from what one left behind.
	for _, wait := range []time.Duration{0, 5 * time.Second} {
		if out, code := run(setup...); code != 0 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		time.Sleep(wait)
		if out, code := run("uninstall", "--all"); code != 0 {
			t.Errorf("after %s: exit %d\n%s", wait, code, out)
		}
		if is, _ := running(); is {
			t.Error("running after uninstall --all")
		}
		left, _ := os.ReadDir(state)
		var names []string
		for _, e := range left {
			names = append(names, e.Name())
		}
		if len(names) > 0 {
			t.Errorf("left after %s: %s", wait, strings.Join(names, " "))
		}
	}
}
