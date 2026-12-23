package agentproto

// SessionRollback describes a rollback that can still be undone.
type SessionRollback struct {
	ID       string `json:"id"`
	Messages int    `json:"messages"`
	AtMs     int64  `json:"at_ms"`
	// Summary means an agent could not return to the exact point and continues
	// from a summary of the kept messages.
	Summary    bool `json:"summary,omitempty"`
	Unfinished bool `json:"unfinished,omitempty"`
	// Final means the messages stay removed. The mark then only tells about the
	// summary and the files.
	Final bool `json:"final,omitempty"`
	// Files is how many files went back too. FilesID is their record, which can
	// put them back.
	Files   int    `json:"files,omitempty"`
	FilesID string `json:"files_id,omitempty"`
}

// RollbackPreview says what a rollback would do.
type RollbackPreview struct {
	Messages int           `json:"messages"`
	Summary  bool          `json:"summary,omitempty"`
	Files    RollbackFiles `json:"files,omitzero"`
}

// Why a rollback cannot take back files.
const (
	RollbackFilesNoWorktree  = "no_worktree"
	RollbackFilesOffline     = "offline" // the computer that holds them cannot be reached
	RollbackFilesShared      = "shared"
	RollbackFilesNotRecorded = "not_recorded"
	RollbackFilesMoved       = "moved"    // another branch is checked out
	RollbackFilesConflict    = "conflict" // Path was changed again
)

// RollbackFiles says what a rollback can do with the files.
type RollbackFiles struct {
	// Token allows a rollback to include the files, exactly as listed here.
	Token   string           `json:"token,omitempty"`
	Changes []FileChangeMeta `json:"changes,omitempty"`
	Count   int              `json:"count,omitempty"` // Changes may list fewer
	Reason  string           `json:"reason,omitempty"`
	Path    string           `json:"path,omitempty"`
	Root    string           `json:"root,omitempty"` // the worktree that all paths are in
}
