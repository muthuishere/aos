package cli

import (
	"reflect"
	"strings"
	"testing"
)

func TestBrowserExtPathsReachTheWindowsHost(t *testing.T) {
	c := &Ctx{Env: func(string) string { return "" }, HostDeps: &HostDeps{
		Exists: func(string) bool { return true },
		Output: func(_, name string, args ...string) (string, error) {
			return "W:" + args[len(args)-1], nil
		},
	}}
	exec := &Command{Group: "browser-ext", Name: "exec"}
	for _, args := range [][]string{
		{"--file=/home/me/a.js", "--tab=5"},
		{"--file", "/home/me/a.js", "--tab=5"},
	} {
		got, err := c.toWindowsArgs(exec, args)
		if err != nil || len(got) != 2 || !strings.HasPrefix(got[0], "--file=W:") || got[1] != "--tab=5" {
			t.Errorf("%q became %q, %v", args, got, err)
		}
	}
	// A script is not a path, whatever it looks like.
	script := []string{"location.href = '/home'", "--tab=/inbox"}
	if got, err := c.toWindowsArgs(exec, script); err != nil || !reflect.DeepEqual(got, script) {
		t.Errorf("%q became %q, %v", script, got, err)
	}
}

func TestBrowserExtOverTheSocket(t *testing.T) {
	env, exists := func(string) string { return "" }, func(string) bool { return true }
	exec := &Command{Group: "browser-ext", Name: "exec"}
	for _, args := range [][]string{{"--file=a.js"}, {"--file", "a.js"}} {
		if _, _, err := socketPlan(exec, args, env, exists); err == nil || !strings.Contains(err.Error(), "exec - < a.js") {
			t.Errorf("%q: %v", args, err)
		}
	}
	if _, _, err := socketPlan(&Command{Group: "browser-ext", Name: "listen", Blocking: true}, []string{"1"}, env, exists); err == nil {
		t.Error("a stream was accepted")
	}
}
