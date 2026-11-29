package kongrpc

import (
	"kong/internal/agentproto"
)

// PluginOverlayPutInput is the RPC payload for `plugin.overlay.put`.
type PluginOverlayPutInput struct {
	PluginID    string                     `json:"plugin_id"`
	SessionID   string                     `json:"session_id"`
	ItemID      string                     `json:"item_id"`
	ContentHash string                     `json:"content_hash,omitempty"`
	Overlay     agentproto.TurnItemOverlay `json:"overlay"`
}

// PluginOverlayPutOutput acknowledges persistence of one item overlay.
type PluginOverlayPutOutput struct {
	Stored    bool                       `json:"stored"`
	PluginID  string                     `json:"plugin_id"`
	SessionID string                     `json:"session_id"`
	ItemID    string                     `json:"item_id"`
	Overlay   agentproto.TurnItemOverlay `json:"overlay"`
}

// PluginOverlayGetInput is the RPC payload for `plugin.overlay.get`.
type PluginOverlayGetInput struct {
	PluginID    string `json:"plugin_id"`
	ContentHash string `json:"content_hash"`
}

// PluginOverlayGetOutput returns a cached content-hash overlay if present.
type PluginOverlayGetOutput struct {
	Found   bool                        `json:"found"`
	Overlay *agentproto.TurnItemOverlay `json:"overlay,omitempty"`
}
