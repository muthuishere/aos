package groups

import (
	"fmt"
	"os"

	"github.com/muthuishere/aos/internal/cli"
)

func init() {
	register(func(r *cli.Registry) {
		r.Describe("shell", "The terminal you are in: load changed environment variables and PATH")
		r.Add(&cli.Command{
			Group: "shell", Name: "reload",
			Summary: "Load the stored variables and PATH (aos env) without a new terminal window: on its own it starts a fresh shell in this window, inside eval it changes the shell you are in",
			Examples: []string{
				"aos shell reload                 # a fresh shell here; exit goes back",
				`eval "$(aos shell reload)"       # this shell: sh, bash, zsh; Git Bash on Windows`,
			},
			Run: runShellReload,
		})
	})
}

// runShellReload does one of two things, because a program cannot change the
// shell that started it. With a person at both ends it starts a fresh shell;
// when its output is read by something, it prints code for that shell to run.
func runShellReload(c *cli.Ctx, args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("`shell reload` takes no arguments")
	}
	// Over MCP the terminal, if any, belongs to the server.
	if c.Source == "cli" && c.Stdout == os.Stdout && stdinIsTerminal() && isTerminal(os.Stdout) {
		return freshShell(c)
	}
	code, set, unset, err := reloadCode()
	if err != nil {
		return err
	}
	c.Printf("%s", code)
	c.Warnf("aos: loaded %d, removed %d (for the shell you are in: eval \"$(aos shell reload)\")\n", set, unset)
	return nil
}
