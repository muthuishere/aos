// Command env is the live check of `aos env`: it sets a throwaway variable in
// the real user scope (and, with -global, for everyone), starts new shells and
// programs the way the system does, looks at what they see, removes the
// variable and checks that nothing is left. It prints no value but its own.
//
//	go build -o out/ ./cmd/aos ./test/env && out/env [-global] [-path]
//
// -global needs root or an administrator. -path also adds and removes a folder
// in the real PATH, so it is for throwaway machines.
package main

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

const name = "AOSLIVE_CHECK"

var failed, aos = 0, ""

func check(what string, ok bool, detail string) {
	state := "PASS"
	if !ok {
		state, failed = "FAIL", failed+1
		what += ": " + detail
	}
	fmt.Println(state, what)
}

func run(args ...string) (string, int) {
	cmd := exec.Command(aos, append([]string{"env"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil && cmd.ProcessState == nil {
		return err.Error(), -1
	}
	return strings.TrimRight(string(out), "\r\n"), cmd.ProcessState.ExitCode()
}

func main() {
	global := flag.Bool("global", false, "also check the global scope (root or administrator)")
	path := flag.Bool("path", false, "also change the real PATH (throwaway machines only)")
	flag.Parse()
	self, _ := os.Executable()
	aos = filepath.Join(filepath.Dir(self), "aos")
	if runtime.GOOS == "windows" {
		aos += ".exe"
	}
	os.Setenv("AOS_NO_SKILL_AUTOINSTALL", "1")
	fmt.Println(runtime.GOOS, runtime.GOARCH)

	before := leftovers()
	if *global {
		scope(*path, "--global")
		both()
	} else {
		out, code := run("set", name+"=x", "--global")
		if code == 0 {
			run("remove", name, "--global")
			fmt.Println("SKIP refusal without admin: this is an administrator")
		} else {
			check("--global without admin is refused", code == 6 && strings.Contains(out, "nothing was changed"), out)
		}
	}
	if userScope() {
		scope(*path)
	}
	after := leftovers()
	var differ []string
	for what := range before {
		if after[what] != before[what] {
			differ = append(differ, what)
		}
	}
	check("nothing is left behind", len(differ) == 0 && len(after) == len(before), fmt.Sprintf("%q differ", differ))
	if failed > 0 {
		fmt.Println(failed, "failed")
		os.Exit(1)
	}
	fmt.Println("all passed")
}

// scope sets, looks and removes in one scope. flags is empty or --global.
func scope(path bool, flags ...string) {
	label := "user"
	if len(flags) > 0 {
		label = "global"
	}
	with := func(args ...string) (string, int) { return run(append(args, flags...)...) }
	out, code := with("set", name+"="+tricky)
	check(label+": set", code == 0, out)
	out, _ = with("get", name)
	check(label+": get", out == tricky, out)
	for where, got := range seen(name) {
		check(label+": seen by "+where, got == tricky, fmt.Sprintf("%q", got))
	}
	for where, got := range reloaded(name, tricky, flags) {
		check(label+": shell reload in "+where, got == "", got)
	}
	out, code = with("set", name+"="+tricky)
	check(label+": set again", code == 0, out)
	out, code = with("remove", name)
	check(label+": remove", code == 0, out)
	for where, got := range seen(name) {
		check(label+": gone from "+where, got == "", fmt.Sprintf("%q", got))
	}
	if !path {
		return
	}
	dir := filepath.Join(os.TempDir(), "aos live path")
	sep := string(os.PathListSeparator)
	has := func(p string) bool { return strings.Contains(sep+p+sep, sep+dir+sep) }
	out, code = with("path", "add", dir)
	check(label+": path add", code == 0, out)
	out, _ = with("path", "list")
	check(label+": path list", strings.Contains(out, dir), "not listed")
	for where, got := range seen("PATH") {
		if where != "apps" {
			check(label+": PATH of "+where, has(got), "the folder is missing")
		}
	}
	out, code = with("path", "remove", dir)
	check(label+": path remove", code == 0, out)
	for where, got := range seen("PATH") {
		check(label+": PATH restored for "+where, !has(got), "the folder is still there")
	}
}

// both checks that the user's value wins, and that the global one comes back.
func both() {
	if !userScope() {
		return
	}
	run("set", name+"=everyone", "--global")
	run("set", name+"=mine")
	for where, got := range seen(name) {
		check("both: user wins in "+where, got == "mine", fmt.Sprintf("%q", got))
	}
	run("remove", name)
	for where, got := range seen(name) {
		check("both: global is back in "+where, got == "everyone", fmt.Sprintf("%q", got))
	}
	run("remove", name, "--global")
}
