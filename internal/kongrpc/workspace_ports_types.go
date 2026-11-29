package kongrpc

// WorkspacePortEntry describes a TCP port currently listening inside a project workspace.
type WorkspacePortEntry struct {
	PID     int    `json:"pid"`
	Port    int    `json:"port"`
	Command string `json:"command"`
}

type WorkspacePortsListInput struct {
	RootPath string `json:"root_path"`
}

type WorkspacePortsListOutput struct {
	Ports []WorkspacePortEntry `json:"ports"`
}

type WorkspacePortStopInput struct {
	PID      int    `json:"pid"`
	RootPath string `json:"root_path"`
}

type LoopbackTicketInput struct {
	Port int `json:"port"`
}

type LoopbackTicketOutput struct {
	Ticket      string `json:"ticket"`
	Port        int    `json:"port"`
	ExpiresAtMs int64  `json:"expires_at_ms"`
}
