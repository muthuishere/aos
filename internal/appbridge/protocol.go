// Package appbridge is a small server on 127.0.0.1 that lets `aos` commands ask
// an add-on running inside another app to do something (ADR 0009). The add-on
// opens one WebSocket per app instance (for a browser: per profile), says who
// it is and what it can do, and answers requests. The server only matches
// requests to instances and results to requests: it knows nothing about
// browsers.
//
// The first command starts the server, later ones reuse it, and it stops by
// itself after a while without work.
package appbridge

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"
)

// Instance is one running copy of an add-on, such as one browser profile.
type Instance struct {
	ID           string            `json:"id"`
	App          string            `json:"app"`
	Build        string            `json:"build,omitempty"`
	Capabilities []string          `json:"capabilities,omitempty"`
	Labels       map[string]string `json:"labels,omitempty"`
	Connected    bool              `json:"connected"`
	LastSeen     time.Time         `json:"last_seen"`
	// Missing: the last server waited for it long enough and it did not come,
	// so it is not waited for again until it has connected.
	Missing bool `json:"missing,omitempty"`
	// Expected: it should connect by itself soon. Only the running server knows.
	Expected bool `json:"expected,omitempty"`
	// Unwatched: Options.Alive said it was not running while it was connected,
	// so for this one it cannot tell.
	Unwatched bool `json:"unwatched,omitempty"`
}

// Manual reports whether the instance connects only when a person says so.
func (i Instance) Manual() bool { return i.Labels["connect"] == "manual" }

// Can reports whether the instance declared a capability.
func (i Instance) Can(name string) bool {
	for _, c := range i.Capabilities {
		if c == name {
			return true
		}
	}
	return false
}

// Target picks an instance. ID is its name, its ID, or the start of its ID as
// it is shown (shortID characters or more, so that it is not taken for a name).
type Target struct {
	App string `json:"app,omitempty"`
	ID  string `json:"id,omitempty"`
}

const shortID = 8

// Error is a failure with a code the caller can act on.
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Stack   string `json:"stack,omitempty"`
}

func (e *Error) Error() string { return e.Message }

func errf(code, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

// Error codes the server itself produces. Add-ons add their own.
const (
	CodeNoInstance   = "no_instance"  // nothing matching is connected
	CodeManual       = "manual"       // the instance connects only by hand
	CodeAmbiguous    = "ambiguous"    // several instances match
	CodeDisconnected = "disconnected" // the app went away before it answered
	CodeTimeout      = "timeout"
	CodeUnsupported  = "unsupported" // the instance lacks the capability
	CodeBadRequest   = "bad_request"
)

// message is every frame on the WebSocket, in both directions.
type message struct {
	Type string `json:"type"`

	// challenge, auth, welcome
	Nonce string `json:"nonce,omitempty"`
	Proof string `json:"proof,omitempty"`

	// hello, update
	Instance *Instance `json:"instance,omitempty"`

	// request, response, cancel
	ID     string          `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *Error          `json:"error,omitempty"`

	// event, end
	Sub    string          `json:"sub,omitempty"`
	Event  string          `json:"event,omitempty"`
	Data   json.RawMessage `json:"data,omitempty"`
	Reason string          `json:"reason,omitempty"`
}

// Request is one question for one instance.
type Request struct {
	Target  Target          `json:"target"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
	Timeout int64           `json:"timeout_ms,omitempty"` // for the answer
	Wait    int64           `json:"wait_ms,omitempty"`    // for the instance to connect
}

// Response is the answer to a Request.
type Response struct {
	OK       bool            `json:"ok"`
	Result   json.RawMessage `json:"result,omitempty"`
	Error    *Error          `json:"error,omitempty"`
	Instance *Instance       `json:"instance,omitempty"`
}

// StreamEvent is one line of a subscription.
type StreamEvent struct {
	Type   string          `json:"type"` // listening, event, error, dropped, end
	Sub    string          `json:"sub,omitempty"`
	Data   json.RawMessage `json:"data,omitempty"`
	Count  int             `json:"count,omitempty"` // of dropped events
	Reason string          `json:"reason,omitempty"`
	Error  *Error          `json:"error,omitempty"`
}

// Subscription is a stream that is open now.
type Subscription struct {
	ID       string    `json:"id"`
	Instance string    `json:"instance"`
	Since    time.Time `json:"since"`
}

// Status is what the server says about itself.
type Status struct {
	Version       string         `json:"version"`
	PID           int            `json:"pid"`
	Port          int            `json:"port"`
	Started       time.Time      `json:"started"`
	IdleSeconds   int            `json:"idle_seconds"`
	IdleLimit     int            `json:"idle_limit_seconds"`
	Active        int            `json:"active"`
	Instances     []Instance     `json:"instances"`
	Subscriptions []Subscription `json:"subscriptions"`
}

// proof shows knowledge of the token without sending it. role keeps an answer
// given for one purpose from being replayed for another.
func proof(token, role string, nonces ...string) string {
	mac := hmac.New(sha256.New, []byte(token))
	mac.Write([]byte(role))
	for _, n := range nonces {
		mac.Write([]byte(":" + n))
	}
	return hex.EncodeToString(mac.Sum(nil))
}

func sameProof(a, b string) bool { return hmac.Equal([]byte(a), []byte(b)) }

// NewID is 16 random bytes in hex.
func NewID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err) // no randomness, no security: do not go on
	}
	return hex.EncodeToString(b)
}
