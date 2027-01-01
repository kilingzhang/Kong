package agentproto

import "runtime"

const (
	WorktreeOriginSession   = "session"
	WorktreeOriginScheduled = "scheduled"
	WorktreeOriginCreation  = "creation"
	// WorktreeOriginRoom is a room member's own copy (docs/specs/hive.md 4.5).
	WorktreeOriginRoom = "room"
	// WorktreeOriginFlow is the folder of a Workflow run (docs/specs/workflows.md 5).
	WorktreeOriginFlow = "flow"
	// WorktreeOriginOwnWork is the copy a Bot changes code in of its own accord
	// (docs/specs/bot-initiative.md 5).
	WorktreeOriginOwnWork = "own_work"

	BranchNamingSemantic = "semantic"
	BranchNamingStatic   = "static"
	BranchNamingCustom   = "custom"

	WorktreeSubmodulesRecursive = "recursive"
	WorktreeSubmodulesTopLevel  = "top-level"
	WorktreeSubmodulesNone      = "none"

	WorktreeKeepAnyLocalFiles      = "any-local-files"
	WorktreeKeepUncommittedChanges = "uncommitted-changes"
	WorktreeKeepTrackedChanges     = "tracked-changes"

	WorktreeCleanupModeInherit = "inherit"
	WorktreeCleanupModeOff     = "off"
	WorktreeCleanupModeCustom  = "custom"

	DefaultWorktreeBranchPrefix = "kong/"
)

// WorktreeCleanupRules defines automated retention and dirty-file protection rules.
type WorktreeCleanupRules struct {
	WorktreeOnDelete         bool   `json:"worktree_on_delete"`
	WorktreeOnMerge          bool   `json:"worktree_on_merge"`
	WorktreeAfterDays        *int   `json:"worktree_after_days,omitempty"`
	WorktreeSettledAfterDays *int   `json:"worktree_settled_after_days,omitempty"`
	WorktreeUnchanged        bool   `json:"worktree_unchanged"`
	WorktreeKeepWhen         string `json:"worktree_keep_when"`
}

// ProjectWorktreeOverride defines per-project overrides over global WorktreeSettings.
type ProjectWorktreeOverride struct {
	NewWorktreesStartFromOrigin *bool                 `json:"new_worktrees_start_from_origin,omitempty"`
	WorktreeSubmodules          *string               `json:"worktree_submodules,omitempty"`
	BranchNamingMode            *string               `json:"branch_naming_mode,omitempty"`
	BranchNamePrefix            *string               `json:"branch_name_prefix,omitempty"`
	BranchNameInstructions      *string               `json:"branch_name_instructions,omitempty"`
	CleanupMode                 string                `json:"cleanup_mode,omitempty"` // "inherit" | "off" | "custom"
	Cleanup                     *WorktreeCleanupRules `json:"cleanup,omitempty"`
}

// WorktreeSettings holds host-wide and per-project Git worktree preferences persisted under <StateDir>/worktree_settings.json.
type WorktreeSettings struct {
	WorktreesDirectory           string                             `json:"worktrees_directory"`
	PreviousWorktreesDirectories []string                           `json:"previous_worktrees_directories,omitempty"`
	FastCheckout                 bool                               `json:"fast_checkout"`
	NewWorktreesStartFromOrigin  bool                               `json:"new_worktrees_start_from_origin"`
	WorktreeSubmodules           string                             `json:"worktree_submodules"`
	BranchNamingMode             string                             `json:"branch_naming_mode"`
	BranchNamePrefix             string                             `json:"branch_name_prefix"`
	BranchNameInstructions       string                             `json:"branch_name_instructions,omitempty"`
	Cleanup                      WorktreeCleanupRules               `json:"cleanup"`
	ProjectOverrides             map[string]ProjectWorktreeOverride `json:"project_overrides,omitempty"`
}

// ResolvedWorktreeSettings is the effective flat configuration resolved for a specific project.
type ResolvedWorktreeSettings struct {
	WorktreesDirectory           string               `json:"worktrees_directory"`
	PreviousWorktreesDirectories []string             `json:"previous_worktrees_directories,omitempty"`
	FastCheckout                 bool                 `json:"fast_checkout"`
	NewWorktreesStartFromOrigin  bool                 `json:"new_worktrees_start_from_origin"`
	WorktreeSubmodules           string               `json:"worktree_submodules"`
	BranchNamingMode             string               `json:"branch_naming_mode"`
	BranchNamePrefix             string               `json:"branch_name_prefix"`
	BranchNameInstructions       string               `json:"branch_name_instructions,omitempty"`
	Cleanup                      WorktreeCleanupRules `json:"cleanup"`
}

// DefaultWorktreeSettings returns Kong's default Git worktree configuration.
func DefaultWorktreeSettings() WorktreeSettings {
	return WorktreeSettings{
		FastCheckout:                runtime.GOOS == "darwin",
		NewWorktreesStartFromOrigin: false,
		WorktreeSubmodules:          WorktreeSubmodulesRecursive,
		BranchNamingMode:            BranchNamingSemantic,
		BranchNamePrefix:            DefaultWorktreeBranchPrefix,
		Cleanup: WorktreeCleanupRules{
			WorktreeKeepWhen: WorktreeKeepUncommittedChanges,
		},
	}
}

// NormalizeWorktreeSubmodules normalizes a submodules mode string to a valid value.
func NormalizeWorktreeSubmodules(raw string) string {
	switch raw {
	case WorktreeSubmodulesRecursive, WorktreeSubmodulesTopLevel, WorktreeSubmodulesNone:
		return raw
	default:
		return WorktreeSubmodulesRecursive
	}
}

// NormalizeBranchNamingMode normalizes a branch naming mode string.
func NormalizeBranchNamingMode(raw string) string {
	switch raw {
	case BranchNamingSemantic, BranchNamingStatic, BranchNamingCustom:
		return raw
	default:
		return BranchNamingSemantic
	}
}

// NormalizeWorktreeKeepWhen normalizes a worktree dirty-file guard mode string.
func NormalizeWorktreeKeepWhen(raw string) string {
	switch raw {
	case WorktreeKeepAnyLocalFiles, WorktreeKeepUncommittedChanges, WorktreeKeepTrackedChanges:
		return raw
	default:
		return WorktreeKeepUncommittedChanges
	}
}

// NormalizeWorktreeCleanupMode normalizes a per-project cleanup inheritance mode string.
func NormalizeWorktreeCleanupMode(raw string) string {
	switch raw {
	case WorktreeCleanupModeInherit, WorktreeCleanupModeOff, WorktreeCleanupModeCustom:
		return raw
	default:
		return WorktreeCleanupModeInherit
	}
}
