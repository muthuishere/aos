package live

import (
	"encoding/json"
	"sync"
	"time"
)

// ring keeps the newest events in memory. Writers never wait for
// readers: a reader that falls behind is told how many it missed.
type ring struct {
	mu      sync.Mutex
	buf     []json.RawMessage
	seqs    []uint64
	start   int // index of the oldest entry
	n       int
	next    uint64 // seq the next event gets
	notify  chan struct{}
	closed  bool
	written uint64 // bytes of events produced
}

func newRing(capacity int) *ring {
	return &ring{buf: make([]json.RawMessage, capacity), seqs: make([]uint64, capacity), next: 1, notify: make(chan struct{})}
}

// add records an event: fields plus seq, kind and t (Unix ms).
func (r *ring) add(kind string, fields map[string]any) uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	if fields == nil {
		fields = map[string]any{}
	}
	seq := r.next
	r.next++
	fields["seq"] = seq
	fields["kind"] = kind
	fields["t"] = time.Now().UnixMilli()
	raw, err := json.Marshal(fields)
	if err != nil {
		raw, _ = json.Marshal(map[string]any{"seq": seq, "kind": "error", "t": time.Now().UnixMilli(), "error": err.Error()})
	}
	r.written += uint64(len(raw))
	i := (r.start + r.n) % len(r.buf)
	if r.n == len(r.buf) {
		r.start = (r.start + 1) % len(r.buf)
	} else {
		r.n++
	}
	r.buf[i], r.seqs[i] = raw, seq
	close(r.notify)
	r.notify = make(chan struct{})
	return seq
}

func (r *ring) close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.closed {
		r.closed = true
		close(r.notify)
		r.notify = make(chan struct{})
	}
}

// since returns events after seq (at most max), waiting up to wait for
// the first one. next is the seq to ask for next time; dropped counts
// events after seq that were already overwritten.
func (r *ring) since(seq uint64, wait time.Duration, max int) (evs []json.RawMessage, next, dropped uint64) {
	deadline := time.Now().Add(wait)
	for {
		r.mu.Lock()
		evs, next, dropped = r.collect(seq, max)
		ch, closed := r.notify, r.closed
		r.mu.Unlock()
		left := time.Until(deadline)
		if len(evs) > 0 || closed || left <= 0 {
			return
		}
		t := time.NewTimer(left)
		select {
		case <-ch:
		case <-t.C:
		}
		t.Stop()
	}
}

func (r *ring) collect(seq uint64, max int) ([]json.RawMessage, uint64, uint64) {
	var out []json.RawMessage
	var dropped uint64
	if r.n > 0 {
		oldest := r.seqs[r.start]
		if seq+1 < oldest {
			dropped = oldest - seq - 1
		}
	}
	last := seq
	for k := 0; k < r.n && (max <= 0 || len(out) < max); k++ {
		i := (r.start + k) % len(r.buf)
		if r.seqs[i] > seq {
			out = append(out, r.buf[i])
			last = r.seqs[i]
		}
	}
	if len(out) == 0 && dropped > 0 {
		last = seq + dropped
	}
	return out, last, dropped
}
