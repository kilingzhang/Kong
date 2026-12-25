package kongproto

// Wire constants and limits for remote attached workspaces (`wsfs`, `workspace.*`, `ai.proxy.*`).
const (
	WSFSChangesPath   = "/api/wsfs/changes"
	AIProxyStreamPath = "/api/rpc/ai.proxy.stream"

	ExtraRootScopeDir = "dir"
	ExtraRootScopeAll = "*"

	WSFSDefaultReadChunkBytes   = 256 << 10 // 256 KiB
	WSFSDefaultCacheBypassBytes = 4 << 20   // 4 MiB
	WSFSDefaultReaddirLimit     = 512
	WSFSDefaultLeaseTTLMs       = 5 * 60 * 1000 // 5 minutes

	AttachedWorkspaceStatusReady           = "ready"
	AttachedWorkspaceStatusFSKitDisabled   = "fskit_disabled"
	AttachedWorkspaceStatusFSKitMissing    = "fskit_missing"
	AttachedWorkspaceStatusWinFspMissing   = "winfsp_missing"
	AttachedWorkspaceStatusFuseUnavailable = "fuse_unavailable"
	AttachedWorkspaceStatusUnsupportedOS   = "unsupported_os"
	AttachedWorkspaceStatusOldKong         = "old_kong"

	WSFSKindFile    = "file"
	WSFSKindDir     = "dir"
	WSFSKindSymlink = "symlink"
)

// ExtraRoot authorizes read (and optional write) access to a host path outside the project directory.
type ExtraRoot struct {
	Alias    string `json:"alias"`
	Scope    string `json:"scope"` // "dir" | "*"
	ReadOnly bool   `json:"read_only"`
	HostPath string `json:"host_path,omitempty"`
}

// WireCopy returns a copy of ExtraRoot safe to send in a WorkspaceAttachment wire lease
// (omitting HostPath so host filesystem layout stays on the Workspace Host).
func (r ExtraRoot) WireCopy() ExtraRoot {
	return ExtraRoot{
		Alias:    r.Alias,
		Scope:    r.Scope,
		ReadOnly: r.ReadOnly,
	}
}

// WorkspaceAttachment binds one remote runner session to a host workspace directory or worktree.
type WorkspaceAttachment struct {
	AttachmentID    string      `json:"attachment_id"`
	HostDeviceKey   string      `json:"host_device_key"`
	HostOS          string      `json:"host_os"`
	HostArch        string      `json:"host_arch"`
	HostShell       string      `json:"host_shell"`
	SessionID       string      `json:"session_id"`
	WorktreeID      string      `json:"worktree_id,omitempty"`
	RepoName        string      `json:"repo_name"`
	RuntimeMode     string      `json:"runtime_mode"`
	ExtraRoots      []ExtraRoot `json:"extra_roots,omitempty"`
	CapabilityToken string      `json:"capability_token"`
	InitialGen      uint64      `json:"initial_gen"`
	ExpiresAtUnixMs int64       `json:"expires_at_unix_ms"`
}

// Clone returns a deep copy of WorkspaceAttachment.
func (a *WorkspaceAttachment) Clone() *WorkspaceAttachment {
	if a == nil {
		return nil
	}
	cp := *a
	if len(a.ExtraRoots) > 0 {
		cp.ExtraRoots = make([]ExtraRoot, len(a.ExtraRoots))
		copy(cp.ExtraRoots, a.ExtraRoots)
	}
	return &cp
}

// WSFSStat describes file or directory metadata returned by `wsfs.stat` and `wsfs.readdir_plus`.
type WSFSStat struct {
	Name          string `json:"name,omitempty"`
	Kind          string `json:"kind"` // "file" | "dir" | "symlink"
	Size          int64  `json:"size"`
	Mode          uint32 `json:"mode"`
	ModTimeUnixMs int64  `json:"mod_time_unix_ms"`
	// AccessTimeUnixMs is 0 when the host system reports no access time.
	AccessTimeUnixMs int64  `json:"access_time_unix_ms,omitempty"`
	Version          string `json:"version,omitempty"`
	SymlinkTarget    string `json:"symlink_target,omitempty"`
	ReadOnly         bool   `json:"read_only,omitempty"`
	OnDemandOnly     bool   `json:"on_demand_only,omitempty"`
}

// WSFSDirEntry is one entry in a `wsfs.readdir_plus` response.
type WSFSDirEntry struct {
	Name string   `json:"name"`
	Stat WSFSStat `json:"stat"`
}

// WSFSAuth carries the lease identity and token on every `wsfs.*` / `workspace.*` request.
type WSFSAuth struct {
	AttachmentID    string `json:"attachment_id"`
	CapabilityToken string `json:"capability_token"`
}

// SetAuth names the lease a request is made on. Every request that embeds
// WSFSAuth has it.
func (a *WSFSAuth) SetAuth(auth WSFSAuth) { *a = auth }

type WSFSStatInput struct {
	WSFSAuth
	RootAlias string `json:"root_alias,omitempty"`
	Path      string `json:"path"`
}

type WSFSStatOutput struct {
	Stat         WSFSStat `json:"stat"`
	WorkspaceGen uint64   `json:"workspace_gen"`
}

type WSFSReaddirPlusInput struct {
	WSFSAuth
	RootAlias string `json:"root_alias,omitempty"`
	Path      string `json:"path"`
	Cursor    int    `json:"cursor,omitempty"`
	Limit     int    `json:"limit,omitempty"`
}

type WSFSReaddirPlusOutput struct {
	Entries      []WSFSDirEntry `json:"entries"`
	NextCursor   int            `json:"next_cursor,omitempty"`
	HasMore      bool           `json:"has_more,omitempty"`
	WorkspaceGen uint64         `json:"workspace_gen"`
	// Reported means the host reports every change in this folder, so the
	// listing stays true until a report says otherwise.
	Reported bool `json:"reported,omitempty"`
}

// WSFSTreeInput asks for the listings of the folders the host reports on, from
// the top down. After is the last folder of the reply before, or empty.
type WSFSTreeInput struct {
	WSFSAuth
	After string `json:"after,omitempty"`
}

// WSFSTreeFolder is one folder of a `wsfs.tree` reply. Self is only set for the
// top folder: every other one is an entry of the folder above it.
type WSFSTreeFolder struct {
	Path    string         `json:"path"`
	Self    *WSFSStat      `json:"self,omitempty"`
	Entries []WSFSDirEntry `json:"entries"`
}

type WSFSTreeOutput struct {
	Folders      []WSFSTreeFolder `json:"folders"`
	HasMore      bool             `json:"has_more,omitempty"`
	WorkspaceGen uint64           `json:"workspace_gen"`
}

// WSFSReadFilesInput asks for several small files of the workspace at once.
// AtStart asks for those that agents read when they start: the host knows which
// ones the project has.
type WSFSReadFilesInput struct {
	WSFSAuth
	Paths   []string `json:"paths,omitempty"`
	AtStart bool     `json:"at_start,omitempty"`
}

// WSFSFileContent is one whole file.
type WSFSFileContent struct {
	Path string   `json:"path"`
	Data []byte   `json:"data"`
	Stat WSFSStat `json:"stat"`
}

// WSFSReadFilesOutput leaves out the files that could not be read, that are not
// small, and those there was no more room for.
type WSFSReadFilesOutput struct {
	Files        []WSFSFileContent `json:"files"`
	WorkspaceGen uint64            `json:"workspace_gen"`
}

type WSFSReadInput struct {
	WSFSAuth
	RootAlias string `json:"root_alias,omitempty"`
	Path      string `json:"path"`
	Offset    int64  `json:"offset"`
	Length    int    `json:"length"`
}

type WSFSReadOutput struct {
	Data         []byte   `json:"data"`
	EOF          bool     `json:"eof"`
	Stat         WSFSStat `json:"stat"`
	WorkspaceGen uint64   `json:"workspace_gen"`
}

type WSFSWriteInput struct {
	WSFSAuth
	RootAlias      string  `json:"root_alias,omitempty"`
	Path           string  `json:"path"`
	Offset         int64   `json:"offset"`
	Data           []byte  `json:"data"`
	Truncate       bool    `json:"truncate,omitempty"`
	TruncateSize   *int64  `json:"truncate_size,omitempty"`
	Mode           *uint32 `json:"mode,omitempty"`
	Create         bool    `json:"create,omitempty"`
	Exclusive      bool    `json:"exclusive,omitempty"`
	IdempotencyKey string  `json:"idempotency_key,omitempty"`
	// DeferSync leaves the written data in the host's page cache instead
	// of flushing it to disk in this call. An operating system mount sets
	// it for every write and asks for a flush with wsfs.sync when the
	// program it serves asks for one.
	DeferSync bool `json:"defer_sync,omitempty"`
}

type WSFSWriteOutput struct {
	Written      int      `json:"written"`
	WriteSeq     uint64   `json:"write_seq"`
	WorkspaceGen uint64   `json:"workspace_gen"`
	Stat         WSFSStat `json:"stat"`
}

type WSFSMkdirInput struct {
	WSFSAuth
	RootAlias string `json:"root_alias,omitempty"`
	Path      string `json:"path"`
	Mode      uint32 `json:"mode,omitempty"`
	All       bool   `json:"all,omitempty"`
}

type WSFSMkdirOutput struct {
	WriteSeq     uint64   `json:"write_seq"`
	WorkspaceGen uint64   `json:"workspace_gen"`
	Stat         WSFSStat `json:"stat"`
}

type WSFSRenameInput struct {
	WSFSAuth
	RootAlias string `json:"root_alias,omitempty"`
	OldPath   string `json:"old_path"`
	NewPath   string `json:"new_path"`
	Replace   bool   `json:"replace,omitempty"`
}

type WSFSRenameOutput struct {
	// Stat is what is at the new path now.
	Stat         *WSFSStat `json:"stat,omitempty"`
	WriteSeq     uint64    `json:"write_seq"`
	WorkspaceGen uint64    `json:"workspace_gen"`
}

type WSFSRemoveInput struct {
	WSFSAuth
	RootAlias string `json:"root_alias,omitempty"`
	Path      string `json:"path"`
	Recursive bool   `json:"recursive,omitempty"`
}

type WSFSRemoveOutput struct {
	WriteSeq     uint64 `json:"write_seq"`
	WorkspaceGen uint64 `json:"workspace_gen"`
}

// WSFSSymlinkInput creates Path as a symbolic link whose text is Target. The
// target is stored as given; every later access through the lease still
// resolves it inside the authorized root.
type WSFSSymlinkInput struct {
	WSFSAuth
	RootAlias string `json:"root_alias,omitempty"`
	Path      string `json:"path"`
	Target    string `json:"target"`
}

type WSFSSymlinkOutput struct {
	WriteSeq     uint64   `json:"write_seq"`
	WorkspaceGen uint64   `json:"workspace_gen"`
	Stat         WSFSStat `json:"stat"`
}

// WSFSSetAttrInput changes the permission bits and the access and
// modification times of Path. A nil field leaves that property unchanged.
type WSFSSetAttrInput struct {
	WSFSAuth
	RootAlias        string  `json:"root_alias,omitempty"`
	Path             string  `json:"path"`
	Mode             *uint32 `json:"mode,omitempty"`
	AccessTimeUnixMs *int64  `json:"access_time_unix_ms,omitempty"`
	ModTimeUnixMs    *int64  `json:"mod_time_unix_ms,omitempty"`
}

type WSFSSetAttrOutput struct {
	WriteSeq     uint64   `json:"write_seq"`
	WorkspaceGen uint64   `json:"workspace_gen"`
	Stat         WSFSStat `json:"stat"`
}

// WSFSSyncInput asks the host to flush the data written to Path to disk.
type WSFSSyncInput struct {
	WSFSAuth
	RootAlias string `json:"root_alias,omitempty"`
	Path      string `json:"path"`
}

type WSFSSyncOutput struct {
	WorkspaceGen uint64 `json:"workspace_gen"`
}

type WSFSLeaseRenewInput struct {
	WSFSAuth
	// Working tells whether the session has a running turn, which keeps the
	// computer that lends the folder awake.
	Working bool `json:"working,omitempty"`
}

type WSFSLeaseRenewOutput struct {
	ExpiresAtUnixMs int64  `json:"expires_at_unix_ms"`
	WorkspaceGen    uint64 `json:"workspace_gen"`
}

type WSFSLeaseReleaseInput struct {
	WSFSAuth
}

type WSFSLeaseReleaseOutput struct {
	Released bool `json:"released"`
}

// WSFSChangeEvent is streamed over `/api/wsfs/changes` for active cache invalidation and self-echo suppression.
type WSFSChangeEvent struct {
	Type               string   `json:"type"` // "changes" | "ping" | "revoked"
	AttachmentID       string   `json:"attachment_id,omitempty"`
	WorkspaceGen       uint64   `json:"workspace_gen,omitempty"`
	ChangedPaths       []string `json:"changed_paths,omitempty"`
	OriginAttachmentID string   `json:"origin_attachment_id,omitempty"`
	OriginWriteSeq     uint64   `json:"origin_write_seq,omitempty"`
	Reset              bool     `json:"reset,omitempty"`
	// Stats says what the changed paths look like now, so that nobody has to
	// ask. A changed path without one has to be asked for again.
	Stats []WSFSChangedStat `json:"stats,omitempty"`
}

// WSFSChangedStat is what a path looks like after a change.
type WSFSChangedStat struct {
	Path string `json:"path"`
	// Stat is nil when nothing is there any more.
	Stat *WSFSStat `json:"stat,omitempty"`
	// Folder means only the folder's own date changed, because of what
	// happened in it. The path is then not one of ChangedPaths.
	Folder bool `json:"folder,omitempty"`
}

// WorkspaceExecInput executes a command on the Workspace Host after the causal write_seq barrier.
type WorkspaceExecInput struct {
	WSFSAuth
	Command     string            `json:"command,omitempty"`
	Argv        []string          `json:"argv,omitempty"`
	Cwd         string            `json:"cwd,omitempty"` // relative to workspace root or mount path
	Env         map[string]string `json:"env,omitempty"`
	TimeoutMs   int               `json:"timeout_ms,omitempty"`
	MaxBytes    int               `json:"max_bytes,omitempty"`
	MinWriteSeq uint64            `json:"min_write_seq,omitempty"`
	MountRoot   string            `json:"mount_root,omitempty"` // Runner mount root for bidirectional path mapping
	// Before are shell lines the project's hooks set up for later commands.
	Before string `json:"before,omitempty"`
}

type WorkspaceExecOutput struct {
	ExitCode     int      `json:"exit_code"`
	Stdout       string   `json:"stdout,omitempty"`
	Stderr       string   `json:"stderr,omitempty"`
	Output       string   `json:"output,omitempty"`
	TimedOut     bool     `json:"timed_out,omitempty"`
	Truncated    bool     `json:"truncated,omitempty"`
	DurationMs   int64    `json:"duration_ms"`
	WorkspaceGen uint64   `json:"workspace_gen"`
	ChangedPaths []string `json:"changed_paths,omitempty"`
}

// WorkspaceSearchInput runs `rg` / `fd` natively on the Workspace Host.
type WorkspaceSearchInput struct {
	WSFSAuth
	Kind        string `json:"kind,omitempty"` // "content" (rg) | "files" (fd)
	Query       string `json:"query"`
	RootAlias   string `json:"root_alias,omitempty"`
	Path        string `json:"path,omitempty"` // relative sub-path or host path when "*" is enabled
	Glob        string `json:"glob,omitempty"`
	MaxResults  int    `json:"max_results,omitempty"`
	IgnoreCase  bool   `json:"ignore_case,omitempty"`
	Regex       bool   `json:"regex,omitempty"`
	MinWriteSeq uint64 `json:"min_write_seq,omitempty"`
	MountRoot   string `json:"mount_root,omitempty"`
}

type WorkspaceSearchMatch struct {
	RootAlias string `json:"root_alias,omitempty"`
	Path      string `json:"path"`
	Line      int    `json:"line,omitempty"`
	Column    int    `json:"column,omitempty"`
	Text      string `json:"text,omitempty"`
}

type WorkspaceSearchOutput struct {
	Matches      []WorkspaceSearchMatch `json:"matches"`
	Truncated    bool                   `json:"truncated,omitempty"`
	Engine       string                 `json:"engine,omitempty"` // "rg" | "fd" | "go"
	WorkspaceGen uint64                 `json:"workspace_gen"`
	ChangedPaths []string               `json:"changed_paths,omitempty"`
}

// WorkspaceGitInput runs structured Git actions on the Workspace Host.
type WorkspaceGitInput struct {
	WSFSAuth
	Action      string   `json:"action"` // "status" | "diff" | "summary" | "branches" | "log" | "stage" | "commit" | "checkout"
	BaseRef     string   `json:"base_ref,omitempty"`
	File        string   `json:"file,omitempty"`
	Paths       []string `json:"paths,omitempty"`
	Message     string   `json:"message,omitempty"`
	Branch      string   `json:"branch,omitempty"`
	Create      bool     `json:"create,omitempty"`
	Limit       int      `json:"limit,omitempty"`
	MinWriteSeq uint64   `json:"min_write_seq,omitempty"`
	MountRoot   string   `json:"mount_root,omitempty"`
}

type WorkspaceGitOutput struct {
	Action       string   `json:"action"`
	Result       any      `json:"result,omitempty"`
	WorkspaceGen uint64   `json:"workspace_gen"`
	ChangedPaths []string `json:"changed_paths,omitempty"`
}

// WorkspaceCapabilityInput forwards session-scoped service_* and device_* capability calls from Runner to Host.
type WorkspaceCapabilityInput struct {
	WSFSAuth
	Name        string `json:"name"`
	Domain      string `json:"domain"`
	Action      string `json:"action"`
	Confirmed   bool   `json:"confirmed,omitempty"`
	Args        []byte `json:"args,omitempty"` // JSON object bytes
	MinWriteSeq uint64 `json:"min_write_seq,omitempty"`
	MountRoot   string `json:"mount_root,omitempty"`
}

// AIProxyConfig configures Tier 1 remote model inference bridging over Kong Mesh.
type AIProxyConfig struct {
	ServerID   string `json:"server_id"`
	ProviderID string `json:"provider_id,omitempty"`
	Protocol   string `json:"protocol,omitempty"` // "openai" | "anthropic"
	Model      string `json:"model,omitempty"`
}

// AIProxyStreamInput proxies an HTTP inference request from a Workspace Host session to a paired peer.
type AIProxyStreamInput struct {
	ProviderID string            `json:"provider_id,omitempty"`
	Protocol   string            `json:"protocol,omitempty"` // "openai" | "anthropic"
	Model      string            `json:"model,omitempty"`
	Method     string            `json:"method"`
	Path       string            `json:"path"` // e.g. "/v1/messages", "/v1/chat/completions", "/v1/models"
	Headers    map[string]string `json:"headers,omitempty"`
	Body       []byte            `json:"body,omitempty"`
}

// WSFSOpenSettingsOutput reports the result of opening System Settings for
// remote workspace mounting (FSKit extension on macOS) and its current status.
type WSFSOpenSettingsOutput struct {
	Opened bool `json:"opened"`
	// OpenError is why nothing opened. It is empty when Opened is true.
	OpenError                 string `json:"open_error,omitempty"`
	SupportsAttachedWorkspace bool   `json:"supports_attached_workspace"`
	AttachedWorkspaceStatus   string `json:"attached_workspace_status"`
}
