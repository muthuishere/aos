// Package browserext is the browser side of `aos browser-ext` (ADR 0005): the
// extension aos ships, where it is unpacked, which browsers and profiles this
// machine has, the setup page, and the recipes.
package browserext

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/muthuishere/aos/internal/appbridge"
)

const (
	// App is what the extension calls itself to the bridge.
	App = "browser"
	// ExtensionID follows from the public key in extension/manifest.json, so it
	// is the same in every browser.
	ExtensionID = "meklcbamophjdgjcdkafekjdmhkgiegk"
	// Origin is the only WebSocket origin the bridge accepts.
	Origin = "chrome-extension://" + ExtensionID
)

//go:embed extension recipes setup.html
var assets embed.FS

func extensionFiles() map[string][]byte {
	files := map[string][]byte{}
	entries, _ := assets.ReadDir("extension")
	for _, e := range entries {
		files[e.Name()], _ = assets.ReadFile("extension/" + e.Name())
	}
	return files
}

// Build names this exact version of the extension: the manifest's version and
// a hash of all its files. A browser that runs another build reloads itself.
var Build = sync.OnceValue(func() string {
	h := sha256.New()
	_ = fs.WalkDir(assets, "extension", func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			data, _ := assets.ReadFile(p)
			h.Write([]byte(p + "\x00"))
			h.Write(data)
		}
		return err
	})
	var m struct {
		Version string `json:"version"`
	}
	_ = json.Unmarshal(extensionFiles()["manifest.json"], &m)
	return m.Version + "+" + hex.EncodeToString(h.Sum(nil))[:10]
})

// Dir is the folder the browser loads, inside the bridge's state directory.
// It never moves: the browser remembers the path.
func Dir(state string) string { return filepath.Join(state, "extension") }

// Unpacked reports whether the extension has been written to state.
func Unpacked(state string) bool {
	_, err := os.Stat(filepath.Join(Dir(state), "manifest.json"))
	return err == nil
}

// Unpack writes the extension, changing only files that differ.
func Unpack(state string) error {
	dir := Dir(state)
	if err := appbridge.EnsureDir(dir); err != nil {
		return err
	}
	files := extensionFiles()
	for name, data := range files {
		if name == "manifest.json" {
			var m map[string]any
			if err := json.Unmarshal(data, &m); err != nil {
				return err
			}
			m["version_name"] = Build()
			data, _ = json.MarshalIndent(m, "", "  ")
		}
		path := filepath.Join(dir, name)
		if old, err := os.ReadFile(path); err == nil && string(old) == string(data) {
			continue
		}
		if err := appbridge.WriteFile(path, data); err != nil {
			return err
		}
	}
	return nil
}

// WriteConfig tells the extension where the server is. The token stays in this
// folder, which only this user can read; web pages cannot reach it, because
// the extension declares no web-accessible files.
func WriteConfig(state string, port int, token string) error {
	data, err := json.Marshal(map[string]any{"port": port, "token": token})
	if err != nil {
		return err
	}
	return appbridge.WriteFile(filepath.Join(Dir(state), "config.json"), data)
}

// Remove deletes the unpacked extension.
func Remove(state string) error { return os.RemoveAll(Dir(state)) }

// SetupPage is the page a person follows to load the extension.
func SetupPage(state, browser, profile string) ([]byte, error) {
	page, err := assets.ReadFile("setup.html")
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(map[string]string{"folder": Dir(state), "browser": browser, "profile": profile, "id": ExtensionID})
	if err != nil {
		return nil, err
	}
	if !strings.Contains(string(page), "/*DATA*/null") {
		return nil, errors.New("setup.html has no place for its data")
	}
	return []byte(strings.Replace(string(page), "/*DATA*/null", string(data), 1)), nil
}
