package groups

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/muthuishere/aos/internal/cli"
	showlib "github.com/muthuishere/aos/show"
)

func init() {
	register(func(r *cli.Registry) {
		r.Describe("show", "Show a window with buttons to the person at the screen and report what they press")
		r.Add(&cli.Command{
			Group: "show", Name: "notice",
			Summary: "Show a round notice with up to four buttons, wait, and print the ID of the pressed one, `timeout` or `closed` (exit 3)",
			Args: "<title> [<text>] [--code=<text>] [--button=<id>=<text>]... [--default=<id>] [--warn=<id>] [--needs-all=<id>] [--timeout=<dur>] " +
				"[--shape=<name>] [--position=<name>] [--badge=<letter>] [--json] [--handler=<program> [-- <args>...]]",
			Examples: []string{
				`aos show notice "Agent wants to run this" --code="docker image prune --force" --button=chat=Chat --button=block=Block --button=allow="Allow once" --warn=block --default=allow --needs-all=allow --timeout=60`,
				`aos show notice "Deploy is ready" --button=go=Deploy --button=later=Later --handler=./deploy.sh -- --env staging`,
				`aos show notice "Tea is ready" --timeout=10`,
			},
			Blocking:  true,
			Platforms: []string{"darwin", "windows"},
			Run:       runShowNotice,
			Forward:   forwardShowNotice,
		})
	})
}

// showCall is a parsed command line.
type showCall struct {
	notice  showlib.Notice
	args    []string // everything for the host: no --json and no handler
	json    bool
	handler string
	extra   []string // after --
}

func parseShowNotice(args []string) (*showCall, error) {
	p := &showCall{}
	n := &p.notice
	value := map[string]*string{
		"code": &n.Code, "default": &n.Default, "needs-all": &n.NeedsAll, "shape": &n.Shape,
		"position": &n.Position, "badge": &n.Badge, "handler": &p.handler,
		"button": nil, "warn": nil, "timeout": nil,
	}
	seen := map[string]bool{}
	warn := ""
	var rest []string
	for i := 0; i < len(args); i++ {
		if args[i] == "--" {
			p.extra = args[i+1:]
			if !seen["handler"] {
				return nil, errors.New("what follows -- is for the --handler, and there is none")
			}
			break
		}
		flag, ok := strings.CutPrefix(args[i], "--")
		if !ok {
			rest = append(rest, args[i])
			p.args = append(p.args, args[i])
			continue
		}
		name, v, has := strings.Cut(flag, "=")
		if name == "json" && !has {
			p.json = true
			continue
		}
		to, known := value[name]
		if !known {
			return nil, fmt.Errorf("unknown flag --%s", name)
		}
		if seen[name] && name != "button" {
			return nil, fmt.Errorf("--%s is given twice", name)
		}
		seen[name] = true
		if !has {
			if i+1 >= len(args) {
				return nil, fmt.Errorf("--%s needs a value", name)
			}
			i++
			v = args[i]
		}
		if v == "" {
			return nil, fmt.Errorf("--%s needs a value", name)
		}
		// One word, so that no value is taken for a flag or a path on the way to another machine.
		if name != "handler" {
			p.args = append(p.args, "--"+name+"="+v)
		}
		switch name {
		case "button":
			id, text, ok := strings.Cut(v, "=")
			if !ok {
				return nil, fmt.Errorf("--button is <id>=<text>, such as --button=ok=OK, not %q", v)
			}
			n.Buttons = append(n.Buttons, showlib.Button{ID: id, Text: text})
		case "warn":
			warn = v
		case "timeout":
			d, err := wbatTimeout(v)
			if err != nil {
				return nil, err
			}
			n.Timeout = d
		default:
			*to = v
		}
	}
	if len(rest) == 0 || len(rest) > 2 {
		return nil, errors.New("`show notice` takes a title and one text; quote text with spaces")
	}
	n.Title = rest[0]
	if len(rest) == 2 {
		n.Text = rest[1]
	}
	if warn != "" {
		found := false
		for i := range n.Buttons {
			if n.Buttons[i].ID == warn {
				n.Buttons[i].Warn, found = true, true
			}
		}
		if !found {
			return nil, fmt.Errorf("there is no button %q", warn)
		}
	}
	if len(n.Buttons) == 0 && n.Timeout == 0 {
		return nil, errors.New("give a --button or a --timeout, or the notice stays until Esc")
	}
	if p.handler != "" {
		if p.json {
			return nil, errors.New("--json is for output, and a --handler has the output; it gets the JSON on its stdin")
		}
		// Found now, not after the person has pressed.
		path, err := findHandler(p.handler)
		if err != nil {
			return nil, err
		}
		p.handler = path
	}
	return p, nil
}

func findHandler(name string) (string, error) {
	path := name
	if filepath.Base(name) == name {
		if info, err := os.Stat(name); err == nil && !info.IsDir() {
			path = "." + string(filepath.Separator) + name // a file here, before the same name in PATH
		}
	}
	found, err := exec.LookPath(path)
	if err != nil {
		return "", fmt.Errorf("the handler %s cannot be started (%w); for a script name its interpreter: --handler=python3 -- %s", name, err, name)
	}
	return found, nil
}

// askNotice is showlib.Ask; tests replace it.
var askNotice = showlib.Ask

func runShowNotice(c *cli.Ctx, args []string) error {
	p, err := parseShowNotice(args)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	a, err := askNotice(ctx, p.notice)
	if errors.Is(err, context.Canceled) {
		return &cli.ExitError{Code: 130}
	}
	if err != nil {
		return err
	}
	stop()
	return p.finish(c, a)
}

// forwardShowNotice shows the notice on another machine; the handler still runs here.
func forwardShowNotice(c *cli.Ctx, args []string, host func(*cli.Ctx, []string) int) int {
	p, err := parseShowNotice(args)
	if err != nil {
		c.Warnf("aos: %v\n", err)
		return 1
	}
	var out bytes.Buffer
	there := *c
	there.Stdout = &out
	code := host(&there, append(p.args, "--json"))
	var a showlib.Answer
	if (code != 0 && code != exitNotFound) || json.Unmarshal(out.Bytes(), &a) != nil || a.Answer == "" {
		_, _ = c.Stdout.Write(out.Bytes())
		if code == 0 {
			c.Warnf("aos: the host sent no answer\n")
			code = 1
		}
		return code
	}
	err = p.finish(c, a)
	var exit *cli.ExitError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &exit):
		return exit.Code
	}
	c.Warnf("aos: %v\n", err)
	return 1
}

// finish prints the answer, or starts the handler with it.
func (p *showCall) finish(c *cli.Ctx, a showlib.Answer) error {
	line, err := json.Marshal(a)
	if err != nil {
		return err
	}
	line = append(line, '\n')
	if p.handler != "" {
		cmd := exec.Command(p.handler, append(append([]string{}, p.extra...), a.Answer, a.ID)...)
		cmd.Env = append(os.Environ(), "AOS_ANSWER="+a.Answer, "AOS_ID="+a.ID)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = bytes.NewReader(line), c.Stdout, c.Stderr
		err := cmd.Run()
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return &cli.ExitError{Code: max(exit.ExitCode(), 1)}
		}
		return err
	}
	if p.json {
		c.Printf("%s", line)
	} else {
		c.Println(a.Answer)
	}
	if !a.Pressed() {
		return &cli.ExitError{Code: exitNotFound}
	}
	return nil
}
