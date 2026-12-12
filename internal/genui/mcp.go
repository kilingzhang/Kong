package genui

import (
	"context"
	"encoding/json"
)

// MCPEvent is what an MCP App page reports to its host: one JSON-RPC message
// from the app, or a host-level event such as a color-scheme change.
type MCPEvent struct {
	// Message is one JSON-RPC frame the app posted.
	Message json.RawMessage `json:"message,omitempty"`
	// Event names a host-level change that is not an app message.
	Event string `json:"event,omitempty"`
	// Appearance is the page's current color scheme: "light" or "dark".
	Appearance string `json:"appearance,omitempty"`
	// Active reports whether the page last saw user activation, which gates
	// actions that must follow a click in the app.
	Active bool `json:"active,omitempty"`
	// Width and Height are the frame's measured size in points.
	Width  float64 `json:"width,omitempty"`
	Height float64 `json:"height,omitempty"`
}

// MCPHandler runs the MCP App host bridge for one event and returns the JSON-RPC
// frames to hand back to the app.
type MCPHandler func(ctx context.Context, ev MCPEvent) []json.RawMessage

// MCPResponse is the body the card page receives for an MCP event.
type MCPResponse struct {
	Messages []json.RawMessage `json:"messages"`
}
