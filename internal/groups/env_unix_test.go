//go:build darwin || linux

package groups

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// envSandbox gives the store a home and a root of its own. Nothing of the real
// machine is read or changed.
func envSandbox(t *testing.T) (home, root string) {
	home, root = t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	oldRoot, oldEuid := envRoot, envEuid
	envRoot, envEuid = root, func() int { return 0 }
	t.Setenv("SUDO_UID", "")
	t.Cleanup(func() { envRoot, envEuid = oldRoot, oldEuid })
	envNoDesktop(t)
	return home, root
}

func envFilesUnder(t *testing.T, dir string) string {
	t.Helper()
	var all []string
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			raw, _ := os.ReadFile(p)
			all = append(all, p+"\n"+string(raw))
		}
		return nil
	})
	return strings.Join(all, "\n--\n")
}

// Setting and removing leaves every startup file as it was, a linked one
// included.
func TestEnvLeavesNoTrace(t *testing.T) {
	home, root := envSandbox(t)
	dotfiles := filepath.Join(home, "dotfiles-zshenv")
	for p, text := range map[string]string{dotfiles: "# mine\n", filepath.Join(home, ".bash_profile"): "x=1\n",
		filepath.Join(home, ".bashrc"): "y=1\n"} {
		if err := os.WriteFile(p, []byte(text), 0o640); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(home, ".zshenv")
	if err := os.Symlink(dotfiles, link); err != nil {
		t.Fatal(err)
	}
	before := envFilesUnder(t, home) + envFilesUnder(t, root)
	for _, global := range []bool{false, true} {
		if _, err := envStoreSet(global, "A", "b"); err != nil {
			t.Fatal(err)
		}
	}
	raw, _ := os.ReadFile(dotfiles)
	if !strings.Contains(string(raw), "added by aos env") {
		t.Errorf("the linked .zshenv was not changed: %q", raw)
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Error("the link was replaced by a file")
	}
	if info, _ := os.Stat(dotfiles); info.Mode().Perm() != 0o640 {
		t.Errorf("mode changed to %v", info.Mode())
	}
	for _, name := range []string{".profile", ".bash_profile"} { // sh reads the one, bash the other
		if raw, _ := os.ReadFile(filepath.Join(home, name)); !strings.Contains(string(raw), "added by aos env") {
			t.Errorf("%s does not load the variables", name)
		}
	}
	path, _, _ := envFile(false)
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("the user's file must be private: %v %v", info, err)
	}
	for _, global := range []bool{false, true} {
		if found, _, err := envStoreUnset(global, "A"); err != nil || !found {
			t.Fatal(found, err)
		}
	}
	if after := envFilesUnder(t, home) + envFilesUnder(t, root); after != before {
		t.Errorf("left behind:\n%s\nwant:\n%s", after, before)
	}
}

func TestEnvGlobalNeedsRoot(t *testing.T) {
	_, root := envSandbox(t)
	envEuid = func() int { return 501 }
	if _, err := envStoreSet(true, "A", "b"); envExit(err) != 6 {
		t.Errorf("got %v", err)
	}
	if got := envFilesUnder(t, root); got != "" {
		t.Errorf("something was changed: %s", got)
	}
}

func TestEnvUserChangeRefusesSudo(t *testing.T) {
	home, _ := envSandbox(t)
	t.Setenv("SUDO_UID", "501")
	if _, err := envStoreSet(false, "A", "b"); err == nil {
		t.Error("sudo must not write into a person's home")
	}
	if got := envFilesUnder(t, home); got != "" {
		t.Errorf("something was changed: %s", got)
	}
}

// A file someone edited is reported and left alone.
func TestEnvHandEditedFile(t *testing.T) {
	envSandbox(t)
	path, _, _ := envFile(false)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("echo mine\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := envStoreSet(false, "A", "b"); err == nil || !strings.Contains(err.Error(), "line 1") {
		t.Errorf("got %v", err)
	}
	if raw, _ := os.ReadFile(path); string(raw) != "echo mine\n" {
		t.Errorf("the edit was lost: %q", raw)
	}
}
