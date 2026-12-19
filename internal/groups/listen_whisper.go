package groups

import (
	"archive/zip"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/muthuishere/aos/internal/cli"
)

// Managed Whisper: `aos listen whisper install` fetches whisper.cpp's server
// and one model into the user cache directory, and `aos listen
// --engine=whisper` starts it on demand on a free 127.0.0.1 port. The server
// keeps the model loaded between utterances and is stopped after it has been
// idle for whisperIdle by a small watcher process (`aos listen whisper watch`).
//
// Where the server comes from, pinned to whisper.cpp v1.8.2:
//   - Windows x64: the official release zip (SHA-256 checked).
//   - macOS, Linux: the project ships no server binary. A `whisper-server`
//     already on PATH is used (Homebrew: `brew install whisper-cpp`);
//     otherwise it is built from the pinned tag when git, cmake and a C++
//     compiler are there.
//
// The server is started with --inference-path /v1/audio/transcriptions, so it
// answers the same call as any other speech server and needs no adapter.

const (
	whisperVersion  = "v1.8.2"
	whisperCommit   = "4979e04f5dcaccb36057e059bbaed8a2f5288315" // tag v1.8.2
	whisperRepo     = "https://github.com/ggml-org/whisper.cpp"
	whisperWinZip   = whisperRepo + "/releases/download/" + whisperVersion + "/whisper-bin-x64.zip"
	whisperWinSHA   = "b1514ebc099765e39fa37eb780b92a140a94c86bb0b3b3d98226b38825979732"
	whisperModelURL = "https://huggingface.co/ggerganov/whisper.cpp/resolve/main" // AOS_WHISPER_MODEL_URL changes it
	whisperDefault  = "base.en"
	whisperIdle     = 10 * time.Minute
	whisperNoEngine = `no speech engine: run "aos listen whisper install" (about 150 MB)`
)

type whisperModel struct {
	Name   string `json:"name"`
	SizeMB int    `json:"size_mb"`
	sha1   string // from whisper.cpp models/README.md at the pinned tag
}

var whisperModels = []whisperModel{
	{"tiny.en", 75, "c78c86eb1a8faa21b369bcd33207cc90d64ae9df"},
	{"base.en", 142, "137c40403d78fd54d454da0f9bd998f78703390c"},
	{"small", 466, "55356645c2b361a969dfd0ef2c5a50d530afd8d5"},
}

func whisperModelByName(name string) (whisperModel, bool) {
	for _, m := range whisperModels {
		if m.Name == name {
			return m, true
		}
	}
	return whisperModel{}, false
}

// whisperHome is everything managed Whisper keeps, in one directory.
type whisperHome struct {
	dir string
	env func(string) string
}

func whisperAt(env func(string) string) (whisperHome, error) {
	if env == nil {
		env = func(string) string { return "" }
	}
	if d := env("AOS_WHISPER_DIR"); d != "" {
		return whisperHome{d, env}, nil
	}
	base, err := os.UserCacheDir()
	if err != nil {
		return whisperHome{}, err
	}
	return whisperHome{filepath.Join(base, "aos", "whisper"), env}, nil
}

func (h whisperHome) modelPath(name string) string {
	return filepath.Join(h.dir, "models", "ggml-"+name+".bin")
}
func (h whisperHome) statePath() string { return filepath.Join(h.dir, "server.json") }
func (h whisperHome) usedPath() string  { return filepath.Join(h.dir, "last-used") }

func exeName(s string) string {
	if runtime.GOOS == "windows" {
		return s + ".exe"
	}
	return s
}

// serverBin is the server to run: AOS_WHISPER_SERVER, the managed one, or one on PATH.
func (h whisperHome) serverBin() string {
	if p := h.env("AOS_WHISPER_SERVER"); p != "" {
		return p
	}
	own := filepath.Join(h.dir, "bin", exeName("whisper-server"))
	if st, err := os.Stat(own); err == nil && !st.IsDir() {
		return own
	}
	if p, err := exec.LookPath("whisper-server"); err == nil {
		return p
	}
	return ""
}

// model is the installed model to load: the chosen one, else the first installed.
func (h whisperHome) model() string {
	if b, err := os.ReadFile(filepath.Join(h.dir, "model")); err == nil {
		if name := strings.TrimSpace(string(b)); name != "" {
			if _, err := os.Stat(h.modelPath(name)); err == nil {
				return name
			}
		}
	}
	for _, m := range whisperModels {
		if _, err := os.Stat(h.modelPath(m.Name)); err == nil {
			return m.Name
		}
	}
	return ""
}

func (h whisperHome) installed() bool { return h.serverBin() != "" && h.model() != "" }

type whisperState struct {
	PID   int    `json:"pid"`
	Port  int    `json:"port"`
	Model string `json:"model"`
}

func (s whisperState) url() string { return fmt.Sprintf("http://127.0.0.1:%d/v1", s.Port) }

// running returns the live server, if there is one that answers.
func (h whisperHome) running() (whisperState, bool) {
	var s whisperState
	b, err := os.ReadFile(h.statePath())
	if err != nil || json.Unmarshal(b, &s) != nil || s.Port == 0 {
		return s, false
	}
	if !videoProcAlive(s.PID) || !whisperAnswers(s.Port, 500*time.Millisecond) {
		return s, false
	}
	return s, true
}

func whisperAnswers(port int, wait time.Duration) bool {
	hc := &http.Client{Timeout: wait}
	resp, err := hc.Get(fmt.Sprintf("http://127.0.0.1:%d/", port))
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode < 500 // 503 while the model loads
}

func (h whisperHome) touch() {
	_ = os.WriteFile(h.usedPath(), []byte(time.Now().UTC().Format(time.RFC3339)), 0o644)
}

// whisperSelf is the program started as the idle watcher; tests turn it off.
var whisperSelf = os.Executable

// ensure returns a running server's URL, starting one when needed.
func (h whisperHome) ensure(ctx context.Context) (string, error) {
	if s, ok := h.running(); ok {
		h.touch()
		return s.url(), nil
	}
	bin, model := h.serverBin(), h.model()
	if bin == "" || model == "" {
		return "", &cli.ExitError{Code: 2, Message: whisperNoEngine}
	}
	_ = h.stop() // a stale one that no longer answers
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	if err := os.MkdirAll(h.dir, 0o755); err != nil {
		return "", err
	}
	logf, err := os.Create(filepath.Join(h.dir, "server.log"))
	if err != nil {
		return "", err
	}
	defer logf.Close()
	cmd := exec.Command(bin, "-m", h.modelPath(model), "--host", "127.0.0.1", "--port", fmt.Sprint(port),
		"--inference-path", "/v1/audio/transcriptions")
	cmd.Dir = h.dir
	cmd.Stdout, cmd.Stderr = logf, logf
	detach(cmd) // it outlives this call: the model stays loaded for the next one
	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("whisper server: %w", err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	s := whisperState{PID: cmd.Process.Pid, Port: port, Model: model}
	b, _ := json.Marshal(s)
	if err := os.WriteFile(h.statePath(), b, 0o644); err != nil {
		_ = cmd.Process.Kill()
		return "", err
	}
	deadline := time.Now().Add(90 * time.Second) // loading a large model from a slow disk
	for !whisperAnswers(port, time.Second) {
		select {
		case <-exited:
			_ = os.Remove(h.statePath())
			return "", fmt.Errorf("the Whisper server stopped while starting; see %s", logf.Name())
		case <-ctx.Done():
			_ = h.stop()
			return "", ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			_ = h.stop()
			return "", fmt.Errorf("the Whisper server did not answer in 90s; see %s", logf.Name())
		}
	}
	h.touch()
	if self, err := whisperSelf(); err == nil {
		w := exec.Command(self, "listen", "whisper", "watch")
		w.Env = append(os.Environ(), "AOS_NO_SKILL_AUTOINSTALL=1", "AOS_WHISPER_DIR="+h.dir)
		detach(w)
		if w.Start() == nil {
			_ = w.Process.Release()
		}
	}
	return s.url(), nil
}

// stop ends the server this directory started. Only that process: the pid comes from our own file.
func (h whisperHome) stop() error {
	var s whisperState
	b, err := os.ReadFile(h.statePath())
	if err != nil {
		return nil
	}
	_ = os.Remove(h.statePath())
	if json.Unmarshal(b, &s) != nil || s.PID <= 0 || !videoProcAlive(s.PID) {
		return nil
	}
	p, err := os.FindProcess(s.PID)
	if err != nil {
		return nil
	}
	return p.Kill()
}

// watch stops the server once it has not been used for idle. It ends when the
// server it watches is gone or replaced.
func (h whisperHome) watch(idle, every time.Duration) {
	var first whisperState
	if b, err := os.ReadFile(h.statePath()); err != nil || json.Unmarshal(b, &first) != nil {
		return
	}
	for {
		time.Sleep(every)
		var s whisperState
		b, err := os.ReadFile(h.statePath())
		if err != nil || json.Unmarshal(b, &s) != nil || s.PID != first.PID || !videoProcAlive(s.PID) {
			return
		}
		st, err := os.Stat(h.usedPath())
		if err != nil || time.Since(st.ModTime()) >= idle {
			_ = h.stop()
			return
		}
	}
}

// ---- install ----

type whisperProgress func(pct int, note string)

// download fetches url to dst through dst+".part", resuming a partial file,
// and checks the SHA (SHA-1 for 40 hex characters, SHA-256 for 64; "" skips).
func whisperDownload(ctx context.Context, hc *http.Client, url, dst, sum, note string, progress whisperProgress) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	part := dst + ".part"
	var have int64
	if st, err := os.Stat(part); err == nil {
		have = st.Size()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	if have > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", have))
	}
	resp, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("download %s: %w", url, err)
	}
	defer resp.Body.Close()
	flags := os.O_CREATE | os.O_WRONLY
	switch {
	case resp.StatusCode == http.StatusPartialContent:
		flags |= os.O_APPEND
	case resp.StatusCode == http.StatusRequestedRangeNotSatisfiable:
		have = 0 // the partial file is not a prefix of this one: start over
		_ = os.Remove(part)
		return whisperDownload(ctx, hc, url, dst, sum, note, progress)
	case resp.StatusCode == http.StatusOK:
		have = 0 // the server sent the whole file again
		flags |= os.O_TRUNC
	default:
		return fmt.Errorf("download %s: %s", url, resp.Status)
	}
	f, err := os.OpenFile(part, flags, 0o644)
	if err != nil {
		return err
	}
	total := have + resp.ContentLength
	if resp.ContentLength < 0 {
		total = 0
	}
	got, last := have, -1
	buf := make([]byte, 256<<10)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, err := f.Write(buf[:n]); err != nil {
				f.Close()
				return err
			}
			got += int64(n)
			if total > 0 && progress != nil {
				if pct := int(got * 100 / total); pct != last {
					last = pct
					progress(pct, note)
				}
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			f.Close()
			return fmt.Errorf("download %s stopped at %d MB (run it again to continue): %w", url, got>>20, rerr)
		}
	}
	if err := f.Close(); err != nil {
		return err
	}
	if total > 0 && got != total {
		return fmt.Errorf("download %s is incomplete (run it again to continue)", url)
	}
	if sum != "" {
		if got, err := fileSum(part, sum); err != nil {
			return err
		} else if got != sum {
			_ = os.Remove(part)
			return fmt.Errorf("download %s: checksum is %s, expected %s; the file was removed", url, got, sum)
		}
	}
	return os.Rename(part, dst)
}

func fileSum(path, like string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	var hh hash.Hash = sha256.New()
	if len(like) == 40 {
		hh = sha1.New()
	}
	if _, err := io.Copy(hh, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(hh.Sum(nil)), nil
}

// whisperUnzip copies the server and the libraries beside it out of the release zip.
func whisperUnzip(zipPath, binDir string) error {
	z, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer z.Close()
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		return err
	}
	found := false
	for _, f := range z.File {
		name := strings.ToLower(filepath.Base(strings.ReplaceAll(f.Name, `\`, "/")))
		if name != "whisper-server.exe" && !strings.HasSuffix(name, ".dll") {
			continue
		}
		in, err := f.Open()
		if err != nil {
			return err
		}
		out, err := os.OpenFile(filepath.Join(binDir, name), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
		if err != nil {
			in.Close()
			return err
		}
		_, err = io.Copy(out, io.LimitReader(in, 64<<20))
		in.Close()
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return err
		}
		found = found || name == "whisper-server.exe"
	}
	if !found {
		return errors.New("the Whisper download holds no whisper-server.exe")
	}
	return nil
}

// whisperBuild builds the server from the pinned tag. About a minute on a laptop.
func whisperBuild(ctx context.Context, h whisperHome, progress whisperProgress) error {
	for _, tool := range []string{"git", "cmake"} {
		if _, err := exec.LookPath(tool); err != nil {
			return errors.New(whisperNoBinaryHint())
		}
	}
	src, build := filepath.Join(h.dir, "src"), filepath.Join(h.dir, "build")
	_ = os.RemoveAll(src)
	_ = os.RemoveAll(build)
	defer os.RemoveAll(src)
	defer os.RemoveAll(build)
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	run := func(note string, pct int, name string, args ...string) error {
		progress(pct, note)
		cmd := exec.CommandContext(ctx, name, args...)
		hideChild(cmd)
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("%s failed: %s", note, lastLine(string(out)))
		}
		return nil
	}
	if err := run("fetching the Whisper source", 1, "git", "clone", "-q", "--depth", "1", "--branch", whisperVersion, whisperRepo, src); err != nil {
		return err
	}
	head, err := exec.CommandContext(ctx, "git", "-C", src, "rev-parse", "HEAD").Output()
	if err != nil || strings.TrimSpace(string(head)) != whisperCommit {
		return fmt.Errorf("the Whisper source is not the pinned commit %s", whisperCommit[:12])
	}
	if err := run("preparing the build", 3, "cmake", "-S", src, "-B", build, "-DCMAKE_BUILD_TYPE=Release",
		"-DBUILD_SHARED_LIBS=OFF", "-DWHISPER_BUILD_TESTS=OFF", "-DWHISPER_BUILD_EXAMPLES=ON", "-DWHISPER_SDL2=OFF"); err != nil {
		return fmt.Errorf("%w (%s)", err, whisperNoBinaryHint())
	}
	if err := run("building the Whisper server (about a minute)", 5, "cmake", "--build", build, "--target", "whisper-server",
		"-j", fmt.Sprint(runtime.NumCPU())); err != nil {
		return err
	}
	bin := filepath.Join(h.dir, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		return err
	}
	b, err := os.ReadFile(filepath.Join(build, "bin", exeName("whisper-server")))
	if err != nil {
		return err
	}
	tmp := filepath.Join(bin, "whisper-server.part")
	if err := os.WriteFile(tmp, b, 0o755); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(bin, exeName("whisper-server")))
}

func whisperNoBinaryHint() string {
	switch runtime.GOOS {
	case "darwin":
		return "no Whisper server for this Mac: run `brew install whisper-cpp`, then `aos listen whisper install` again"
	case "windows":
		return "the Whisper download is for 64-bit Intel/AMD Windows only; on this PC use a speech server with --base-url"
	}
	return "no Whisper server for Linux to download: install git, cmake and g++, then run `aos listen whisper install` again (it builds it, about a minute)"
}

// install puts the server and one model in place. Each step is skipped when already done.
func (h whisperHome) install(ctx context.Context, hc *http.Client, model string, progress whisperProgress) error {
	m, ok := whisperModelByName(model)
	if !ok {
		return fmt.Errorf("unknown model %q; choose tiny.en, base.en or small", model)
	}
	if h.serverBin() == "" {
		switch {
		case runtime.GOOS == "windows" && runtime.GOARCH == "amd64":
			zipPath := filepath.Join(h.dir, "whisper-bin-x64.zip")
			url := whisperWinZip
			if v := h.env("AOS_WHISPER_BIN_URL"); v != "" {
				url = v
			}
			if err := whisperDownload(ctx, hc, url, zipPath, whisperWinSHA, "downloading the Whisper server", func(p int, n string) { progress(p/20, n) }); err != nil {
				return err
			}
			if err := whisperUnzip(zipPath, filepath.Join(h.dir, "bin")); err != nil {
				return err
			}
			_ = os.Remove(zipPath)
		case runtime.GOOS == "windows":
			return errors.New(whisperNoBinaryHint())
		default:
			if err := whisperBuild(ctx, h, progress); err != nil {
				return err
			}
		}
	}
	if _, err := os.Stat(h.modelPath(m.Name)); err != nil {
		base := whisperModelURL
		sum := m.sha1
		if v := strings.TrimRight(h.env("AOS_WHISPER_MODEL_URL"), "/"); v != "" {
			base = v
			if h.env("AOS_WHISPER_MODEL_SHA") != "" { // a mirror with its own files says what to expect
				sum = h.env("AOS_WHISPER_MODEL_SHA")
			}
			if sum == "none" {
				sum = ""
			}
		}
		url := base + "/ggml-" + m.Name + ".bin"
		if err := whisperDownload(ctx, hc, url, h.modelPath(m.Name), sum, "downloading model", func(p int, n string) { progress(5+p*95/100, n) }); err != nil {
			return err
		}
	}
	if err := os.WriteFile(filepath.Join(h.dir, "model"), []byte(m.Name+"\n"), 0o644); err != nil {
		return err
	}
	if s, ok := h.running(); ok && s.Model != m.Name {
		_ = h.stop() // the next call loads the newly chosen model
	}
	return nil
}

// ---- commands ----

func init() {
	register(func(r *cli.Registry) {
		r.Add(&cli.Command{
			Group: "listen", Name: "whisper",
			Summary: "Speech recognition that aos downloads and runs itself (Whisper, on this machine)",
			Args:    "status|install|start|stop|remove [--model=tiny.en|base.en|small] [--json]",
			Examples: []string{
				"aos listen whisper install                 # downloads Whisper and the base.en model (about 150 MB), once",
				"aos listen whisper install --model=small   # a larger, more accurate model that also hears other languages (466 MB)",
				"aos listen whisper status --json           # {\"installed\":…,\"running\":…,\"model\":…,\"size_mb\":…,\"url\":…,\"models\":[…]}",
				"aos listen --engine=whisper --until=silence # starts it when needed; it stops itself after 10 idle minutes",
				"aos listen whisper stop                    # stop it now",
				"aos listen whisper remove                  # stop it and delete what was downloaded",
				"# install --json prints one line per step: {\"event\":\"progress\",\"pct\":37,\"note\":\"downloading model\"} … {\"event\":\"done\"}",
			},
			Run: runListenWhisper,
		})
	})
}

type whisperStatus struct {
	Installed bool           `json:"installed"`
	Running   bool           `json:"running"`
	Model     string         `json:"model"`
	SizeMB    int            `json:"size_mb"`
	URL       string         `json:"url"`
	Models    []whisperModel `json:"models"`
}

func (h whisperHome) status() whisperStatus {
	st := whisperStatus{Installed: h.installed(), Model: h.model(), Models: whisperModels}
	if st.Model == "" {
		st.Model = whisperDefault
	}
	if m, ok := whisperModelByName(st.Model); ok {
		st.SizeMB = m.SizeMB
	}
	if s, ok := h.running(); ok {
		st.Running, st.URL, st.Model = true, s.url(), s.Model
	}
	return st
}

func runListenWhisper(c *cli.Ctx, args []string) error {
	set, err := parseArgs(args, "model")
	if err != nil {
		return err
	}
	if err := set.Reject("model", "json"); err != nil {
		return err
	}
	if len(set.Rest) != 1 {
		return errors.New("usage: aos listen whisper status|install|start|stop|remove")
	}
	h, err := whisperAt(c.Env)
	if err != nil {
		return err
	}
	asJSON := set.Has("json")
	out := json.NewEncoder(c.Stdout)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	switch set.Rest[0] {
	case "status":
		st := h.status()
		if asJSON {
			return out.Encode(st)
		}
		switch {
		case !st.Installed:
			c.Println("not installed; run `aos listen whisper install` (about 150 MB)")
		case st.Running:
			c.Println("installed, running at " + st.URL + " with model " + st.Model)
		default:
			c.Println("installed, not running (it starts when `aos listen --engine=whisper` needs it); model " + st.Model)
		}
		return nil
	case "install":
		last := ""
		progress := func(pct int, note string) {
			line := fmt.Sprintf("%d %s", pct, note)
			if line == last {
				return
			}
			last = line
			if asJSON {
				_ = out.Encode(map[string]any{"event": "progress", "pct": pct, "note": note})
			} else {
				fmt.Fprintf(c.Stderr, "\r%-60s", fmt.Sprintf("%s… %d%%", note, pct))
			}
		}
		err := h.install(ctx, &http.Client{}, set.String("model", whisperDefault), progress)
		if !asJSON {
			fmt.Fprintln(c.Stderr)
		}
		if err != nil {
			if asJSON {
				_ = out.Encode(map[string]any{"event": "error", "text": err.Error()})
				return &cli.ExitError{Code: 1}
			}
			return err
		}
		if asJSON {
			return out.Encode(map[string]any{"event": "done"})
		}
		c.Println("Whisper is installed. `aos listen --engine=whisper` uses it.")
		return nil
	case "start":
		url, err := h.ensure(ctx)
		if err != nil {
			return err
		}
		c.Println(url)
		return nil
	case "stop":
		return h.stop()
	case "remove":
		_ = h.stop()
		if err := os.RemoveAll(h.dir); err != nil {
			return err
		}
		if asJSON {
			return out.Encode(map[string]any{"removed": true})
		}
		return nil
	case "watch": // the idle watcher `ensure` starts; not for people
		h.watch(whisperIdle, 20*time.Second)
		return nil
	}
	return fmt.Errorf("unknown `listen whisper` action %q; use status, install, start, stop or remove", set.Rest[0])
}
