package browserext

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"

	"github.com/muthuishere/aos/internal/appbridge"
)

// Browser is a Chromium-family browser on this machine.
type Browser struct {
	Key      string    `json:"browser"` // chrome, edge, brave...
	Name     string    `json:"name"`
	Exe      string    `json:"exe"`
	DataDir  string    `json:"data_dir"`
	Custom   bool      `json:"-"` // DataDir is not the browser's own
	Profiles []Profile `json:"profiles"`
}

// Profile is one person in a browser: its folder and the name the browser
// shows.
type Profile struct {
	Dir  string `json:"profile"`
	Name string `json:"name"`
}

type location struct {
	key, name string
	exes      []string
	dataDir   string
}

// locations are the browsers aos knows, with the usual places of the program
// and its profiles.
func locations(goos string, env func(string) string) []location {
	home := env("HOME")
	switch goos {
	case "darwin":
		mac := func(key, name, app, data string) location {
			bin := filepath.Join(app+".app", "Contents", "MacOS", app)
			return location{key, name,
				[]string{filepath.Join("/Applications", bin), filepath.Join(home, "Applications", bin)},
				filepath.Join(home, "Library", "Application Support", data)}
		}
		return []location{
			mac("chrome", "Google Chrome", "Google Chrome", "Google/Chrome"),
			mac("chrome-canary", "Google Chrome Canary", "Google Chrome Canary", "Google/Chrome Canary"),
			mac("edge", "Microsoft Edge", "Microsoft Edge", "Microsoft Edge"),
			mac("brave", "Brave", "Brave Browser", "BraveSoftware/Brave-Browser"),
			mac("vivaldi", "Vivaldi", "Vivaldi", "Vivaldi"),
			mac("chromium", "Chromium", "Chromium", "Chromium"),
		}
	case "windows":
		win := func(key, name, program, exe, data string) location {
			var exes []string
			for _, root := range []string{env("ProgramFiles"), env("ProgramFiles(x86)"), env("LOCALAPPDATA")} {
				if root != "" {
					exes = append(exes, filepath.Join(root, filepath.FromSlash(program), "Application", exe))
				}
			}
			return location{key, name, exes, filepath.Join(env("LOCALAPPDATA"), filepath.FromSlash(data), "User Data")}
		}
		return []location{
			win("chrome", "Google Chrome", "Google/Chrome", "chrome.exe", "Google/Chrome"),
			win("chrome-canary", "Google Chrome Canary", "Google/Chrome SxS", "chrome.exe", "Google/Chrome SxS"),
			win("edge", "Microsoft Edge", "Microsoft/Edge", "msedge.exe", "Microsoft/Edge"),
			win("brave", "Brave", "BraveSoftware/Brave-Browser", "brave.exe", "BraveSoftware/Brave-Browser"),
			win("vivaldi", "Vivaldi", "Vivaldi", "vivaldi.exe", "Vivaldi"),
			win("chromium", "Chromium", "Chromium", "chrome.exe", "Chromium"),
		}
	default:
		config := env("XDG_CONFIG_HOME")
		if config == "" {
			config = filepath.Join(home, ".config")
		}
		lin := func(key, name, data string, names ...string) location {
			var exes []string
			for _, n := range names {
				for _, dir := range []string{"/usr/bin", "/usr/local/bin", "/snap/bin"} {
					exes = append(exes, filepath.Join(dir, n))
				}
			}
			return location{key, name, exes, filepath.Join(config, data)}
		}
		return []location{
			lin("chrome", "Google Chrome", "google-chrome", "google-chrome-stable", "google-chrome"),
			lin("edge", "Microsoft Edge", "microsoft-edge", "microsoft-edge-stable", "microsoft-edge"),
			lin("brave", "Brave", "BraveSoftware/Brave-Browser", "brave-browser", "brave"),
			lin("vivaldi", "Vivaldi", "vivaldi", "vivaldi-stable", "vivaldi"),
			lin("chromium", "Chromium", "chromium", "chromium", "chromium-browser"),
		}
	}
}

// Detect lists the installed browsers with their profiles. It only reads the
// browser's list of profile names, never anything inside a profile.
func Detect(goos string, env func(string) string) []Browser {
	out := []Browser{}
	for _, l := range locations(goos, env) {
		for _, exe := range l.exes {
			if info, err := os.Stat(exe); err != nil || info.IsDir() {
				continue
			}
			out = append(out, Browser{Key: l.key, Name: l.name, Exe: exe, DataDir: l.dataDir, Profiles: readProfiles(l.dataDir)})
			break
		}
	}
	return out
}

// Custom is a browser, or a data folder, that is not in the list.
func Custom(key, exe, dataDir string) (Browser, error) {
	if info, err := os.Stat(exe); err != nil || info.IsDir() {
		return Browser{}, fmt.Errorf("%s is not a browser program", exe)
	}
	abs, err := filepath.Abs(dataDir)
	if err != nil {
		return Browser{}, err
	}
	return Browser{Key: key, Name: key, Exe: exe, DataDir: abs, Custom: true, Profiles: readProfiles(abs)}, nil
}

// readProfiles reads the names from "Local State". A browser that was never
// started has only the profile it will create.
func readProfiles(dataDir string) []Profile {
	var state struct {
		Profile struct {
			Cache map[string]struct {
				Name string `json:"name"`
			} `json:"info_cache"`
		} `json:"profile"`
	}
	data, err := os.ReadFile(filepath.Join(dataDir, "Local State"))
	if err == nil {
		_ = json.Unmarshal(data, &state)
	}
	list := []Profile{}
	for dir, p := range state.Profile.Cache {
		list = append(list, Profile{Dir: dir, Name: p.Name})
	}
	if len(list) == 0 {
		list = append(list, Profile{Dir: "Default"})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Dir < list[j].Dir })
	return list
}

// Running reports whether the browser of an instance is running, by the lock
// that a Chromium browser holds on its data folder. It is true when aos does
// not know the folder.
func Running(goos string, env func(string) string, i appbridge.Instance) bool {
	dir := i.Labels["data_dir"]
	if dir == "" {
		for _, l := range locations(goos, env) {
			if l.key == i.Labels["browser"] {
				dir = l.dataDir
			}
		}
	}
	if dir == "" {
		return true
	}
	if goos == "windows" { // removed when the browser ends, however it ends
		_, err := os.Lstat(filepath.Join(dir, "lockfile"))
		return err == nil
	}
	owner, err := os.Readlink(filepath.Join(dir, "SingletonLock")) // host-pid
	if err != nil {
		return false
	}
	pid, err := strconv.Atoi(owner[strings.LastIndex(owner, "-")+1:])
	if err != nil {
		return true
	}
	p, err := os.FindProcess(pid)
	return err == nil && !errors.Is(p.Signal(syscall.Signal(0)), os.ErrProcessDone) // left over from a crash
}

// Labels are how an instance of this browser and profile is found again, and
// started again.
func (b Browser) Labels(p Profile) map[string]string {
	labels := map[string]string{"browser": b.Key, "profile": p.Dir, "profile_name": p.Name, "exe": b.Exe}
	if b.Custom {
		labels["data_dir"] = b.DataDir
	}
	return labels
}

// launchArgs is the command that opens url in the profile an instance's
// labels name.
//
// Opening an app on macOS brings it to the front unless it is told not to;
// front is for the setup, where the person has to look at it.
func launchArgs(goos string, labels map[string]string, url string, front bool) (string, []string) {
	var args []string
	if dir := labels["data_dir"]; dir != "" {
		args = append(args, "--user-data-dir="+dir)
	}
	args = append(args, "--profile-directory="+labels["profile"])
	if url != "" {
		args = append(args, url)
	}
	exe := labels["exe"]
	// Through `open`, so the browser is its own app and not a child of the
	// terminal. -n hands over to the running browser if there is one.
	if app, _, ok := strings.Cut(exe, ".app/Contents/MacOS/"); goos == "darwin" && ok {
		how := []string{"-n", "-a", app + ".app", "--args"}
		if !front {
			how = append([]string{"-g"}, how...)
		}
		return "open", append(how, args...)
	}
	return exe, args
}

// Launch opens url in the browser and profile that labels name, starting the
// browser when it is not running.
func Launch(goos string, labels map[string]string, url string, front bool) error {
	if labels["exe"] == "" || labels["profile"] == "" {
		return fmt.Errorf("aos does not know which program and profile this is; run `aos browser-ext install` for it")
	}
	name, args := launchArgs(goos, labels, url, front)
	cmd := exec.Command(name, args...)
	appbridge.Detach(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}
