package groups

import (
	"encoding/json"

	"github.com/muthuishere/aos/internal/cli"
	"github.com/muthuishere/aos/internal/engine"
)

func init() {
	register(func(r *cli.Registry) {
		r.Add(&cli.Command{
			Group: "window", Name: "elements",
			Summary: "List a window's controls (buttons, links, tabs, fields…) with a short ref each; --since gives only what changed",
			Args:    "(<app> | --app=<name> | --title=<substring> | --id=<window id> | --focused) [--all] [--since=<token>] [--json]",
			Examples: []string{
				"aos window elements Mail",
				"aos window elements --app=Mail --json",
				"aos window elements --app=Mail --since=3f9a1c22b07e   # only what was added, removed or changed since that listing",
				"aos mouse click --app=Mail --ref=b3f9a                # press one by its ref: no pointer, no focus change",
				"# reads the accessibility tree only: the window is never raised and no pixels are read",
				"# --all also lists plain text and images. exit 3 when no window matches",
			},
			Run: runWindowElements,
		})
	})
}

func runWindowElements(c *cli.Ctx, args []string) error {
	set, err := parseArgs(args, "app", "title", "id", "since")
	if err != nil {
		return err
	}
	if err := set.Reject("app", "title", "id", "since", "focused", "all", "json"); err != nil {
		return err
	}
	w, err := windowForText(set)
	if err != nil {
		return err
	}
	// A Chromium window shows nothing below its toolbar to accessibility
	// until asked; prepare it (and undo that afterwards) like window text does.
	if windowKind(w.App) == "browser" {
		if restore, _ := engine.WebPrepare(w); restore != nil {
			defer restore()
		}
	}
	els, err := engine.WindowElements(w, engine.ElementsOptions{All: set.Has("all"), Since: set.String("since", "")})
	if err != nil {
		return err
	}
	if set.Has("json") {
		enc := json.NewEncoder(c.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(els)
	}
	line := func(mark string, e engine.Element) {
		s := mark + e.Ref + "  " + e.Role + "  " + e.Label
		if e.Value != "" {
			s += " = " + e.Value
		}
		c.Println(s)
	}
	if d := els.Changes; d != nil {
		for _, e := range d.Added {
			line("+ ", e)
		}
		for _, ref := range d.Removed {
			c.Println("- " + ref)
		}
		for _, e := range d.Changed {
			line("~ ", e)
		}
	} else {
		for _, e := range els.Elements {
			line("", e)
		}
	}
	c.Println("token: " + els.Token)
	return nil
}
