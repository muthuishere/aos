package gencommands

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/muthuishere/aos/internal/cli"
	"github.com/muthuishere/aos/internal/groups"
)

func TestHostTableIsCurrent(t *testing.T) {
	b, err := os.ReadFile("../assets/aos/references/host-wsl-ssh.md")
	if err != nil {
		t.Fatal(err)
	}
	if want, err := SpliceHostTable(string(b), RenderHostTable()); err != nil || want != string(b) {
		t.Errorf("the host table is out of date (%v); run: go generate ./internal/skill/...", err)
	}
}

// The guides show how to use a command, --help only its flags, so each public
// command must be in one of them.
func TestGuidesMentionEveryPublicCommand(t *testing.T) {
	files, _ := filepath.Glob("../assets/aos/references/*.md")
	files = append(files, "../assets/aos/SKILL.md")
	var text strings.Builder
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		text.Write(b)
	}
	r := cli.NewRegistry()
	groups.Register(r)
	n := 0
	for _, g := range r.Groups() {
		for _, c := range g.Commands {
			if c.Hidden || c.Binary != "" {
				continue
			}
			n++
			if !strings.Contains(text.String(), c.Route()) {
				t.Errorf("no guide mentions %q", c.Route())
			}
		}
	}
	if n < 200 {
		t.Errorf("only %d commands looked at", n)
	}
}
