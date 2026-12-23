package agentproto

// SessionServiceState describes the lifecycle of a provider-independent
// long-running process started for a session.
type SessionServiceState string

const (
	SessionServiceStarting SessionServiceState = "starting"
	SessionServiceRunning  SessionServiceState = "running"
	SessionServiceStopped  SessionServiceState = "stopped"
	SessionServiceFailed   SessionServiceState = "failed"
)

// SessionService is a long-running process owned by one session but not by
// the provider process tree. It survives provider idle reclamation.
type SessionService struct {
	ID                  string              `json:"id"`
	SessionID           string              `json:"session_id"`
	ProjectID           string              `json:"project_id,omitempty"`
	Name                string              `json:"name"`
	Command             string              `json:"command"`
	Cwd                 string              `json:"cwd"`
	Port                int                 `json:"port,omitempty"`
	PID                 int                 `json:"pid,omitempty"`
	PGID                int                 `json:"pgid,omitempty"`
	LogPath             string              `json:"log_path,omitempty"`
	State               SessionServiceState `json:"state"`
	ExitCode            *int                `json:"exit_code,omitempty"`
	Error               string              `json:"error,omitempty"`
	StartedAtMs         int64               `json:"started_at_ms,omitempty"`
	StoppedAtMs         int64               `json:"stopped_at_ms,omitempty"`
	CreatedAtMs         int64               `json:"created_at_ms"`
	UpdatedAtMs         int64               `json:"updated_at_ms"`
	ProcStartedAtMicros int64               `json:"proc_started_at_micros,omitempty"`
}

// SessionServiceStartRequest asks Kong to start one detached session service.
type SessionServiceStartRequest struct {
	Name    string            `json:"name"`
	Command string            `json:"command"`
	Cwd     string            `json:"cwd,omitempty"`
	Port    int               `json:"port,omitempty"`
	WaitMs  int               `json:"wait_ms,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
}

// SessionServiceStartResult reports the started service and optional probe
// details. LogTail is populated when startup failed early.
type SessionServiceStartResult struct {
	Service  SessionService `json:"service"`
	PortOpen bool           `json:"port_open,omitempty"`
	LogTail  string         `json:"log_tail,omitempty"`
}

// SessionServiceListResult lists services owned by one session.
type SessionServiceListResult struct {
	Services []SessionService `json:"services"`
}

// SessionServiceStopResult reports the stopped service.
type SessionServiceStopResult struct {
	Service SessionService `json:"service"`
}

// SessionServiceLogsResult returns a bounded tail of one service log.
type SessionServiceLogsResult struct {
	Log       string `json:"log"`
	Truncated bool   `json:"truncated,omitempty"`
}
