package groups

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"golang.org/x/sys/windows/registry"
)

// envSandbox points both scopes at keys of their own. The real variables are
// not read or changed.
func envSandbox(t *testing.T) {
	base := fmt.Sprintf(`Software\aos-env-test-%d`, os.Getpid())
	old := envKeys
	envKeys = map[bool]envRegKey{false: {registry.CURRENT_USER, base + `\user`}, true: {registry.CURRENT_USER, base + `\global`}}
	t.Setenv("AOS_TEST_NO_BROADCAST", "1")
	for _, at := range envKeys {
		k, _, err := registry.CreateKey(at.root, at.path, registry.ALL_ACCESS)
		if err != nil {
			t.Fatal(err)
		}
		k.Close()
	}
	t.Cleanup(func() {
		for _, at := range envKeys {
			_ = registry.DeleteKey(at.root, at.path)
		}
		_ = registry.DeleteKey(registry.CURRENT_USER, base)
		envKeys = old
	})
}

func TestEditWindowsPath(t *testing.T) {
	old := `%SystemRoot%\system32;C:\Tools\;"C:\With Space"`
	for _, dir := range []string{`c:\tools`, os.Getenv("SystemRoot") + `\System32`, `C:\With Space`} {
		if got, changed := editWindowsPath(old, dir, true); changed || got != old {
			t.Errorf("%s was added twice: %q", dir, got)
		}
	}
	added, changed := editWindowsPath(old, `C:\New`, true)
	if !changed || added != old+`;C:\New` {
		t.Errorf("add: %q", added)
	}
	if got, _ := editWindowsPath("C:\\a;", `C:\New`, true); got != `C:\a;C:\New;` {
		t.Errorf("add after a closing separator: %q", got)
	} else if back, _ := editWindowsPath(got, `C:\New`, false); back != `C:\a;` {
		t.Errorf("the closing separator was lost: %q", back)
	}
	if back, changed := editWindowsPath(added, `C:\New`, false); !changed || back != old {
		t.Errorf("remove: %q", back)
	}
}

// A PATH longer than setx allows, with %NAME% parts, survives both ways with
// its type.
func TestWindowsPathKeepsLengthAndType(t *testing.T) {
	envSandbox(t)
	long := `%USERPROFILE%\bin;` + strings.Repeat(`C:\some\folder;`, 200) + `C:\end`
	k, err := registry.OpenKey(envKeys[false].root, envKeys[false].path, registry.ALL_ACCESS)
	if err != nil {
		t.Fatal(err)
	}
	defer k.Close()
	if err := k.SetExpandStringValue("Path", long); err != nil {
		t.Fatal(err)
	}
	for _, add := range []bool{true, false} {
		if changed, _, err := envStorePath(false, `C:\New`, add); err != nil || !changed {
			t.Fatal(changed, err)
		}
	}
	got, typ, err := k.GetStringValue("Path")
	if err != nil || got != long || typ != registry.EXPAND_SZ {
		t.Errorf("PATH changed: type %d, %d characters, %v", typ, len(got), err)
	}
}

func TestWindowsValueTypes(t *testing.T) {
	envSandbox(t)
	for value, want := range map[string]uint32{"plain": registry.SZ, "100% sure": registry.SZ, `%USERPROFILE%\x`: registry.EXPAND_SZ} {
		if _, err := envStoreSet(false, "V", value); err != nil {
			t.Fatal(err)
		}
		k, err := registry.OpenKey(envKeys[false].root, envKeys[false].path, registry.ALL_ACCESS)
		if err != nil {
			t.Fatal(err)
		}
		got, typ, err := k.GetStringValue("V")
		if err != nil || got != value || typ != want {
			t.Errorf("%q: got %q type %d %v", value, got, typ, err)
		}
		_ = k.DeleteValue("V")
		k.Close()
	}
}
