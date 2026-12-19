package engine

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func mailTexts() []TextItem {
	return []TextItem{
		ti("Compose", "button", 110, 110, 80, 24),
		ti("Inbox", "text", 110, 150, 60, 20),
		ti("Send", "button", 300, 110, 60, 24),
		ti("Send", "button", 300, 400, 60, 24), // a second Send lower down
		{Text: "Subject", Value: "hello", Role: "textfield", Source: "accessibility", Bounds: Rect{X: 110, Y: 200, W: 300, H: 24}},
	}
}

func refOf(t *testing.T, els []Element, label string, nth int) string {
	t.Helper()
	for _, e := range els {
		if e.Label == label {
			if nth == 0 {
				return e.Ref
			}
			nth--
		}
	}
	t.Fatalf("no element %q in %+v", label, els)
	return ""
}

func TestWindowElementsListsControlsWithStableRefs(t *testing.T) {
	a := newTargeted()
	a.axTexts = map[string][]TextItem{"doc": mailTexts()}
	w := a.windows[1]
	dir := t.TempDir()
	one, err := windowElementsWith(a, w, ElementsOptions{}, dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(one.Elements) != 4 || one.Changes != nil || one.Token == "" {
		t.Fatalf("controls only, got %+v", one)
	}
	s1, s2 := refOf(t, one.Elements, "Send", 0), refOf(t, one.Elements, "Send", 1)
	if s1 == s2 || s1[0] != 'b' || refOf(t, one.Elements, "Subject", 0)[0] != 'f' {
		t.Fatalf("refs %q %q", s1, s2)
	}
	// the same window read again gives the same refs and the same token
	two, _ := windowElementsWith(a, w, ElementsOptions{}, dir)
	if two.Token != one.Token || refOf(t, two.Elements, "Send", 1) != s2 {
		t.Fatalf("refs or token moved: %+v", two)
	}
	// --all adds plain text
	all, _ := windowElementsWith(a, w, ElementsOptions{All: true}, dir)
	if len(all.Elements) != 5 {
		t.Fatalf("all: %+v", all.Elements)
	}
}

func TestWindowElementsSinceGivesOnlyChanges(t *testing.T) {
	a := newTargeted()
	a.axTexts = map[string][]TextItem{"doc": mailTexts()}
	w := a.windows[1]
	dir := t.TempDir()
	first, _ := windowElementsWith(a, w, ElementsOptions{}, dir)
	// nothing changed
	same, _ := windowElementsWith(a, w, ElementsOptions{Since: first.Token}, dir)
	if same.Changes == nil || len(same.Changes.Added)+len(same.Changes.Removed)+len(same.Changes.Changed) != 0 || same.Elements != nil {
		t.Fatalf("unchanged: %+v", same)
	}
	// Compose goes away, Attach appears, the subject is edited
	next := mailTexts()[1:]
	next[3].Value = "hello there"
	next = append(next, ti("Attach", "button", 400, 110, 60, 24))
	a.axTexts["doc"] = next
	d, _ := windowElementsWith(a, w, ElementsOptions{Since: first.Token}, dir)
	c := d.Changes
	if c == nil || len(c.Added) != 1 || c.Added[0].Label != "Attach" || len(c.Removed) != 1 || c.Removed[0] != refOf(t, first.Elements, "Compose", 0) ||
		len(c.Changed) != 1 || c.Changed[0].Value != "hello there" || d.Token == first.Token {
		t.Fatalf("diff: %+v", c)
	}
	// an unknown or malformed token falls back to the whole list and reads no other file
	for _, tok := range []string{"deadbeef0000", "../../etc/passwd", "zz"} {
		full, _ := windowElementsWith(a, w, ElementsOptions{Since: tok}, dir)
		if full.Changes != nil || len(full.Elements) != 4 {
			t.Fatalf("since %q: %+v", tok, full)
		}
	}
	// saved listings are private files, and only hex names are ever written
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		i, _ := e.Info()
		private := i.Mode().Perm() == 0o600 || runtime.GOOS == "windows" // Windows has no mode bits; the folder's access list decides
		if !private || filepath.Ext(e.Name()) != ".json" {
			t.Fatalf("%s mode %v", e.Name(), i.Mode())
		}
	}
}

func TestSavedListingsArePruned(t *testing.T) {
	dir := t.TempDir()
	for i := 0; i < elementsKept+10; i++ {
		saveElements(dir, elementsToken("w", []Element{{Ref: "b", Value: string(rune('a' + i))}}), nil)
	}
	if ents, _ := os.ReadDir(dir); len(ents) > elementsKept {
		t.Fatalf("%d files kept", len(ents))
	}
}

func TestClickRefPressesTheRightOneWithoutPointer(t *testing.T) {
	a := newTargeted()
	a.axTexts = map[string][]TextItem{"doc": mailTexts()}
	m := Match{App: "TextEdit", Title: "notes"}
	els, _ := windowElementsWith(a, a.windows[1], ElementsOptions{}, t.TempDir())
	res, err := clickRefWith(a, m, refOf(t, els.Elements, "Send", 1), false)
	if err != nil {
		t.Fatal(err)
	}
	if res.Route != "press" || a.pressedAt == nil || *a.pressedAt != [2]int{330, 412} || a.clickedAt != nil || a.focused != "" {
		t.Fatalf("res %+v pressed %v clicked %v focused %q", res, a.pressedAt, a.clickedAt, a.focused)
	}
	// a ref that is gone presses nothing
	a.pressedAt = nil
	a.axTexts["doc"] = mailTexts()[:2]
	if _, err := clickRefWith(a, m, refOf(t, els.Elements, "Send", 1), false); !errors.Is(err, ErrNoMatch) || a.pressedAt != nil {
		t.Fatalf("stale ref: err %v pressed %v", err, a.pressedAt)
	}
	if _, err := clickRefWith(a, Match{}, "b1234", false); err == nil {
		t.Fatal("a ref with no window must be refused")
	}
}
