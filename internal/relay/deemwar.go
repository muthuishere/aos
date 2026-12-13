package relay

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	DefaultAPI  = "https://mcpconsoleapi.deemwar.com"
	DefaultName = "aos"
)

// ErrRevoked is returned when the Deemwar MCP Store explicitly revokes the
// device credentials. Local stored credentials are cleared before returning.
var ErrRevoked = errors.New("device revoked in Deemwar MCP Store")

var revocationCodes = []string{
	"device_revoked",
	"owner_removed",
	"token_revoked",
	"refresh_reuse_detected",
}

// PairURI represents a parsed `deemwar-mcp://pair?api=...&code=...&name=...`
// link or bare pairing code.
type PairURI struct {
	API  string
	Code string
	Name string
}

// ParsePairURI parses either a `deemwar-mcp://pair?...` URI or a bare pair code.
func ParsePairURI(raw, fallbackAPI, fallbackName string) (PairURI, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return PairURI{}, errors.New("pairing code or URI is required")
	}
	if fallbackAPI == "" {
		fallbackAPI = DefaultAPI
	}
	if fallbackName == "" {
		fallbackName = DefaultName
	}
	if !strings.Contains(s, "://") {
		if len(s) < 4 || strings.ContainsAny(s, " \t\r\n") {
			return PairURI{}, errors.New("invalid pairing code")
		}
		api := strings.TrimRight(fallbackAPI, "/")
		if err := validateAPIURL(api); err != nil {
			return PairURI{}, err
		}
		return PairURI{API: api, Code: s, Name: fallbackName}, nil
	}
	u, err := url.Parse(s)
	if err != nil {
		return PairURI{}, fmt.Errorf("invalid pairing URI: %w", err)
	}
	if !strings.EqualFold(u.Scheme, "deemwar-mcp") {
		return PairURI{}, fmt.Errorf("unsupported pairing URI scheme %q (want deemwar-mcp)", u.Scheme)
	}
	q := u.Query()
	code := strings.TrimSpace(q.Get("code"))
	if code == "" {
		return PairURI{}, errors.New("pairing URI missing code parameter")
	}
	api := strings.TrimSpace(q.Get("api"))
	if api == "" {
		api = fallbackAPI
	}
	api = strings.TrimRight(api, "/")
	if err := validateAPIURL(api); err != nil {
		return PairURI{}, err
	}
	name := strings.TrimSpace(q.Get("name"))
	if name == "" {
		name = fallbackName
	}
	return PairURI{API: api, Code: code, Name: name}, nil
}

func validateAPIURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return fmt.Errorf("invalid API URL %q", raw)
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return nil
	case "http":
		host := u.Hostname()
		if host == "127.0.0.1" || host == "localhost" || host == "::1" {
			return nil
		}
		return fmt.Errorf("API URL must use https (got %q)", raw)
	default:
		return fmt.Errorf("unsupported API URL scheme %q", u.Scheme)
	}
}

// Exchange trades a one-time pairing code for revocable device credentials
// and saves them into store.
func Exchange(ctx context.Context, httpClient *http.Client, store Store, pair PairURI, device, appVersion string) (*Config, error) {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 15 * time.Second}
	}
	if device == "" {
		device, _ = os.Hostname()
	}
	if device == "" {
		device = "desktop"
	}
	payload := map[string]any{
		"code":        pair.Code,
		"device":      device,
		"kind":        "desktop",
		"app_version": appVersion,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, pair.API+"/v1/relayed-mcp/pair/exchange", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("pairing request failed: %w", err)
	}
	defer resp.Body.Close()
	respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		msg := extractErrorMessage(respBytes)
		return nil, fmt.Errorf("pairing failed (%d): %s", resp.StatusCode, msg)
	}
	var cfg Config
	if err := json.Unmarshal(respBytes, &cfg); err != nil {
		return nil, fmt.Errorf("invalid pairing response: %w", err)
	}
	if cfg.Token == "" || cfg.RelayURL == "" {
		return nil, errors.New("invalid pairing response: missing token or relay URL")
	}
	cfg.API = pair.API
	cfg.RelayURL = strings.TrimRight(cfg.RelayURL, "/")
	cfg.RefreshURL = strings.TrimRight(cfg.RefreshURL, "/")
	if cfg.Name == "" {
		cfg.Name = pair.Name
	}
	cfg.Device = device
	if store != nil {
		if err := store.Save(&cfg); err != nil {
			return nil, fmt.Errorf("save relay credentials: %w", err)
		}
	}
	return &cfg, nil
}

// StatusEvent is emitted to DeemwarProvider.OnEvent for logging/observability.
type StatusEvent struct {
	State   string // connecting, online, reconnecting, revoked, disconnected
	Message string
	URL     string
}

// DeemwarProvider implements Provider for Deemwar MCP Store (Spec 007/009).
type DeemwarProvider struct {
	Store      Store
	Device     string
	AppVersion string
	HTTPClient *http.Client
	OnEvent    func(StatusEvent)

	// BaseBackoff overrides the initial reconnect delay (default 1s, for tests).
	BaseBackoff time.Duration

	mu          sync.Mutex
	cur         *Config
	refreshMu   sync.Mutex
	pushSeq     atomic.Int64
	inflightMu  sync.Mutex
	inflight    map[string]context.CancelFunc
	idemMu      sync.Mutex
	idemCache   map[string]idemEntry
}

type idemEntry struct {
	expires time.Time
	result  json.RawMessage
}

func (p *DeemwarProvider) Name() string { return "deemwar" }

func (p *DeemwarProvider) httpClient() *http.Client {
	if p.HTTPClient != nil {
		return p.HTTPClient
	}
	return &http.Client{Timeout: 40 * time.Second}
}

func (p *DeemwarProvider) emit(state, msg, publicURL string) {
	if p.OnEvent != nil {
		p.OnEvent(StatusEvent{State: state, Message: msg, URL: publicURL})
	}
}

func (p *DeemwarProvider) getConfig() *Config {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cur == nil {
		return nil
	}
	cp := *p.cur
	return &cp
}

func (p *DeemwarProvider) setConfig(cfg *Config) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if cfg == nil {
		p.cur = nil
		return
	}
	cp := *cfg
	p.cur = &cp
}

func (p *DeemwarProvider) nextBackoff(attempt int) time.Duration {
	base := p.BaseBackoff
	if base <= 0 {
		base = time.Second
	}
	shift := attempt
	if shift > 5 {
		shift = 5
	}
	d := base << shift
	maxD := 30 * time.Second
	if base < 100*time.Millisecond {
		maxD = base * 8
	}
	if d > maxD {
		d = maxD
	}
	// +/- 20% jitter
	jitter := time.Duration(float64(d) * 0.2 * (rand.Float64()*2 - 1))
	if d+jitter < 10*time.Millisecond {
		return 10 * time.Millisecond
	}
	return d + jitter
}

// Run connects outbound to Deemwar MCP Store and forwards MCP calls to target
// until ctx is cancelled or the device is explicitly revoked.
func (p *DeemwarProvider) Run(ctx context.Context, target Endpoint) error {
	if p.Store == nil {
		return errors.New("relay store is required")
	}
	cfg, err := p.Store.Load()
	if err != nil {
		return err
	}
	p.setConfig(cfg)
	p.inflight = make(map[string]context.CancelFunc)
	p.idemCache = make(map[string]idemEntry)
	defer p.cancelAllInflight()

	attempt := 0
	connectedOnce := false
	for ctx.Err() == nil {
		cur := p.getConfig()
		if cur == nil {
			return ErrRevoked
		}
		if !connectedOnce {
			p.emit("connecting", "", cur.URL)
		} else {
			p.emit("reconnecting", "", cur.URL)
		}

		sid, status, err := p.openSession(ctx, cur, target)
		if ctx.Err() != nil {
			break
		}
		if status == http.StatusUnauthorized {
			if _, rerr := p.tryRefresh(ctx, cur.Token); rerr != nil {
				if errors.Is(rerr, ErrRevoked) {
					return ErrRevoked
				}
				p.emit("reconnecting", rerr.Error(), cur.URL)
				sleepCtx(ctx, p.nextBackoff(attempt))
				attempt++
				continue
			}
			continue
		}
		if err != nil {
			p.emit("reconnecting", err.Error(), cur.URL)
			sleepCtx(ctx, p.nextBackoff(attempt))
			attempt++
			continue
		}

		connectedOnce = true
		attempt = 0
		p.emit("online", "", cur.URL)
		var afterSeq int64

		for ctx.Err() == nil {
			pollCfg := p.getConfig()
			if pollCfg == nil {
				return ErrRevoked
			}
			if isExpiringSoon(pollCfg.ExpiresAt) {
				if _, rerr := p.tryRefresh(ctx, pollCfg.Token); errors.Is(rerr, ErrRevoked) {
					return ErrRevoked
				}
				pollCfg = p.getConfig()
				if pollCfg == nil {
					return ErrRevoked
				}
			}

			code, lines, perr := p.pollEvents(ctx, pollCfg, sid, afterSeq)
			if ctx.Err() != nil {
				break
			}
			if perr != nil {
				p.emit("reconnecting", perr.Error(), pollCfg.URL)
				sleepCtx(ctx, p.nextBackoff(attempt))
				attempt++
				break
			}

			switch code {
			case http.StatusOK:
				attempt = 0
				for _, line := range lines {
					line = strings.TrimSpace(line)
					if line == "" {
						continue
					}
					var ev relayEvent
					if json.Unmarshal([]byte(line), &ev) != nil {
						continue
					}
					if ev.Seq > afterSeq {
						afterSeq = ev.Seq
					}
					switch ev.Type {
					case "call":
						if ev.Method == "mcp" {
							p.handleCallAsync(ctx, sid, target, ev)
						}
					case "cancel":
						p.cancelInflight(ev.ID)
					}
				}
			case http.StatusUnauthorized:
				// Refresh token in place and keep the active session open.
				if _, rerr := p.tryRefresh(ctx, pollCfg.Token); rerr != nil {
					if errors.Is(rerr, ErrRevoked) {
						return ErrRevoked
					}
					p.emit("reconnecting", rerr.Error(), pollCfg.URL)
					sleepCtx(ctx, p.nextBackoff(attempt))
					attempt++
				}
			case http.StatusNotFound:
				// Session expired or replaced: back off slightly and reopen.
				sleepCtx(ctx, p.nextBackoff(attempt))
				attempt++
				goto reopen
			default:
				p.emit("reconnecting", fmt.Sprintf("poll error (%d)", code), pollCfg.URL)
				sleepCtx(ctx, p.nextBackoff(attempt))
				attempt++
				goto reopen
			}
		}
	reopen:
	}

	p.emit("disconnected", "", "")
	return ctx.Err()
}

type relayEvent struct {
	Type   string          `json:"type"`
	ID     string          `json:"id"`
	Seq    int64           `json:"seq"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

type callParams struct {
	Who      string          `json:"who"`
	Voice    bool            `json:"voice"`
	Deadline string          `json:"deadline"`
	Body     json.RawMessage `json:"body"`
}

func (p *DeemwarProvider) openSession(ctx context.Context, cfg *Config, target Endpoint) (string, int, error) {
	device := p.Device
	if device == "" {
		device = cfg.Device
	}
	if device == "" {
		device, _ = os.Hostname()
	}
	scopes := target.Groups
	if scopes == nil {
		scopes = []string{}
	}
	hello := map[string]any{
		"type":        "hello",
		"protocol":    1,
		"name":        cfg.Name,
		"device":      device,
		"kind":        "desktop",
		"app_version": p.AppVersion,
		"scopes":      scopes,
		"capabilities_summary": map[string]any{
			"tools":  target.ToolCount,
			"groups": scopes,
		},
		"sharing": true,
		"publish": true,
	}
	body, err := json.Marshal(hello)
	if err != nil {
		return "", 0, err
	}
	reqCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, cfg.RelayURL+"/session", bytes.NewReader(body))
	if err != nil {
		return "", 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+cfg.Token)
	resp, err := p.httpClient().Do(req)
	if err != nil {
		return "", 0, err
	}
	defer resp.Body.Close()
	respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode == http.StatusUnauthorized {
		return "", http.StatusUnauthorized, errors.New("unauthorized")
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return "", resp.StatusCode, fmt.Errorf("session failed (%d): %s", resp.StatusCode, extractErrorMessage(respBytes))
	}
	var out struct {
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal(respBytes, &out); err != nil || out.SessionID == "" {
		return "", resp.StatusCode, errors.New("missing session_id in relay response")
	}
	return out.SessionID, resp.StatusCode, nil
}

func (p *DeemwarProvider) pollEvents(ctx context.Context, cfg *Config, sid string, afterSeq int64) (int, []string, error) {
	u := fmt.Sprintf("%s/events?session=%s&after=%d", cfg.RelayURL, url.QueryEscape(sid), afterSeq)
	reqCtx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, u, nil)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+cfg.Token)
	req.Header.Set("Accept", "application/x-ndjson")
	resp, err := p.httpClient().Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		return resp.StatusCode, nil, nil
	}
	var lines []string
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 0, 64<<10), 4<<20)
	for sc.Scan() {
		lines = append(lines, sc.Text())
	}
	if err := sc.Err(); err != nil && !errors.Is(err, io.EOF) {
		return resp.StatusCode, lines, err
	}
	return resp.StatusCode, lines, nil
}

// tryRefresh serializes token refresh and only clears credentials on explicit
// revocation codes, preserving them across 409 conflicts and transient errors.
func (p *DeemwarProvider) tryRefresh(ctx context.Context, failedToken string) (*Config, error) {
	p.refreshMu.Lock()
	defer p.refreshMu.Unlock()

	cur := p.getConfig()
	if cur == nil {
		return nil, ErrRevoked
	}
	if failedToken != "" && cur.Token != failedToken {
		return cur, nil
	}
	refreshURL := cur.RefreshURL
	if refreshURL == "" {
		refreshURL = strings.TrimRight(cur.API, "/") + "/v1/relayed-mcp/device/token/refresh"
	}
	bearer := cur.RefreshToken
	if bearer == "" {
		bearer = cur.Token
	}

	reqCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, refreshURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+bearer)
	resp, err := p.httpClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		errCode := extractErrorCode(respBytes)
		if isExplicitRevocation(errCode) {
			p.setConfig(nil)
			_ = p.Store.Clear()
			p.emit("revoked", fmt.Sprintf("Device revoked in MCP Store (%s)", errCode), "")
			return nil, ErrRevoked
		}
		return nil, fmt.Errorf("refresh rejected (%d: %s)", resp.StatusCode, errCode)
	}
	if resp.StatusCode == http.StatusConflict {
		return nil, errors.New("refresh conflict (409), will retry")
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, fmt.Errorf("refresh failed (%d)", resp.StatusCode)
	}

	var refreshed struct {
		Token        string `json:"token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresAt    string `json:"expires_at"`
		URL          string `json:"url"`
	}
	if err := json.Unmarshal(respBytes, &refreshed); err != nil {
		return nil, err
	}
	next := *cur
	if refreshed.Token != "" {
		next.Token = refreshed.Token
	}
	if refreshed.RefreshToken != "" {
		next.RefreshToken = refreshed.RefreshToken
	}
	if refreshed.ExpiresAt != "" {
		next.ExpiresAt = refreshed.ExpiresAt
	}
	if refreshed.URL != "" {
		next.URL = refreshed.URL
	}
	p.setConfig(&next)
	_ = p.Store.Save(&next)
	return &next, nil
}

func (p *DeemwarProvider) handleCallAsync(parentCtx context.Context, sid string, target Endpoint, ev relayEvent) {
	callCtx, cancel := context.WithCancel(parentCtx)
	if ev.ID != "" {
		p.inflightMu.Lock()
		p.inflight[ev.ID] = cancel
		p.inflightMu.Unlock()
	}

	go func() {
		defer func() {
			cancel()
			if ev.ID != "" {
				p.inflightMu.Lock()
				delete(p.inflight, ev.ID)
				p.inflightMu.Unlock()
			}
		}()

		var params callParams
		_ = json.Unmarshal(ev.Params, &params)
		bodyBytes := unwrapBody(params.Body)

		var reply map[string]any
		if isPastDeadline(params.Deadline) {
			reply = map[string]any{
				"type":   "result",
				"id":     ev.ID,
				"result": jsonRPCErr(extractRPCID(bodyBytes), -32005, "call deadline expired", map[string]any{"notRun": true}),
			}
		} else {
			res, err := p.dispatchMCP(callCtx, target, bodyBytes)
			if callCtx.Err() != nil {
				return
			}
			if err != nil {
				reply = map[string]any{
					"type":  "result",
					"id":    ev.ID,
					"error": err.Error(),
				}
			} else {
				reply = map[string]any{
					"type":   "result",
					"id":     ev.ID,
					"result": json.RawMessage(res),
				}
			}
		}

		if callCtx.Err() != nil {
			return
		}
		line, err := json.Marshal(reply)
		if err != nil {
			return
		}
		p.pushWithRetry(parentCtx, sid, append(line, '\n'))
	}()
}

func (p *DeemwarProvider) dispatchMCP(ctx context.Context, target Endpoint, body []byte) (json.RawMessage, error) {
	var rpc struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Method  string          `json:"method"`
		Params  json.RawMessage `json:"params"`
	}
	if err := json.Unmarshal(body, &rpc); err == nil {
		// Spec 009: serve embedded SKILL.md via resources/* and skills/* directly.
		if handled, res := p.handleSkillMethod(rpc.ID, rpc.Method, rpc.Params, target); handled {
			return res, nil
		}
		// Spec 007: honor _meta["com.deemwar/idempotencyKey"] deduplication.
		if idemKey := extractIdempotencyKey(rpc.Params); idemKey != "" {
			if cached, ok := p.getIdem(idemKey); ok {
				return cached, nil
			}
			res, err := p.forwardToLocalMCP(ctx, target, body, rpc.Method)
			if err == nil {
				p.putIdem(idemKey, res)
			}
			return res, err
		}
	}
	return p.forwardToLocalMCP(ctx, target, body, rpc.Method)
}

func (p *DeemwarProvider) handleSkillMethod(id json.RawMessage, method string, params json.RawMessage, target Endpoint) (bool, json.RawMessage) {
	if target.SkillURI == "" || target.SkillText == "" {
		return false, nil
	}
	switch method {
	case "resources/list":
		res := map[string]any{
			"jsonrpc": "2.0",
			"id":      rpcIDOrNull(id),
			"result": map[string]any{
				"resources": []map[string]any{{
					"uri":         target.SkillURI,
					"name":        "AOS Agent Skill",
					"description": "Authoritative usage guide for AOS desktop tools",
					"mimeType":    "text/markdown",
				}},
			},
		}
		b, _ := json.Marshal(res)
		return true, b
	case "resources/read":
		var pReq struct {
			URI string `json:"uri"`
		}
		_ = json.Unmarshal(params, &pReq)
		if pReq.URI != target.SkillURI {
			b, _ := json.Marshal(jsonRPCErr(rpcIDOrNull(id), -32002, "resource not found: "+pReq.URI, map[string]any{"notRun": true}))
			return true, b
		}
		res := map[string]any{
			"jsonrpc": "2.0",
			"id":      rpcIDOrNull(id),
			"result": map[string]any{
				"contents": []map[string]any{{
					"uri":      target.SkillURI,
					"mimeType": "text/markdown",
					"text":     target.SkillText,
				}},
			},
		}
		b, _ := json.Marshal(res)
		return true, b
	case "skills/list":
		res := map[string]any{
			"jsonrpc": "2.0",
			"id":      rpcIDOrNull(id),
			"result": map[string]any{
				"skills": []map[string]any{{
					"uri":         target.SkillURI,
					"name":        "aos",
					"description": "Authoritative usage guide for AOS desktop tools",
				}},
			},
		}
		b, _ := json.Marshal(res)
		return true, b
	case "skills/read":
		var pReq struct {
			URI string `json:"uri"`
		}
		_ = json.Unmarshal(params, &pReq)
		if pReq.URI != "" && pReq.URI != target.SkillURI {
			b, _ := json.Marshal(jsonRPCErr(rpcIDOrNull(id), -32002, "skill not found: "+pReq.URI, map[string]any{"notRun": true}))
			return true, b
		}
		res := map[string]any{
			"jsonrpc": "2.0",
			"id":      rpcIDOrNull(id),
			"result": map[string]any{
				"uri":      target.SkillURI,
				"mimeType": "text/markdown",
				"text":     target.SkillText,
			},
		}
		b, _ := json.Marshal(res)
		return true, b
	}
	return false, nil
}

func (p *DeemwarProvider) forwardToLocalMCP(ctx context.Context, target Endpoint, body []byte, method string) (json.RawMessage, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target.URL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if target.Token != "" {
		req.Header.Set("Authorization", "Bearer "+target.Token)
	}
	resp, err := p.httpClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, fmt.Errorf("local MCP returned %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	out := extractStreamableHTTPJSON(resp.Header.Get("Content-Type"), raw)
	if method == "tools/list" && target.SkillURI != "" {
		out = attachSkillMeta(out, target.SkillURI)
	}
	return out, nil
}

func extractStreamableHTTPJSON(contentType string, raw []byte) json.RawMessage {
	if strings.Contains(strings.ToLower(contentType), "text/event-stream") {
		sc := bufio.NewScanner(bytes.NewReader(raw))
		sc.Buffer(make([]byte, 0, 64<<10), 8<<20)
		var last []byte
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if strings.HasPrefix(line, "data:") {
				d := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
				if d != "" && json.Valid([]byte(d)) {
					last = []byte(d)
				}
			}
		}
		if len(last) > 0 {
			return json.RawMessage(last)
		}
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return json.RawMessage(`{}`)
	}
	return json.RawMessage(trimmed)
}

func attachSkillMeta(raw json.RawMessage, skillURI string) json.RawMessage {
	var msg map[string]any
	if err := json.Unmarshal(raw, &msg); err != nil {
		return raw
	}
	res, ok := msg["result"].(map[string]any)
	if !ok {
		return raw
	}
	tools, ok := res["tools"].([]any)
	if !ok {
		return raw
	}
	for _, item := range tools {
		t, ok := item.(map[string]any)
		if !ok {
			continue
		}
		meta, _ := t["_meta"].(map[string]any)
		if meta == nil {
			meta = map[string]any{}
		}
		meta["com.deemwar/skills"] = []string{skillURI}
		t["_meta"] = meta

		// Spec 009: populate annotations.readOnlyHint when not already set.
		if _, hasAnn := t["annotations"]; !hasAnn {
			name, _ := t["name"].(string)
			t["annotations"] = map[string]any{
				"readOnlyHint": isReadOnlyToolName(name),
			}
		}
	}
	out, err := json.Marshal(msg)
	if err != nil {
		return raw
	}
	return out
}

func isReadOnlyToolName(name string) bool {
	if name == "" {
		return false
	}
	readOnlyPrefixes := []string{
		"battery_", "display_", "disk_", "font_", "permission_", "version", "doctor",
		"ocr_", "find_", "color_", "window_list", "window_get", "window_active",
		"process_list", "service_list", "network_", "clipboard_get", "clipboard_history",
		"file_read", "file_list", "file_stat", "file_search", "file_recent",
		"app_list", "tab_list", "tab_read", "audio_output_get", "audio_input_get",
		"bluetooth_list", "media_status", "focus_status", "appearance_get",
		"capture_screen", "capture_window",
	}
	for _, p := range readOnlyPrefixes {
		if name == p || strings.HasPrefix(name, p) {
			return true
		}
	}
	for _, suffix := range []string{"_list", "_get", "_status", "_info", "_read", "_check", "_show"} {
		if strings.HasSuffix(name, suffix) {
			return true
		}
	}
	return false
}

func (p *DeemwarProvider) pushWithRetry(ctx context.Context, sid string, payload []byte) {
	seq := p.pushSeq.Add(1)
	cfg1 := p.getConfig()
	if cfg1 == nil {
		return
	}
	code := p.doPush(ctx, cfg1, sid, seq, payload)
	if code == http.StatusUnauthorized && ctx.Err() == nil {
		fresh, err := p.tryRefresh(ctx, cfg1.Token)
		if err != nil || fresh == nil {
			return
		}
		_ = p.doPush(ctx, fresh, sid, seq, payload)
	}
}

func (p *DeemwarProvider) doPush(ctx context.Context, cfg *Config, sid string, seq int64, payload []byte) int {
	reqCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	u := fmt.Sprintf("%s/push?session=%s&seq=%d", cfg.RelayURL, url.QueryEscape(sid), seq)
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, u, bytes.NewReader(payload))
	if err != nil {
		return 0
	}
	req.Header.Set("Content-Type", "application/x-ndjson")
	req.Header.Set("Authorization", "Bearer "+cfg.Token)
	resp, err := p.httpClient().Do(req)
	if err != nil {
		return 0
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	return resp.StatusCode
}

func (p *DeemwarProvider) cancelInflight(id string) {
	if id == "" {
		return
	}
	p.inflightMu.Lock()
	cancel, ok := p.inflight[id]
	delete(p.inflight, id)
	p.inflightMu.Unlock()
	if ok {
		cancel()
	}
}

func (p *DeemwarProvider) cancelAllInflight() {
	p.inflightMu.Lock()
	for id, cancel := range p.inflight {
		cancel()
		delete(p.inflight, id)
	}
	p.inflightMu.Unlock()
}

func (p *DeemwarProvider) getIdem(key string) (json.RawMessage, bool) {
	p.idemMu.Lock()
	defer p.idemMu.Unlock()
	now := time.Now()
	if e, ok := p.idemCache[key]; ok {
		if now.Before(e.expires) {
			return e.result, true
		}
		delete(p.idemCache, key)
	}
	return nil, false
}

func (p *DeemwarProvider) putIdem(key string, res json.RawMessage) {
	p.idemMu.Lock()
	defer p.idemMu.Unlock()
	now := time.Now()
	for k, v := range p.idemCache {
		if now.After(v.expires) {
			delete(p.idemCache, k)
		}
	}
	p.idemCache[key] = idemEntry{expires: now.Add(5 * time.Minute), result: res}
}

func unwrapBody(raw json.RawMessage) []byte {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return []byte(`{}`)
	}
	if trimmed[0] == '"' {
		var s string
		if json.Unmarshal(trimmed, &s) == nil {
			return []byte(s)
		}
	}
	return trimmed
}

func extractRPCID(body []byte) any {
	var obj struct {
		ID any `json:"id"`
	}
	if json.Unmarshal(body, &obj) == nil {
		return obj.ID
	}
	return nil
}

func rpcIDOrNull(id json.RawMessage) any {
	if len(bytes.TrimSpace(id)) == 0 {
		return nil
	}
	var v any
	if json.Unmarshal(id, &v) == nil {
		return v
	}
	return nil
}

func extractIdempotencyKey(params json.RawMessage) string {
	var p struct {
		Meta map[string]any `json:"_meta"`
	}
	if json.Unmarshal(params, &p) != nil || p.Meta == nil {
		return ""
	}
	if v, ok := p.Meta["com.deemwar/idempotencyKey"].(string); ok {
		return strings.TrimSpace(v)
	}
	return ""
}

func jsonRPCErr(id any, code int, msg string, data map[string]any) map[string]any {
	errObj := map[string]any{
		"code":    code,
		"message": msg,
	}
	if data != nil {
		errObj["data"] = data
	}
	return map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"error":   errObj,
	}
}

func isPastDeadline(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return false
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		t, err = time.Parse(time.RFC3339, s)
		if err != nil {
			return false
		}
	}
	return time.Now().After(t)
}

func isExpiringSoon(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return false
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		t, err = time.Parse(time.RFC3339, s)
		if err != nil {
			return false
		}
	}
	return time.Now().Add(2 * time.Minute).After(t)
}

func extractErrorCode(body []byte) string {
	trimmed := strings.TrimSpace(string(body))
	if trimmed == "" {
		return ""
	}
	var obj struct {
		Code  string `json:"code"`
		Error string `json:"error"`
	}
	if json.Unmarshal([]byte(trimmed), &obj) == nil {
		if obj.Code != "" {
			return strings.ToLower(obj.Code)
		}
		if obj.Error != "" {
			return strings.ToLower(obj.Error)
		}
	}
	if len(trimmed) > 80 {
		trimmed = trimmed[:80]
	}
	return strings.ToLower(trimmed)
}

func extractErrorMessage(body []byte) string {
	trimmed := strings.TrimSpace(string(body))
	var obj struct {
		Error   string `json:"error"`
		Message string `json:"message"`
	}
	if json.Unmarshal([]byte(trimmed), &obj) == nil {
		if obj.Error != "" {
			return obj.Error
		}
		if obj.Message != "" {
			return obj.Message
		}
	}
	if len(trimmed) > 160 {
		return trimmed[:160]
	}
	return trimmed
}

func isExplicitRevocation(code string) bool {
	if code == "" {
		return false
	}
	for _, r := range revocationCodes {
		if strings.Contains(code, r) {
			return true
		}
	}
	return false
}

func sleepCtx(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}
