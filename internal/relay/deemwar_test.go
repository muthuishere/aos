package relay

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestParsePairURI(t *testing.T) {
	p, err := ParsePairURI("deemwar-mcp://pair?api=https://mcpconsoleapi.deemwar.com&code=ABCD1234&name=my-mac", "", "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if p.API != "https://mcpconsoleapi.deemwar.com" || p.Code != "ABCD1234" || p.Name != "my-mac" {
		t.Fatalf("got %+v", p)
	}

	p2, err := ParsePairURI("CODE9999", "http://127.0.0.1:8080/", "work")
	if err != nil {
		t.Fatalf("bare code failed: %v", err)
	}
	if p2.API != "http://127.0.0.1:8080" || p2.Code != "CODE9999" || p2.Name != "work" {
		t.Fatalf("got %+v", p2)
	}

	if _, err := ParsePairURI("deemwar-mcp://pair?api=http://evil.example.com&code=ABCD1234", "", ""); err == nil {
		t.Fatal("expected error for non-HTTPS remote API URL")
	}
	if _, err := ParsePairURI("https://example.com/pair?code=ABCD", "", ""); err == nil {
		t.Fatal("expected error for wrong URI scheme")
	}
	if _, err := ParsePairURI("deemwar-mcp://pair?name=aos", "", ""); err == nil {
		t.Fatal("expected error for missing code")
	}
}

func TestFileStoreRoundTrip(t *testing.T) {
	dir := t.TempDir()
	store := &FileStore{Path: filepath.Join(dir, "deemwar-relay.json")}
	if _, err := store.Load(); !errors.Is(err, ErrNotPaired) {
		t.Fatalf("want ErrNotPaired, got %v", err)
	}
	cfg := &Config{
		API:          "https://mcpconsoleapi.deemwar.com",
		Token:        "tok_1",
		RefreshToken: "ref_1",
		Tenant:       "acme",
		Name:         "aos",
		URL:          "https://mcp.deemwar.com/acme/aos",
		RelayURL:     "https://relay.deemwar.com",
	}
	if err := store.Save(cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(store.Path)
		if err != nil {
			t.Fatalf("Stat: %v", err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("want 0600 perms, got %o", perm)
		}
	}
	loaded, err := store.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if loaded.Token != "tok_1" || loaded.URL != cfg.URL {
		t.Fatalf("loaded mismatch: %+v", loaded)
	}
	if err := store.Clear(); err != nil {
		t.Fatalf("Clear: %v", err)
	}
	if _, err := store.Load(); !errors.Is(err, ErrNotPaired) {
		t.Fatalf("after Clear want ErrNotPaired, got %v", err)
	}
}

func TestExchangeAndRelayEndToEnd(t *testing.T) {
	const localToken = "local-secret-token-123456"
	var localCalls atomic.Int32

	// Mock guarded local MCP endpoint (enforces local bearer token).
	localMCP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+localToken {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		var req struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
			Params struct {
				Name string `json:"name"`
			} `json:"params"`
		}
		_ = json.Unmarshal(raw, &req)
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "tools/list":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"tools": []map[string]any{{"name": "battery_status", "description": "battery"}},
				},
			})
		case "tools/call":
			n := localCalls.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"content": []map[string]any{{"type": "text", "text": "battery 99%"}},
					"callNum": n,
				},
			})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{}})
		}
	}))
	defer localMCP.Close()

	// Collect pushed results from the relay client.
	var pushedMu sync.Mutex
	pushed := map[string]map[string]any{}
	allDone := make(chan struct{})
	const expectedPushes = 6

	var relayServer *httptest.Server
	var pollCount atomic.Int32
	relayServer = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/relayed-mcp/pair/exchange":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["kind"] != "desktop" || body["code"] != "PAIR42" {
				http.Error(w, `{"error":"bad_code"}`, http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"token":         "dev_tok_1",
				"refresh_token": "dev_ref_1",
				"expires_at":    time.Now().Add(30 * time.Minute).UTC().Format(time.RFC3339),
				"tenant":        "deemwar",
				"name":          "my-mac",
				"url":           "https://mcp.deemwar.com/deemwar/my-mac",
				"relay":         relayServer.URL + "/relay",
				"refresh":       relayServer.URL + "/v1/relayed-mcp/device/token/refresh",
			})
		case "/relay/session":
			if r.Header.Get("Authorization") != "Bearer dev_tok_1" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"session_id": "sess-1"})
		case "/relay/events":
			if pollCount.Add(1) == 1 {
				past := time.Now().Add(-10 * time.Second).UTC().Format(time.RFC3339)
				events := []map[string]any{
					{"type": "call", "id": "c1", "seq": 1, "method": "mcp", "params": map[string]any{
						"who":  "alice",
						"body": map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"},
					}},
					{"type": "call", "id": "c2", "seq": 2, "method": "mcp", "params": map[string]any{
						"who": "alice",
						"body": map[string]any{
							"jsonrpc": "2.0", "id": 2, "method": "tools/call",
							"params": map[string]any{
								"name":  "battery_status",
								"_meta": map[string]any{"com.deemwar/idempotencyKey": "idem-1"},
							},
						},
					}},
					{"type": "call", "id": "c3", "seq": 3, "method": "mcp", "params": map[string]any{
						"who":      "alice",
						"deadline": past,
						"body":     map[string]any{"jsonrpc": "2.0", "id": 3, "method": "tools/call", "params": map[string]any{"name": "battery_status"}},
					}},
					{"type": "call", "id": "c4", "seq": 4, "method": "mcp", "params": map[string]any{
						"body": map[string]any{"jsonrpc": "2.0", "id": 4, "method": "resources/read", "params": map[string]any{"uri": "skill://aos/SKILL.md"}},
					}},
					{"type": "call", "id": "c5", "seq": 5, "method": "mcp", "params": map[string]any{
						"body": map[string]any{"jsonrpc": "2.0", "id": 5, "method": "skills/list"},
					}},
				}
				w.Header().Set("Content-Type", "application/x-ndjson")
				for _, ev := range events {
					b, _ := json.Marshal(ev)
					_, _ = w.Write(append(b, '\n'))
				}
				return
			}
			if pollCount.Load() == 2 {
				// Wait briefly so c2 populates idempotency cache, then send duplicate c6 with same key.
				time.Sleep(80 * time.Millisecond)
				ev := map[string]any{"type": "call", "id": "c6", "seq": 6, "method": "mcp", "params": map[string]any{
					"who": "alice",
					"body": map[string]any{
						"jsonrpc": "2.0", "id": 6, "method": "tools/call",
						"params": map[string]any{
							"name":  "battery_status",
							"_meta": map[string]any{"com.deemwar/idempotencyKey": "idem-1"},
						},
					},
				}}
				w.Header().Set("Content-Type", "application/x-ndjson")
				b, _ := json.Marshal(ev)
				_, _ = w.Write(append(b, '\n'))
				return
			}
			// Idle poll until test cancels context.
			<-r.Context().Done()
		case "/relay/push":
			raw, _ := io.ReadAll(r.Body)
			for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
				if line == "" {
					continue
				}
				var msg map[string]any
				if json.Unmarshal([]byte(line), &msg) == nil {
					if id, _ := msg["id"].(string); id != "" {
						pushedMu.Lock()
						pushed[id] = msg
						n := len(pushed)
						pushedMu.Unlock()
						if n == expectedPushes {
							select {
							case <-allDone:
							default:
								close(allDone)
							}
						}
					}
				}
			}
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	defer relayServer.Close()

	store := &FileStore{Path: filepath.Join(t.TempDir(), "relay.json")}
	pair, err := ParsePairURI("PAIR42", relayServer.URL, "my-mac")
	if err != nil {
		t.Fatalf("ParsePairURI: %v", err)
	}
	cfg, err := Exchange(context.Background(), relayServer.Client(), store, pair, "test-host", "0.21.0")
	if err != nil {
		t.Fatalf("Exchange: %v", err)
	}
	if cfg.URL != "https://mcp.deemwar.com/deemwar/my-mac" {
		t.Fatalf("unexpected url: %s", cfg.URL)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	provider := &DeemwarProvider{
		Store:       store,
		Device:      "test-host",
		AppVersion:  "0.21.0",
		HTTPClient:  relayServer.Client(),
		BaseBackoff: 10 * time.Millisecond,
	}
	runErr := make(chan error, 1)
	go func() {
		runErr <- provider.Run(ctx, Endpoint{
			URL:       localMCP.URL,
			Token:     localToken,
			Groups:    []string{"battery"},
			ToolCount: 1,
			SkillURI:  "skill://aos/SKILL.md",
			SkillText: "# AOS Skill\nUse aos tools.",
		})
	}()

	select {
	case <-allDone:
		cancel()
	case <-ctx.Done():
		t.Fatalf("timed out waiting for %d pushed replies", expectedPushes)
	}
	<-runErr

	pushedMu.Lock()
	defer pushedMu.Unlock()

	// 1. tools/list has _meta["com.deemwar/skills"] and annotations.readOnlyHint attached.
	c1Bytes, _ := json.Marshal(pushed["c1"])
	if !strings.Contains(string(c1Bytes), "skill://aos/SKILL.md") || !strings.Contains(string(c1Bytes), `"readOnlyHint":true`) {
		t.Fatalf("tools/list missing skill meta or readOnlyHint: %s", c1Bytes)
	}
	// 2. battery_status called through local guarded MCP, and c6 was deduplicated by idempotencyKey.
	if got := localCalls.Load(); got != 1 {
		t.Fatalf("expected exactly 1 local tools/call (c6 deduped, c3 expired), got %d", got)
	}
	c2Bytes, _ := json.Marshal(pushed["c2"])
	if !strings.Contains(string(c2Bytes), "battery 99%") {
		t.Fatalf("c2 missing battery output: %s", c2Bytes)
	}
	// 3. Expired deadline returned -32005 with data.notRun=true.
	c3Bytes, _ := json.Marshal(pushed["c3"])
	if !strings.Contains(string(c3Bytes), `"notRun":true`) || !strings.Contains(string(c3Bytes), `-32005`) {
		t.Fatalf("c3 missing notRun/-32005: %s", c3Bytes)
	}
	// 4. resources/read served SKILL.md.
	c4Bytes, _ := json.Marshal(pushed["c4"])
	if !strings.Contains(string(c4Bytes), "Use aos tools.") {
		t.Fatalf("c4 missing SKILL.md text: %s", c4Bytes)
	}
	// 5. skills/list returned skill://aos/SKILL.md.
	c5Bytes, _ := json.Marshal(pushed["c5"])
	if !strings.Contains(string(c5Bytes), "skill://aos/SKILL.md") {
		t.Fatalf("c5 missing skill URI: %s", c5Bytes)
	}
}

func TestRefreshInPlaceAndExplicitRevocation(t *testing.T) {
	var sessionOpens atomic.Int32
	var refreshCalls atomic.Int32
	var eventsCalls atomic.Int32

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/relay/session":
			sessionOpens.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{"session_id": "sess-keep"})
		case "/relay/events":
			n := eventsCalls.Add(1)
			if n == 1 {
				// First poll triggers 401 -> refresh returns 409 (must preserve creds!).
				http.Error(w, "expired", http.StatusUnauthorized)
				return
			}
			if n == 2 {
				// Second poll triggers 401 -> refresh succeeds with tok_2.
				http.Error(w, "expired", http.StatusUnauthorized)
				return
			}
			if n == 3 {
				if r.Header.Get("Authorization") != "Bearer tok_2" {
					t.Errorf("want refreshed token tok_2, got %s", r.Header.Get("Authorization"))
				}
				// Third poll triggers 401 -> refresh returns explicit device_revoked.
				http.Error(w, "revoked", http.StatusUnauthorized)
				return
			}
			<-r.Context().Done()
		case "/refresh":
			c := refreshCalls.Add(1)
			switch c {
			case 1:
				http.Error(w, `{"code":"conflict"}`, http.StatusConflict)
			case 2:
				_ = json.NewEncoder(w).Encode(map[string]any{
					"token":         "tok_2",
					"refresh_token": "ref_2",
					"expires_at":    time.Now().Add(30 * time.Minute).UTC().Format(time.RFC3339),
				})
			default:
				http.Error(w, `{"code":"device_revoked"}`, http.StatusUnauthorized)
			}
		}
	}))
	defer srv.Close()

	store := &FileStore{Path: filepath.Join(t.TempDir(), "relay.json")}
	_ = store.Save(&Config{
		API:          srv.URL,
		Token:        "tok_1",
		RefreshToken: "ref_1",
		RelayURL:     srv.URL + "/relay",
		RefreshURL:   srv.URL + "/refresh",
		Name:         "aos",
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	p := &DeemwarProvider{
		Store:       store,
		HTTPClient:  srv.Client(),
		BaseBackoff: 10 * time.Millisecond,
	}
	err := p.Run(ctx, Endpoint{URL: "http://127.0.0.1:1"})
	if !errors.Is(err, ErrRevoked) {
		t.Fatalf("want ErrRevoked, got %v", err)
	}
	if got := sessionOpens.Load(); got != 1 {
		t.Fatalf("expected session to stay open across in-place refresh (1 open), got %d", got)
	}
	if _, lerr := store.Load(); !errors.Is(lerr, ErrNotPaired) {
		t.Fatalf("expected credentials cleared on explicit revocation, got %v", lerr)
	}
}

func TestCancelEventCancelsInflightCall(t *testing.T) {
	started := make(chan struct{})
	cancelled := make(chan struct{})
	localMCP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		close(started)
		<-r.Context().Done()
		close(cancelled)
	}))

	var pollN atomic.Int32
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/relay/session":
			_ = json.NewEncoder(w).Encode(map[string]any{"session_id": "sess-c"})
		case "/relay/events":
			n := pollN.Add(1)
			w.Header().Set("Content-Type", "application/x-ndjson")
			if n == 1 {
				_, _ = w.Write([]byte(`{"type":"call","id":"slow-1","seq":1,"method":"mcp","params":{"body":{"jsonrpc":"2.0","id":1,"method":"tools/call"}}}` + "\n"))
				return
			}
			if n == 2 {
				select {
				case <-started:
				case <-r.Context().Done():
					return
				}
				_, _ = w.Write([]byte(`{"type":"cancel","id":"slow-1","seq":2}` + "\n"))
				return
			}
			<-r.Context().Done()
		}
	}))

	store := &FileStore{Path: filepath.Join(t.TempDir(), "relay.json")}
	_ = store.Save(&Config{API: srv.URL, Token: "tok", RelayURL: srv.URL + "/relay", Name: "aos"})

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	runDone := make(chan struct{})
	p := &DeemwarProvider{Store: store, HTTPClient: &http.Client{Timeout: 5 * time.Second}, BaseBackoff: 10 * time.Millisecond}
	go func() {
		_ = p.Run(ctx, Endpoint{URL: localMCP.URL})
		close(runDone)
	}()

	defer func() {
		cancel()
		<-runDone
		srv.Close()
		localMCP.Close()
	}()

	select {
	case <-cancelled:
	case <-ctx.Done():
		t.Fatal("timed out waiting for inflight call cancellation")
	}
}
