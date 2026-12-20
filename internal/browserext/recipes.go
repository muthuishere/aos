package browserext

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/muthuishere/aos/internal/cli"
)

// Recipe is a named script. Its first lines describe it with the same
// `aos:key=value` comments plugins use: summary, kind (exec or listen) and an
// example input.
type Recipe struct {
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	Summary string `json:"summary"`
	Input   string `json:"input,omitempty"`
	Source  string `json:"source"` // builtin, or the file
	Code    string `json:"-"`
}

// RecipeDir holds the person's own recipes.
func RecipeDir(state string) string { return filepath.Join(state, "recipes") }

// Recipes lists the shipped recipes and the person's own, by name. Like
// plugins, an own one never replaces a shipped one.
func Recipes(state string) []Recipe {
	found := map[string]Recipe{}
	add := func(file, source string, data []byte) {
		name := strings.TrimSuffix(file, ".js")
		if _, taken := found[name]; taken || name == file {
			return
		}
		meta := cli.ReadMetadata(strings.NewReader(string(data)))
		r := Recipe{Name: name, Kind: meta["kind"], Summary: meta["summary"], Input: meta["input"], Source: source, Code: string(data)}
		if r.Kind != "listen" {
			r.Kind = "exec"
		}
		if r.Summary == "" {
			r.Summary = "(no summary)"
		}
		found[name] = r
	}
	entries, _ := assets.ReadDir("recipes")
	for _, e := range entries {
		data, _ := assets.ReadFile("recipes/" + e.Name())
		add(e.Name(), "builtin", data)
	}
	own, _ := os.ReadDir(RecipeDir(state))
	for _, e := range own {
		path := filepath.Join(RecipeDir(state), e.Name())
		if data, err := os.ReadFile(path); err == nil {
			add(e.Name(), path, data)
		}
	}
	list := make([]Recipe, 0, len(found))
	for _, r := range found {
		list = append(list, r)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
	return list
}

// FindRecipe returns one recipe, of the kind that is needed.
func FindRecipe(state, name, kind string) (Recipe, error) {
	var names []string
	for _, r := range Recipes(state) {
		if r.Name == name {
			if r.Kind != kind {
				return r, fmt.Errorf("%q is a recipe for `aos browser-ext %s`", name, r.Kind)
			}
			return r, nil
		}
		if r.Kind == kind {
			names = append(names, r.Name)
		}
	}
	return Recipe{}, fmt.Errorf("no recipe %q; there are: %s", name, strings.Join(names, ", "))
}
