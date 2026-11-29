package kongproto

const (
	// HostKeyService identifies the per-bundle signing HMAC key stored in Login Keychain.
	HostKeyService = "com.kong.creation.hostkey"

	// RootDirName is the user- and agent-visible Creation Mode state root.
	RootDirName = "creation"

	SlotFactory = "factory"
	SlotA       = "slot-a"
	SlotB       = "slot-b"
	SlotPending = "pending"

	FeatureStatusActive          = "active"
	FeatureStatusDisabled        = "disabled"
	FeatureStatusNeedsAdaptation = "needs_adaptation"
	FeatureStatusUpstreamed      = "upstreamed"
)

// Manifest is written alongside libKongCore.dylib in builds/<slot>/manifest.json
// and verified in constant time by cmd/kong-host before dlopen.
type Manifest struct {
	V           int    `json:"v"`
	Slot        string `json:"slot"`
	BuildID     string `json:"build_id"`
	BaseVersion string `json:"base_version"`
	SrcSHA256   string `json:"src_sha256"`
	DylibSHA256 string `json:"dylib_sha256"`
	DylibCDHash string `json:"dylib_cdhash"`
	ServerSHA   string `json:"server_sha256"`
	BundleID    string `json:"bundle_id"`
	TeamID      string `json:"team_id"`
	HMACSHA256  string `json:"hmac_sha256"`
}

// ActiveSlotState persists which verified core slot kong-host boots by default.
type ActiveSlotState struct {
	ActiveSlot       string `json:"active_slot"`
	Reason           string `json:"reason,omitempty"`
	UpgradedFromSlot string `json:"upgraded_from_slot,omitempty"`
	BuildID          string `json:"build_id,omitempty"`
	VersionID        string `json:"version_id,omitempty"`
	UpdatedAt        string `json:"updated_at,omitempty"`
}

// BootSentinel detects crash loops during startup before GUI ready fires.
type BootSentinel struct {
	Slot     string `json:"slot"`
	Attempts int    `json:"attempts"`
}

// GateStepStatus summarizes one verification gate during creation build.
type GateStepStatus struct {
	Name       string `json:"name"`
	Passed     bool   `json:"passed"`
	DurationMS int64  `json:"duration_ms"`
	Summary    string `json:"summary,omitempty"`
}

// GateReceipt is the unsigned artifact produced by `kong creation` in builds/pending/.
// Only the trusted Kong.app process reads Keychain K_host to sign Manifest from this receipt.
type GateReceipt struct {
	V             int              `json:"v"`
	BuildID       string           `json:"build_id"`
	BaseVersion   string           `json:"base_version"`
	SrcSHA256     string           `json:"src_sha256"`
	DylibSHA256   string           `json:"dylib_sha256"`
	DylibCDHash   string           `json:"dylib_cdhash"`
	ServerSHA     string           `json:"server_sha256"`
	ServerChanged bool             `json:"server_changed"`
	BundleID      string           `json:"bundle_id"`
	TeamID        string           `json:"team_id"`
	ChangedFiles  []string         `json:"changed_files"`
	Steps         []GateStepStatus `json:"steps"`
	BuiltAt       string           `json:"built_at"`
}

// ConflictHunk captures a structural 3-way merge conflict without dirtying files on disk.
type ConflictHunk struct {
	BaseStartLine int      `json:"base_start_line"`
	BaseLines     []string `json:"base_lines,omitempty"`
	OursLines     []string `json:"ours_lines,omitempty"`
	TheirsLines   []string `json:"theirs_lines,omitempty"`
}

// FileDelta describes one changed file within a FeaturePatch.
type FileDelta struct {
	Path         string         `json:"path"`
	BaseSHA256   string         `json:"base_sha256,omitempty"`
	TargetSHA256 string         `json:"target_sha256,omitempty"`
	Mode         uint32         `json:"mode"`
	Deleted      bool           `json:"deleted,omitempty"`
	Binary       bool           `json:"binary,omitempty"`
	Diff         string         `json:"diff,omitempty"`
	Conflicts    []ConflictHunk `json:"conflicts,omitempty"`
}

// FeaturePatch represents one self-contained user customization stacked atop Factory.
type FeaturePatch struct {
	ID                  string       `json:"id"`
	Slug                string       `json:"slug"`
	Title               string       `json:"title"`
	PromptSummary       string       `json:"prompt_summary,omitempty"`
	BaseVersion         string       `json:"base_version"`
	BaseSrcSHA256       string       `json:"base_src_sha256"`
	Enabled             bool         `json:"enabled"`
	Status              string       `json:"status"`
	UpstreamedInVersion string       `json:"upstreamed_in_version,omitempty"`
	PatchID             string       `json:"patch_id"`
	Files               []FileDelta  `json:"files"`
	GateReceipt         *GateReceipt `json:"gate_receipt,omitempty"`
	CreatedAt           string       `json:"created_at"`
	UpdatedAt           string       `json:"updated_at"`
}

// FeatureIndex persists ordering and summary metadata of FeaturePatches.
type FeatureIndex struct {
	V      int      `json:"v"`
	Order  []string `json:"order"`
	Base   string   `json:"base_version"`
	SrcSHA string   `json:"base_src_sha256"`
}

// BaselineFileEntry describes a tracked file in an official baseline snapshot.
type BaselineFileEntry struct {
	SHA256 string `json:"sha256"`
	Mode   uint32 `json:"mode"`
}

// Baseline describes an immutable official Kong source archive unpacked into objects/.
type Baseline struct {
	Version   string                       `json:"version"`
	SrcSHA256 string                       `json:"src_sha256"`
	Files     map[string]BaselineFileEntry `json:"files"`
	CreatedAt string                       `json:"created_at"`
}

// MigrationReport summarizes per-feature replay across an official upgrade.
type MigrationReport struct {
	OldVersion  string   `json:"old_version"`
	NewVersion  string   `json:"new_version"`
	CleanIDs    []string `json:"clean_ids,omitempty"`
	UpstreamIDs []string `json:"upstreamed_ids,omitempty"`
	ConflictIDs []string `json:"conflict_ids,omitempty"`
	MigratedAt  string   `json:"migrated_at"`
}

// ExportResult describes a generated upstream contribution patch bundle.
type ExportResult struct {
	FeatureID   string `json:"feature_id"`
	PatchPath   string `json:"patch_path"`
	ReceiptPath string `json:"receipt_path"`
	DiffText    string `json:"diff_text,omitempty"`
}

// CollectionItem records one enabled Workshop Item snapshot inside a saved Collection.
type CollectionItem struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// SavedVersion stores a user-named Collection snapshot alongside its baseline diff, item list, and cached binaries.
type SavedVersion struct {
	ID             string           `json:"id"`
	Name           string           `json:"name"`
	Description    string           `json:"description,omitempty"`
	BuildID        string           `json:"build_id,omitempty"`
	BaseVersion    string           `json:"base_version"`
	BaseSrcSHA256  string           `json:"base_src_sha256,omitempty"`
	Items          []CollectionItem `json:"items,omitempty"`
	Files          []FileDelta      `json:"files,omitempty"`
	ServerChanged  bool             `json:"server_changed,omitempty"`
	ArtifactCached bool             `json:"artifact_cached,omitempty"`
	NeedsRebuild   bool             `json:"needs_rebuild,omitempty"`
	Receipt        *GateReceipt     `json:"receipt,omitempty"`
	CreatedAt      string           `json:"created_at"`
	UpdatedAt      string           `json:"updated_at"`
}

// SavedVersionIndex tracks ordered SavedVersions and which version currently anchors creation/repo.
type SavedVersionIndex struct {
	V                int      `json:"v"`
	Order            []string `json:"order"`
	WorkingVersionID string   `json:"working_version_id,omitempty"`
}

// StatusSnapshot is served over kongd creation.* RPCs and "creation_changed" events.
//
//archlint:allow ARCH-STATE flat JSON-RPC creation status wire payload
type StatusSnapshot struct {
	ActiveSlot            string         `json:"active_slot"`
	CoreBuildID           string         `json:"core_build_id,omitempty"`
	ActiveVersionID       string         `json:"active_version_id,omitempty"`
	ActiveVersionName     string         `json:"active_version_name,omitempty"`
	WorkingVersionID      string         `json:"working_version_id,omitempty"`
	WorkingVersionName    string         `json:"working_version_name,omitempty"`
	WorktreeDirty         bool           `json:"worktree_dirty,omitempty"`
	BundleVersion         string         `json:"bundle_version,omitempty"`
	BundleSrcSHA256       string         `json:"bundle_src_sha256,omitempty"`
	BundleArchiveSHA256   string         `json:"bundle_archive_sha256,omitempty"`
	BaselineVersion       string         `json:"baseline_version,omitempty"`
	BaselineSHA256        string         `json:"baseline_sha256,omitempty"`
	SourceURL             string         `json:"source_url,omitempty"`
	SourceUpdateNeeded    bool           `json:"source_update_needed,omitempty"`
	SourceInstalling      bool           `json:"source_installing,omitempty"`
	SourceStage           string         `json:"source_stage,omitempty"`
	SourceProgress        float64        `json:"source_progress,omitempty"`
	SourceError           string         `json:"source_error,omitempty"`
	RepoReady             bool           `json:"repo_ready"`
	RepoDir               string         `json:"repo_dir"`
	ToolchainReady        bool           `json:"toolchain_ready"`
	ToolchainInstalling   bool           `json:"toolchain_installing,omitempty"`
	ToolchainStage        string         `json:"toolchain_stage,omitempty"`
	ToolchainProgress     float64        `json:"toolchain_progress,omitempty"`
	ToolchainError        string         `json:"toolchain_error,omitempty"`
	BuildRunning          bool           `json:"build_running,omitempty"`
	BuildStage            string         `json:"build_stage,omitempty"`
	BuildProgress         float64        `json:"build_progress,omitempty"`
	BuildDetail           string         `json:"build_detail,omitempty"`
	BuildError            string         `json:"build_error,omitempty"`
	BuildLog              string         `json:"build_log,omitempty"`
	PendingReady          bool           `json:"pending_ready,omitempty"`
	PendingServerChanged  bool           `json:"pending_server_changed,omitempty"`
	LastReceipt           *GateReceipt   `json:"last_receipt,omitempty"`
	UpgradeFallbackReason string         `json:"upgrade_fallback_reason,omitempty"`
	UpgradedFromSlot      string         `json:"upgraded_from_slot,omitempty"`
	NeedsAdaptationCount  int            `json:"needs_adaptation_count,omitempty"`
	Features              []FeaturePatch `json:"features,omitempty"`
	Versions              []SavedVersion `json:"versions,omitempty"`
}

// SaveVersionRequest specifies how to snapshot a built customization slot as a named SavedVersion.
type SaveVersionRequest struct {
	ID            string
	Name          string
	Description   string
	SourceSlot    string
	NameIsDefault bool
	ForceNew      bool
	SetWorking    bool
}
