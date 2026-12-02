// Package engine runs one logic module (Go compiled to a WASI reactor) inside this stable host.
// The module has no files, no sockets, no clock of its own beyond WASI time, a memory cap and a per-call
// deadline. Everything it can do for the outside world is a host import below.
package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"
)

// Host is what a module may ask the outside world for. Nothing else is reachable.
type Host interface {
	// Location returns the phone's location as JSON (the same document get_location returns).
	Location(maxAgeSec uint32) []byte
	Log(msg string)
	NowMs() uint64
}

const (
	MaxModuleBytes  = 16 << 20
	MemoryPages     = 2048 // 128 MiB: a Go runtime needs a few MiB; this caps a runaway module
	MaxResponse     = 1 << 20
	DefaultDeadline = 10 * time.Second
)

type Engine struct {
	mu       sync.Mutex
	rt       wazero.Runtime
	mod      api.Module
	host     Host
	wasm     []byte
	alloc    api.Function
	free     api.Function
	callFn   api.Function
	resets   int // consecutive calls that ended with the instance closed
	Deadline time.Duration
}

// ErrReset: this call failed and the instance was thrown away; the next call starts a fresh one.
// ErrUnhealthy: it keeps happening, so the module itself is bad (the phone's updater rolls it back).
var (
	ErrReset     = errors.New("module was reset")
	ErrUnhealthy = errors.New("module keeps failing")
)

const MaxConsecutiveResets = 3

// New compiles and starts a module. A module without the three exports (alloc, free, call) is refused.
func New(ctx context.Context, wasm []byte, host Host) (*Engine, error) {
	if len(wasm) == 0 || len(wasm) > MaxModuleBytes {
		return nil, fmt.Errorf("module size %d out of range", len(wasm))
	}
	e := &Engine{host: host, wasm: wasm, Deadline: DefaultDeadline}
	if err := e.instantiate(ctx); err != nil {
		return nil, err
	}
	return e, nil
}

// instantiate builds a fresh runtime and instance from the module bytes (used at start and after a reset).
func (e *Engine) instantiate(ctx context.Context) error {
	if e.rt != nil {
		e.rt.Close(ctx)
		e.rt, e.mod = nil, nil
	}
	host := e.host
	rt := wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfigInterpreter().
		WithMemoryLimitPages(MemoryPages).WithCloseOnContextDone(true))

	_, err := rt.NewHostModuleBuilder("host").
		NewFunctionBuilder().WithGoModuleFunction(api.GoModuleFunc(func(ctx context.Context, m api.Module, st []uint64) {
		if b, ok := m.Memory().Read(uint32(st[0]), uint32(st[1])); ok {
			host.Log(string(b))
		}
	}), []api.ValueType{api.ValueTypeI32, api.ValueTypeI32}, nil).Export("log").
		NewFunctionBuilder().WithGoFunction(api.GoFunc(func(ctx context.Context, st []uint64) {
		st[0] = host.NowMs()
	}), nil, []api.ValueType{api.ValueTypeI64}).Export("now_ms").
		// location(maxAgeSec, bufPtr, bufCap) -> bytes written (0 = unavailable). The module owns the buffer, so the
		// host never calls back into the module while it is inside a host call.
		NewFunctionBuilder().WithGoModuleFunction(api.GoModuleFunc(func(ctx context.Context, m api.Module, st []uint64) {
		doc := host.Location(uint32(st[0]))
		ptr, capacity := uint32(st[1]), uint32(st[2])
		if len(doc) == 0 || uint32(len(doc)) > capacity || !m.Memory().Write(ptr, doc) {
			st[0] = 0
			return
		}
		st[0] = uint64(len(doc))
	}), []api.ValueType{api.ValueTypeI32, api.ValueTypeI32, api.ValueTypeI32}, []api.ValueType{api.ValueTypeI32}).Export("location").
		Instantiate(ctx)
	if err != nil {
		rt.Close(ctx)
		return err
	}
	wasi_snapshot_preview1.MustInstantiate(ctx, rt) // clock, random, exit only: no file system is mounted, no args, no env

	mod, err := rt.InstantiateWithConfig(ctx, e.wasm, wazero.NewModuleConfig().
		WithStartFunctions("_initialize").WithName("logic"))
	if err != nil {
		rt.Close(ctx)
		return fmt.Errorf("start module: %w", err)
	}
	e.rt, e.mod = rt, mod
	e.alloc, e.free, e.callFn = mod.ExportedFunction("alloc"), mod.ExportedFunction("free"), mod.ExportedFunction("call")
	if e.alloc == nil || e.free == nil || e.callFn == nil {
		rt.Close(ctx)
		e.rt, e.mod = nil, nil
		return errors.New("module must export alloc, free and call")
	}
	return nil
}

// Call sends one JSON request and returns the module's JSON answer. One call at a time; each has a deadline.
func (e *Engine) Call(ctx context.Context, req []byte) ([]byte, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.resets >= MaxConsecutiveResets {
		return nil, ErrUnhealthy
	}
	// A call that ran past its deadline closes the instance for good. Start a fresh one instead of staying dead.
	if e.mod == nil || e.mod.IsClosed() {
		if err := e.instantiate(context.Background()); err != nil {
			e.resets++
			return nil, fmt.Errorf("%w: %v", ErrReset, err)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, e.Deadline)
	defer cancel()
	out, err := e.callOnce(ctx, req)
	if err != nil && e.mod != nil && e.mod.IsClosed() {
		e.resets++
		e.mod = nil
		if e.resets >= MaxConsecutiveResets {
			return nil, fmt.Errorf("%w: %v", ErrUnhealthy, err)
		}
		return nil, fmt.Errorf("%w: %v", ErrReset, err)
	}
	// Only a real tool call proves the module healthy: "ping" and "tools" answer even on a module that hangs in every call.
	if err == nil && isToolCall(req) {
		e.resets = 0
	}
	return out, err
}

func (e *Engine) callOnce(ctx context.Context, req []byte) ([]byte, error) {
	r, err := e.alloc.Call(ctx, uint64(len(req)))
	if err != nil {
		return nil, fmt.Errorf("alloc: %w", err)
	}
	if !e.mod.Memory().Write(uint32(r[0]), req) {
		return nil, errors.New("request does not fit in module memory")
	}
	res, err := e.callFn.Call(ctx, r[0], uint64(len(req)))
	_, _ = e.free.Call(ctx, r[0])
	if err != nil {
		return nil, fmt.Errorf("call: %w", err)
	}
	ptr, n := uint32(res[0]>>32), uint32(res[0])
	if n == 0 {
		return nil, errors.New("module returned nothing")
	}
	if n > MaxResponse {
		return nil, fmt.Errorf("response too large (%d bytes)", n)
	}
	b, ok := e.mod.Memory().Read(ptr, n)
	if !ok {
		return nil, errors.New("module returned a bad pointer")
	}
	out := append([]byte(nil), b...)
	_, _ = e.free.Call(ctx, uint64(ptr))
	return out, nil
}

func (e *Engine) Close(ctx context.Context) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.rt != nil {
		e.rt.Close(ctx)
	}
}

func isToolCall(req []byte) bool {
	var h struct {
		Op string `json:"op"`
	}
	return json.Unmarshal(req, &h) == nil && h.Op == "call"
}
