package groups

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// The macOS and Linux store: one shell file per scope that only aos writes,
// loaded by one line in the shells' own startup files. This part is plain
// text handling, so its tests run on every system.

// envMarkPrefix names the variables that say a shell already has the values.
// Without them every nested zsh would set everything again, and
// `JAVA_HOME=/other zsh build.zsh` would silently get the stored value.
const envMarkPrefix = "AOS_ENV_"

func envMark(global bool) string { return envMarkPrefix + strings.ToUpper(envScope(global)) }

// shellEnv is the content of one scope's file.
type shellEnv struct {
	Vars  []envVar
	Paths []string
}

func (e shellEnv) empty() bool { return len(e.Vars) == 0 && len(e.Paths) == 0 }

func (e *shellEnv) set(name, value string) {
	for i := range e.Vars {
		if e.Vars[i].Name == name {
			e.Vars[i].Value = value
			return
		}
	}
	e.Vars = append(e.Vars, envVar{name, value})
}

func (e *shellEnv) unset(name string) bool {
	for i := range e.Vars {
		if e.Vars[i].Name == name {
			e.Vars = append(e.Vars[:i], e.Vars[i+1:]...)
			return true
		}
	}
	return false
}

func (e *shellEnv) path(dir string, add bool) bool {
	for i, p := range e.Paths {
		if p == dir {
			if !add {
				e.Paths = append(e.Paths[:i], e.Paths[i+1:]...)
			}
			return !add
		}
	}
	if add {
		e.Paths = append(e.Paths, dir)
	}
	return add
}

func envQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// envUnquote reverses envQuote and nothing else.
func envUnquote(s string) (string, bool) {
	if len(s) < 2 || s[0] != '\'' || s[len(s)-1] != '\'' {
		return "", false
	}
	out := strings.ReplaceAll(s[1:len(s)-1], `'\''`, "\x00")
	if strings.Contains(out, "'") {
		return "", false
	}
	return strings.ReplaceAll(out, "\x00", "'"), true
}

const (
	envPathHead = `case ":$PATH:" in *:`
	envPathMid  = `:*) ;; *) export PATH="$PATH":`
	envPathTail = ` ;; esac`
)

// render writes the file. Variables are set once per version of the file (see
// envMarkPrefix); a new global version makes the user file apply again after
// it, so the user's values keep winning. PATH folders are checked every time,
// because a login shell may have started PATH over.
func (e shellEnv) render(global bool) string {
	var b strings.Builder
	b.WriteString("# Written by `aos env`. Change it with `aos env set`, `remove` and `path`.\n")
	if len(e.Vars) > 0 {
		mark, rev := envMark(global), e.revision()
		fmt.Fprintf(&b, "if [ \"${%s-}\" != '%s' ]; then\n%s", mark, rev, e.exports())
		if global {
			fmt.Fprintf(&b, "unset %s\n", envMark(false))
		}
		fmt.Fprintf(&b, "export %s='%s'\nfi\n", mark, rev)
	}
	for _, p := range e.Paths {
		q := envQuote(p)
		b.WriteString(envPathHead + q + envPathMid + q + envPathTail + "\n")
	}
	if len(e.Paths) > 0 {
		fmt.Fprintf(&b, "export %s=%s\n", envPathMark(global), envQuote(strings.Join(e.Paths, ":")))
	}
	return b.String()
}

func (e shellEnv) exports() string {
	var b strings.Builder
	for _, v := range e.Vars {
		fmt.Fprintf(&b, "export %s=%s\n", v.Name, envQuote(v.Value))
	}
	return b.String()
}

// revision is what a shell keeps in envMark: a digest of the variables, then
// their names, so that a reload knows what to take out again.
func (e shellEnv) revision() string {
	if len(e.Vars) == 0 {
		return ""
	}
	rev := fmt.Sprintf("%x", sha256.Sum256([]byte(e.exports())))[:12]
	for _, v := range e.Vars {
		rev += ":" + v.Name
	}
	return rev
}

// envPathMark holds the folders a shell got from a scope.
func envPathMark(global bool) string { return envMark(global) + "_PATH" }

// envReload is what an open shell has to change to match the stored values.
type envReload struct {
	Unset []string
	Set   []envVar
}

// reloadShell compares the environment of an open shell with the store.
// Names and folders that the shell got from aos and that are gone now are
// taken out; everything else in the shell stays.
func reloadShell(getenv func(string) string, user, global shellEnv) envReload {
	var out envReload
	merged := shellEnv{}
	for _, e := range []shellEnv{global, user} { // the user's value wins
		for _, v := range e.Vars {
			merged.set(v.Name, v.Value)
		}
		for _, p := range e.Paths {
			merged.path(p, true)
		}
	}
	gone := map[string]bool{}
	for _, scope := range []bool{true, false} {
		names := strings.Split(getenv(envMark(scope)), ":")
		for _, name := range names[1:] {
			if _, kept := findEnv(merged.Vars, name); !kept && envNamePattern.MatchString(name) && !gone[name] {
				gone[name] = true
				out.Unset = append(out.Unset, name)
			}
		}
	}
	out.Set = merged.Vars

	old := strings.Split(getenv(envPathMark(true))+":"+getenv(envPathMark(false)), ":")
	var path []string
	has := map[string]bool{}
	for _, dir := range strings.Split(getenv("PATH"), ":") {
		if slices.Contains(old, dir) && dir != "" && !slices.Contains(merged.Paths, dir) {
			continue
		}
		has[dir] = true
		path = append(path, dir)
	}
	for _, dir := range merged.Paths {
		if !has[dir] {
			path = append(path, dir)
		}
	}
	if next := strings.Join(path, ":"); next != getenv("PATH") {
		out.Set = append(out.Set, envVar{"PATH", next})
	}
	return out
}

// marks are aos's own variables after a reload, empty ones to be unset.
func reloadMarks(user, global shellEnv) []envVar {
	return []envVar{
		{envMark(true), global.revision()}, {envMark(false), user.revision()},
		{envPathMark(true), strings.Join(global.Paths, ":")}, {envPathMark(false), strings.Join(user.Paths, ":")},
	}
}

// shellCode is the reload as code for sh, bash and zsh.
func (r envReload) shellCode(marks []envVar) string {
	var b strings.Builder
	for _, name := range r.Unset {
		b.WriteString("unset " + name + "\n")
	}
	for _, v := range append(append([]envVar{}, r.Set...), marks...) {
		if v.Value == "" && strings.HasPrefix(v.Name, envMarkPrefix) {
			b.WriteString("unset " + v.Name + "\n")
			continue
		}
		b.WriteString("export " + v.Name + "=" + envQuote(v.Value) + "\n")
	}
	return b.String()
}

// parseShellEnv reads what render wrote. Any other line is an error, so a hand
// edit is reported instead of lost at the next change.
func parseShellEnv(text string) (shellEnv, error) {
	var e shellEnv
	for i, line := range strings.Split(text, "\n") {
		bad := fmt.Errorf("line %d was not written by aos: %q; move it to your own shell file", i+1, line)
		switch {
		case line == "", line == "fi", strings.HasPrefix(line, "#"),
			strings.HasPrefix(line, `if [ "${`+envMarkPrefix),
			strings.HasPrefix(line, "unset "+envMarkPrefix),
			strings.HasPrefix(line, "export "+envMarkPrefix):
		case strings.HasPrefix(line, "export "):
			name, quoted, _ := strings.Cut(strings.TrimPrefix(line, "export "), "=")
			value, ok := envUnquote(quoted)
			if !ok || !envNamePattern.MatchString(name) {
				return e, bad
			}
			e.Vars = append(e.Vars, envVar{name, value})
		case strings.HasPrefix(line, envPathHead) && strings.HasSuffix(line, envPathTail):
			body := strings.TrimSuffix(strings.TrimPrefix(line, envPathHead), envPathTail)
			// Both halves are the same quoted folder.
			n := (len(body) - len(envPathMid)) / 2
			if n < 2 || body[:n]+envPathMid+body[:n] != body {
				return e, bad
			}
			dir, ok := envUnquote(body[:n])
			if !ok {
				return e, bad
			}
			e.Paths = append(e.Paths, dir)
		default:
			return e, bad
		}
	}
	return e, nil
}

// envLoadLine is the one line aos adds to a startup file. file is shell text,
// so it may hold $HOME.
func envLoadLine(file string) string {
	return fmt.Sprintf(`if [ -r "%s" ]; then . "%s"; fi # added by aos env`, file, file)
}

// withLine returns text with line in it once (want) or not at all.
func withLine(text, line string, want bool) string {
	var kept []string
	had := false
	for _, l := range strings.SplitAfter(text, "\n") {
		if strings.TrimRight(l, "\r\n") == line {
			if want && !had {
				kept = append(kept, l)
			}
			had = true
			continue
		}
		kept = append(kept, l)
	}
	text = strings.Join(kept, "")
	if want && !had {
		if text != "" && !strings.HasSuffix(text, "\n") {
			text += "\n"
		}
		text += line + "\n"
	}
	return text
}

// editStartupFile adds or removes the line. A file that holds nothing else
// afterwards is deleted, so an unset leaves no empty files behind.
func editStartupFile(path, line string, want bool) error {
	raw, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	exists := err == nil
	next := withLine(string(raw), line, want)
	if next == string(raw) {
		return nil
	}
	if next == "" && exists {
		return os.Remove(path)
	}
	return replaceFile(path, next, 0o644)
}

// replaceFile swaps a file in one step, so a full disk never leaves half a
// startup file. A symlink (dotfiles kept in a repo) stays a symlink, and an
// existing file keeps its mode.
func replaceFile(path, text string, mode os.FileMode) error {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".aos-env-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.WriteString(text)
	if err == nil {
		err = tmp.Chmod(mode)
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
