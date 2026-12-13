package engine

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type fakeHost struct{ logs []string }

func (f *fakeHost) Location(max uint32) []byte {
	return []byte(`{"status":"ok","latitude":12.9716,"longitude":77.5946,"accuracy_m":8,"age_s":3}`)
}
func (f *fakeHost) Log(m string)  { f.logs = append(f.logs, m) }
func (f *fakeHost) NowMs() uint64 { return 42 }

var dir string

func build(name, ver, code string, extra ...string) string {
	out := filepath.Join(dir, name)
	args := append([]string{out, ver, code}, extra...)
	if b, err := exec.Command("../../scripts/build-logic.sh", args...).CombinedOutput(); err != nil {
		panic(string(b))
	}
	return out
}

var v2, v1, bad, hang string

func TestMain(m *testing.M) {
	dir, _ = os.MkdirTemp("", "wasm")
	v2 = build("v2.wasm", "1.1.0", "2")
	v1 = build("v1.wasm", "1.0.0", "1", "v1")
	bad = build("bad.wasm", "9.9.9", "99", "badping")
	hang = build("hang.wasm", "9.9.8", "98", "hang")
	c := m.Run()
	os.RemoveAll(dir)
	os.Exit(c)
}

func load(t *testing.T, path string) *Engine {
	b, _ := os.ReadFile(path)
	e, err := New(context.Background(), b, &fakeHost{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close(context.Background()) })
	return e
}

func call(t *testing.T, e *Engine, req string) map[string]any {
	t.Helper()
	out, err := e.Call(context.Background(), []byte(req))
	if err != nil {
		t.Fatal(err)
	}
	m := map[string]any{}
	if json.Unmarshal(out, &m) != nil {
		var arr []any
		if json.Unmarshal(out, &arr) != nil {
			t.Fatal(string(out))
		}
		return map[string]any{"list": arr}
	}
	return m
}

func TestPingReportsVersionAndCode(t *testing.T) {
	r := call(t, load(t, v2), `{"op":"ping"}`)
	if r["version"] != "1.1.0" || r["code"] != "2" || r["ok"] != true {
		t.Fatal(r)
	}
}

func TestV2ToolsAndDigestUseTheHostLocation(t *testing.T) {
	e := load(t, v2)
	tools := call(t, e, `{"op":"tools"}`)["list"].([]any)
	if len(tools) != 2 {
		t.Fatal(tools)
	}
	r := call(t, e, `{"op":"call","name":"logic_location_digest","args":{}}`)
	d := r["data"].(map[string]any)
	if !strings.Contains(r["text"].(string), "12.97160") || d["confidence"] != "high" || d["suggested_search_radius_m"].(float64) != 500 ||
		len(d["geohash"].(string)) != 7 || !strings.HasPrefix(d["geohash"].(string), "td") || d["logic_version"] != "1.1.0" {
		t.Fatal(r)
	}
}

func TestV2DistanceTool(t *testing.T) {
	r := call(t, load(t, v2), `{"op":"call","name":"logic_distance_m","args":{"latitude":12.9716,"longitude":77.5956}}`)
	got := r["data"].(map[string]any)["distance_m"].(float64)
	if got < 107 || got > 111 {
		t.Fatal(got)
	}
	if call(t, load(t, v2), `{"op":"call","name":"logic_distance_m","args":{}}`)["error"] == nil {
		t.Fatal("missing args accepted")
	}
}

func TestV1IsTheOlderBehaviour(t *testing.T) {
	e := load(t, v1)
	if len(call(t, e, `{"op":"tools"}`)["list"].([]any)) != 1 {
		t.Fatal("v1 must have one tool")
	}
	r := call(t, e, `{"op":"call","name":"logic_location_digest","args":{}}`)
	if _, has := r["data"].(map[string]any)["geohash"]; has || r["data"].(map[string]any)["logic_version"] != "1.0.0" {
		t.Fatal(r)
	}
	if call(t, e, `{"op":"call","name":"logic_distance_m","args":{}}`)["error"] == nil {
		t.Fatal("v1 must not know the v2 tool")
	}
}

func TestBadModuleFailsItsHealthCheck(t *testing.T) {
	e := load(t, bad) // it loads (a trap only happens on ping), which is exactly why the updater pings before activating
	if _, err := e.Call(context.Background(), []byte(`{"op":"ping"}`)); err == nil {
		t.Fatal("badping module answered its ping")
	}
}

func TestRepeatedCallsDoNotLeakOrTrap(t *testing.T) {
	e := load(t, v2)
	for i := 0; i < 500; i++ {
		if _, err := e.Call(context.Background(), []byte(`{"op":"ping"}`)); err != nil {
			t.Fatal(i, err)
		}
	}
}

func TestDeadlineStopsARunawayCall(t *testing.T) {
	e := load(t, v2)
	e.Deadline = time.Nanosecond
	if _, err := e.Call(context.Background(), []byte(`{"op":"ping"}`)); err == nil {
		t.Fatal("deadline not enforced")
	}
	// the question that matters in production: is the module still usable afterwards?
	e.Deadline = DefaultDeadline
	if _, err := e.Call(context.Background(), []byte(`{"op":"ping"}`)); err != nil {
		t.Logf("after a deadline the module is unusable: %v", err)
		t.Fail()
	}
}

func TestOneBadCallDoesNotBreakTheNextOne(t *testing.T) {
	e := load(t, bad)
	if _, err := e.Call(context.Background(), []byte(`{"op":"ping"}`)); err == nil {
		t.Fatal("badping module answered its ping")
	}
	// a Go panic ends the instance; a later call must either work or fail cleanly so the host can restart it
	if _, err := e.Call(context.Background(), []byte(`{"op":"tools"}`)); err != nil {
		t.Logf("after a panic the module is unusable: %v", err)
		t.Fail()
	}
}

func TestRejectsNonModulesAndOversize(t *testing.T) {
	if _, err := New(context.Background(), []byte("not wasm"), &fakeHost{}); err == nil {
		t.Fatal("garbage accepted")
	}
	if _, err := New(context.Background(), nil, &fakeHost{}); err == nil {
		t.Fatal("empty accepted")
	}
	if _, err := New(context.Background(), make([]byte, MaxModuleBytes+1), &fakeHost{}); err == nil {
		t.Fatal("oversize accepted")
	}
}

func TestColdLoadTime(t *testing.T) {
	b, _ := os.ReadFile(v2)
	t0 := time.Now()
	e, err := New(context.Background(), b, &fakeHost{})
	if err != nil {
		t.Fatal(err)
	}
	load := time.Since(t0)
	t1 := time.Now()
	_, _ = e.Call(context.Background(), []byte(`{"op":"ping"}`))
	t.Logf("cold load %v, first call %v", load, time.Since(t1))
	e.Close(context.Background())
}

func TestRepeatedDeadlinesMarkTheModuleUnhealthy(t *testing.T) {
	e := load(t, v2)
	e.Deadline = time.Nanosecond
	var last error
	for i := 0; i < MaxConsecutiveResets+1; i++ {
		_, last = e.Call(context.Background(), []byte(`{"op":"ping"}`))
		if last == nil {
			t.Fatal("deadline not enforced")
		}
	}
	if !errors.Is(last, ErrUnhealthy) {
		t.Fatalf("want ErrUnhealthy after %d resets, got %v", MaxConsecutiveResets, last)
	}
	e.Deadline = DefaultDeadline
	if _, err := e.Call(context.Background(), []byte(`{"op":"ping"}`)); !errors.Is(err, ErrUnhealthy) {
		t.Fatal("an unhealthy module must stay refused so the phone can roll it back")
	}
}

func TestASuccessfulCallClearsTheResetCount(t *testing.T) {
	e := load(t, v2)
	for round := 0; round < 3; round++ {
		e.Deadline = time.Nanosecond
		if _, err := e.Call(context.Background(), []byte(`{"op":"ping"}`)); !errors.Is(err, ErrReset) {
			t.Fatalf("round %d: want ErrReset, got %v", round, err)
		}
		e.Deadline = DefaultDeadline
		if _, err := e.Call(context.Background(), []byte(`{"op":"call","name":"logic_location_digest","args":{}}`)); err != nil {
			t.Fatalf("round %d: a fresh instance must work: %v", round, err)
		}
	}
}

func TestPingAndToolsDoNotHideAModuleThatFailsEveryCall(t *testing.T) {
	e := load(t, v2)
	for i := 0; i < MaxConsecutiveResets; i++ {
		e.Deadline = time.Nanosecond
		_, _ = e.Call(context.Background(), []byte(`{"op":"call","name":"logic_location_digest","args":{}}`))
		e.Deadline = DefaultDeadline
		if i < MaxConsecutiveResets-1 { // in between, cheap ops succeed, exactly as the MCP layer does before every tool call
			if _, err := e.Call(context.Background(), []byte(`{"op":"tools"}`)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := e.Call(context.Background(), []byte(`{"op":"ping"}`)); !errors.Is(err, ErrUnhealthy) {
		t.Fatalf("successful ping/tools must not clear the failure count: %v", err)
	}
}

func TestAModuleThatNeverReturnsIsCutOffAndReported(t *testing.T) {
	e := load(t, hang)
	if _, err := e.Call(context.Background(), []byte(`{"op":"ping"}`)); err != nil {
		t.Fatal("a hanging module still passes ping and tools; that is why the deadline exists:", err)
	}
	e.Deadline = 300 * time.Millisecond
	var last error
	start := time.Now()
	for i := 0; i < MaxConsecutiveResets; i++ {
		_, _ = e.Call(context.Background(), []byte(`{"op":"tools"}`)) // what the MCP layer asks before every tool call
		_, last = e.Call(context.Background(), []byte(`{"op":"call","name":"logic_location_digest","args":{}}`))
	}
	if !errors.Is(last, ErrUnhealthy) {
		t.Fatalf("want ErrUnhealthy, got %v", last)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatalf("the deadline did not cut the loop off promptly: %v", time.Since(start))
	}
}
