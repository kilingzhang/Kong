package agentproto

// MemoryCitationSource describes the verified file and preview on the server host.
type MemoryCitationSource struct {
	Path      string `json:"path,omitempty"`
	Excerpt   string `json:"excerpt,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
}
