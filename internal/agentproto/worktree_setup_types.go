package agentproto

const (
	WorktreeSetupStageFetch       = "fetch"
	WorktreeSetupStageCheckout    = "checkout"
	WorktreeSetupStageSubmodules  = "submodules"
	WorktreeSetupStageSetupScript = "setup-script"
	WorktreeSetupStageAgent       = "agent"

	WorktreeSetupStatusPending = "pending"
	WorktreeSetupStatusRunning = "running"
	WorktreeSetupStatusDone    = "done"
	WorktreeSetupStatusSkipped = "skipped"
	WorktreeSetupStatusWarning = "warning"
	WorktreeSetupStatusFailed  = "failed"

	WorktreeSetupPhaseRunning   = "running"
	WorktreeSetupPhaseDone      = "done"
	WorktreeSetupPhaseFailed    = "failed"
	WorktreeSetupPhaseCancelled = "cancelled"
)

// WorktreeSetupStageOrder defines the canonical 5-stage setup sequence.
var WorktreeSetupStageOrder = []string{
	WorktreeSetupStageFetch,
	WorktreeSetupStageCheckout,
	WorktreeSetupStageSubmodules,
	WorktreeSetupStageSetupScript,
	WorktreeSetupStageAgent,
}

// WorktreeSetupStage captures progress for one stage of worktree preparation.
type WorktreeSetupStage struct {
	ID          string   `json:"id"`
	Status      string   `json:"status"` // pending | running | done | skipped | warning | failed
	StartedAtMs int64    `json:"started_at_ms,omitempty"`
	EndedAtMs   int64    `json:"ended_at_ms,omitempty"`
	Percent     *int     `json:"percent,omitempty"`
	Detail      string   `json:"detail,omitempty"`
	Tail        []string `json:"tail,omitempty"`
}

// WorktreeSetupScriptMeta describes the setup script running in a persistent PTY.
type WorktreeSetupScriptMeta struct {
	Name       string `json:"name"`
	Command    string `json:"command"`
	TerminalID string `json:"terminal_id"`
	Async      bool   `json:"async,omitempty"`
}

// WorktreeSetupSnapshot is the live state broadcast to clients during async worktree preparation.
type WorktreeSetupSnapshot struct {
	SessionID    string                   `json:"session_id"`
	Phase        string                   `json:"phase"` // running | done | failed | cancelled
	StartedAtMs  int64                    `json:"started_at_ms"`
	EndedAtMs    int64                    `json:"ended_at_ms,omitempty"`
	Branch       string                   `json:"branch,omitempty"`
	BaseRef      string                   `json:"base_ref,omitempty"`
	WorktreePath string                   `json:"worktree_path,omitempty"`
	SetupScript  *WorktreeSetupScriptMeta `json:"setup_script,omitempty"`
	Stages       []WorktreeSetupStage     `json:"stages"`
	Error        string                   `json:"error,omitempty"`
	Sequence     int64                    `json:"sequence"`
	Cancellable  bool                     `json:"cancellable"`
}
