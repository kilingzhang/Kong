package agentproto

// HookTrustStatus describes whether a provider hook configuration is trusted to run.
type HookTrustStatus string

const (
	HookTrustManaged   HookTrustStatus = "managed"
	HookTrustTrusted   HookTrustStatus = "trusted"
	HookTrustUntrusted HookTrustStatus = "untrusted"
	HookTrustModified  HookTrustStatus = "modified"
)

// HookInfo describes one configured hook returned by provider.hooks.list.
type HookInfo struct {
	Key           string          `json:"key"`
	EventName     string          `json:"event_name"`
	HandlerType   string          `json:"handler_type"`
	Command       string          `json:"command,omitempty"`
	Matcher       string          `json:"matcher,omitempty"`
	StatusMessage string          `json:"status_message,omitempty"`
	Source        string          `json:"source"`
	SourcePath    string          `json:"source_path"`
	PluginID      string          `json:"plugin_id,omitempty"`
	Server        string          `json:"server,omitempty"`
	Tool          string          `json:"tool,omitempty"`
	Enabled       bool            `json:"enabled"`
	IsManaged     bool            `json:"is_managed"`
	CurrentHash   string          `json:"current_hash,omitempty"`
	TrustStatus   HookTrustStatus `json:"trust_status"`
	TimeoutSec    uint64          `json:"timeout_sec,omitempty"`
	Async         bool            `json:"async,omitempty"`
}

// HooksErrorInfo describes a hook configuration load or parse error for a cwd.
type HooksErrorInfo struct {
	Path    string `json:"path,omitempty"`
	Message string `json:"message"`
}

// HooksListEntry groups discovered hooks, warnings, and errors for one cwd.
type HooksListEntry struct {
	Cwd      string           `json:"cwd"`
	Hooks    []HookInfo       `json:"hooks"`
	Warnings []string         `json:"warnings,omitempty"`
	Errors   []HooksErrorInfo `json:"errors,omitempty"`
}

// HooksListResult is the normalized payload returned by provider.hooks.* RPCs.
type HooksListResult struct {
	Driver string           `json:"driver"`
	Data   []HooksListEntry `json:"data"`
}

// HookTrustTarget identifies one hook key and optional hash pin to trust.
type HookTrustTarget struct {
	Key         string `json:"key"`
	CurrentHash string `json:"current_hash,omitempty"`
}
