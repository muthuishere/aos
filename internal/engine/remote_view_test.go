package engine

import (
	"bytes"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
)

// fakeView is a RemoteView that records what reaches it.
type fakeView struct {
	mu     sync.Mutex
	paused bool
	inputs []RemoteInput
}

func (v *fakeView) Capture(out string) (int, int, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.paused {
		return 0, 0, ErrRemotePaused
	}
	f, err := os.Create(out)
	if err != nil {
		return 0, 0, err
	}
	defer f.Close()
	return 4, 3, png.Encode(f, image.NewRGBA(image.Rect(0, 0, 4, 3)))
}

func (v *fakeView) Input(a RemoteInput) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.paused {
		return ErrRemotePaused
	}
	v.inputs = append(v.inputs, a)
	return nil
}

func (v *fakeView) State() RemoteViewState {
	v.mu.Lock()
	defer v.mu.Unlock()
	return RemoteViewState{Paused: v.paused, Width: 4, Height: 3, Control: true, Label: "Docs"}
}

func startView(t *testing.T, v RemoteView) (base, key string) {
	t.Helper()
	h, err := Remote(RemoteOptions{Bind: "127.0.0.1", View: v})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Stop() })
	return h.LoopbackURL[:strings.Index(h.LoopbackURL, "/?")], h.Key
}

// A view share never names the machine's monitors: /monitors is the view's
// own frame, at origin 0,0.
func TestRemoteViewHidesMonitors(t *testing.T) {
	base, key := startView(t, &fakeView{})
	resp, err := http.Get(base + "/monitors?t=" + key)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var ms []Monitor
	if err := json.NewDecoder(resp.Body).Decode(&ms); err != nil {
		t.Fatal(err)
	}
	if len(ms) != 1 || ms[0].X != 0 || ms[0].Y != 0 || ms[0].Width != 4 || ms[0].Height != 3 {
		t.Fatalf("got %+v", ms)
	}
}

// Input goes to the view, never to the desktop, and a paused view refuses it.
func TestRemoteViewInputGoesToView(t *testing.T) {
	v := &fakeView{}
	base, key := startView(t, v)
	post := func() int {
		resp, err := http.Post(base+"/input?t="+key, "application/json", bytes.NewBufferString(`{"type":"click","x":1,"y":2}`))
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	if code := post(); code != http.StatusNoContent {
		t.Fatalf("live view: got %d", code)
	}
	v.mu.Lock()
	v.paused = true
	v.mu.Unlock()
	if code := post(); code != http.StatusConflict {
		t.Fatalf("paused view: got %d", code)
	}
	if len(v.inputs) != 1 || v.inputs[0].X != 1 || v.inputs[0].Y != 2 {
		t.Fatalf("inputs %+v", v.inputs)
	}
}

// /state reports the pause; /frame refuses to serve while paused.
func TestRemoteViewStateAndPausedFrame(t *testing.T) {
	v := &fakeView{paused: true}
	base, key := startView(t, v)
	resp, err := http.Get(base + "/state?t=" + key)
	if err != nil {
		t.Fatal(err)
	}
	var st RemoteViewState
	_ = json.NewDecoder(resp.Body).Decode(&st)
	resp.Body.Close()
	if !st.Paused || st.Label != "Docs" {
		t.Fatalf("state %+v", st)
	}
	resp, err = http.Get(base + "/frame?t=" + key)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("paused frame: got %d", resp.StatusCode)
	}
	resp, err = http.Get(base + "/?t=" + key)
	if err != nil {
		t.Fatal(err)
	}
	page, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(page), "const VIEW = true;") {
		t.Fatal("viewer page is not in view mode")
	}
}
