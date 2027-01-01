package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const tricky = `a b 'q' "d" \back 100% é`

func userScope() bool { return true }

// seen builds the environment Windows gives to a program started from the
// desktop now, and also starts one with it.
func seen(name string) map[string]string {
	got := map[string]string{}
	token := windows.GetCurrentProcessToken()
	env, err := token.Environ(false)
	if err != nil {
		return map[string]string{"a new program": err.Error()}
	}
	for _, kv := range env {
		if k, v, _ := strings.Cut(kv, "="); strings.EqualFold(k, name) {
			got["a new program"] = v
		}
	}
	if _, ok := got["a new program"]; !ok {
		got["a new program"] = ""
	}
	cmd := exec.Command("cmd", "/d", "/u", "/c", "set "+name)
	cmd.Env = env
	out, _ := cmd.Output()
	u := make([]uint16, len(out)/2)
	for i := range u {
		u[i] = uint16(out[2*i]) | uint16(out[2*i+1])<<8
	}
	got["cmd"] = ""
	for _, line := range strings.Split(windows.UTF16ToString(u), "\r\n") {
		if k, v, _ := strings.Cut(line, "="); strings.EqualFold(k, name) {
			got["cmd"] = v
		}
	}
	return got
}

// leftovers is a digest of both keys: names, types and values, none printed.
func leftovers() string {
	var all []string
	for root, path := range map[registry.Key]string{registry.CURRENT_USER: "Environment",
		registry.LOCAL_MACHINE: `SYSTEM\CurrentControlSet\Control\Session Manager\Environment`} {
		k, err := registry.OpenKey(root, path, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		names, _ := k.ReadValueNames(-1)
		for _, n := range names {
			v, typ, _ := k.GetStringValue(n)
			all = append(all, fmt.Sprint(path, n, typ, v))
		}
		k.Close()
	}
	sort.Strings(all)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(all, "\x00"))))
}

// reloaded lets a Git Bash that is older than the change reload.
func reloaded(name, want string, _ []string) map[string]string {
	bash := filepath.Join(os.Getenv("ProgramFiles"), "Git", "bin", "bash.exe")
	if _, err := os.Stat(bash); err != nil {
		fmt.Println("SKIP shell reload: no Git Bash")
		return nil
	}
	cmd := exec.Command(bash, "-c", `eval "$("$AOS" shell reload 2>/dev/null)"; [ "$`+name+`" = "$WANT" ] || echo "got: $`+name+`"; command -v ls >/dev/null || echo "PATH is broken"`)
	cmd.Env = append(os.Environ(), "AOS="+filepath.ToSlash(aos), "WANT="+want)
	out, err := cmd.CombinedOutput()
	got := strings.TrimSpace(string(out))
	if err != nil && got == "" {
		got = err.Error()
	}
	return map[string]string{"Git Bash": got}
}
