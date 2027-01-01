package groups

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// envNoDesktop keeps tests away from the running session.
func envNoDesktop(t *testing.T) {
	old := envLaunchctl
	envLaunchctl = func(string, ...string) error { return nil }
	t.Cleanup(func() { envLaunchctl = old })
}

// The login script, with launchctl swapped for a recorder: both scopes, the
// user's value last, and none of aos's own marks.
func TestEnvLoginScript(t *testing.T) {
	home, _ := envSandbox(t)
	for _, v := range []struct {
		global bool
		value  string
	}{{true, "everyone"}, {false, trickyEnv}} {
		if _, err := envStoreSet(v.global, "A", v.value); err != nil {
			t.Fatal(err)
		}
	}
	rec := filepath.Join(home, "rec")
	log := filepath.Join(home, "log")
	if err := os.WriteFile(rec, []byte("#!/bin/sh\nprintf '%s|%s\\n' \"$2\" \"$3\" >> \"$HOME/log\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	script := strings.ReplaceAll(envLoginScript(), "/bin/launchctl", "'"+rec+"'")
	cmd := exec.Command("/bin/sh", "-c", script)
	cmd.Env = []string{"HOME=" + home}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	raw, _ := os.ReadFile(log)
	if want := "A|everyone\nA|" + trickyEnv + "\n"; string(raw) != want {
		t.Errorf("got %q, want %q", raw, want)
	}
	path, _, err := envAgent(false)
	if err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("/usr/bin/plutil", "-lint", path).CombinedOutput(); err != nil {
		t.Errorf("plist: %s", out)
	}
}

func TestPasswdHome(t *testing.T) {
	if got := passwdHome("me:***:501:20::0:0:Me:/Users/me:/bin/zsh"); got != "/Users/me" {
		t.Errorf("got %q", got)
	}
}
