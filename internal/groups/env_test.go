package groups

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/muthuishere/aos/internal/cli"
)

// trickyEnv is everything a shell would act on if the quoting were wrong.
const trickyEnv = `a b $HOME 'q' "d" \back ` + "`id` $(id) ; # é %PATH%"

func TestEnvAssignment(t *testing.T) {
	for _, tc := range []struct {
		args        []string
		stdin       string
		fromStdin   bool
		name, value string
		fails       bool
	}{
		{args: []string{"A=b=c"}, name: "A", value: "b=c"},
		{args: []string{"A", "b=c"}, name: "A", value: "b=c"},
		{args: []string{"A="}, name: "A"},
		{args: []string{"A"}, fromStdin: true, stdin: "x y\r\n", name: "A", value: "x y"},
		{args: []string{"A=b"}, fromStdin: true, fails: true},
		{args: []string{"A"}, fails: true},
		{args: nil, fails: true},
		{args: []string{"A=b", "c"}, fails: true},
	} {
		name, value, err := envAssignment(tc.args, tc.fromStdin, strings.NewReader(tc.stdin))
		if (err != nil) != tc.fails || name != tc.name || value != tc.value {
			t.Errorf("%v: got %q %q %v", tc.args, name, value, err)
		}
	}
}

func TestEnvChecks(t *testing.T) {
	for _, tc := range []struct {
		goos, name, value string
		ok                bool
	}{
		{"linux", "JAVA_HOME", trickyEnv, true},
		{"linux", "EMPTY", "", true},
		{"windows", "EMPTY", "", false},
		{"linux", "1A", "x", false},
		{"linux", "A-B", "x", false},
		{"linux", "A", "one\ntwo", false},
		{"linux", "PATH", "/x", false},
		{"windows", "Path", "C:\\x", false},
		{"darwin", "HOME", "/x", false},
		{"darwin", "AOS_ENV_USER", "x", false},
		{"linux", "A", strings.Repeat("x", maxEnvValue+1), false},
	} {
		if err := checkEnvSet(tc.goos, tc.name, tc.value); (err == nil) != tc.ok {
			t.Errorf("%s %s: %v", tc.goos, tc.name, err)
		}
	}
	if checkEnvRemove("windows", "ComSpec", true) == nil {
		t.Error("a variable Windows needs must not be removed for everyone")
	}
	if checkPathEntry("linux", "/a:/b") == nil || checkPathEntry("windows", `C:\a;C:\b`) == nil {
		t.Error("two folders in one must be refused")
	}
	if err := checkPathEntry("windows", `C:\a`); err != nil {
		t.Error(err)
	}
}

func TestEnvRows(t *testing.T) {
	rows := envRows([]envVar{{"B", "u"}, {"PATH", "/u"}}, []envVar{{"A", "g"}, {"B", "g"}, {"PATH", "/g"}}, false)
	want := []envRow{{"A", "g", "global", false}, {"B", "u", "user", false}, {"B", "g", "global", true},
		{"PATH", "/u", "user", false}, {"PATH", "/g", "global", false}}
	if !reflect.DeepEqual(rows, want) {
		t.Errorf("got %+v", rows)
	}
}

func TestAllPathRows(t *testing.T) {
	a, b, c := t.TempDir(), t.TempDir(), t.TempDir()
	sep := string(os.PathListSeparator)
	got := allPathRows(a+sep+b+string(os.PathSeparator)+sep+a, []envPathRow{{Folder: b, Scope: "user"}, {Folder: c, Scope: "global"}})
	want := []envPathRow{{Folder: a, Scope: "other"}, {Folder: b + string(os.PathSeparator), Scope: "user"},
		{Folder: c, Scope: "global", NotHere: true}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v", got)
	}
}

func TestShellEnvRoundTrip(t *testing.T) {
	for _, global := range []bool{false, true} {
		e := shellEnv{Vars: []envVar{{"A", trickyEnv}, {"EMPTY", ""}}, Paths: []string{"/opt/it's here/bin", "/b"}}
		got, err := parseShellEnv(e.render(global))
		if err != nil || !reflect.DeepEqual(got, e) {
			t.Errorf("global=%v: got %+v, %v", global, got, err)
		}
	}
	for _, text := range []string{"export A=b\n", "echo hi\n", "export A='x'; rm -rf /tmp/x'\n"} {
		if _, err := parseShellEnv(text); err == nil {
			t.Errorf("a hand-written line was accepted: %q", text)
		}
	}
}

// The file has to mean the same to every shell that loads it.
func TestShellEnvInRealShells(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) string {
		p := filepath.ToSlash(filepath.Join(dir, name))
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	user := write("user.sh", shellEnv{Vars: []envVar{{"A", trickyEnv}}, Paths: []string{"/opt/it's/bin"}}.render(false))
	global := write("global.sh", shellEnv{Vars: []envVar{{"A", "global"}, {"G", "g"}}}.render(true))
	global2 := write("global2.sh", shellEnv{Vars: []envVar{{"A", "global"}, {"G", "g2"}}}.render(true))
	load := ". " + global + "; . " + user + "; "
	tried := 0
	for _, shell := range []string{"sh", "bash", "zsh", "dash"} {
		if os.PathSeparator == '\\' {
			break // Git's sh is not a shell these files are for
		}
		bin, err := exec.LookPath(shell)
		if err != nil {
			continue
		}
		tried++
		run := func(script string) string {
			cmd := exec.Command(bin, "-c", "set -eu; "+script)
			cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + dir}
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Errorf("%s: %v: %s", shell, err, out)
			}
			return string(out)
		}
		if got := run(load + `printf %s "$A|$G"`); got != trickyEnv+"|g" {
			t.Errorf("%s: got %q", shell, got)
		}
		// A value given for one run is kept in the shells below it.
		if got := run(load + "A=mine; " + load + `printf %s "$A"`); got != "mine" {
			t.Errorf("%s: an override was lost: %q", shell, got)
		}
		// A changed global file must not put its value over the user's.
		if got := run(load + ". " + global2 + "; . " + user + `; printf %s "$A|$G"`); got != trickyEnv+"|g2" {
			t.Errorf("%s: after a global change: %q", shell, got)
		}
		// PATH gets the folder once, and again after something reset PATH.
		if got := run(load + load + `printf %s "$PATH"`); got != "/usr/bin:/bin:/opt/it's/bin" {
			t.Errorf("%s: PATH %q", shell, got)
		}
		if got := run(load + "PATH=/bin; " + load + `printf %s "$PATH"`); got != "/bin:/opt/it's/bin" {
			t.Errorf("%s: PATH after a reset %q", shell, got)
		}
	}
	if tried == 0 {
		t.Skip("no shell here")
	}
}

// An open shell follows the store: new values, removed names and folders, and
// nothing else of it changes.
func TestReloadShell(t *testing.T) {
	old := shellEnv{Vars: []envVar{{"A", "old"}, {"GONE", "x"}}, Paths: []string{"/keep", "/gone"}}
	user := shellEnv{Vars: []envVar{{"A", trickyEnv}}, Paths: []string{"/keep", "/new dir"}}
	global := shellEnv{Vars: []envVar{{"A", "everyone"}, {"G", "g"}}}
	env := map[string]string{"PATH": "/usr/bin:/keep:/gone:/bin", "GONE": "x", "A": "old", "OTHER": "mine"}
	for _, m := range reloadMarks(old, shellEnv{}) {
		env[m.Name] = m.Value
	}
	r := reloadShell(func(k string) string { return env[k] }, user, global)
	want := envReload{Unset: []string{"GONE"}, Set: []envVar{{"A", trickyEnv}, {"G", "g"}, {"PATH", "/usr/bin:/keep:/bin:/new dir"}}}
	if !reflect.DeepEqual(r, want) {
		t.Errorf("got %+v", r)
	}
	// A shell that never had any of it, and a store that is empty.
	if r := reloadShell(func(k string) string { return map[string]string{"PATH": "/bin"}[k] }, shellEnv{}, shellEnv{}); len(r.Set)+len(r.Unset) != 0 {
		t.Errorf("nothing to do, got %+v", r)
	}
}

func TestStartupLine(t *testing.T) {
	line := envLoadLine("$HOME/x")
	for _, before := range []string{"", "a\n", "a", "a\r\nb\r\n"} {
		once := withLine(before, line, true)
		if withLine(once, line, true) != once || strings.Count(once, line) != 1 {
			t.Errorf("%q: added twice", before)
		}
		want := before
		if before == "a" {
			want = "a\n"
		}
		if got := withLine(once, line, false); got != want {
			t.Errorf("%q: removing left %q", before, got)
		}
	}
}

func envRun(t *testing.T, stdin string, run cli.Runner, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	err := run(&cli.Ctx{Stdin: strings.NewReader(stdin), Stdout: &out, Stderr: &out}, args)
	return out.String(), err
}

func envExit(err error) int {
	if e, ok := err.(*cli.ExitError); ok {
		return e.Code
	}
	return -1
}

// The commands against a store of their own (envSandbox is per system).
func TestEnvCommands(t *testing.T) {
	envSandbox(t)
	pathAdd := func(c *cli.Ctx, args []string) error { return runEnvPath(c, args, true) }
	pathRemove := func(c *cli.Ctx, args []string) error { return runEnvPath(c, args, false) }
	ok := func(run cli.Runner, args ...string) string {
		t.Helper()
		out, err := envRun(t, "", run, args...)
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		return out
	}

	ok(runEnvSet, "AOSLIVE_A="+trickyEnv)
	if got := ok(runEnvGet, "AOSLIVE_A"); got != trickyEnv+"\n" {
		t.Errorf("get: %q", got)
	}
	out := ok(runEnvSet, "AOSLIVE_A=everyone", "--global")
	if !strings.Contains(out, "that one wins for you") {
		t.Errorf("no word about the user value: %q", out)
	}
	if strings.Contains(out, "everyone=") || strings.Contains(out, "=everyone") {
		t.Errorf("set printed the value: %q", out)
	}
	if got := ok(runEnvGet, "AOSLIVE_A", "--global"); got != "everyone\n" {
		t.Errorf("get --global: %q", got)
	}
	if got := ok(runEnvList); !strings.Contains(got, "global  AOSLIVE_A=everyone  (your user value wins)") {
		t.Errorf("list: %q", got)
	}
	ok(runEnvRemove, "AOSLIVE_A")
	if got := ok(runEnvGet, "AOSLIVE_A"); got != "everyone\n" {
		t.Errorf("get falls through to global: %q", got)
	}
	ok(runEnvRemove, "AOSLIVE_A", "--global")
	if _, err := envRun(t, "", runEnvGet, "AOSLIVE_A"); envExit(err) != 3 {
		t.Errorf("get of nothing: %v", err)
	}
	if _, err := envRun(t, "", runEnvRemove, "AOSLIVE_A"); envExit(err) != 3 {
		t.Errorf("remove of nothing: %v", err)
	}

	dir := t.TempDir()
	gone := filepath.Join(dir, "gone")
	ok(pathAdd, dir)
	ok(pathAdd, gone)
	ok(pathAdd, dir, "--global")
	if got := ok(pathAdd, dir); !strings.Contains(got, "already in PATH") {
		t.Errorf("second add: %q", got)
	}
	want := "global  " + dir + "\nuser    " + dir + "\nuser    " + gone + "  (no such folder)\n"
	if got := ok(runEnvPathList); got != want {
		t.Errorf("path list: %q, want %q", got, want)
	}
	if got := ok(runEnvPathList, "--global", "--json"); strings.Count(got, `"folder"`) != 1 {
		t.Errorf("path list --global --json: %s", got)
	}
	ok(pathRemove, dir)
	ok(pathRemove, gone)
	ok(pathRemove, dir, "--global")
	if _, err := envRun(t, "", pathRemove, dir); envExit(err) != 3 {
		t.Errorf("remove of a folder that is not there: %v", err)
	}
	if got := ok(runEnvPathList); got != "" {
		t.Errorf("left over: %q", got)
	}
}
