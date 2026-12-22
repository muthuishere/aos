// locationkit: Deemwar Location logic that ships as a signed WebAssembly module and updates without an APK update.
// The module gets only the host imports (location, log, clock). No files, no sockets.
// Version: -ldflags "-X main.version=1.1.0 -X main.code=2". Build: scripts/build-logic.sh.
package main

import (
	"encoding/json"
	"unsafe"
)

//go:wasmimport host log
func hostLog(ptr, n uint32)

//go:wasmimport host now_ms
func hostNowMs() uint64

//go:wasmimport host location
func hostLocation(maxAgeSec, bufPtr, bufCap uint32) uint32

var (
	version = "dev"
	code    = "0"
	mode    = "" // test modules, never published: "badping" fails its health check, "hang" never returns from a tool call
)

var keep = map[uint32][]byte{}

//go:wasmexport alloc
func alloc(n uint32) uint32 {
	if n == 0 {
		n = 1
	}
	b := make([]byte, n)
	p := uint32(uintptr(unsafe.Pointer(&b[0])))
	keep[p] = b
	return p
}

//go:wasmexport free
func free(p uint32) { delete(keep, p) }

func pack(b []byte) uint64 {
	p := alloc(uint32(len(b)))
	copy(keep[p], b)
	return uint64(p)<<32 | uint64(len(b))
}

func read(p, n uint32) []byte { return unsafe.Slice((*byte)(unsafe.Pointer(uintptr(p))), n) }

type request struct {
	Op   string          `json:"op"`
	Name string          `json:"name"`
	Args json.RawMessage `json:"args"`
}

//go:wasmexport call
func call(ptr, n uint32) uint64 {
	var req request
	_ = json.Unmarshal(read(ptr, n), &req)
	var out any
	switch req.Op {
	case "ping":
		if mode == "badping" {
			panic("badping: this module is meant to fail its health check")
		}
		out = map[string]any{"ok": true, "version": version, "code": code}
	case "tools":
		out = tools()
	case "call":
		out = callTool(req.Name, req.Args)
	default:
		out = map[string]any{"error": "unknown op"}
	}
	b, _ := json.Marshal(out)
	return pack(b)
}

// location asks the host for the phone's location document (the same JSON get_location returns).
func location(maxAge uint32) map[string]any {
	buf := make([]byte, 8192)
	got := hostLocation(maxAge, uint32(uintptr(unsafe.Pointer(&buf[0]))), uint32(len(buf)))
	doc := map[string]any{}
	if got > 0 {
		_ = json.Unmarshal(buf[:got], &doc)
	}
	return doc
}

func main() {}
