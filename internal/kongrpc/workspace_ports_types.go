package kongrpc

// WorkspacePortEntry describes a TCP port currently listening inside a project workspace.
type WorkspacePortEntry struct {
	PID     int    `json:"pid"`
	Port    int    `json:"port"`
	Command string `json:"command"`
	// SessionID is the chat that started the program, and ServiceID its
	// managed service. Both are empty for what a person started.
	SessionID string `json:"session_id,omitempty"`
	ServiceID string `json:"service_id,omitempty"`
}

type WorkspacePortsListInput struct {
	RootPath string `json:"root_path"`
	// SessionID asks for the servers of one chat: what it started, wherever
	// that runs, and what no chat started inside RootPath.
	SessionID string `json:"session_id,omitempty"`
}

type WorkspacePortsListOutput struct {
	Ports []WorkspacePortEntry `json:"ports"`
}

type WorkspacePortStopInput struct {
	PID       int    `json:"pid"`
	RootPath  string `json:"root_path"`
	SessionID string `json:"session_id,omitempty"`
}

type LoopbackTicketInput struct {
	Port int `json:"port"`
}

type LoopbackTicketOutput struct {
	Ticket      string `json:"ticket"`
	Port        int    `json:"port"`
	ExpiresAtMs int64  `json:"expires_at_ms"`
}
