package live

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	"image/png"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Entry is a running session as the registry records it. The file is
// 0600 in a 0700 per-user directory; the lease is never written there.
type Entry struct {
	ID        string `json:"id"`
	PID       int    `json:"pid"`
	Addr      string `json:"addr"`
	Token     string `json:"token"`
	StartedMs int64  `json:"started_ms"`
}

// Dir is the per-user registry directory (AOS_LIVE_DIR overrides it).
func Dir() (string, error) {
	if d := os.Getenv("AOS_LIVE_DIR"); d != "" {
		return d, os.MkdirAll(d, 0o700)
	}
	base, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	d := filepath.Join(base, "aos", "live")
	return d, os.MkdirAll(d, 0o700)
}

// RandomToken returns n random bytes as hex.
func RandomToken(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Serve runs a session until it stops: it listens on 127.0.0.1, records
// itself in the registry, and removes the entry when it ends.
func Serve(ctx context.Context, opts Options, p Platform, lease string, ready func(Entry)) (string, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	dir, err := Dir()
	if err != nil {
		ln.Close()
		return "", err
	}
	s := New(opts, p, lease)
	if err := p.Indicator(true); err != nil {
		if !opts.NoNotice {
			ln.Close()
			return "", fmt.Errorf("no on-screen notice could be shown (%v); a live session never watches unseen. On a machine nobody sits at (headless), pass --no-notice", err)
		}
		s.warn("no on-screen notice (--no-notice): " + err.Error())
	}
	e := Entry{ID: opts.ID, PID: os.Getpid(), Addr: ln.Addr().String(), Token: RandomToken(24), StartedMs: time.Now().UnixMilli()}
	srv := &http.Server{Handler: s.Handler(e.Token), ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	path := filepath.Join(dir, e.ID+".json")
	raw, _ := json.Marshal(e)
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		srv.Close()
		_ = p.Indicator(false)
		return "", err
	}
	defer os.Remove(path)
	if ready != nil {
		ready(e)
	}
	reason := s.Run(ctx)
	sctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_ = srv.Shutdown(sctx)
	return reason, nil
}

func writeJSONResp(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, err error) {
	writeJSONResp(w, code, map[string]any{"ok": false, "error": err.Error()})
}

// Handler serves the session API; every call needs the bearer token.
func (s *Session) Handler(token string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/events", s.hEvents)
	mux.HandleFunc("/status", func(w http.ResponseWriter, r *http.Request) { writeJSONResp(w, 200, s.Status()) })
	mux.HandleFunc("/act", s.hAct)
	mux.HandleFunc("/cancel", func(w http.ResponseWriter, r *http.Request) {
		var b struct {
			ID string `json:"id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&b)
		writeJSONResp(w, 200, map[string]any{"ok": true, "cancelled": s.Cancel(b.ID)})
	})
	mux.HandleFunc("/pause", func(w http.ResponseWriter, r *http.Request) {
		s.Pause()
		writeJSONResp(w, 200, map[string]any{"ok": true, "holder": HolderPaused})
	})
	mux.HandleFunc("/resume", func(w http.ResponseWriter, r *http.Request) {
		var b struct {
			Lease string `json:"lease"`
			Force bool   `json:"force"`
		}
		_ = json.NewDecoder(r.Body).Decode(&b)
		if err := s.Resume(b.Lease, b.Force); err != nil {
			code := http.StatusConflict
			if errors.Is(err, ErrLease) {
				code = http.StatusForbidden
			}
			writeErr(w, code, err)
			return
		}
		writeJSONResp(w, 200, map[string]any{"ok": true, "holder": HolderAgent})
	})
	mux.HandleFunc("/stop", func(w http.ResponseWriter, r *http.Request) {
		writeJSONResp(w, 200, map[string]any{"ok": true})
		go s.Stop("stop")
	})
	mux.HandleFunc("/frame", s.hFrame)
	want := []byte("Bearer " + token)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), want) != 1 {
			writeErr(w, http.StatusUnauthorized, errors.New("bad token"))
			return
		}
		s.Touch()
		mux.ServeHTTP(w, r)
	})
}

func (s *Session) hEvents(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	since, _ := strconv.ParseUint(q.Get("since"), 10, 64)
	waitMs, _ := strconv.Atoi(q.Get("wait"))
	waitMs = max(0, min(waitMs, 30000))
	maxN, _ := strconv.Atoi(q.Get("max"))
	if maxN <= 0 {
		maxN = 200
	}
	evs, next, dropped := s.ring.since(since, time.Duration(waitMs)*time.Millisecond, maxN)
	if evs == nil {
		evs = []json.RawMessage{}
	}
	select {
	case <-s.stopped:
		writeJSONResp(w, 200, map[string]any{"events": evs, "next": next, "dropped": dropped, "stopped": true})
	default:
		writeJSONResp(w, 200, map[string]any{"events": evs, "next": next, "dropped": dropped})
	}
}

func (s *Session) hAct(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Lease     string     `json:"lease"`
		Action    ActionSpec `json:"action"`
		Wait      bool       `json:"wait"`
		TimeoutMs int        `json:"timeout_ms"`
	}
	if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
		writeErr(w, 400, err)
		return
	}
	a, err := s.Submit(b.Action, b.Lease)
	if err != nil {
		code := 400
		var nh ErrNotHolder
		switch {
		case errors.Is(err, ErrLease):
			code = 403
		case errors.As(err, &nh):
			code = 409
		}
		writeErr(w, code, err)
		return
	}
	if !b.Wait {
		s.mu.Lock()
		snap := *a
		s.mu.Unlock()
		writeJSONResp(w, 202, snap)
		return
	}
	to := time.Duration(b.TimeoutMs) * time.Millisecond
	if to <= 0 {
		to = 30 * time.Second
	}
	writeJSONResp(w, 200, s.Wait(a, to))
}

func (s *Session) hFrame(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	s.mu.Lock()
	f := s.frame
	var img *image.RGBA
	var seq uint64
	var origin image.Point
	if f != nil {
		sub := f.img.Rect
		if reg := q.Get("region"); reg != "" {
			var x, y, ww, hh int
			if _, err := fmt.Sscanf(reg, "%d,%d,%d,%d", &x, &y, &ww, &hh); err != nil {
				s.mu.Unlock()
				writeErr(w, 400, fmt.Errorf("region must be x,y,w,h in screen coordinates"))
				return
			}
			sub = image.Rect(x-f.rect.X, y-f.rect.Y, x-f.rect.X+ww, y-f.rect.Y+hh).Intersect(f.img.Rect)
		}
		img = image.NewRGBA(image.Rect(0, 0, sub.Dx(), sub.Dy()))
		draw.Draw(img, img.Rect, f.img, sub.Min, draw.Src)
		seq = f.seq
		origin = image.Pt(f.rect.X+sub.Min.X, f.rect.Y+sub.Min.Y)
	}
	s.mu.Unlock()
	if img == nil {
		writeErr(w, 404, errors.New("no frame yet"))
		return
	}
	if img.Rect.Empty() {
		writeErr(w, 400, errors.New("the region is outside the watched area"))
		return
	}
	var buf bytes.Buffer
	ctype := "image/png"
	if strings.EqualFold(q.Get("format"), "jpeg") || strings.EqualFold(q.Get("format"), "jpg") {
		quality, _ := strconv.Atoi(q.Get("quality"))
		if quality <= 0 || quality > 100 {
			quality = 70
		}
		ctype = "image/jpeg"
		_ = jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality})
	} else {
		enc := png.Encoder{CompressionLevel: png.BestSpeed}
		_ = enc.Encode(&buf, img)
	}
	s.mu.Lock()
	s.frameBytes += uint64(buf.Len())
	s.mu.Unlock()
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("X-Frame-Seq", strconv.FormatUint(seq, 10))
	w.Header().Set("X-Origin-X", strconv.Itoa(origin.X))
	w.Header().Set("X-Origin-Y", strconv.Itoa(origin.Y))
	_, _ = w.Write(buf.Bytes())
}

// Status reports the session's state, counters and latencies.
func (s *Session) Status() map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	cpu, rss := usage()
	queued := len(s.queue)
	running := ""
	if s.current != nil {
		running = s.current.ID
	}
	var lastHuman any
	if !s.lastHuman.IsZero() {
		lastHuman = s.lastHuman.UnixMilli()
	}
	s.ring.mu.Lock()
	events, eventBytes := s.ring.next-1, s.ring.written
	s.ring.mu.Unlock()
	up := time.Since(s.start).Seconds()
	st := map[string]any{
		"ok": true, "id": s.opts.ID, "pid": os.Getpid(), "started_ms": s.start.UnixMilli(), "uptime_s": round3(up),
		"holder": s.holder, "holder_reason": s.holderReason, "stopped": s.stopReason != "",
		"capture": s.captureMode, "human_watch": s.humanMode, "ax": s.opts.AX,
		"fps_now": round3(s.fpsNow), "fps_max": s.opts.FPS, "fps_min": s.opts.MinFPS,
		"rect":     map[string]int{"x": s.rect.X, "y": s.rect.Y, "w": s.rect.W, "h": s.rect.H},
		"captures": s.captures, "frames": s.frames, "events": events,
		"event_bytes": eventBytes, "frame_bytes": s.frameBytes,
		"event_bytes_per_s": round3(float64(eventBytes) / max(up, 0.001)),
		"queued":            queued, "running": running, "actions": s.counts,
		"last_human_ms": lastHuman, "human_inputs": s.humanEvents,
		"latency_ms": map[string]any{
			"capture_to_observation": percentiles(s.latCapture),
			"action_to_feedback":     percentiles(s.latFeedback),
			"action_run":             percentiles(s.latAction),
		},
		"cpu_ms": cpu, "max_rss_mb": round3(rss), "go_heap_mb": round3(float64(mem.HeapAlloc) / (1 << 20)),
		"warnings": s.warnings,
	}
	recent := make([]Action, 0, len(s.recent))
	for _, a := range s.recent {
		recent = append(recent, *a)
	}
	if len(recent) > 10 {
		recent = recent[len(recent)-10:]
	}
	st["recent_actions"] = recent
	return st
}
