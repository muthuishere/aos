package groups

import (
	"errors"
	"os"
	"regexp"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// The Windows store is the registry, the same two places the system's own
// "Environment Variables" window edits.

type envRegKey struct {
	root registry.Key
	path string
}

// envKeys is indexed by scope; tests point it at keys of their own.
var envKeys = map[bool]envRegKey{
	false: {registry.CURRENT_USER, "Environment"},
	true:  {registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Control\Session Manager\Environment`},
}

func envOpen(global bool, access uint32) (registry.Key, error) {
	at := envKeys[global]
	k, err := registry.OpenKey(at.root, at.path, access)
	if global && errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return k, envNeedsAdmin("run the same command in a terminal opened with \"Run as administrator\"")
	}
	return k, err
}

func envStoreLoad(global bool) ([]envVar, error) {
	k, err := envOpen(global, registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer k.Close()
	names, err := k.ReadValueNames(-1)
	if err != nil {
		return nil, err
	}
	var vars []envVar
	for _, name := range names {
		// Anything but text is not an environment variable.
		if value, _, err := k.GetStringValue(name); err == nil && name != "" {
			vars = append(vars, envVar{name, value})
		}
	}
	return vars, nil
}

// envExpands finds a %NAME% that Windows should fill in.
var envExpands = regexp.MustCompile(`%[^%=]+%`)

// envPut stores text. A value that already expands %NAME% parts keeps doing
// so; a new one does when it has such a part.
func envPut(k registry.Key, name, value string, oldType uint32) error {
	if oldType == registry.EXPAND_SZ || envExpands.MatchString(value) {
		return k.SetExpandStringValue(name, value)
	}
	return k.SetStringValue(name, value)
}

func envStoreSet(global bool, name, value string) ([]string, error) {
	k, err := envOpen(global, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return nil, err
	}
	defer k.Close()
	_, oldType, err := k.GetStringValue(name)
	if err != nil {
		oldType = 0
	}
	if err := envPut(k, name, value, oldType); err != nil {
		return nil, err
	}
	envBroadcast()
	return nil, nil
}

func envStoreUnset(global bool, name string) (bool, []string, error) {
	k, err := envOpen(global, registry.SET_VALUE)
	if err != nil {
		return false, nil, err
	}
	defer k.Close()
	err = k.DeleteValue(name)
	if errors.Is(err, registry.ErrNotExist) {
		return false, nil, nil
	}
	if err != nil {
		return false, nil, err
	}
	envBroadcast()
	return true, nil, nil
}

func envStorePath(global bool, dir string, add bool) (bool, []string, error) {
	k, err := envOpen(global, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return false, nil, err
	}
	defer k.Close()
	old, oldType, err := k.GetStringValue("Path")
	if errors.Is(err, registry.ErrNotExist) {
		old, oldType, err = "", registry.EXPAND_SZ, nil
	}
	if err != nil {
		return false, nil, err // never write over a PATH that could not be read
	}
	next, changed := editWindowsPath(old, dir, add)
	if !changed {
		return false, nil, nil
	}
	if next == "" {
		err = k.DeleteValue("Path")
	} else {
		err = envPut(k, "Path", next, oldType)
	}
	if err != nil {
		return false, nil, err
	}
	envBroadcast()
	return true, nil, nil
}

func envExpand(dir string) string {
	if full, err := registry.ExpandString(dir); err == nil {
		return full
	}
	return dir
}

// editWindowsPath adds or removes one folder and leaves every other entry
// exactly as it was. Case, a closing backslash and %NAME% parts do not make
// two folders different.
func editWindowsPath(path, dir string, add bool) (string, bool) {
	same := func(s string) string {
		s = envExpand(strings.Trim(strings.TrimSpace(s), `"`))
		return strings.ToLower(strings.TrimRight(s, `\/`))
	}
	var kept []string
	found := false
	for _, entry := range strings.Split(path, ";") {
		if entry != "" && same(entry) == same(dir) {
			found = true
			continue
		}
		kept = append(kept, entry)
	}
	if !add {
		return strings.Join(kept, ";"), found
	}
	if found {
		return path, false
	}
	if path == "" {
		return dir, true
	}
	if strings.HasSuffix(path, ";") {
		return path + dir + ";", true // so that removing it gives back the same text
	}
	return path + ";" + dir, true
}

// envBroadcast tells Explorer and other running programs to read the
// environment again, so what they start next has it.
func envBroadcast() {
	if os.Getenv("AOS_TEST_NO_BROADCAST") != "" {
		return
	}
	param, _ := windows.UTF16PtrFromString("Environment")
	var result uintptr
	procSendMessageTimeout.Call(hwndBroadcast, wmSettingChange, 0, uintptr(unsafe.Pointer(param)),
		smtoAbortIfHung, 2000, uintptr(unsafe.Pointer(&result)))
}
