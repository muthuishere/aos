package appbridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// ErrNotRunning means no server answers for this state directory.
var ErrNotRunning = errors.New("the aos bridge server is not running")

const (
	startTimeout  = 10 * time.Second
	stopTimeout   = 5 * time.Second
	healthTimeout = 2 * time.Second
)

// Client talks to the server of one state directory.
type Client struct {
	token string
	base  string
	port  int
	ver   string
}

// Dial returns a client for the running server, or ErrNotRunning.
func Dial(ctx context.Context, dir string) (*Client, error) {
	a, ok := readAddress(dir)
	if !ok {
		return nil, ErrNotRunning
	}
	token, err := Token(dir)
	if err != nil {
		return nil, err
	}
	c := &Client{port: a.Port, token: token, base: fmt.Sprintf("http://127.0.0.1:%d", a.Port)}
	if c.ver, err = c.health(ctx); err != nil {
		return nil, ErrNotRunning
	}
	return c, nil
}

// Ensure returns a client for the running server, starting one with start if
// there is none. A server of another aos version is replaced when it has
// nothing to do.
func Ensure(ctx context.Context, dir, version string, start func() error) (*Client, error) {
	c, err := Dial(ctx, dir)
	if err == nil && c.ver != version {
		if st, e := c.Status(ctx); e == nil && st.Active == 0 && c.Shutdown(ctx) == nil {
			err = ErrNotRunning
		}
	}
	if err == nil {
		return c, nil
	}
	if !errors.Is(err, ErrNotRunning) {
		return nil, err
	}
	if err := start(); err != nil {
		return nil, fmt.Errorf("could not start the aos bridge server: %w", err)
	}
	for until := time.Now().Add(startTimeout); time.Now().Before(until); time.Sleep(25 * time.Millisecond) {
		if c, err = Dial(ctx, dir); err == nil {
			return c, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	return nil, fmt.Errorf("the aos bridge server did not start in %s", startTimeout)
}

// health checks that the server knows the token before it is sent to it.
func (c *Client) health(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, healthTimeout)
	defer cancel()
	nonce := NewID()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/v1/health?nonce="+nonce, nil)
	if err != nil {
		return "", err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var body struct {
		Proof   string `json:"proof"`
		Version string `json:"version"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&body); err != nil {
		return "", err
	}
	if !sameProof(body.Proof, proof(c.token, "health", nonce)) {
		return "", errors.New("another program answers on the aos bridge port")
	}
	return body.Version, nil
}

func (c *Client) do(ctx context.Context, method, path string, body any) (*http.Response, error) {
	var payload []byte
	if body != nil {
		var err error
		if payload, err = json.Marshal(body); err != nil {
			return nil, err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		text, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("aos bridge server: %s", strings.TrimSpace(string(text)))
	}
	return resp, nil
}

func (c *Client) call(ctx context.Context, method, path string, body, out any) error {
	resp, err := c.do(ctx, method, path, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// WriteConfig hands the server's port and the token to save, so a command can
// tell an add-on where the server is.
func (c *Client) WriteConfig(save func(port int, token string) error) error {
	return save(c.port, c.token)
}

// Status asks the server about itself. It does not count as work.
func (c *Client) Status(ctx context.Context) (Status, error) {
	var st Status
	return st, c.call(ctx, http.MethodGet, "/v1/status", nil, &st)
}

// Shutdown stops the server and waits until it answers no more.
func (c *Client) Shutdown(ctx context.Context) error {
	if err := c.call(ctx, http.MethodPost, "/v1/shutdown", nil, nil); err != nil {
		return err
	}
	for until := time.Now().Add(stopTimeout); time.Now().Before(until); time.Sleep(25 * time.Millisecond) {
		if _, err := c.health(ctx); err != nil {
			return ctx.Err()
		}
	}
	return fmt.Errorf("the aos bridge server did not stop in %s", stopTimeout)
}

// Request sends one request and returns the answer. The error is an *Error
// when the server or the app refused.
func (c *Client) Request(ctx context.Context, req Request) (Response, error) {
	var resp Response
	if err := c.call(ctx, http.MethodPost, "/v1/request", req, &resp); err != nil {
		return resp, err
	}
	if resp.Error != nil {
		return resp, resp.Error
	}
	return resp, nil
}

// Subscribe opens a stream and calls each for every line, until the stream
// ends, the context ends, or each returns false.
func (c *Client) Subscribe(ctx context.Context, req Request, each func(StreamEvent) bool) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	resp, err := c.do(ctx, http.MethodPost, "/v1/subscribe", req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	dec := json.NewDecoder(resp.Body)
	for {
		var ev StreamEvent
		if err := dec.Decode(&ev); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return errf(CodeDisconnected, "the stream broke off: %v", err)
		}
		if !each(ev) || ev.Type == "end" {
			return nil
		}
	}
}

// Unsubscribe ends streams by id prefix, or all of them.
func (c *Client) Unsubscribe(ctx context.Context, id string, all bool) ([]string, error) {
	var out struct {
		Ended []string `json:"ended"`
	}
	err := c.call(ctx, http.MethodPost, "/v1/unsubscribe", map[string]any{"id": id, "all": all}, &out)
	return out.Ended, err
}

// Pair opens a setup session and returns its id and page.
func (c *Client) Pair(ctx context.Context, labels map[string]string) (session, url string, err error) {
	var out struct {
		Session string `json:"session"`
		URL     string `json:"url"`
	}
	err = c.call(ctx, http.MethodPost, "/v1/pair", labels, &out)
	return out.Session, out.URL, err
}

// WaitPaired waits until the add-on of a setup session is connected and has
// the capability. When the time is over it returns what there is.
func (c *Client) WaitPaired(ctx context.Context, session, capability string, timeout time.Duration) (Instance, error) {
	var inst Instance
	err := c.call(ctx, http.MethodPost, "/v1/pair/wait", map[string]any{
		"session": session, "capability": capability, "timeout_ms": timeout.Milliseconds(),
	}, &inst)
	return inst, err
}

// Forget drops an instance from the list of known ones.
func (c *Client) Forget(ctx context.Context, id string) error {
	return c.call(ctx, http.MethodPost, "/v1/forget", map[string]string{"id": id}, nil)
}
