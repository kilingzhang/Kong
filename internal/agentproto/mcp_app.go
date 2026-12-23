package agentproto

import "encoding/json"

// McpAppMeta marks a completed MCP tool call whose result carries an MCP App
// UI. The fields mirror what Codex reports for the call, plus the input and
// result so the card host can hand them to the app after it initializes.
type McpAppMeta struct {
	Server        string `json:"server,omitempty"`
	Tool          string `json:"tool,omitempty"`
	ResourceURI   string `json:"resource_uri,omitempty"`
	DisplayMode   string `json:"display_mode,omitempty"`
	EnvironmentID string `json:"environment_id,omitempty"`
	// ReadOnly is the tool's declared readOnlyHint; calls an app makes to a
	// tool that is not read-only ask the user first.
	ReadOnly bool `json:"read_only,omitempty"`
	// Arguments and Result are the call's JSON input and MCP result object,
	// bounded by the driver. Omitted when they cannot be represented.
	Arguments json.RawMessage `json:"arguments,omitempty"`
	Result    json.RawMessage `json:"result,omitempty"`
	// ResultOmitted reports that the result did not fit the message limit.
	ResultOmitted bool `json:"result_omitted,omitempty"`
	// Snapshot reports that the server stored the app document with the item,
	// so the card can be shown without the provider session.
	Snapshot bool `json:"snapshot,omitempty"`
}

// Clone returns a deep copy.
func (m *McpAppMeta) Clone() *McpAppMeta {
	if m == nil {
		return nil
	}
	cp := *m
	cp.Arguments = CloneRawMessage(m.Arguments)
	cp.Result = CloneRawMessage(m.Result)
	return &cp
}

// CloneRawMessage copies raw JSON.
func CloneRawMessage(raw json.RawMessage) json.RawMessage {
	if raw == nil {
		return nil
	}
	return append(json.RawMessage(nil), raw...)
}

// McpAppDocumentInput asks for the stored MCP App document of a tool item.
// Server, ResourceURI and EnvironmentID let the server take a snapshot when
// one was never stored.
type McpAppDocumentInput struct {
	SessionID     string `json:"session_id"`
	ItemID        string `json:"item_id"`
	Server        string `json:"server,omitempty"`
	ResourceURI   string `json:"resource_uri,omitempty"`
	EnvironmentID string `json:"environment_id,omitempty"`
}

// McpAppDocument is the document and reference metadata a card renders.
type McpAppDocument struct {
	Server        string          `json:"server"`
	Tool          string          `json:"tool"`
	ResourceURI   string          `json:"resource_uri"`
	Title         string          `json:"title,omitempty"`
	DisplayMode   string          `json:"display_mode,omitempty"`
	HTML          string          `json:"html"`
	CSP           json.RawMessage `json:"csp,omitempty"`
	Permissions   json.RawMessage `json:"permissions,omitempty"`
	PrefersBorder *bool           `json:"prefers_border,omitempty"`
	ToolInput     json.RawMessage `json:"tool_input,omitempty"`
	ToolResult    json.RawMessage `json:"tool_result,omitempty"`
	ReadOnly      bool            `json:"read_only,omitempty"`
}

// McpAppCallToolInput asks the provider to run one tool on the app's server.
type McpAppCallToolInput struct {
	SessionID     string          `json:"session_id"`
	ItemID        string          `json:"item_id"`
	Server        string          `json:"server"`
	EnvironmentID string          `json:"environment_id,omitempty"`
	Tool          string          `json:"tool"`
	Arguments     json.RawMessage `json:"arguments,omitempty"`
}

// McpAppReadResourceInput asks the provider for one resource of the app's
// server.
type McpAppReadResourceInput struct {
	SessionID     string `json:"session_id"`
	ItemID        string `json:"item_id"`
	Server        string `json:"server"`
	EnvironmentID string `json:"environment_id,omitempty"`
	URI           string `json:"uri"`
}

// McpAppToolInfoInput asks what one tool of the app's server looks like.
type McpAppToolInfoInput struct {
	SessionID string `json:"session_id"`
	ItemID    string `json:"item_id"`
	Server    string `json:"server"`
	Name      string `json:"name"`
}

// McpAppToolInfo is a tool definition as an app sees it through its host.
type McpAppToolInfo struct {
	Callable bool            `json:"callable"`
	ReadOnly bool            `json:"read_only"`
	Title    string          `json:"title,omitempty"`
	Tool     json.RawMessage `json:"tool,omitempty"`
}

// ModelContextInput sets what a card tells the agent on its next turn. An
// empty Text removes the note.
type ModelContextInput struct {
	SessionID string `json:"session_id"`
	Key       string `json:"key"`
	Text      string `json:"text"`
}
