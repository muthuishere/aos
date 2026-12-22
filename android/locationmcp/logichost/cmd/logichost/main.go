// logichost: the stable half of "Go logic that updates without reinstalling the APK".
// It is built once into the APK (libLogic.so in the native library directory, the only place Android lets an app run
// its own binary) and runs logic modules, which are WebAssembly: data that is verified and swapped by the updater.
//
// Protocol, one JSON object per line on stdin/stdout (no port, no token, nothing else can talk to it):
//
//	{"id":1,"op":"load","path":"/abs/logic.wasm"}     -> {"id":1,"ok":true,"load_ms":70}
//	{"id":2,"op":"ping"|"tools"|"call","name":..,"args":{..}} -> {"id":2,"result":<module JSON>} | {"id":2,"error":".."}
//	{"op":"quit"}
//
// While a call runs, a module may ask the phone for its location: this process writes {"hostcall":"location","max_age":30}
// and reads one reply line {"result":{..}} from stdin.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/deemwar/locationmcp/logichost/engine"
)

type stdioHost struct {
	in  *bufio.Scanner
	out *json.Encoder
	mu  *sync.Mutex
}

func (h *stdioHost) Location(max uint32) []byte {
	h.mu.Lock()
	_ = h.out.Encode(map[string]any{"hostcall": "location", "max_age": max})
	h.mu.Unlock()
	if !h.in.Scan() {
		return nil
	}
	var r struct {
		Result json.RawMessage `json:"result"`
	}
	if json.Unmarshal(h.in.Bytes(), &r) != nil {
		return nil
	}
	return r.Result
}

func (h *stdioHost) Log(m string) {
	if len(m) > 512 {
		m = m[:512]
	}
	h.mu.Lock()
	_ = h.out.Encode(map[string]any{"log": m})
	h.mu.Unlock()
}

func (h *stdioHost) NowMs() uint64 { return uint64(time.Now().UnixMilli()) }

func main() {
	if len(os.Args) == 3 && os.Args[1] == "bench" {
		bench(os.Args[2])
		return
	}
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 1<<20), 4<<20)
	out := json.NewEncoder(os.Stdout)
	mu := &sync.Mutex{}
	host := &stdioHost{in: in, out: out, mu: mu}
	var eng *engine.Engine
	reply := func(v map[string]any) { mu.Lock(); _ = out.Encode(v); mu.Unlock() }

	for in.Scan() {
		var req struct {
			ID   int64           `json:"id"`
			Op   string          `json:"op"`
			Path string          `json:"path"`
			Name string          `json:"name"`
			Args json.RawMessage `json:"args"`
		}
		if err := json.Unmarshal(in.Bytes(), &req); err != nil {
			reply(map[string]any{"id": 0, "error": "bad request"})
			continue
		}
		switch req.Op {
		case "quit":
			return
		case "load":
			t0 := time.Now()
			b, err := os.ReadFile(req.Path)
			if err != nil {
				reply(map[string]any{"id": req.ID, "error": "cannot read module"})
				continue
			}
			e, err := engine.New(context.Background(), b, host)
			if err != nil {
				reply(map[string]any{"id": req.ID, "error": err.Error()})
				continue
			}
			if eng != nil {
				eng.Close(context.Background())
			}
			eng = e
			reply(map[string]any{"id": req.ID, "ok": true, "load_ms": time.Since(t0).Milliseconds()})
		case "ping", "tools", "call":
			if eng == nil {
				reply(map[string]any{"id": req.ID, "error": "no module loaded"})
				continue
			}
			args := req.Args
			if len(args) == 0 {
				args = json.RawMessage("{}")
			}
			body, _ := json.Marshal(map[string]any{"op": req.Op, "name": req.Name, "args": args})
			res, err := eng.Call(context.Background(), body)
			if err != nil {
				// "fatal": the module keeps failing (not just this call); the phone's updater rolls it back
				reply(map[string]any{"id": req.ID, "error": err.Error(), "fatal": errors.Is(err, engine.ErrUnhealthy)})
				continue
			}
			reply(map[string]any{"id": req.ID, "result": json.RawMessage(res)})
		default:
			reply(map[string]any{"id": req.ID, "error": "unknown op"})
		}
	}
}

type benchHost struct{}

func (benchHost) Location(uint32) []byte { return []byte(`{"status":"ok"}`) }
func (benchHost) Log(string)             {}
func (benchHost) NowMs() uint64          { return 0 }

// bench prints cold load and per-call times on the machine it runs on (used on a phone over adb).
func bench(path string) {
	b, err := os.ReadFile(path)
	if err != nil {
		fmt.Println("read:", err)
		os.Exit(1)
	}
	t0 := time.Now()
	e, err := engine.New(context.Background(), b, benchHost{})
	if err != nil {
		fmt.Println("load:", err)
		os.Exit(1)
	}
	load := time.Since(t0)
	t1 := time.Now()
	_, err = e.Call(context.Background(), []byte(`{"op":"ping"}`))
	first := time.Since(t1)
	t2 := time.Now()
	for i := 0; i < 200; i++ {
		_, _ = e.Call(context.Background(), []byte(`{"op":"call","name":"logic_hello"}`))
	}
	fmt.Printf("module=%dKB cold_load=%v first_call=%v avg_call=%v err=%v\n", len(b)/1024, load, first, time.Since(t2)/200, err)
}
