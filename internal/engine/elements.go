package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Element is one control of a window: something that can be pressed or
// filled in. Ref is a short handle that stays the same while the control
// keeps its role, its label and its place among controls with that same
// role and label, so a caller can list once and act on a ref afterwards.
type Element struct {
	Ref    string `json:"ref"`
	Role   string `json:"role"`
	Label  string `json:"label"`
	Value  string `json:"value,omitempty"`
	Bounds Rect   `json:"bounds"`
}

// ElementsDiff is what changed between two listings of one window.
type ElementsDiff struct {
	From    string    `json:"from"`
	Added   []Element `json:"added"`
	Removed []string  `json:"removed"` // refs
	Changed []Element `json:"changed"` // same ref, another value
}

// Elements is the controls of one window. Token names this exact listing;
// pass it back as Since to get only what changed.
type Elements struct {
	Window   Window        `json:"window"`
	App      string        `json:"app"`
	Token    string        `json:"token"`
	Elements []Element     `json:"elements,omitempty"`
	Changes  *ElementsDiff `json:"changes,omitempty"`
}

// ElementsOptions selects what WindowElements lists.
type ElementsOptions struct {
	// All also lists plain text and images, not only controls.
	All bool
	// Since is the token of an earlier listing: return only the changes.
	// An unknown token falls back to the whole list.
	Since string
}

var controlRoles = map[string]bool{"button": true, "menuitem": true, "link": true, "tab": true,
	"checkbox": true, "radio": true, "textfield": true}

var roleLetter = map[string]string{"button": "b", "menuitem": "m", "link": "l", "tab": "t",
	"checkbox": "c", "radio": "r", "textfield": "f", "text": "x", "image": "i"}

// WindowElements lists the controls of w from the accessibility tree. It
// never raises the window and never reads pixels.
func WindowElements(w Window, o ElementsOptions) (Elements, error) {
	return windowElementsWith(defaultAdapter, w, o, elementsDir())
}

func windowElementsWith(a Adapter, w Window, o ElementsOptions, cacheDir string) (Elements, error) {
	out := Elements{Window: w, App: w.App}
	items, err := a.AccessibleTexts(w.ID)
	if err != nil {
		return out, err
	}
	all := listElements(items, w.Bounds, true)
	out.Token = elementsToken(w.ID, all)
	saveElements(cacheDir, out.Token, all)
	shown := all
	if !o.All {
		shown = controlsOnly(all)
	}
	if o.Since != "" && o.Since != out.Token {
		if old, ok := loadElements(cacheDir, o.Since); ok {
			if !o.All {
				old = controlsOnly(old)
			}
			d := diffElements(old, shown)
			d.From = o.Since
			out.Changes = &d
			return out, nil
		}
	}
	if o.Since == out.Token {
		out.Changes = &ElementsDiff{From: o.Since, Added: []Element{}, Removed: []string{}, Changed: []Element{}}
		return out, nil
	}
	out.Elements = shown
	return out, nil
}

// listElements turns the tree's text items into elements in reading order,
// each with its ref. all keeps text and images too.
func listElements(items []TextItem, wb Rect, all bool) []Element {
	ordered := orderText(mergeText(visibleIn(items, wb)))
	seen := map[string]int{}
	used := map[string]bool{}
	var out []Element
	for _, it := range ordered {
		if !all && !controlRoles[it.Role] {
			continue
		}
		label := strings.TrimSpace(it.Text)
		key := it.Role + "\x00" + norm(label)
		n := seen[key]
		seen[key] = n + 1
		out = append(out, Element{Ref: makeRef(it.Role, key, n, used), Role: it.Role, Label: label, Value: it.Value, Bounds: it.Bounds})
	}
	return out
}

func controlsOnly(in []Element) []Element {
	out := []Element{}
	for _, e := range in {
		if controlRoles[e.Role] {
			out = append(out, e)
		}
	}
	return out
}

// makeRef is the role's letter plus a short hash of role, label and which
// one of its kind it is. A clash (rare) gets one more digit until it is free.
func makeRef(role, key string, n int, used map[string]bool) string {
	letter := roleLetter[role]
	if letter == "" {
		letter = "o"
	}
	h := fnv.New64a()
	fmt.Fprintf(h, "%s\x00%d", key, n)
	hex := fmt.Sprintf("%016x", h.Sum64())
	for size := 4; size <= len(hex); size++ {
		if ref := letter + hex[:size]; !used[ref] {
			used[ref] = true
			return ref
		}
	}
	return letter + hex
}

func elementsToken(windowID string, els []Element) string {
	h := fnv.New64a()
	fmt.Fprintf(h, "%s\x00", windowID)
	for _, e := range els {
		fmt.Fprintf(h, "%s\x00%s\x00", e.Ref, e.Value)
	}
	return fmt.Sprintf("%012x", h.Sum64()&0xffffffffffff)
}

func diffElements(old, cur []Element) ElementsDiff {
	d := ElementsDiff{Added: []Element{}, Removed: []string{}, Changed: []Element{}}
	was := map[string]Element{}
	for _, e := range old {
		was[e.Ref] = e
	}
	now := map[string]bool{}
	for _, e := range cur {
		now[e.Ref] = true
		o, ok := was[e.Ref]
		switch {
		case !ok:
			d.Added = append(d.Added, e)
		case o.Value != e.Value:
			d.Changed = append(d.Changed, e)
		}
	}
	for _, e := range old {
		if !now[e.Ref] {
			d.Removed = append(d.Removed, e.Ref)
		}
	}
	return d
}

// Listings are kept in the user's cache folder so a later call, in another
// process, can answer --since. They hold labels and field values of a window,
// so the folder and files are private to the user, and only the newest few stay.
const elementsKept = 24

func elementsDir() string {
	d, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	return filepath.Join(d, "aos", "elements")
}

func validToken(t string) bool {
	if len(t) == 0 || len(t) > 32 {
		return false
	}
	for _, c := range t {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func saveElements(dir, token string, els []Element) {
	if dir == "" || !validToken(token) {
		return
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	b, err := json.Marshal(els)
	if err != nil {
		return
	}
	tmp := filepath.Join(dir, token+".tmp")
	if os.WriteFile(tmp, b, 0o600) != nil {
		return
	}
	_ = os.Rename(tmp, filepath.Join(dir, token+".json"))
	ents, err := os.ReadDir(dir)
	if err != nil || len(ents) <= elementsKept {
		return
	}
	type f struct {
		name string
		mod  int64
	}
	var fs []f
	for _, e := range ents {
		if i, err := e.Info(); err == nil {
			fs = append(fs, f{e.Name(), i.ModTime().UnixNano()})
		}
	}
	sort.Slice(fs, func(i, j int) bool { return fs[i].mod > fs[j].mod })
	for _, x := range fs[min(len(fs), elementsKept):] {
		_ = os.Remove(filepath.Join(dir, x.name))
	}
}

func loadElements(dir, token string) ([]Element, bool) {
	if dir == "" || !validToken(token) { // a token is hex only: it can never name another path
		return nil, false
	}
	b, err := os.ReadFile(filepath.Join(dir, token+".json"))
	if err != nil {
		return nil, false
	}
	var els []Element
	if json.Unmarshal(b, &els) != nil {
		return nil, false
	}
	return els, true
}

// ClickRef presses the control with this ref in the matched window, the
// way ClickFound presses a control found by its text: through the
// accessibility action where there is one (no pointer, no focus change).
// A ref that is no longer in the window is an error; nothing is pressed.
func ClickRef(match Match, ref string, focus bool) (ClickResult, error) {
	return clickRefWith(defaultAdapter, match, ref, focus)
}

func clickRefWith(a Adapter, match Match, ref string, focus bool) (ClickResult, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return ClickResult{}, errors.New("click: the ref is required")
	}
	if match.Title == "" && match.App == "" {
		return ClickResult{}, errors.New("click: give the window with --title or --app")
	}
	w, err := matchOne(a, match)
	if err != nil {
		return ClickResult{}, err
	}
	items, err := a.AccessibleTexts(w.ID)
	if err != nil {
		return ClickResult{}, err
	}
	for _, e := range listElements(items, w.Bounds, true) {
		if e.Ref != ref {
			continue
		}
		b := e.Bounds
		hit := FoundText{Text: e.Label, Label: e.Label, Role: e.Role, Source: "accessibility", Bounds: b,
			Center: Point{b.X + b.W/2, b.Y + b.H/2}}
		return clickHit(a, match, hit, focus)
	}
	return ClickResult{}, fmt.Errorf("%w: no control with ref %q in %q now; list the window's elements again", ErrNoMatch, ref, w.Title)
}
