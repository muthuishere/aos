package skill

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The limits of the Agent Skills format and of Anthropic's advice for it. An agent reads the description
// in every session and SKILL.md for every task with aos, so new detail belongs in a guide.
func TestSkillStaysSmall(t *testing.T) {
	b, err := os.ReadFile("assets/aos/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	header, body, _ := strings.Cut(strings.TrimPrefix(string(b), "---\n"), "\n---\n")
	_, description, ok := strings.Cut(header, "description: >\n")
	if !ok {
		t.Fatal("no folded description at the end of the frontmatter")
	}
	description = strings.Join(strings.Fields(description), " ")
	if n := len([]rune(description)); n > 1024 { // the format's limit; past 1536 Claude Code cuts it off
		t.Errorf("the description has %d characters, more than 1024", n)
	}
	if strings.ContainsAny(description, "<>") {
		t.Error("the description must not have < or >")
	}
	if !strings.Contains(description, "Use when") {
		t.Error("the description must say when to use the skill")
	}
	if n := len(body); n > 10_000 { // about 2500 tokens; the format advises at most 5000
		t.Errorf("SKILL.md has %d bytes; move detail to references/", n)
	}

	if !strings.Contains(body, "](assets/scenarios/index.md)") {
		t.Error("SKILL.md does not link the scenarios")
	}
	linked := map[string]bool{}
	for _, m := range regexp.MustCompile(`\]\(references/([a-z-]+\.md)\)`).FindAllStringSubmatch(body, -1) {
		linked[m[1]] = true
		if _, err := os.Stat("assets/aos/references/" + m[1]); err != nil {
			t.Error(err)
		}
	}
	guides, _ := filepath.Glob("assets/aos/references/*.md")
	for _, g := range guides {
		name := filepath.Base(g)
		if !linked[name] {
			t.Errorf("SKILL.md does not link %s, so no agent finds it", name)
		}
		b, _ := os.ReadFile(g)
		lines := strings.Split(string(b), "\n")
		if len(b) > 16_000 {
			t.Errorf("%s has %d bytes; split it", name, len(b))
		}
		if len(lines) <= 100 {
			continue
		}
		// An agent may read only the start of a long file.
		_, contents, ok := strings.Cut(string(b), "\nContents:\n")
		if !ok {
			t.Errorf("%s has %d lines and no Contents list", name, len(lines))
			continue
		}
		contents, _, _ = strings.Cut(contents, "\n\n#")
		contents += "\n"
		fence := false
		for _, l := range lines {
			if strings.HasPrefix(l, "```") {
				fence = !fence
			}
			if h, ok := strings.CutPrefix(l, "## "); ok && !fence && !strings.Contains(contents, "- "+strings.TrimSpace(h)+"\n") {
				t.Errorf("%s: the Contents list does not have %q", name, h)
			}
		}
	}
}
