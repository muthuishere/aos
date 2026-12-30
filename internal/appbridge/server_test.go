package appbridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

const testOrigin = "chrome-extension://test"

// bridge is a running server with its state folder and a client.
type bridge struct {
	*Client
	t      *testing.T
	dir    string
	server *Server
	ended  chan error
}

func startBridge(t *testing.T, opts Options) *bridge {
	t.Helper()
	if opts.Dir == "" {
		opts.Dir = t.TempDir()
	}
	token, err := Token(opts.Dir)
	if err != nil {
		t.Fatal(err)
	}
	opts.Token, opts.Origins, opts.Version = token, []string{testOrigin}, "v1"
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	b := &bridge{t: t, dir: opts.Dir, server: NewServer(opts), ended: make(chan error, 1)}
	if err := WriteAddress(opts.Dir, Address{Port: l.Addr().(*net.TCPAddr).Port, PID: os.Getpid()}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { b.ended <- b.server.Serve(ctx, l) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-b.server.over: // it writes nothing any more
		case <-time.After(5 * time.Second):
			t.Error("the server did not stop")
		}
	})
	if b.Client, err = Dial(ctx, opts.Dir); err != nil {
		t.Fatal(err)
	}
	return b
}

// addOn is an add-on written in Go that follows the same protocol as the
// browser extension.
type addOn struct {
	t      *testing.T
	ws     *websocket.Conn
	answer func(m message) (any, *Error)
	asked  chan message // methods that need no answer from the test
}

func (b *bridge) dial(origin string) (*websocket.Conn, error) {
	ws, _, err := websocket.Dial(b.t.Context(), strings.Replace(b.base, "http", "ws", 1)+"/v1/connect",
		&websocket.DialOptions{HTTPHeader: http.Header{"Origin": {origin}}})
	return ws, err
}

func (b *bridge) join(inst Instance, answer func(m message) (any, *Error)) *addOn {
	b.t.Helper()
	ctx := b.t.Context()
	ws, err := b.dial(testOrigin)
	if err != nil {
		b.t.Fatal(err)
	}
	a := &addOn{t: b.t, ws: ws, answer: answer, asked: make(chan message, 100)}
	b.t.Cleanup(func() { ws.CloseNow() })
	challenge, err := receive(ctx, ws)
	if err != nil {
		b.t.Fatal(err)
	}
	nonce := NewID()
	send(ctx, ws, message{Type: "auth", Nonce: nonce, Proof: proof(b.token, "client", challenge.Nonce, nonce)})
	welcome, err := receive(ctx, ws)
	if err != nil || welcome.Proof != proof(b.token, "server", nonce, challenge.Nonce) {
		b.t.Fatalf("the server did not prove itself: %v %+v", err, welcome)
	}
	if inst.App == "" {
		inst.App = "test"
	}
	send(ctx, ws, message{Type: "hello", Instance: &inst})
	go func() {
		for {
			m, err := receive(ctx, ws)
			if err != nil {
				close(a.asked)
				return
			}
			if m.Type != "request" {
				a.asked <- m
				continue
			}
			go func() {
				if a.answer == nil || m.Method == "unlisten" {
					a.asked <- m
					send(ctx, ws, message{Type: "response", ID: m.ID})
					return
				}
				result, e := a.answer(m)
				raw, _ := json.Marshal(result)
				send(ctx, ws, message{Type: "response", ID: m.ID, Result: raw, Error: e})
			}()
		}
	}()
	b.eventually("it is connected", func() bool { return b.connected(inst.ID) })
	return a
}

func (b *bridge) connected(id string) bool {
	st, err := b.Status(b.t.Context())
	for _, i := range st.Instances {
		if i.ID == id && i.Connected {
			return err == nil
		}
	}
	return false
}

func (b *bridge) eventually(what string, ok func() bool) {
	b.t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if ok() {
			return
		}
	}
	b.t.Fatalf("never happened: %s", what)
}

func (a *addOn) expect(kind, method string) message {
	a.t.Helper()
	select {
	case m := <-a.asked:
		if m.Type != kind || m.Method != method {
			a.t.Fatalf("got %s %s, want %s %s", m.Type, m.Method, kind, method)
		}
		return m
	case <-time.After(5 * time.Second):
		a.t.Fatalf("no %s %s", kind, method)
	}
	return message{}
}

func code(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return fmt.Sprint(err)
}

func echo(name string) func(message) (any, *Error) {
	return func(m message) (any, *Error) { return name + string(m.Params), nil }
}

func TestRequestsReachTheRightInstance(t *testing.T) {
	b := startBridge(t, Options{})
	work := Instance{ID: "aaaa1111", Capabilities: []string{"say"}, Labels: map[string]string{"browser": "chrome", "profile": "Profile 1", "profile_name": "Work"}}
	home := Instance{ID: "bbbb2222", Capabilities: []string{"say"}, Labels: map[string]string{"browser": "chrome", "profile": "Default", "profile_name": "Home"}}
	b.join(work, echo("work"))
	b.join(home, echo("home"))
	for _, c := range []struct {
		target Target
		want   string
	}{
		{Target{ID: "aaaa"}, `"work1"`},
		{Target{Labels: map[string]string{"profile": "home"}}, `"home1"`},
		{Target{Labels: map[string]string{"profile": "Profile 1", "browser": "Chrome"}}, `"work1"`},
		{Target{}, CodeAmbiguous},
		{Target{Labels: map[string]string{"browser": "chrome"}}, CodeAmbiguous},
		{Target{Labels: map[string]string{"browser": "edge"}}, CodeNoInstance},
		{Target{App: "editor"}, CodeNoInstance},
	} {
		resp, err := b.Request(t.Context(), Request{Target: c.target, Method: "say", Params: json.RawMessage("1")})
		got := string(resp.Result)
		if err != nil {
			got = code(err)
		}
		if got != c.want {
			t.Errorf("%+v: %s, want %s", c.target, got, c.want)
		}
	}
	if _, err := b.Request(t.Context(), Request{Target: Target{ID: "aaaa"}, Method: "fly"}); code(err) != CodeUnsupported {
		t.Error(err)
	}
}

func TestManyAnswersOutOfOrder(t *testing.T) {
	b := startBridge(t, Options{})
	answer := func(name string) func(message) (any, *Error) {
		return func(m message) (any, *Error) {
			var n int
			json.Unmarshal(m.Params, &n)
			time.Sleep(time.Duration(50-n) * time.Millisecond)
			if n%7 == 0 {
				return nil, errf("odd", "%s %d", name, n)
			}
			return fmt.Sprint(name, n), nil
		}
	}
	b.join(Instance{ID: "one", Capabilities: []string{"x"}}, answer("one"))
	b.join(Instance{ID: "two", Capabilities: []string{"x"}}, answer("two"))
	var wg sync.WaitGroup
	for n := range 50 {
		for _, id := range []string{"one", "two"} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				resp, err := b.Request(t.Context(), Request{Target: Target{ID: id}, Method: "x", Params: json.RawMessage(fmt.Sprint(n))})
				if n%7 == 0 {
					if code(err) != "odd" || err.Error() != fmt.Sprint(id, " ", n) {
						t.Errorf("%s %d: %v", id, n, err)
					}
				} else if want := fmt.Sprintf("%q", fmt.Sprint(id, n)); string(resp.Result) != want {
					t.Errorf("got %s, want %s (%v)", resp.Result, want, err)
				}
			}()
		}
	}
	wg.Wait()
}

func TestTimeoutAndDisconnect(t *testing.T) {
	b := startBridge(t, Options{})
	hang := make(chan struct{})
	defer close(hang)
	a := b.join(Instance{ID: "one", Capabilities: []string{"x"}}, func(message) (any, *Error) { <-hang; return nil, nil })
	if _, err := b.Request(t.Context(), Request{Method: "x", Timeout: 50}); code(err) != CodeTimeout {
		t.Error(err)
	}
	a.expect("cancel", "")
	time.AfterFunc(50*time.Millisecond, func() { a.ws.CloseNow() })
	if _, err := b.Request(t.Context(), Request{Method: "x", Timeout: 5000}); code(err) != CodeDisconnected {
		t.Error(err)
	}
	b.eventually("it is known but not connected", func() bool {
		st, _ := b.Status(t.Context())
		return len(st.Instances) == 1 && !st.Instances[0].Connected
	})
}

func TestWhoMayConnect(t *testing.T) {
	b := startBridge(t, Options{})
	for _, origin := range []string{"", "https://example.com", "chrome-extension://other", testOrigin + ".example.com"} {
		if ws, err := b.dial(origin); err == nil {
			ws.CloseNow()
			t.Errorf("origin %q was let in", origin)
		}
	}
	ws, err := b.dial(testOrigin)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	challenge, _ := receive(t.Context(), ws)
	send(t.Context(), ws, message{Type: "auth", Nonce: NewID(), Proof: proof("wrong", "client", challenge.Nonce, NewID())})
	if m, err := receive(t.Context(), ws); err == nil {
		t.Errorf("a wrong proof got %+v", m)
	}

	get := func(change func(*http.Request)) int {
		r, _ := http.NewRequest(http.MethodGet, b.base+"/v1/status", nil)
		r.Header.Set("Authorization", "Bearer "+b.token)
		change(r)
		resp, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	for name, c := range map[string]struct {
		want   int
		change func(*http.Request)
	}{
		"the command line":    {200, func(*http.Request) {}},
		"no token":            {401, func(r *http.Request) { r.Header.Del("Authorization") }},
		"a wrong token":       {401, func(r *http.Request) { r.Header.Set("Authorization", "Bearer x") }},
		"a web page":          {401, func(r *http.Request) { r.Header.Set("Origin", b.base) }},
		"another name for us": {403, func(r *http.Request) { r.Host = "evil.example:" + r.URL.Port() }},
	} {
		if got := get(c.change); got != c.want {
			t.Errorf("%s: %d, want %d", name, got, c.want)
		}
	}
}

func TestAnotherProgramOnThePort(t *testing.T) {
	dir := t.TempDir()
	if _, err := Token(dir); err != nil {
		t.Fatal(err)
	}
	var sent []string
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	go http.Serve(l, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent = append(sent, r.Header.Get("Authorization"))
		fmt.Fprint(w, `{"proof": "0000", "version": "v1"}`)
	}))
	defer l.Close()
	WriteAddress(dir, Address{Port: l.Addr().(*net.TCPAddr).Port})
	if _, err := Dial(t.Context(), dir); !errors.Is(err, ErrNotRunning) {
		t.Errorf("took it for the server: %v", err)
	}
	if strings.Join(sent, "") != "" {
		t.Error("it was sent the token")
	}
}

func TestIdle(t *testing.T) {
	const idle = 400 * time.Millisecond
	stopped := func(b *bridge, within time.Duration) bool {
		select {
		case err := <-b.ended:
			if err != nil {
				t.Error(err)
			}
			return true
		case <-time.After(within):
			return false
		}
	}
	t.Run("connections and status are not work", func(t *testing.T) {
		started := time.Now()
		b := startBridge(t, Options{Idle: idle, Heartbeat: 20 * time.Millisecond})
		a := b.join(Instance{ID: "one"}, nil)
		go func() { // keeps coming back, and answers every ping
			for m := range a.asked {
				if m.Type == "ping" {
					send(t.Context(), a.ws, message{Type: "pong"})
					b.Status(t.Context())
				}
			}
		}()
		if !stopped(b, 10*idle) {
			t.Fatal("a connected add-on kept it up")
		}
		if d := time.Since(started); d < idle {
			t.Errorf("stopped after %s, before %s", d, idle)
		}
	})
	t.Run("a request and a stream are", func(t *testing.T) {
		b := startBridge(t, Options{Idle: idle})
		b.join(Instance{ID: "one", Capabilities: []string{"x", "listen"}}, func(m message) (any, *Error) {
			if m.Method == "x" {
				time.Sleep(3 * idle)
			}
			return "done", nil
		})
		if resp, err := b.Request(t.Context(), Request{Method: "x"}); err != nil || string(resp.Result) != `"done"` {
			t.Fatal(resp, err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		go b.Subscribe(ctx, Request{Method: "listen"}, func(StreamEvent) bool { return true })
		if stopped(b, 3*idle) {
			t.Fatal("stopped under an open stream")
		}
		cancel()
		if !stopped(b, 10*idle) {
			t.Fatal("never stopped after the stream")
		}
	})
	t.Run("0 is never", func(t *testing.T) {
		if b := startBridge(t, Options{}); stopped(b, idle) {
			t.Fatal("stopped")
		}
	})
}

func TestStreams(t *testing.T) {
	b := startBridge(t, Options{})
	subs := make(chan string, 10)
	a := b.join(Instance{ID: "one", Capabilities: []string{"listen"}}, func(m message) (any, *Error) {
		var p struct{ Sub, Say string }
		json.Unmarshal(m.Params, &p)
		if p.Say == "no" {
			return nil, errf("script", "refused")
		}
		subs <- p.Sub
		return nil, nil
	})
	stranger := b.join(Instance{ID: "two"}, nil)

	type result struct {
		lines []StreamEvent
		err   error
	}
	open := func(max int) (string, chan result) {
		done := make(chan result, 1)
		go func() {
			var r result
			r.err = b.Subscribe(t.Context(), Request{Target: Target{ID: "one"}, Method: "listen"}, func(ev StreamEvent) bool {
				r.lines = append(r.lines, ev)
				return len(r.lines) != max
			})
			done <- r
		}()
		sub := <-subs
		b.eventually("it is listed", func() bool {
			st, _ := b.Status(t.Context())
			for _, s := range st.Subscriptions {
				if s.ID == sub {
					return true
				}
			}
			return false
		})
		return sub, done
	}
	event := func(a *addOn, sub, data string) {
		send(t.Context(), a.ws, message{Type: "event", Sub: sub, Data: json.RawMessage(data)})
	}

	// Two streams do not mix, and the caller's leaving cleans up in the app.
	first, gotFirst := open(3)
	second, gotSecond := open(0)
	event(a, first, "1")
	event(a, second, "2")
	event(stranger, first, `"forged"`)
	event(a, first, "3")
	r := <-gotFirst
	if len(r.lines) != 3 || r.lines[0].Type != "listening" || string(r.lines[1].Data) != "1" || string(r.lines[2].Data) != "3" {
		t.Errorf("%+v", r)
	}
	if m := a.expect("request", "unlisten"); !strings.Contains(string(m.Params), first) {
		t.Errorf("cleaned up %s, want %s", m.Params, first)
	}

	// The app ends one; everything it sent before still arrives.
	event(a, second, "4")
	send(t.Context(), a.ws, message{Type: "end", Sub: second, Reason: "navigated"})
	r = <-gotSecond
	if n := len(r.lines); n != 4 || r.lines[n-1].Reason != "navigated" || string(r.lines[n-2].Data) != "4" {
		t.Errorf("%+v", r)
	}
	a.expect("request", "unlisten")

	// Another command ends one.
	third, gotThird := open(0)
	if ended, err := b.Unsubscribe(t.Context(), third[:6], false); err != nil || len(ended) != 1 || ended[0] != third {
		t.Error(ended, err)
	}
	if r = <-gotThird; r.lines[len(r.lines)-1].Reason != "unlisten" {
		t.Errorf("%+v", r)
	}
	a.expect("request", "unlisten")

	// It could not start.
	var last StreamEvent
	b.Subscribe(t.Context(), Request{Target: Target{ID: "one"}, Method: "listen", Params: json.RawMessage(`{"say": "no"}`)}, func(ev StreamEvent) bool { last = ev; return true })
	if last.Type != "end" || last.Error == nil || last.Error.Message != "refused" {
		t.Errorf("%+v", last)
	}
	a.expect("request", "unlisten")

	// The app goes away.
	_, gotFourth := open(0)
	a.ws.CloseNow()
	if r = <-gotFourth; r.lines[len(r.lines)-1].Reason != "disconnected" {
		t.Errorf("%+v", r)
	}
	b.eventually("no stream is left", func() bool { st, _ := b.Status(t.Context()); return len(st.Subscriptions) == 0 && st.Active == 0 })
}

func TestASlowReaderLosesEventsButIsTold(t *testing.T) {
	sub := &subscription{events: make(chan StreamEvent, 10)}
	for range 100 {
		sub.push(StreamEvent{Type: "event"})
	}
	for range 5 {
		<-sub.events
	}
	sub.push(StreamEvent{Type: "event", Reason: "after"})
	sub.finish(StreamEvent{Type: "end"})
	sub.push(StreamEvent{Type: "event", Reason: "too late"})
	seen, dropped, last := 5, 0, StreamEvent{}
	for ev := range sub.events {
		if ev.Type == "event" {
			seen++
		}
		dropped += ev.Count
		last = ev
	}
	if seen+dropped != 101 || last.Type != "end" {
		t.Errorf("%d seen, %d dropped, last %+v", seen, dropped, last)
	}
}

func TestReconnect(t *testing.T) {
	const window = 600 * time.Millisecond
	dir := t.TempDir()
	one := Instance{ID: "one", Capabilities: []string{"x"}, Labels: map[string]string{"profile": "A"}}
	two := Instance{ID: "two", Capabilities: []string{"x"}, Labels: map[string]string{"profile": "B"}}

	b := startBridge(t, Options{Dir: dir, Reconnect: window})
	b.join(one, echo("1"))
	b.join(two, echo("2"))
	if err := b.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
	<-b.ended

	// After a restart a request waits for the browsers to come back...
	b = startBridge(t, Options{Dir: dir, Reconnect: window})
	go func() {
		time.Sleep(100 * time.Millisecond)
		b.join(one, echo("1"))
		time.Sleep(200 * time.Millisecond)
		b.join(two, echo("2"))
	}()
	// ...and does not take the first one for the only one.
	if _, err := b.Request(t.Context(), Request{Method: "x", Wait: 3000}); code(err) != CodeAmbiguous {
		t.Errorf("got %v", err)
	}
	if err := b.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
	<-b.ended

	// If the other one stays away, the one that is there is meant.
	b = startBridge(t, Options{Dir: dir, Reconnect: window})
	b.join(one, echo("1"))
	if resp, err := b.Request(t.Context(), Request{Method: "x", Wait: 3000}); err != nil || resp.Instance.ID != "one" {
		t.Error(resp, err)
	}
	// The same instance again takes the place of its old connection.
	b.join(one, echo("again"))
	b.eventually("the new connection answers", func() bool {
		resp, err := b.Request(t.Context(), Request{Method: "x"})
		return err == nil && strings.HasPrefix(string(resp.Result), `"again`)
	})
	// A label that fits both does not mean the one that is back first either.
	if err := b.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
	<-b.ended
	one.Labels["browser"], two.Labels["browser"] = "chrome", "chrome"
	b = startBridge(t, Options{Dir: dir, Reconnect: window})
	b.join(one, echo("1"))
	b.join(two, echo("2"))
	if err := b.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
	<-b.ended
	b = startBridge(t, Options{Dir: dir, Reconnect: window})
	b.join(one, echo("1"))
	go func() {
		time.Sleep(200 * time.Millisecond)
		b.join(two, echo("2"))
	}()
	if _, err := b.Request(t.Context(), Request{Target: Target{Labels: map[string]string{"browser": "chrome"}}, Method: "x", Wait: 3000}); code(err) != CodeAmbiguous {
		t.Errorf("got %v", err)
	}
	// Nothing known matches, so nothing is waited for.
	started := time.Now()
	time.Sleep(window)
	if _, err := b.Request(t.Context(), Request{Target: Target{ID: "never"}, Method: "x", Wait: 10000}); code(err) != CodeNoInstance || time.Since(started) > 3*time.Second {
		t.Errorf("%v after %s", err, time.Since(started))
	}
}

// Which known add-ons a request waits for.
func TestExpected(t *testing.T) {
	const window = 500 * time.Millisecond
	dir := t.TempDir()
	alive := map[string]bool{"one": true, "two": true, "hand": true}
	opts := Options{Dir: dir, Reconnect: window, Alive: func(i Instance) bool { return alive[i.ID] }}
	one := Instance{ID: "one", Capabilities: []string{"x"}, Labels: map[string]string{"name": "chrome-work"}}
	two := Instance{ID: "two", Capabilities: []string{"x"}}
	hand := Instance{ID: "hand", Capabilities: []string{"x"}, Labels: map[string]string{"connect": "manual"}}
	restart := func(b *bridge) *bridge {
		t.Helper()
		if b != nil {
			if err := b.Shutdown(t.Context()); err != nil {
				t.Fatal(err)
			}
			<-b.ended
		}
		return startBridge(t, opts)
	}
	ask := func(b *bridge, target Target) (string, time.Duration) {
		started := time.Now()
		resp, err := b.Request(t.Context(), Request{Target: target, Method: "x", Wait: 50})
		if err != nil {
			return code(err), time.Since(started)
		}
		return resp.Instance.ID, time.Since(started)
	}
	b := restart(nil)
	b.join(one, echo("1"))
	b.join(two, echo("2"))
	b.join(hand, echo("3"))

	// By hand only: said at once, and nobody waits for it.
	b = restart(b)
	if got, d := ask(b, Target{ID: "hand"}); got != CodeManual || d > window/2 {
		t.Error(got, d)
	}
	b.join(one, echo("1"))
	if got, d := ask(b, Target{ID: "Chrome-Work"}); got != "one" || d > window/2 {
		t.Error("by name:", got, d)
	}
	// A browser that is closed is not waited for, one that runs is.
	if got, d := ask(b, Target{}); got != "one" || d < window/3 {
		t.Error("did not wait for the other:", got, d)
	}
	time.Sleep(window) // now "two" has had its time

	b = restart(b)
	b.join(one, echo("1"))
	if got, d := ask(b, Target{}); got != "one" || d > window/2 {
		t.Error("waited again for one that did not come the last time:", got, d)
	}
	b.join(two, echo("2")) // it is back
	alive["two"] = false
	b = restart(b)
	b.join(one, echo("1"))
	if got, d := ask(b, Target{}); got != "one" || d > window/2 {
		t.Error("waited for a closed browser:", got, d)
	}
	alive["two"] = true
	if got, d := ask(b, Target{ID: "two"}); got != CodeNoInstance || d < window/3 {
		t.Error("gave up on one that is expected:", got, d)
	}
}

func TestPairing(t *testing.T) {
	b := startBridge(t, Options{PairPage: func(w http.ResponseWriter, _ *http.Request, labels map[string]string) {
		fmt.Fprint(w, "setting up ", labels["profile"])
	}})
	get := func(url string) (int, string) {
		resp, err := http.Get(url)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		buf := make([]byte, 4096)
		n, _ := resp.Body.Read(buf)
		return resp.StatusCode, string(buf[:n])
	}
	session, url, err := b.Pair(t.Context(), map[string]string{"profile": "Work"})
	if err != nil {
		t.Fatal(err)
	}
	if status, text := get(url); status != 200 || text != "setting up Work" {
		t.Error(status, text)
	}
	if status, _ := get(b.base + "/setup?s=guess"); status != 404 {
		t.Error(status)
	}
	a := b.join(Instance{ID: "one", Labels: map[string]string{"browser": "chrome"}}, nil)
	if inst, err := b.WaitPaired(t.Context(), session, "", 50*time.Millisecond); err != nil || inst.Connected {
		t.Errorf("paired by itself: %+v %v", inst, err)
	}
	send(t.Context(), a.ws, message{Type: "pair", Session: session})
	inst, err := b.WaitPaired(t.Context(), session, "", 5*time.Second)
	if err != nil || inst.Labels["profile"] != "Work" || inst.Labels["browser"] != "chrome" {
		t.Errorf("%+v %v", inst, err)
	}
	if m := a.expect("paired", ""); m.Labels["profile"] != "Work" {
		t.Errorf("%+v", m)
	}
	time.AfterFunc(50*time.Millisecond, func() {
		send(t.Context(), a.ws, message{Type: "update", Instance: &Instance{Capabilities: []string{"exec"}}})
	})
	if inst, err := b.WaitPaired(t.Context(), session, "exec", 5*time.Second); err != nil || !inst.Can("exec") || inst.Labels["profile"] != "Work" {
		t.Errorf("%+v %v", inst, err)
	}
	if _, text := get(b.base + "/setup/status?s=" + session); !strings.Contains(text, `"exec"`) || strings.Contains(text, "Work") {
		t.Error(text)
	}
}

func TestAnOldAddOnIsToldToReloadOnce(t *testing.T) {
	b := startBridge(t, Options{Builds: map[string]string{"test": "new"}})
	ws, err := b.dial(testOrigin)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	challenge, _ := receive(t.Context(), ws)
	nonce := NewID()
	send(t.Context(), ws, message{Type: "auth", Nonce: nonce, Proof: proof(b.token, "client", challenge.Nonce, nonce)})
	receive(t.Context(), ws)
	send(t.Context(), ws, message{Type: "hello", Instance: &Instance{ID: "one", App: "test", Build: "old"}})
	if m, err := receive(t.Context(), ws); err != nil || m.Type != "reload" {
		t.Fatalf("%+v %v", m, err)
	}
	b.join(Instance{ID: "one", Build: "old"}, nil) // still old: loaded from elsewhere
}

func TestEnsure(t *testing.T) {
	dir := t.TempDir()
	var mu sync.Mutex
	started, trying := 0, 0
	count := func(n *int, by int) {
		mu.Lock()
		defer mu.Unlock()
		*n += by
	}
	start := func(version string) func() error {
		return func() error {
			count(&trying, 1)
			go func() {
				release, err := Lock(t.Context(), dir)
				count(&trying, -1)
				if err != nil {
					return
				}
				defer release()
				token, _ := Token(dir)
				l, _ := net.Listen("tcp", "127.0.0.1:0")
				count(&started, 1)
				s := NewServer(Options{Dir: dir, Token: token, Version: version})
				WriteAddress(dir, Address{Port: l.Addr().(*net.TCPAddr).Port, PID: os.Getpid()})
				s.Serve(context.Background(), l)
				RemoveAddress(dir, os.Getpid())
			}()
			return nil
		}
	}
	var wg sync.WaitGroup
	for range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := Ensure(t.Context(), dir, "v1", start("v1")); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	// A v1 server that still waits for the lock would take over from the one
	// that v2 stops below.
	for busy := true; busy; time.Sleep(5 * time.Millisecond) {
		mu.Lock()
		busy = trying > 0
		mu.Unlock()
	}
	mu.Lock()
	if started != 1 {
		t.Errorf("%d servers for ten first commands", started)
	}
	mu.Unlock()
	// Another aos version brings its own server.
	c, err := Ensure(t.Context(), dir, "v2", start("v2"))
	if err != nil {
		t.Fatal(err)
	}
	if st, err := c.Status(t.Context()); err != nil || st.Version != "v2" {
		t.Errorf("%+v %v", st, err)
	}
	c.Shutdown(t.Context())
	if _, err := Ensure(t.Context(), t.TempDir(), "v1", func() error { return errors.New("no program") }); err == nil {
		t.Error("no error")
	}
}

func TestStateFilesArePrivate(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	token, err := Token(dir)
	if err != nil {
		t.Fatal(err)
	}
	if again, _ := Token(dir); again != token || len(token) != 64 {
		t.Errorf("%q then %q", token, again)
	}
	WriteFile(filepath.Join(dir, "x"), []byte("1"))
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		info, _ := e.Info()
		if os.PathSeparator == '/' && info.Mode().Perm() != 0o600 {
			t.Errorf("%s is %v", e.Name(), info.Mode())
		}
	}
	if len(entries) != 2 {
		t.Errorf("left over: %v", entries)
	}
	os.WriteFile(filepath.Join(dir, "token"), []byte("short"), 0o600)
	if _, err := Token(dir); err == nil {
		t.Error("a damaged token was used")
	}
}
