package groups

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"

	"github.com/muthuishere/aos/internal/cli"
)

// Persistent environment variables (ADR 0012), for the current user or, with
// --global, for everyone on the machine. The stored values are what get and
// list report, never the environment aos itself was started with.

// envVar is one stored variable.
type envVar struct {
	Name  string
	Value string
}

// envRow is a variable as get and list print it.
type envRow struct {
	Name  string `json:"name"`
	Value string `json:"value"`
	Scope string `json:"scope"`
	// Overridden is set on a global variable that the user has too: the
	// user's value is the one programs see.
	Overridden bool `json:"overridden,omitempty"`
}

func envScope(global bool) string {
	if global {
		return "global"
	}
	return "user"
}

func init() {
	register(func(r *cli.Registry) {
		r.Describe("env", "Environment variables that stay set, for you or for everyone (--global)")
		r.Add(
			&cli.Command{
				Group: "env", Name: "set",
				Summary: "Set a variable for the current user, or for everyone with --global (needs admin); stored as plain text, so not for passwords",
				Args:    "<NAME=VALUE | NAME VALUE | NAME --stdin> [--global]",
				Examples: []string{
					"aos env set JAVA_HOME=/opt/jdk21",
					"sudo aos env set JAVA_HOME=/opt/jdk21 --global   # Windows: a terminal run as administrator",
					"echo /opt/jdk21 | aos env set JAVA_HOME --stdin",
				},
				Run: runEnvSet,
			},
			&cli.Command{
				Group: "env", Name: "get",
				Summary:  "Print a stored variable: the user's, else the global one; exits 3 when it is not set",
				Args:     "<NAME> [--global] [--json]",
				Examples: []string{"aos env get JAVA_HOME", "aos env get JAVA_HOME --global"},
				Run:      runEnvGet,
			},
			&cli.Command{
				Group: "env", Name: "list",
				Summary:  "List the stored variables with their scope (on macOS and Linux: those set with aos)",
				Args:     "[--global] [--json]",
				Examples: []string{"aos env list", "aos env list --global --json"},
				Run:      runEnvList,
			},
			&cli.Command{
				Group: "env", Name: "remove",
				Summary:  "Remove a stored variable; exits 3 when it is not set",
				Args:     "<NAME> [--global]",
				Examples: []string{"aos env remove JAVA_HOME", "sudo aos env remove JAVA_HOME --global"},
				Run:      runEnvRemove,
			},
			&cli.Command{
				// The word shells use for it.
				Group: "env", Name: "unset", Hidden: true,
				Summary:  "Same as env remove",
				Args:     "<NAME> [--global]",
				Examples: []string{"aos env unset JAVA_HOME"},
				Run:      runEnvRemove,
			},
			&cli.Command{
				Group: "env", Name: "path list",
				Summary:  "List the stored PATH folders with their scope (on macOS and Linux: those added with aos); --all lists every folder in PATH, in search order",
				Args:     "[--all | --global] [--json]",
				Examples: []string{"aos env path list", "aos env path list --all", "aos env path list --global --json"},
				Run:      runEnvPathList,
			},
			&cli.Command{
				Group: "env", Name: "path add",
				Summary:  "Add a folder to the end of PATH, once",
				Args:     "<folder> [--global]",
				Examples: []string{"aos env path add /opt/jdk21/bin", "sudo aos env path add /opt/jdk21/bin --global"},
				Run:      func(c *cli.Ctx, args []string) error { return runEnvPath(c, args, true) },
			},
			&cli.Command{
				Group: "env", Name: "path remove",
				Summary:  "Take a folder out of PATH again; exits 3 when it is not there",
				Args:     "<folder> [--global]",
				Examples: []string{"aos env path remove /opt/jdk21/bin"},
				Run:      func(c *cli.Ctx, args []string) error { return runEnvPath(c, args, false) },
			},
		)
	})
}

// envNewPrograms is the line every change ends with: no system can change the
// environment of a program that is already running.
const envNewPrograms = "programs that are already open keep the old value: open a new terminal or run `aos shell reload`, and restart the app"

func runEnvSet(c *cli.Ctx, args []string) error {
	set, err := parseArgs(args)
	if err != nil {
		return err
	}
	if err := set.Reject("global", "stdin"); err != nil {
		return err
	}
	name, value, err := envAssignment(set.Rest, set.Has("stdin"), c.Stdin)
	if err != nil {
		return err
	}
	if err := checkEnvSet(runtime.GOOS, name, value); err != nil {
		return err
	}
	global := set.Has("global")
	notes, err := envStoreSet(global, name, value)
	if err != nil {
		return err
	}
	c.Printf("set %s (%s)\n", name, envScope(global))
	if global {
		if user, err := envStoreLoad(false); err == nil {
			if _, ok := findEnv(user, name); ok {
				notes = append(notes, "you also have a user value for "+name+", and that one wins for you")
			}
		}
	}
	printEnvNotes(c, append(notes, envNewPrograms))
	return nil
}

func runEnvGet(c *cli.Ctx, args []string) error {
	set, name, err := envOneArg("env get", "a variable name", args, "global", "json")
	if err != nil {
		return err
	}
	scopes := []bool{false, true}
	if set.Has("global") {
		scopes = []bool{true}
	}
	for _, global := range scopes {
		vars, err := envStoreLoad(global)
		if err != nil {
			return err
		}
		v, ok := findEnv(vars, name)
		if !ok {
			continue
		}
		if set.Has("json") {
			return writeJSON(c, envRow{Name: v.Name, Value: v.Value, Scope: envScope(global)})
		}
		c.Println(v.Value)
		return nil
	}
	return envNotSet(name, set.Has("global"))
}

func runEnvList(c *cli.Ctx, args []string) error {
	set, err := parseArgs(args)
	if err != nil {
		return err
	}
	if err := set.Reject("global", "json"); err != nil {
		return err
	}
	if len(set.Rest) > 0 {
		return fmt.Errorf("`env list` takes no positional arguments")
	}
	user, global, err := envLoadBoth()
	if err != nil {
		return err
	}
	rows := envRows(user, global, set.Has("global"))
	if set.Has("json") {
		return writeJSON(c, rows)
	}
	for _, row := range rows {
		note := ""
		if row.Overridden {
			note = "  (your user value wins)"
		}
		c.Printf("%-6s  %s=%s%s\n", row.Scope, row.Name, row.Value, note)
	}
	return nil
}

func envLoadBoth() (user, global []envVar, err error) {
	if user, err = envStoreLoad(false); err != nil {
		return nil, nil, err
	}
	global, err = envStoreLoad(true)
	return user, global, err
}

// envPathRow is one PATH folder as path list prints it.
type envPathRow struct {
	Folder string `json:"folder"`
	Scope  string `json:"scope"`
	// Missing marks a folder that is not there (any more).
	Missing bool `json:"missing,omitempty"`
	// NotHere marks a stored folder that the PATH aos was started with lacks:
	// this terminal is older than the change.
	NotHere bool `json:"not_in_this_terminal,omitempty"`
}

// allPathRows is every folder of path in search order, with the scope of the
// stored ones and "other" for the rest. Stored folders it lacks come last.
func allPathRows(path string, stored []envPathRow) []envPathRow {
	same := func(a, b string) bool {
		a, b = filepath.Clean(envExpand(a)), filepath.Clean(envExpand(b))
		return a == b || (runtime.GOOS == "windows" && strings.EqualFold(a, b))
	}
	in := func(rows []envPathRow, dir string) int {
		for i, row := range rows {
			if same(row.Folder, dir) {
				return i
			}
		}
		return -1
	}
	rows := []envPathRow{}
	for _, row := range envPathRows([]envVar{{"PATH", path}}, false) {
		if in(rows, row.Folder) >= 0 {
			continue // only the first one counts in a search
		}
		row.Scope = "other"
		if i := in(stored, row.Folder); i >= 0 {
			row.Scope = stored[i].Scope
		}
		rows = append(rows, row)
	}
	for _, row := range stored {
		if in(rows, row.Folder) < 0 {
			row.NotHere = true
			rows = append(rows, row)
		}
	}
	return rows
}

func runEnvPathList(c *cli.Ctx, args []string) error {
	set, err := parseArgs(args)
	if err != nil {
		return err
	}
	if err := set.Reject("all", "global", "json"); err != nil {
		return err
	}
	if len(set.Rest) > 0 {
		return fmt.Errorf("`env path list` takes no positional arguments")
	}
	if set.Has("all") && set.Has("global") {
		return fmt.Errorf("use --all or --global, not both")
	}
	user, global, err := envLoadBoth()
	if err != nil {
		return err
	}
	rows := []envPathRow{}
	// The order programs search in: Windows puts the global folders first, and
	// so do the shell files.
	rows = append(rows, envPathRows(global, true)...)
	if !set.Has("global") {
		rows = append(rows, envPathRows(user, false)...)
	}
	if set.Has("all") {
		rows = allPathRows(os.Getenv("PATH"), rows)
	}
	if set.Has("json") {
		return writeJSON(c, rows)
	}
	for _, row := range rows {
		note := ""
		if row.Missing {
			note = "  (no such folder)"
		}
		if row.NotHere {
			note += "  (not in this terminal yet: open a new one)"
		}
		c.Printf("%-6s  %s%s\n", row.Scope, row.Folder, note)
	}
	return nil
}

func envPathRows(vars []envVar, global bool) []envPathRow {
	path, _ := findEnv(vars, "PATH")
	var rows []envPathRow
	for _, dir := range filepath.SplitList(path.Value) {
		if dir == "" {
			continue
		}
		info, err := os.Stat(envExpand(dir))
		rows = append(rows, envPathRow{Folder: dir, Scope: envScope(global), Missing: err != nil || !info.IsDir()})
	}
	return rows
}

// envRows merges both scopes into the order list prints: by name, the winning
// user value first.
func envRows(user, global []envVar, onlyGlobal bool) []envRow {
	rows := []envRow{}
	if !onlyGlobal {
		for _, v := range user {
			rows = append(rows, envRow{Name: v.Name, Value: v.Value, Scope: "user"})
		}
	}
	for _, v := range global {
		_, both := findEnv(user, v.Name)
		// PATH is the one variable whose two scopes are joined.
		rows = append(rows, envRow{Name: v.Name, Value: v.Value, Scope: "global",
			Overridden: both && !strings.EqualFold(v.Name, "PATH")})
	}
	sort.SliceStable(rows, func(i, j int) bool {
		return strings.ToUpper(rows[i].Name) < strings.ToUpper(rows[j].Name)
	})
	return rows
}

func runEnvRemove(c *cli.Ctx, args []string) error {
	set, name, err := envOneArg("env remove", "a variable name", args, "global")
	if err != nil {
		return err
	}
	if err := checkEnvRemove(runtime.GOOS, name, set.Has("global")); err != nil {
		return err
	}
	found, notes, err := envStoreUnset(set.Has("global"), name)
	if err != nil {
		return err
	}
	if !found {
		return envNotSet(name, set.Has("global"))
	}
	c.Printf("removed %s (%s)\n", name, envScope(set.Has("global")))
	printEnvNotes(c, append(notes, envNewPrograms))
	return nil
}

func runEnvPath(c *cli.Ctx, args []string, add bool) error {
	route := "env path remove"
	if add {
		route = "env path add"
	}
	set, dir, err := envOneArg(route, "a folder", args, "global")
	if err != nil {
		return err
	}
	// %VAR% entries are normal in a Windows PATH and only Windows expands them.
	if !(runtime.GOOS == "windows" && strings.Contains(dir, "%")) {
		if dir, err = filepath.Abs(dir); err != nil {
			return err
		}
	}
	if err := checkPathEntry(runtime.GOOS, dir); err != nil {
		return err
	}
	scope := envScope(set.Has("global"))
	changed, notes, err := envStorePath(set.Has("global"), dir, add)
	if err != nil {
		return err
	}
	switch {
	case !changed && add:
		c.Printf("%s is already in PATH (%s)\n", dir, scope)
		return nil
	case !changed:
		return &cli.ExitError{Code: 3, Message: fmt.Sprintf("%s is not in PATH (%s)", dir, scope)}
	case add:
		c.Printf("added %s to PATH (%s)\n", dir, scope)
	default:
		c.Printf("removed %s from PATH (%s)\n", dir, scope)
	}
	printEnvNotes(c, append(notes, envNewPrograms))
	return nil
}

func printEnvNotes(c *cli.Ctx, notes []string) {
	for _, note := range notes {
		c.Printf("note: %s\n", note)
	}
}

// envOneArg parses a command that takes exactly one positional argument.
func envOneArg(route, what string, args []string, flags ...string) (*argSet, string, error) {
	set, err := parseArgs(args)
	if err != nil {
		return nil, "", err
	}
	if err := set.Reject(flags...); err != nil {
		return nil, "", err
	}
	if len(set.Rest) != 1 || set.Rest[0] == "" {
		return nil, "", fmt.Errorf("`%s` needs exactly one argument: %s", route, what)
	}
	return set, set.Rest[0], nil
}

func envNotSet(name string, global bool) error {
	where := "for you or globally"
	if global {
		where = "globally"
	}
	return &cli.ExitError{Code: 3, Message: fmt.Sprintf("%s is not set %s", name, where)}
}

// envNeedsAdmin is the answer to --global without the rights. aos never falls
// back to the user scope: a value in the wrong place is worse than an error.
func envNeedsAdmin(how string) error {
	return &cli.ExitError{Code: 6, Message: "--global changes this for everyone and needs admin rights: " + how + " (nothing was changed)"}
}

// envAssignment reads NAME=VALUE, NAME VALUE or NAME with the value on stdin.
func envAssignment(rest []string, fromStdin bool, stdin io.Reader) (name, value string, err error) {
	usage := fmt.Errorf("`env set` needs NAME=VALUE, NAME VALUE, or NAME --stdin")
	switch {
	case fromStdin:
		if len(rest) != 1 || strings.Contains(rest[0], "=") || stdin == nil {
			return "", "", usage
		}
		raw, err := io.ReadAll(io.LimitReader(bufio.NewReader(stdin), maxEnvValue+3))
		if err != nil {
			return "", "", err
		}
		// One line ending belongs to echo, not to the value.
		return rest[0], strings.TrimSuffix(strings.TrimSuffix(string(raw), "\n"), "\r"), nil
	case len(rest) == 1:
		name, value, ok := strings.Cut(rest[0], "=")
		if !ok {
			return "", "", usage
		}
		return name, value, nil
	case len(rest) == 2 && !strings.Contains(rest[0], "="):
		return rest[0], rest[1], nil
	}
	return "", "", usage
}

// maxEnvValue is the longest value Windows allows; the same limit everywhere
// keeps a value portable.
const maxEnvValue = 32766

var envNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// envReserved are names a shell or a login owns. Exporting them for every
// shell breaks logins, or is an error because the shell has them read-only.
var envReserved = map[string]bool{
	"HOME": true, "USER": true, "LOGNAME": true, "SHELL": true, "PWD": true, "OLDPWD": true, "IFS": true,
	"UID": true, "EUID": true, "GID": true, "EGID": true, "PPID": true, "SHLVL": true, "USERNAME": true,
	"BASHOPTS": true, "SHELLOPTS": true, "BASH_VERSINFO": true,
}

// envSystem are the machine-wide Windows variables it does not run well without.
var envSystem = map[string]bool{
	"COMSPEC": true, "PATHEXT": true, "WINDIR": true, "SYSTEMROOT": true, "SYSTEMDRIVE": true, "OS": true,
	"TEMP": true, "TMP": true, "PSMODULEPATH": true, "DRIVERDATA": true,
	"NUMBER_OF_PROCESSORS": true, "PROCESSOR_ARCHITECTURE": true,
}

func checkEnvSet(goos, name, value string) error {
	if !envNamePattern.MatchString(name) {
		return fmt.Errorf("%q is not a variable name: use letters, digits and _, and do not start with a digit", name)
	}
	if err := checkEnvPathName(name); err != nil {
		return err
	}
	if strings.HasPrefix(name, envMarkPrefix) || (goos != "windows" && envReserved[name]) {
		return fmt.Errorf("%s belongs to the system or the shell and cannot be set here", name)
	}
	if value == "" && goos == "windows" {
		return fmt.Errorf("Windows has no empty variables: use `aos env remove %s`", name)
	}
	if len(value) > maxEnvValue {
		return fmt.Errorf("the value is too long (%d characters at most)", maxEnvValue)
	}
	return checkEnvText("the value", value)
}

func checkEnvRemove(goos, name string, global bool) error {
	if err := checkEnvPathName(name); err != nil {
		return err
	}
	if goos == "windows" && global && envSystem[strings.ToUpper(name)] {
		return fmt.Errorf("Windows needs %s, so aos does not remove it", name)
	}
	return nil
}

// checkEnvPathName keeps PATH out of set and remove, where one typo would wipe it.
func checkEnvPathName(name string) error {
	if strings.EqualFold(name, "PATH") {
		return fmt.Errorf("PATH is changed one folder at a time: `aos env path add <folder>` or `aos env path remove <folder>`")
	}
	return nil
}

func checkPathEntry(goos, dir string) error {
	sep := ":"
	if goos == "windows" {
		sep = ";"
	}
	if strings.Contains(dir, sep) && !(goos == "windows" && sep == ":") {
		return fmt.Errorf("a PATH folder cannot contain %q: add one folder at a time", sep)
	}
	if strings.Contains(dir, `"`) && goos == "windows" {
		return fmt.Errorf("a PATH folder cannot contain a quote")
	}
	return checkEnvText("the folder", dir)
}

// checkEnvText refuses what a one-line store cannot hold exactly.
func checkEnvText(what, s string) error {
	for _, r := range s {
		if r < ' ' && r != '\t' || r == 0x7f {
			return fmt.Errorf("%s contains a line break or another control character, which is not supported", what)
		}
	}
	return nil
}

// findEnv looks a variable up the way the system does: Windows ignores case.
func findEnv(vars []envVar, name string) (envVar, bool) {
	for _, v := range vars {
		if v.Name == name || (runtime.GOOS == "windows" && strings.EqualFold(v.Name, name)) {
			return v, true
		}
	}
	return envVar{}, false
}
