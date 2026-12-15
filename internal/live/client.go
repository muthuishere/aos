package live

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// ErrNoSession: no live session is running.
var ErrNoSession = errors.New("no live session is running (start one with `aos live start --observe`)")

// List returns running sessions, oldest first, removing entries whose
// session no longer answers.
func List() ([]Entry, error) {
	dir, err := Dir()
	if err != nil {
		return nil, err
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	var out []Entry
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		var e Entry
		if json.Unmarshal(raw, &e) != nil || e.Addr == "" {
			continue
		}
		if !ping(e) {
			if !pidAlive(e.PID) {
				_ = os.Remove(f)
			}
			continue
		}
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StartedMs < out[j].StartedMs })
	return out, nil
}

// Find picks the session with id, or the only one running.
func Find(id string) (Entry, error) {
	all, err := List()
	if err != nil {
		return Entry{}, err
	}
	if id != "" {
		for _, e := range all {
			if e.ID == id {
				return e, nil
			}
		}
		return Entry{}, fmt.Errorf("no live session %q is running", id)
	}
	switch len(all) {
	case 0:
		return Entry{}, ErrNoSession
	case 1:
		return all[0], nil
	}
	ids := make([]string, len(all))
	for i, e := range all {
		ids[i] = e.ID
	}
	return Entry{}, fmt.Errorf("%d live sessions are running (%s); pick one with --session=<id>", len(all), strings.Join(ids, ", "))
}

func ping(e Entry) bool {
	c := http.Client{Timeout: 700 * time.Millisecond}
	req, _ := http.NewRequest("GET", "http://"+e.Addr+"/status", nil)
	req.Header.Set("Authorization", "Bearer "+e.Token)
	resp, err := c.Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == 200
}

// APIError is a refusal from the session, with its HTTP status.
type APIError struct {
	Status  int
	Message string
}

func (e *APIError) Error() string { return e.Message }

// Call sends one request to the session and returns the raw body.
func Call(e Entry, method, path string, body any, timeout time.Duration) ([]byte, http.Header, error) {
	var rd io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, nil, err
		}
		rd = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, "http://"+e.Addr+path, rd)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+e.Token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	c := http.Client{Timeout: timeout}
	resp, err := c.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("the live session did not answer: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, nil, err
	}
	if resp.StatusCode >= 400 {
		var m struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(raw, &m)
		if m.Error == "" {
			m.Error = strings.TrimSpace(string(raw))
		}
		return raw, resp.Header, &APIError{Status: resp.StatusCode, Message: m.Error}
	}
	return raw, resp.Header, nil
}

// EStop stops every session without needing its help: it asks each to
// stop, then kills any whose process is still there. Returns how many
// sessions it found.
func EStop() (int, error) {
	dir, err := Dir()
	if err != nil {
		return 0, err
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	n := 0
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		var e Entry
		if json.Unmarshal(raw, &e) != nil {
			_ = os.Remove(f)
			continue
		}
		n++
		_, _, _ = Call(e, "POST", "/stop", map[string]any{}, 300*time.Millisecond)
		deadline := time.Now().Add(800 * time.Millisecond)
		for time.Now().Before(deadline) && pidAlive(e.PID) {
			time.Sleep(50 * time.Millisecond)
		}
		if e.PID > 0 && e.PID != os.Getpid() && pidAlive(e.PID) {
			if p, err := os.FindProcess(e.PID); err == nil {
				_ = p.Kill()
			}
		}
		_ = os.Remove(f)
	}
	return n, nil
}
