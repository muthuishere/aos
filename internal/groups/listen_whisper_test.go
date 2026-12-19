package groups

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/muthuishere/aos/internal/cli"
)

// The test binary doubles as a stand-in Whisper server: started with
// AOS_FAKE_WHISPER=1 it listens on --port and answers the transcription call.
func init() {
	if os.Getenv("AOS_FAKE_WHISPER") != "1" {
		return
	}
	port := ""
	for i, a := range os.Args {
		if a == "--port" && i+1 < len(os.Args) {
			port = os.Args[i+1]
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "ok") })
	mux.HandleFunc("/v1/audio/transcriptions", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"text":" heard by the stand-in "}`)
	})
	_ = http.ListenAndServe("127.0.0.1:"+port, mux)
	os.Exit(0)
}

func whisperTestHome(t *testing.T, kv ...string) (whisperHome, func(string) string) {
	t.Helper()
	dir := t.TempDir()
	m := map[string]string{"AOS_WHISPER_DIR": dir}
	for i := 0; i+1 < len(kv); i += 2 {
		m[kv[i]] = kv[i+1]
	}
	env := func(k string) string { return m[k] }
	h, err := whisperAt(env)
	if err != nil {
		t.Fatal(err)
	}
	old := whisperSelf
	whisperSelf = func() (string, error) { return "", errors.New("no watcher in tests") }
	t.Cleanup(func() { whisperSelf = old; _ = h.stop() })
	return h, env
}

// rangeServer serves body with Range support and counts the bytes it sent.
func rangeServer(t *testing.T, body []byte, sent *int) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		from := 0
		if _, err := fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-", &from); err == nil {
			if from >= len(body) {
				w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
				return
			}
			w.Header().Set("Content-Length", fmt.Sprint(len(body)-from))
			w.WriteHeader(http.StatusPartialContent)
		} else {
			w.Header().Set("Content-Length", fmt.Sprint(len(body)))
		}
		*sent += len(body) - from
		_, _ = w.Write(body[from:])
	}))
	t.Cleanup(srv.Close)
	return srv
}

func sum256(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

func TestWhisperDownloadReportsProgressAndRenames(t *testing.T) {
	body := bytes.Repeat([]byte("model"), 200_000) // 1 MB
	sent := 0
	srv := rangeServer(t, body, &sent)
	dst := filepath.Join(t.TempDir(), "models", "m.bin")
	var pcts []int
	err := whisperDownload(context.Background(), srv.Client(), srv.URL, dst, sum256(body), "downloading model", func(p int, note string) {
		pcts = append(pcts, p)
		if note != "downloading model" {
			t.Errorf("note %q", note)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(dst)
	if !bytes.Equal(got, body) {
		t.Fatal("the file is not what was served")
	}
	if _, err := os.Stat(dst + ".part"); err == nil {
		t.Fatal("the partial file is still there")
	}
	if len(pcts) < 2 || pcts[len(pcts)-1] != 100 {
		t.Fatalf("progress %v", pcts)
	}
	for i := 1; i < len(pcts); i++ {
		if pcts[i] <= pcts[i-1] {
			t.Fatalf("progress goes back: %v", pcts)
		}
	}
}

func TestWhisperDownloadResumesAPartialFile(t *testing.T) {
	body := bytes.Repeat([]byte("0123456789"), 50_000)
	sent := 0
	srv := rangeServer(t, body, &sent)
	dst := filepath.Join(t.TempDir(), "m.bin")
	if err := os.WriteFile(dst+".part", body[:300_000], 0o644); err != nil {
		t.Fatal(err)
	}
	if err := whisperDownload(context.Background(), srv.Client(), srv.URL, dst, sum256(body), "", nil); err != nil {
		t.Fatal(err)
	}
	if sent != len(body)-300_000 {
		t.Fatalf("the server sent %d bytes, want only the missing %d", sent, len(body)-300_000)
	}
	if got, _ := os.ReadFile(dst); !bytes.Equal(got, body) {
		t.Fatal("the resumed file is wrong")
	}
}

func TestWhisperDownloadRefusesAWrongChecksum(t *testing.T) {
	body := []byte("not the model you asked for")
	sent := 0
	srv := rangeServer(t, body, &sent)
	dst := filepath.Join(t.TempDir(), "m.bin")
	err := whisperDownload(context.Background(), srv.Client(), srv.URL, dst, strings.Repeat("0", 40), "", nil)
	if err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("err = %v", err)
	}
	for _, p := range []string{dst, dst + ".part"} {
		if _, err := os.Stat(p); err == nil {
			t.Fatalf("%s must not be kept", p)
		}
	}
	if err := whisperDownload(context.Background(), srv.Client(), srv.URL+"/gone", dst, "", "", nil); err != nil {
		t.Fatal(err) // "" skips the check
	}
	srv404 := httptest.NewServer(http.NotFoundHandler())
	defer srv404.Close()
	if err := whisperDownload(context.Background(), srv404.Client(), srv404.URL, dst+"2", "", "", nil); err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("err = %v", err)
	}
}

func TestWhisperUnzipTakesTheServerAndItsLibraries(t *testing.T) {
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for _, n := range []string{"Release/whisper-server.exe", "Release/whisper.dll", "Release/ggml.dll", "Release/main.exe", "../evil.dll"} {
		w, _ := z.Create(n)
		_, _ = w.Write([]byte(n))
	}
	_ = z.Close()
	dir := t.TempDir()
	zp := filepath.Join(dir, "w.zip")
	_ = os.WriteFile(zp, buf.Bytes(), 0o644)
	bin := filepath.Join(dir, "bin")
	if err := whisperUnzip(zp, bin); err != nil {
		t.Fatal(err)
	}
	names, _ := filepath.Glob(filepath.Join(bin, "*"))
	if len(names) != 4 { // server + 3 libraries, all inside bin
		t.Fatalf("%v", names)
	}
	if _, err := os.Stat(filepath.Join(dir, "evil.dll")); err == nil {
		t.Fatal("a file escaped the bin directory")
	}
}

// run calls `aos listen whisper …` and returns stdout.
func runWhisper(t *testing.T, env func(string) string, args ...string) (string, error) {
	t.Helper()
	var out, errb bytes.Buffer
	c := &cli.Ctx{GOOS: "linux", Env: env, Stdout: &out, Stderr: &errb}
	err := runListenWhisper(c, args)
	return out.String(), err
}

func TestWhisperStatusInstallStartReuseStop(t *testing.T) {
	model := []byte("a pretend model file")
	sent := 0
	srv := rangeServer(t, model, &sent)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	h, env := whisperTestHome(t, "AOS_WHISPER_SERVER", self, "AOS_WHISPER_MODEL_URL", srv.URL+"/", "AOS_WHISPER_MODEL_SHA", "none")
	t.Setenv("AOS_FAKE_WHISPER", "1") // the child started below becomes the stand-in server

	var st whisperStatus
	out, err := runWhisper(t, env, "status", "--json")
	if err != nil || json.Unmarshal([]byte(out), &st) != nil {
		t.Fatalf("%q %v", out, err)
	}
	if st.Installed || st.Running || st.Model != "base.en" || st.SizeMB != 142 || len(st.Models) != 3 || st.URL != "" {
		t.Fatalf("before install: %+v", st)
	}
	for _, key := range []string{`"installed"`, `"running"`, `"model"`, `"size_mb"`, `"url"`, `"models"`, `"name"`} {
		if !strings.Contains(out, key) {
			t.Fatalf("status JSON lacks %s: %s", key, out)
		}
	}

	out, err = runWhisper(t, env, "install", "--model=tiny.en", "--json")
	if err != nil {
		t.Fatal(err, out)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	var first, last map[string]any
	_ = json.Unmarshal([]byte(lines[0]), &first)
	_ = json.Unmarshal([]byte(lines[len(lines)-1]), &last)
	if first["event"] != "progress" || first["note"] != "downloading model" || last["event"] != "done" {
		t.Fatalf("install events: %s", out)
	}
	if got, _ := os.ReadFile(h.modelPath("tiny.en")); !bytes.Equal(got, model) {
		t.Fatal("the model was not saved")
	}
	if !h.installed() || h.model() != "tiny.en" {
		t.Fatal("not installed after install")
	}

	url, err := h.ensure(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	s1, ok := h.running()
	if !ok || s1.url() != url || s1.Model != "tiny.en" {
		t.Fatalf("%+v %v", s1, ok)
	}
	again, err := h.ensure(context.Background())
	s2, _ := h.running()
	if err != nil || again != url || s2.PID != s1.PID {
		t.Fatalf("a running server must be reused: %s %s %v", url, again, err)
	}
	// The whole path: --engine=whisper sends a file to the managed server.
	wav := filepath.Join(t.TempDir(), "a.wav")
	_ = os.WriteFile(wav, wavBytes(make([]byte, 3200)), 0o644)
	var sout, serr bytes.Buffer
	c := &cli.Ctx{GOOS: "linux", Env: env, Stdout: &sout, Stderr: &serr, Stdin: strings.NewReader("")}
	if err := runListen(c, []string{"--engine=whisper", "--file=" + wav}); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(sout.String()) != "heard by the stand-in" {
		t.Fatalf("heard %q (%s)", sout.String(), serr.String())
	}

	out, _ = runWhisper(t, env, "status", "--json")
	_ = json.Unmarshal([]byte(out), &st)
	if !st.Running || st.URL != url {
		t.Fatalf("running status: %s", out)
	}
	if _, err := runWhisper(t, env, "stop"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for whisperAnswers(s1.Port, 200*time.Millisecond) && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if _, ok := h.running(); ok {
		t.Fatal("still running after stop")
	}
	if _, err := runWhisper(t, env, "remove", "--json"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(h.dir); err == nil {
		t.Fatal("remove left the directory")
	}
}

func TestWhisperWatcherStopsAnIdleServer(t *testing.T) {
	self, _ := os.Executable()
	h, _ := whisperTestHome(t, "AOS_WHISPER_SERVER", self)
	t.Setenv("AOS_FAKE_WHISPER", "1")
	_ = os.MkdirAll(filepath.Dir(h.modelPath("base.en")), 0o755)
	_ = os.WriteFile(h.modelPath("base.en"), []byte("m"), 0o644)
	if _, err := h.ensure(context.Background()); err != nil {
		t.Fatal(err)
	}
	s, _ := h.running()
	done := make(chan struct{})
	go func() { h.watch(150*time.Millisecond, 30*time.Millisecond); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the watcher never stopped the idle server")
	}
	deadline := time.Now().Add(3 * time.Second)
	for whisperAnswers(s.Port, 200*time.Millisecond) && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if whisperAnswers(s.Port, 200*time.Millisecond) {
		t.Fatal("the idle server still answers")
	}
}

func TestWhisperInstallErrorsAreOneJSONLine(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	self, _ := os.Executable()
	_, env := whisperTestHome(t, "AOS_WHISPER_SERVER", self, "AOS_WHISPER_MODEL_URL", srv.URL)
	out, err := runWhisper(t, env, "install", "--json")
	var ee *cli.ExitError
	if !errors.As(err, &ee) || ee.Code == 0 {
		t.Fatalf("err = %v", err)
	}
	var ev map[string]any
	if json.Unmarshal([]byte(strings.TrimSpace(out)), &ev) != nil || ev["event"] != "error" || !strings.Contains(fmt.Sprint(ev["text"]), "404") {
		t.Fatalf("out = %q", out)
	}
	if _, err := runWhisper(t, env, "install", "--model=huge"); err == nil || !strings.Contains(err.Error(), "unknown model") {
		t.Fatalf("err = %v", err)
	}
	if _, err := runWhisper(t, env, "dance"); err == nil {
		t.Fatal("an unknown action must fail")
	}
	// Not installed: starting says what to run, with exit code 2.
	_, env = whisperTestHome(t, "AOS_WHISPER_SERVER", filepath.Join(t.TempDir(), "missing"))
	_, err = runWhisper(t, env, "start")
	if !errors.As(err, &ee) || ee.Code != 2 || ee.Message != whisperNoEngine {
		t.Fatalf("err = %v", err)
	}
}
