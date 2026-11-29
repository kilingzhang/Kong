package agentproto

const (
	WorkspaceStrategyLocal            = "local"
	WorkspaceStrategyExistingWorktree = "existing_worktree"
	WorkspaceStrategyWorktree         = "worktree"
)

// WorkspaceStrategy selects how a new session's working directory is provisioned.
type WorkspaceStrategy struct {
	Type            string   `json:"type"` // "local" | "existing_worktree" | "worktree"
	BaseRef         string   `json:"base_ref,omitempty"`
	Branch          string   `json:"branch,omitempty"`
	WorktreePath    string   `json:"worktree_path,omitempty"`
	StartFromOrigin bool     `json:"start_from_origin,omitempty"`
	Repositories    []string `json:"repositories,omitempty"`
}

// LaunchSessionWithWorkspaceOptions creates a session and optionally provisions a worktree asynchronously.
type LaunchSessionWithWorkspaceOptions struct {
	Create          CreateSessionOptions
	Strategy        WorkspaceStrategy
	InitialPrompt   string
	InitialTurnOpts TurnOptions
}

// CancelWorktreeSetupResult returns draft data so the UI can restore the user's input on Cancel.
type CancelWorktreeSetupResult struct {
	Cancelled           bool     `json:"cancelled"`
	DeletedSession      bool     `json:"deleted_session"`
	RestoredPrompt      string   `json:"restored_prompt,omitempty"`
	RestoredAttachments []string `json:"restored_attachments,omitempty"`
}

// SessionWorkspacePatch atomically updates workspace/branch fields on a persisted Session.
type SessionWorkspacePatch struct {
	WorktreePath         *string
	WorktreeLeaseID      *string
	TaskFolderRoot       *string
	Branch               *string
	ExpectedWorktreePath *string
	ExpectedBranch       *string
}

// WorktreeCleanupEntry describes one managed worktree evaluated during cleanup.
type WorktreeCleanupEntry struct {
	Path      string `json:"path"`
	ProjectID string `json:"project_id,omitempty"`
	Branch    string `json:"branch,omitempty"`
	Reason    string `json:"reason"`
	DryRun    bool   `json:"dry_run,omitempty"`
}

// WorktreeCleanupReport summarizes a manual or automatic worktree cleanup pass.
type WorktreeCleanupReport struct {
	Removed []WorktreeCleanupEntry `json:"removed,omitempty"`
	Kept    []WorktreeCleanupEntry `json:"kept,omitempty"`
	Errors  []string               `json:"errors,omitempty"`
}

// WorktreeCleanupRunOptions configures a cleanup sweep.
type WorktreeCleanupRunOptions struct {
	ProjectID     string
	DryRun        bool
	OverrideRules *WorktreeCleanupRules
	AllowRoots    []string
}
