package appbridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// DefaultIdle is how long the server stays up with nothing to do.
const DefaultIdle = 300 * time.Second

const (
	maxFrame      = 64 << 20 // one message from an add-on
	maxBody       = 32 << 20 // one request from the CLI
	eventBuffer   = 1024     // events waiting for a slow reader, per stream
	authTimeout   = 5 * time.Second
	writeTimeout  = 10 * time.Second
	defaultAnswer = 30 * time.Second
)

// DefaultReconnect is how long a known instance may need to notice that the
// server is back. The browser add-on tries after 3, 6, 12 and 30 seconds and then
// once a minute, so that the browser can stop it in between.
const DefaultReconnect = 65 * time.Second

// DefaultHeartbeat keeps the connection, and a browser's extension worker,
// alive.
const DefaultHeartbeat = 20 * time.Second

// Options configure a Server.
type Options struct {
	Dir     string   // state: token, server.json, instances.json
	Token   string   // shared with the add-ons and the CLI
	Origins []string // the only Origins a WebSocket may come from
	Version string   // of aos, so a newer CLI can replace an older server
	// Idle stops the server after this long without work; 0 means never.
	Idle time.Duration
	// Alive says whether the instance's app is running at all; nil means yes.
	Alive func(Instance) bool
	// Reconnect and Heartbeat are for tests; 0 means the defaults.
	Reconnect time.Duration
	Heartbeat time.Duration
	// Builds is the add-on build this aos ships, by app. An instance that says
	// another one is asked to reload itself once.
	Builds map[string]string
	// PairPage serves the page a person sees while setting an add-on up. The
	// labels are the ones given to /v1/pair.
	PairPage func(w http.ResponseWriter, r *http.Request, labels map[string]string)
}

// Server is the bridge.
type Server struct {
	opts    Options
	started time.Time
	port    int
	stop    context.CancelFunc
	over    chan struct{} // closed when Serve has returned

	mu       sync.Mutex
	conns    map[string]*conn // by instance ID
	known    map[string]Instance
	pairs    map[string]*pair
	subs     map[string]*subscription
	reloaded map[string]bool
	active   int
	stopping bool // the state files are no longer this server's
	lastWork time.Time
	changed  chan struct{} // closed and replaced when an instance or pair changes
}

type conn struct {
	inst    Instance
	ws      *websocket.Conn
	done    chan struct{}
	mu      sync.Mutex
	pending map[string]chan message
}

type subscription struct {
	Subscription
	events  chan StreamEvent
	mu      sync.Mutex
	dropped int
	ended   bool
}

type pair struct {
	labels   map[string]string
	instance string
	created  time.Time
}

// NewServer prepares a server; Serve runs it.
func NewServer(opts Options) *Server {
	if opts.Reconnect == 0 {
		opts.Reconnect = DefaultReconnect
	}
	if opts.Heartbeat == 0 {
		opts.Heartbeat = DefaultHeartbeat
	}
	s := &Server{
		opts: opts, started: time.Now(), lastWork: time.Now(), stop: func() {},
		conns: map[string]*conn{}, known: map[string]Instance{}, pairs: map[string]*pair{},
		subs: map[string]*subscription{}, reloaded: map[string]bool{}, over: make(chan struct{}), changed: make(chan struct{}),
	}
	for _, inst := range readKnown(opts.Dir) {
		s.known[inst.ID] = inst
	}
	return s
}

// Serve answers on the listener until the context ends, /v1/shutdown is
// called, or the server has been idle for Options.Idle.
func (s *Server) Serve(ctx context.Context, l net.Listener) error {
	defer close(s.over)
	ctx, s.stop = context.WithCancel(ctx)
	defer s.stop()
	s.port = l.Addr().(*net.TCPAddr).Port
	srv := &http.Server{
		Handler:           s.handler(),
		ReadHeaderTimeout: 5 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return ctx },
	}
	failed := make(chan error, 1)
	go func() { failed <- srv.Serve(l) }()
	go s.watchIdle(ctx)

	var err error
	select {
	case <-ctx.Done():
	case err = <-failed:
	}
	s.mu.Lock()
	if time.Since(s.started) >= s.opts.Reconnect {
		for id, k := range s.known {
			k.Missing = s.conns[id] == nil && !k.Manual()
			s.known[id] = k
		}
		writeKnown(s.opts.Dir, s.known)
	}
	s.stopping = true
	for _, c := range s.conns {
		go c.ws.Close(websocket.StatusGoingAway, "aos bridge stopped")
	}
	s.mu.Unlock()
	end, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if srv.Shutdown(end) != nil {
		srv.Close()
	}
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// watchIdle stops the server when no request and no subscription has been
// open for Options.Idle. Connections, heartbeats and status checks are not
// work, so a connected browser alone never keeps the server up.
func (s *Server) watchIdle(ctx context.Context) {
	if s.opts.Idle <= 0 {
		return
	}
	for {
		s.mu.Lock()
		left := s.opts.Idle
		if s.active == 0 {
			left = s.opts.Idle - time.Since(s.lastWork)
		}
		s.mu.Unlock()
		if left <= 0 {
			s.stop()
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(left):
		}
	}
}

// work marks the server busy until the returned function is called.
func (s *Server) work() func() {
	s.mu.Lock()
	s.active++
	s.mu.Unlock()
	return func() {
		s.mu.Lock()
		s.active--
		s.lastWork = time.Now()
		s.mu.Unlock()
	}
}

func (s *Server) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/health", s.handleHealth)
	mux.HandleFunc("GET /v1/connect", s.handleConnect)
	mux.HandleFunc("GET /setup", s.handlePairPage)
	mux.HandleFunc("GET /setup/status", s.handlePairStatus)
	mux.Handle("GET /v1/status", s.private(s.handleStatus))
	mux.Handle("POST /v1/request", s.private(s.handleRequest))
	mux.Handle("POST /v1/subscribe", s.private(s.handleSubscribe))
	mux.Handle("POST /v1/unsubscribe", s.private(s.handleUnsubscribe))
	mux.Handle("POST /v1/pair", s.private(s.handlePair))
	mux.Handle("POST /v1/pair/wait", s.private(s.handlePairWait))
	mux.Handle("POST /v1/forget", s.private(s.handleForget))
	mux.Handle("POST /v1/shutdown", s.private(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]bool{"ok": true})
		s.stop()
	}))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// A page on another site that points its own name at 127.0.0.1 (DNS
		// rebinding) still sends that name as Host.
		host, port, err := net.SplitHostPort(r.Host)
		if err != nil || port != strconv.Itoa(s.port) || (host != "127.0.0.1" && host != "localhost") {
			http.Error(w, "bad host", http.StatusForbidden)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// private lets only the CLI in: it must carry the token, and nothing that a
// web page sends (which always has an Origin on these requests) gets through.
func (s *Server) private(next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if r.Header.Get("Origin") != "" || !ok || !sameProof(token, s.opts.Token) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxBody)
		next(w, r)
	})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// handleHealth proves to the CLI that this is the real server before the CLI
// sends it the token.
func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	nonce := r.URL.Query().Get("nonce")
	if len(nonce) < 16 || len(nonce) > 128 {
		http.Error(w, "nonce needed", http.StatusBadRequest)
		return
	}
	writeJSON(w, map[string]any{"proof": proof(s.opts.Token, "health", nonce), "version": s.opts.Version})
}

// handleConnect is an add-on joining. Both sides prove they hold the token, so
// another program that took the port cannot drive the app, and another
// add-on cannot pose as ours.
func (s *Server) handleConnect(w http.ResponseWriter, r *http.Request) {
	allowed := false
	for _, o := range s.opts.Origins {
		allowed = allowed || r.Header.Get("Origin") == o
	}
	if !allowed {
		http.Error(w, "origin not allowed", http.StatusForbidden)
		return
	}
	// The exact Origin was checked above; the library only compares hosts.
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	defer ws.CloseNow()
	ws.SetReadLimit(1 << 16)
	inst, err := s.authenticate(r.Context(), ws)
	if err != nil {
		ws.Close(websocket.StatusPolicyViolation, "authentication failed")
		return
	}
	ws.SetReadLimit(maxFrame)
	s.serveInstance(r.Context(), ws, inst)
}

func (s *Server) authenticate(ctx context.Context, ws *websocket.Conn) (Instance, error) {
	ctx, cancel := context.WithTimeout(ctx, authTimeout)
	defer cancel()
	nonce := NewID()
	if err := send(ctx, ws, message{Type: "challenge", Nonce: nonce}); err != nil {
		return Instance{}, err
	}
	auth, err := receive(ctx, ws)
	if err != nil {
		return Instance{}, err
	}
	if auth.Type != "auth" || len(auth.Nonce) < 16 || !sameProof(auth.Proof, proof(s.opts.Token, "client", nonce, auth.Nonce)) {
		return Instance{}, errors.New("bad proof")
	}
	if err := send(ctx, ws, message{Type: "welcome", Proof: proof(s.opts.Token, "server", auth.Nonce, nonce)}); err != nil {
		return Instance{}, err
	}
	hello, err := receive(ctx, ws)
	if err != nil {
		return Instance{}, err
	}
	if hello.Type != "hello" || hello.Instance == nil || hello.Instance.ID == "" || hello.Instance.App == "" {
		return Instance{}, errors.New("bad hello")
	}
	return *hello.Instance, nil
}

func send(ctx context.Context, ws *websocket.Conn, m message) error {
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, writeTimeout)
	defer cancel()
	return ws.Write(ctx, websocket.MessageText, data)
}

func receive(ctx context.Context, ws *websocket.Conn) (message, error) {
	var m message
	_, data, err := ws.Read(ctx)
	if err != nil {
		return m, err
	}
	return m, json.Unmarshal(data, &m)
}

// serveInstance reads one add-on's messages until it goes away.
func (s *Server) serveInstance(ctx context.Context, ws *websocket.Conn, inst Instance) {
	// An add-on from an older aos reloads itself from the files this server
	// refreshed. Once only: if it still says the old build it was loaded from
	// somewhere else, and an old add-on is better than a reload loop.
	if want := s.opts.Builds[inst.App]; want != "" && inst.Build != want {
		s.mu.Lock()
		again := s.reloaded[inst.ID]
		s.reloaded[inst.ID] = true
		s.mu.Unlock()
		if !again {
			_ = send(ctx, ws, message{Type: "reload"})
			ws.Close(websocket.StatusNormalClosure, "reload")
			return
		}
	}

	inst.Connected, inst.Missing, inst.Expected, inst.LastSeen = true, false, false, time.Now()
	c := &conn{inst: inst, ws: ws, done: make(chan struct{}), pending: map[string]chan message{}}
	s.mu.Lock()
	if old := s.conns[inst.ID]; old != nil {
		go old.ws.Close(websocket.StatusNormalClosure, "replaced")
	}
	s.conns[inst.ID] = c
	s.remember(inst)
	s.notify()
	s.mu.Unlock()

	defer func() {
		close(c.done)
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.conns[inst.ID] != c {
			return // a newer connection took over
		}
		delete(s.conns, inst.ID)
		if _, ok := s.known[inst.ID]; ok {
			last := c.inst
			last.LastSeen = time.Now()
			s.remember(last)
		}
		s.notify()
	}()

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(s.opts.Heartbeat):
				if send(ctx, ws, message{Type: "ping"}) != nil {
					return
				}
			}
		}
	}()

	for {
		readCtx, done := context.WithTimeout(ctx, 3*s.opts.Heartbeat)
		m, err := receive(readCtx, ws)
		done()
		if err != nil {
			return
		}
		s.handleMessage(ctx, c, m)
	}
}

func (s *Server) handleMessage(ctx context.Context, c *conn, m message) {
	switch m.Type {
	case "response":
		c.mu.Lock()
		answer := c.pending[m.ID]
		delete(c.pending, m.ID)
		c.mu.Unlock()
		if answer != nil {
			answer <- m
		}
	case "event", "end":
		s.mu.Lock()
		sub := s.subs[m.Sub]
		s.mu.Unlock()
		// An add-on may only feed streams that were opened on it.
		if sub == nil || sub.Instance != c.inst.ID {
			return
		}
		if m.Type == "end" {
			sub.finish(StreamEvent{Type: "end", Reason: m.Reason, Error: m.Error})
			return
		}
		kind := m.Event
		if kind != "error" && kind != "listening" {
			kind = "event"
		}
		sub.push(StreamEvent{Type: kind, Data: m.Data, Error: m.Error})
	case "update":
		if m.Instance == nil {
			return
		}
		s.mu.Lock()
		c.inst.Capabilities = m.Instance.Capabilities
		if m.Instance.Labels != nil {
			c.inst.Labels = m.Instance.Labels
		}
		s.remember(c.inst)
		s.notify()
		s.mu.Unlock()
	case "pair":
		s.mu.Lock()
		p := s.pairs[m.Session]
		if p != nil {
			p.instance = c.inst.ID
			labels := map[string]string{}
			maps.Copy(labels, c.inst.Labels)
			maps.Copy(labels, p.labels)
			c.inst.Labels = labels
			s.remember(c.inst)
		}
		s.notify()
		s.mu.Unlock()
		if p != nil {
			_ = send(ctx, c.ws, message{Type: "paired", Session: m.Session, Labels: p.labels})
		}
	}
}

// notify wakes everything that waits for an instance or a pairing. Call with
// the lock held.
func (s *Server) notify() {
	close(s.changed)
	s.changed = make(chan struct{})
}

// remember saves an instance for the time it is not connected. Call with the
// lock held.
func (s *Server) remember(inst Instance) {
	inst.Connected = false
	s.known[inst.ID] = inst
	if !s.stopping {
		writeKnown(s.opts.Dir, s.known)
	}
}

// Matches reports whether the instance is one the target can mean.
func (t Target) Matches(i Instance) bool {
	if t.App != "" && t.App != i.App || !strings.HasPrefix(i.ID, t.ID) && !strings.EqualFold(i.Labels["name"], t.ID) {
		return false
	}
	for k, want := range t.Labels {
		// "profile" is what a person types: the folder or the shown name.
		got := strings.EqualFold(i.Labels[k], want)
		if !got && !strings.EqualFold(i.Labels[k+"_name"], want) {
			return false
		}
	}
	return true
}

// expected reports whether a known instance should connect by itself soon.
// Call with the lock held.
func (s *Server) expected(k Instance) bool {
	return s.conns[k.ID] == nil && !k.Missing && !k.Manual() && time.Since(s.started) < s.opts.Reconnect &&
		(s.opts.Alive == nil || s.opts.Alive(k))
}

// find returns the one connected instance the target means, waiting for it to
// connect. Right after the server starts, instances come back one by one, so
// an answer that would depend on their order waits until the known ones had
// their chance.
func (s *Server) find(ctx context.Context, t Target, wait time.Duration) (*conn, *Error) {
	deadline := time.Now().Add(wait)
	for {
		s.mu.Lock()
		var match []*conn
		for _, c := range s.conns {
			if t.Matches(c.inst) {
				match = append(match, c)
			}
		}
		expected, manual, others := 0, 0, 0
		for _, k := range s.known {
			switch {
			case !t.Matches(k):
			case s.expected(k):
				expected++
			case k.Manual():
				manual++
			default:
				others++
			}
		}
		changed := s.changed
		var names []string
		for _, c := range match {
			names = append(names, describe(c.inst))
		}
		s.mu.Unlock()

		switch {
		case len(match) > 1:
			sort.Strings(names)
			return nil, errf(CodeAmbiguous, "several are connected, pick one:\n  %s", strings.Join(names, "\n  "))
		case len(match) == 1 && (expected == 0 || t.ID != ""):
			return match[0], nil
		}
		// One that is expected is worth waiting for, however long the caller
		// meant to wait for one that may never come.
		if expected == 0 {
			if manual > 0 && others == 0 {
				return nil, errf(CodeManual, "it connects only when a person says so")
			}
			if time.Now().After(deadline) || time.Since(s.started) >= s.opts.Reconnect {
				return nil, errf(CodeNoInstance, "nothing that matches is connected")
			}
		}
		select {
		case <-ctx.Done():
			return nil, errf(CodeTimeout, "stopped waiting")
		case <-changed:
		case <-time.After(min(time.Second, s.opts.Reconnect/10)): // or it was closed
		}
	}
}

func describe(i Instance) string {
	out := i.ID
	if len(out) > 8 {
		out = out[:8]
	}
	for _, k := range []string{"name", "browser", "profile", "profile_name"} {
		if v := i.Labels[k]; v != "" {
			out += fmt.Sprintf("  %s=%q", k, v)
		}
	}
	return out
}

// ask sends one request and waits for its answer.
func (s *Server) ask(ctx context.Context, c *conn, method string, params any, timeout time.Duration) (json.RawMessage, *Error) {
	raw, err := json.Marshal(params)
	if err != nil {
		return nil, errf(CodeBadRequest, "%v", err)
	}
	id, answer := NewID(), make(chan message, 1)
	c.mu.Lock()
	c.pending[id] = answer
	c.mu.Unlock()
	forget := func() {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
	}
	if err := send(ctx, c.ws, message{Type: "request", ID: id, Method: method, Params: raw}); err != nil {
		forget()
		return nil, errf(CodeDisconnected, "the app went away: %v", err)
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case m := <-answer:
		if m.Error != nil {
			return nil, m.Error
		}
		return m.Result, nil
	case <-c.done:
		forget()
		return nil, errf(CodeDisconnected, "the app went away before it answered")
	case <-timer.C:
		forget()
		_ = send(context.WithoutCancel(ctx), c.ws, message{Type: "cancel", ID: id})
		return nil, errf(CodeTimeout, "no answer in %s", timeout)
	case <-ctx.Done():
		forget()
		_ = send(context.WithoutCancel(ctx), c.ws, message{Type: "cancel", ID: id})
		return nil, errf(CodeTimeout, "the caller stopped waiting")
	}
}

func (s *Server) handleStatus(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	st := Status{
		Version: s.opts.Version, PID: os.Getpid(), Port: s.port, Started: s.started,
		IdleLimit: int(s.opts.Idle.Seconds()), Active: s.active,
		Instances: []Instance{}, Subscriptions: []Subscription{},
	}
	if s.active == 0 {
		st.IdleSeconds = int(time.Since(s.lastWork).Seconds())
	}
	for id, k := range s.known {
		if c := s.conns[id]; c != nil {
			k = c.inst
		}
		k.Expected = s.expected(k)
		st.Instances = append(st.Instances, k)
	}
	for _, sub := range s.subs {
		st.Subscriptions = append(st.Subscriptions, sub.Subscription)
	}
	s.mu.Unlock()
	sort.Slice(st.Instances, func(i, j int) bool { return st.Instances[i].ID < st.Instances[j].ID })
	sort.Slice(st.Subscriptions, func(i, j int) bool { return st.Subscriptions[i].Since.Before(st.Subscriptions[j].Since) })
	writeJSON(w, st)
}

// prepare reads a request and finds its instance.
func (s *Server) prepare(w http.ResponseWriter, r *http.Request) (Request, *conn, *Error) {
	var req Request
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Method == "" {
		return req, nil, errf(CodeBadRequest, "bad request: %v", err)
	}
	if req.Timeout <= 0 {
		req.Timeout = defaultAnswer.Milliseconds()
	}
	c, e := s.find(r.Context(), req.Target, time.Duration(req.Wait)*time.Millisecond)
	if e != nil {
		return req, nil, e
	}
	return req, c, nil
}

func (s *Server) snapshot(c *conn) *Instance {
	s.mu.Lock()
	defer s.mu.Unlock()
	inst := c.inst
	return &inst
}

func (s *Server) handleRequest(w http.ResponseWriter, r *http.Request) {
	defer s.work()()
	req, c, e := s.prepare(w, r)
	if e != nil {
		writeJSON(w, Response{Error: e})
		return
	}
	inst := s.snapshot(c)
	if !inst.Can(req.Method) {
		writeJSON(w, Response{Error: errf(CodeUnsupported, "this instance cannot do %q now", req.Method), Instance: inst})
		return
	}
	result, e := s.ask(r.Context(), c, req.Method, req.Params, time.Duration(req.Timeout)*time.Millisecond)
	writeJSON(w, Response{OK: e == nil, Result: result, Error: e, Instance: inst})
}

// push queues an event, or counts it as dropped when the reader is too slow:
// a page that fires thousands of events must not fill the memory.
func (sub *subscription) push(ev StreamEvent) {
	sub.mu.Lock()
	defer sub.mu.Unlock()
	if sub.ended {
		return
	}
	if sub.dropped > 0 && len(sub.events) < cap(sub.events)-1 {
		sub.events <- StreamEvent{Type: "dropped", Count: sub.dropped}
		sub.dropped = 0
	}
	if len(sub.events) >= cap(sub.events)-1 { // the last place is for "end"
		sub.dropped++
		return
	}
	sub.events <- ev
}

func (sub *subscription) finish(ev StreamEvent) {
	sub.mu.Lock()
	defer sub.mu.Unlock()
	if sub.ended {
		return
	}
	sub.ended = true
	sub.events <- ev
	close(sub.events)
}

// handleSubscribe asks the instance to start sending events and streams them
// until it ends them, unsubscribe is called, or the caller goes away. The
// instance is always told to clean up.
func (s *Server) handleSubscribe(w http.ResponseWriter, r *http.Request) {
	defer s.work()()
	enc := json.NewEncoder(w)
	out := func(ev StreamEvent) bool {
		if enc.Encode(ev) != nil {
			return false
		}
		return http.NewResponseController(w).Flush() == nil
	}
	w.Header().Set("Content-Type", "application/x-ndjson")
	req, c, e := s.prepare(w, r)
	if e != nil {
		out(StreamEvent{Type: "end", Reason: "error", Error: e})
		return
	}
	inst := s.snapshot(c)
	if !inst.Can(req.Method) {
		out(StreamEvent{Type: "end", Reason: "error", Error: errf(CodeUnsupported, "this instance cannot do %q now", req.Method)})
		return
	}

	params := map[string]any{}
	if len(req.Params) > 0 {
		if err := json.Unmarshal(req.Params, &params); err != nil {
			out(StreamEvent{Type: "end", Reason: "error", Error: errf(CodeBadRequest, "%v", err)})
			return
		}
	}
	sub := &subscription{
		Subscription: Subscription{ID: NewID()[:12], Instance: c.inst.ID, Since: time.Now()},
		events:       make(chan StreamEvent, eventBuffer),
	}
	params["sub"] = sub.ID
	s.mu.Lock()
	s.subs[sub.ID] = sub
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.subs, sub.ID)
		s.mu.Unlock()
		select {
		case <-c.done:
		default:
			ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), writeTimeout)
			defer cancel()
			_, _ = s.ask(ctx, c, "unlisten", map[string]string{"sub": sub.ID}, writeTimeout)
		}
	}()

	if _, e := s.ask(r.Context(), c, req.Method, params, time.Duration(req.Timeout)*time.Millisecond); e != nil {
		out(StreamEvent{Type: "end", Sub: sub.ID, Reason: "error", Error: e})
		return
	}
	if !out(StreamEvent{Type: "listening", Sub: sub.ID}) {
		return
	}
	for {
		select {
		case ev, ok := <-sub.events:
			if !ok {
				return
			}
			ev.Sub = sub.ID
			if !out(ev) {
				return
			}
		case <-c.done:
			// Everything the app sent is already queued: deliver it first.
			sub.finish(StreamEvent{Type: "end", Reason: "disconnected"})
		case <-r.Context().Done():
			return
		}
	}
}

func (s *Server) handleUnsubscribe(w http.ResponseWriter, r *http.Request) {
	defer s.work()()
	var req struct {
		ID  string `json:"id"`
		All bool   `json:"all"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	ended := []string{}
	s.mu.Lock()
	for id, sub := range s.subs {
		if req.All || (req.ID != "" && strings.HasPrefix(id, req.ID)) {
			sub.finish(StreamEvent{Type: "end", Reason: "unlisten"})
			ended = append(ended, id)
		}
	}
	s.mu.Unlock()
	sort.Strings(ended)
	writeJSON(w, map[string]any{"ended": ended})
}

// handlePair opens a setup session: the add-on that sees the session's page
// takes the given labels as its own.
func (s *Server) handlePair(w http.ResponseWriter, r *http.Request) {
	defer s.work()()
	var labels map[string]string
	if err := json.NewDecoder(r.Body).Decode(&labels); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	id := NewID()
	s.mu.Lock()
	for old, p := range s.pairs {
		if time.Since(p.created) > time.Hour {
			delete(s.pairs, old)
		}
	}
	s.pairs[id] = &pair{labels: labels, created: time.Now()}
	s.mu.Unlock()
	writeJSON(w, map[string]string{"session": id, "url": fmt.Sprintf("http://127.0.0.1:%d/setup?s=%s", s.port, id)})
}

// paired is the connected instance of a setup session, if it is there yet.
func (s *Server) paired(session string) (inst Instance, known bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.pairs[session]
	if p == nil {
		return Instance{}, false
	}
	if c := s.conns[p.instance]; c != nil {
		return c.inst, true
	}
	return Instance{}, true
}

// handlePairWait answers when the session's instance is connected and has the
// capability, or with what there is when the time is over.
func (s *Server) handlePairWait(w http.ResponseWriter, r *http.Request) {
	defer s.work()()
	var req struct {
		Session    string `json:"session"`
		Capability string `json:"capability"`
		Timeout    int64  `json:"timeout_ms"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	deadline := time.After(time.Duration(req.Timeout) * time.Millisecond)
	for {
		s.mu.Lock()
		changed := s.changed
		s.mu.Unlock()
		inst, known := s.paired(req.Session)
		if !known {
			http.Error(w, "no such setup session", http.StatusNotFound)
			return
		}
		if inst.Connected && (req.Capability == "" || inst.Can(req.Capability)) {
			writeJSON(w, inst)
			return
		}
		select {
		case <-changed:
		case <-deadline:
			writeJSON(w, inst)
			return
		case <-r.Context().Done():
			return
		}
	}
}

func (s *Server) handlePairPage(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	p := s.pairs[r.URL.Query().Get("s")]
	s.mu.Unlock()
	if p == nil || s.opts.PairPage == nil {
		http.Error(w, "This setup page has expired. Run the install command again.", http.StatusNotFound)
		return
	}
	s.opts.PairPage(w, r, p.labels)
}

// handlePairStatus tells the setup page how far it is. The random session id
// is the permission, and it gives away nothing but that.
func (s *Server) handlePairStatus(w http.ResponseWriter, r *http.Request) {
	inst, known := s.paired(r.URL.Query().Get("s"))
	if !known {
		http.Error(w, "expired", http.StatusNotFound)
		return
	}
	caps := inst.Capabilities
	if caps == nil {
		caps = []string{}
	}
	writeJSON(w, map[string]any{"connected": inst.Connected, "capabilities": caps})
}

func (s *Server) handleForget(w http.ResponseWriter, r *http.Request) {
	defer s.work()()
	var req struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	delete(s.known, req.ID)
	writeKnown(s.opts.Dir, s.known)
	s.mu.Unlock()
	writeJSON(w, map[string]bool{"ok": true})
}
