package groups

import (
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"unsafe"

	"github.com/muthuishere/aos/internal/cli"
	"golang.org/x/sys/windows"
)

// freshEnviron is the environment Windows gives to a program started from the
// desktop now: both registry keys, with %NAME% parts filled in.
func freshEnviron() ([]string, error) { return windows.GetCurrentProcessToken().Environ(false) }

func environGet(env []string, name string) string {
	for _, kv := range env {
		if k, v, _ := strings.Cut(kv, "="); strings.EqualFold(k, name) {
			return v
		}
	}
	return ""
}

// reloadCode serves Git Bash, the one Windows shell here that can run code for
// itself. It has no record of what the shell got from the registry, so a
// removed variable stays until the next terminal.
func reloadCode() (code string, set, unset int, err error) {
	if os.Getenv("MSYSTEM") == "" {
		return "", 0, 0, &cli.ExitError{Code: 2, Message: "only Git Bash can load the variables into an open shell on Windows: run `aos shell reload` on its own in Command Prompt, or open a new terminal"}
	}
	fresh, err := freshEnviron()
	if err != nil {
		return "", 0, 0, err
	}
	user, global, err := envLoadBoth()
	if err != nil {
		return "", 0, 0, err
	}
	var b strings.Builder
	done := map[string]bool{}
	for _, v := range append(user, global...) {
		key := strings.ToUpper(v.Name)
		if done[key] || key == "PATH" || envSystem[key] || envReserved[key] || !envNamePattern.MatchString(v.Name) {
			continue
		}
		done[key] = true
		if value := environGet(fresh, v.Name); value != os.Getenv(v.Name) {
			b.WriteString("export " + v.Name + "=" + envQuote(value) + "\n")
			set++
		}
	}
	// Git Bash has its own form of PATH, so add what is missing and leave the rest.
	path := os.Getenv("PATH")
	for _, dir := range strings.Split(environGet(fresh, "PATH"), ";") {
		if dir == "" {
			continue
		}
		if next, changed := editWindowsPath(path, dir, true); changed {
			path = next
			b.WriteString(`export PATH="$PATH:$(cygpath -u ` + envQuote(dir) + `)"` + "\n")
			set++
		}
	}
	return b.String(), set, 0, nil
}

// parentShell names the nearest shell above this process.
func parentShell() string {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(snap)
	type proc struct {
		parent uint32
		name   string
	}
	procs := map[uint32]proc{}
	e := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		procs[e.ProcessID] = proc{e.ParentProcessID, strings.ToLower(windows.UTF16ToString(e.ExeFile[:]))}
	}
	pid := uint32(os.Getpid())
	for range 6 {
		pid = procs[pid].parent
		switch name := strings.TrimSuffix(procs[pid].name, ".exe"); name {
		case "cmd", "powershell", "pwsh", "bash", "nu", "zsh", "fish":
			return name
		}
	}
	return ""
}

// windowsSession are variables of the window, not of the registry.
var windowsSession = []string{"WT_SESSION", "WT_PROFILE_ID", "SESSIONNAME", "CLIENTNAME", "PROMPT", "TERM", "TERM_PROGRAM", "COLORTERM"}

// freshShell starts a Command Prompt with the registry's values and waits for
// it, so that `exit` comes back to the old one.
func freshShell(c *cli.Ctx) error {
	if shell := parentShell(); shell != "cmd" && shell != "" {
		return &cli.ExitError{Code: 2, Message: "aos starts a fresh shell only for Command Prompt on Windows, and this is " + shell + ": open a new tab, it has the new values"}
	}
	env, err := freshEnviron()
	if err != nil {
		return err
	}
	for _, name := range windowsSession {
		if v := os.Getenv(name); v != "" && environGet(env, name) == "" {
			env = append(env, name+"="+v)
		}
	}
	program := os.Getenv("ComSpec")
	if program == "" {
		program = "cmd.exe"
	}
	c.Warnf("aos: a fresh Command Prompt with the stored variables; `exit` goes back to the old one\n")
	signal.Ignore(os.Interrupt) // Ctrl-C is for what runs in the new shell
	cmd := exec.Command(program)
	cmd.Env = env
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil && cmd.ProcessState == nil {
		return err
	}
	return nil
}
