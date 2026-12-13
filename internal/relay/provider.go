// Package relay implements pluggable outbound MCP exposure providers for
// `aos serve mcp` (ADR 0007, issue #141). The first provider is Deemwar MCP
// Store (Spec 007 / Spec 009 outbound HTTPS Cloud Relay).
package relay

import "context"

// Endpoint describes the local guarded MCP Streamable HTTP server that a
// relay provider forwards incoming remote MCP JSON-RPC calls to.
type Endpoint struct {
	// URL is the full local MCP endpoint URL, e.g. "http://127.0.0.1:14320/mcp".
	URL string
	// Token is the local bearer token required by the guarded proxy.
	Token string
	// Groups lists the exposed command group allowlist (empty means all).
	Groups []string
	// ToolCount is the number of MCP tools exposed by the local server.
	ToolCount int
	// SkillURI is the MCP skill resource URI (e.g. "skill://aos/SKILL.md").
	SkillURI string
	// SkillText is the markdown content served for SkillURI.
	SkillText string
}

// Provider exposes a local guarded MCP endpoint through an outbound tunnel or
// relay without opening inbound ports.
type Provider interface {
	Name() string
	Run(ctx context.Context, target Endpoint) error
}
