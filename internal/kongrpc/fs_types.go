package kongrpc

type FSListInput struct {
	Path          string `json:"path,omitempty"`
	IncludeHidden bool   `json:"include_hidden,omitempty"`
	DirsOnly      bool   `json:"dirs_only,omitempty"`
}

type FSEntry struct {
	Name      string `json:"name"`
	Path      string `json:"path"`
	IsDir     bool   `json:"is_dir"`
	IsSymlink bool   `json:"is_symlink,omitempty"`
	Size      int64  `json:"size"`
	ModTime   string `json:"mod_time,omitempty"`
}

type FSListOutput struct {
	Path      string    `json:"path"`
	Parent    string    `json:"parent,omitempty"`
	HomeDir   string    `json:"home_dir,omitempty"`
	Entries   []FSEntry `json:"entries"`
	Truncated bool      `json:"truncated,omitempty"`
}

// FSListAheadInput asks for folders which a file tree shows, before anyone
// opens them.
type FSListAheadInput struct {
	Folders []string `json:"folders"`
}

type FSListAheadOutput struct {
	Folders []FSFolder `json:"folders"`
}

// FSFolder is all that a folder holds, hidden files included. Path is the one
// it was asked for with.
type FSFolder struct {
	Path    string    `json:"path"`
	Entries []FSEntry `json:"entries"`
}

type FSMkdirInput struct {
	Path string `json:"path"`
}

type FSSearchInput struct {
	Path          string `json:"path"`
	Query         string `json:"query"`
	IncludeHidden bool   `json:"include_hidden,omitempty"`
	MaxResults    int    `json:"max_results,omitempty"`
}

type FSSearchEntry struct {
	Name    string `json:"name"`
	RelPath string `json:"rel_path"`
	Path    string `json:"path"`
	IsDir   bool   `json:"is_dir"`
	Size    int64  `json:"size"`
	ModTime string `json:"mod_time,omitempty"`
}

type FSSearchOutput struct {
	Root      string          `json:"root"`
	Entries   []FSSearchEntry `json:"entries"`
	Truncated bool            `json:"truncated,omitempty"`
}

type FSWriteInput struct {
	Path       string `json:"path"`
	Content    string `json:"content"`
	Encoding   string `json:"encoding,omitempty"` // "utf8" (default) or "base64"
	CreateOnly bool   `json:"create_only,omitempty"`
}

type FSWriteOutput struct {
	Path    string `json:"path"`
	Size    int64  `json:"size"`
	ModTime string `json:"mod_time,omitempty"`
	// Tag names the version written, as reading the file does.
	Tag string `json:"tag,omitempty"`
}

type FSRenameInput struct {
	OldPath string `json:"old_path"`
	NewPath string `json:"new_path"`
}

type FSRenameOutput struct {
	OldPath string `json:"old_path"`
	NewPath string `json:"new_path"`
}

type FSDeleteInput struct {
	Path      string `json:"path"`
	Recursive bool   `json:"recursive,omitempty"`
}

type FSDeleteOutput struct {
	Path    string `json:"path"`
	Deleted bool   `json:"deleted"`
}

type FSStatInput struct {
	Path string `json:"path"`
	// Paths asks in the same request what further paths name.
	Paths []string `json:"paths,omitempty"`
}

// FSPathKind says what one of the further paths of an fs.stat request names.
type FSPathKind struct {
	Path string `json:"path,omitempty"` // as the computer reads it
	Kind string `json:"kind"`           // "file", "directory", or "missing"
}

type FSStatOutput struct {
	Path          string `json:"path"`
	RealPath      string `json:"real_path,omitempty"`
	Name          string `json:"name"`
	Exists        bool   `json:"exists"`
	IsDir         bool   `json:"is_dir"`
	IsSymlink     bool   `json:"is_symlink,omitempty"`
	BrokenSymlink bool   `json:"broken_symlink,omitempty"`
	Size          int64  `json:"size"`
	Mode          string `json:"mode,omitempty"`
	ModTime       string `json:"mod_time,omitempty"`
	Kind          string `json:"kind"` // "directory", "text", "image", "sqlite", "pdf", "binary", "missing"
	Mime          string `json:"mime,omitempty"`
	// Paths answers for the further paths of the request, in their order. An
	// older Kong leaves it out.
	Paths []FSPathKind `json:"paths,omitempty"`
}

type FSReadInput struct {
	Path   string `json:"path"`
	Offset int64  `json:"offset,omitempty"`
	Limit  int    `json:"limit,omitempty"`
}

type FSReadOutput struct {
	Path      string `json:"path"`
	Size      int64  `json:"size"`
	Offset    int64  `json:"offset"`
	BytesRead int    `json:"bytes_read"`
	EOF       bool   `json:"eof"`
	Truncated bool   `json:"truncated"`
	Encoding  string `json:"encoding"` // "utf8" or "base64"
	Content   string `json:"content"`
	Kind      string `json:"kind"`
	Mime      string `json:"mime,omitempty"`
}

type FSGitInfoInput struct {
	Path       string `json:"path"`
	BranchOnly bool   `json:"branch_only,omitempty"`
}

type FSGitInfoOutput struct {
	IsRepo bool              `json:"is_repo"`
	Root   string            `json:"root,omitempty"`
	Branch string            `json:"branch,omitempty"`
	Files  map[string]string `json:"files,omitempty"`
}

type FSGitDiffInput struct {
	Path             string `json:"path"`
	File             string `json:"file,omitempty"`
	Staged           bool   `json:"staged,omitempty"`
	BaseRef          string `json:"base_ref,omitempty"`
	IncludeUntracked bool   `json:"include_untracked,omitempty"`
}

type FSGitDiffOutput struct {
	IsRepo    bool   `json:"is_repo"`
	Root      string `json:"root,omitempty"`
	Diff      string `json:"diff"`
	Truncated bool   `json:"truncated,omitempty"`
}

type FSGitFileChange struct {
	Path      string `json:"path"`
	OldPath   string `json:"old_path,omitempty"`
	Status    string `json:"status"` // "M", "A", "D", "R", "U", "C"
	Staged    bool   `json:"staged,omitempty"`
	Unstaged  bool   `json:"unstaged,omitempty"`
	Additions int    `json:"additions"`
	Deletions int    `json:"deletions"`
	Binary    bool   `json:"binary,omitempty"`
}

type FSGitSummaryInput struct {
	Path    string `json:"path"`
	BaseRef string `json:"base_ref,omitempty"`
}

type FSFileScriptItem struct {
	Name    string `json:"name"`
	Command string `json:"command"`
	Icon    string `json:"icon,omitempty"`
	Source  string `json:"source"` // "t3.json" or "package.json"
}

type FSGitSummaryOutput struct {
	IsRepo         bool   `json:"is_repo"`
	Root           string `json:"root,omitempty"`
	Branch         string `json:"branch,omitempty"`
	Detached       bool   `json:"detached,omitempty"`
	Upstream       string `json:"upstream,omitempty"`
	Ahead          int    `json:"ahead,omitempty"`
	Behind         int    `json:"behind,omitempty"`
	DefaultBranch  string `json:"default_branch,omitempty"`
	EffectiveBase  string `json:"effective_base,omitempty"`
	TotalAdditions int    `json:"total_additions"`
	TotalDeletions int    `json:"total_deletions"`
	ChangedFiles   int    `json:"changed_files"`
	HasStaged      bool   `json:"has_staged,omitempty"`
	HasRemote      bool   `json:"has_remote,omitempty"`
	// CodeHost is what the code host of the repository runs, "github" or
	// "gitlab", empty for an address Kong does not know. HasHostTool tells that
	// gh or glab is there to open requests on it.
	CodeHost    string             `json:"code_host,omitempty"`
	HasHostTool bool               `json:"has_host_tool,omitempty"`
	Files       []FSGitFileChange  `json:"files,omitempty"`
	FileScripts []FSFileScriptItem `json:"file_scripts,omitempty"`
}

type FSGitBranchesInput struct {
	Path string `json:"path"`
}

type FSGitBranchItem struct {
	Name         string `json:"name"`
	Current      bool   `json:"current,omitempty"`
	Remote       bool   `json:"remote,omitempty"`
	IsDefault    bool   `json:"is_default,omitempty"`
	WorktreePath string `json:"worktree_path,omitempty"`
	Upstream     string `json:"upstream,omitempty"`
	Subject      string `json:"subject,omitempty"`
	UpdatedAt    int64  `json:"updated_at,omitempty"`
}

type FSGitCheckoutPRInput struct {
	Path           string `json:"path"`
	PRRef          string `json:"pr_ref"`
	CreateWorktree bool   `json:"create_worktree,omitempty"`
	ProjectID      string `json:"project_id,omitempty"`
	SessionID      string `json:"session_id,omitempty"`
}

type FSGitCheckoutPROutput struct {
	PRNumber     int    `json:"pr_number"`
	Branch       string `json:"branch"`
	WorktreePath string `json:"worktree_path,omitempty"`
	Reused       bool   `json:"reused,omitempty"`
	Refreshed    bool   `json:"refreshed,omitempty"`
}

type FSGitBranchesOutput struct {
	IsRepo   bool              `json:"is_repo"`
	Root     string            `json:"root,omitempty"`
	Current  string            `json:"current,omitempty"`
	Branches []FSGitBranchItem `json:"branches,omitempty"`
}

type FSGitCheckoutInput struct {
	Path       string `json:"path"`
	Branch     string `json:"branch"`
	Create     bool   `json:"create,omitempty"`
	StartPoint string `json:"start_point,omitempty"`
}

type FSGitCheckoutOutput struct {
	Branch string `json:"branch"`
	Output string `json:"output,omitempty"`
}

type FSGitActionInput struct {
	Path          string   `json:"path"`
	Action        string   `json:"action"` // "generate_message", "commit", "commit_push", "push", "pull", "fetch", "create_pr"
	Message       string   `json:"message,omitempty"`
	PRTitle       string   `json:"pr_title,omitempty"`
	PRBody        string   `json:"pr_body,omitempty"`
	PRBase        string   `json:"pr_base,omitempty"`
	PRDraft       bool     `json:"pr_draft,omitempty"`
	StageAll      bool     `json:"stage_all,omitempty"`
	Files         []string `json:"files,omitempty"`
	FeatureBranch bool     `json:"feature_branch,omitempty"`
}

type FSGitActionOutput struct {
	Action           string   `json:"action"`
	Branch           string   `json:"branch,omitempty"`
	CommitSHA        string   `json:"commit_sha,omitempty"`
	Summary          string   `json:"summary,omitempty"`
	Output           string   `json:"output,omitempty"`
	PRURL            string   `json:"pr_url,omitempty"`
	CodeHost         string   `json:"code_host,omitempty"`
	GeneratedMessage string   `json:"generated_message,omitempty"`
	PushHooks        []string `json:"push_hooks,omitempty"`
}

type FSGitPullRequestsInput struct {
	Path string `json:"path"`
}

type FSGitPullRequestItem struct {
	Number      int    `json:"number"`
	Title       string `json:"title"`
	State       string `json:"state"` // "OPEN", "CLOSED", "MERGED"
	IsDraft     bool   `json:"is_draft,omitempty"`
	URL         string `json:"url"`
	HeadRefName string `json:"head_ref_name"`
	BaseRefName string `json:"base_ref_name"`
	Author      string `json:"author,omitempty"`
	UpdatedAt   string `json:"updated_at,omitempty"`
	Additions   int    `json:"additions,omitempty"`
	Deletions   int    `json:"deletions,omitempty"`
	Body        string `json:"body,omitempty"`
}

type FSGitPullRequestsOutput struct {
	IsRepo       bool                   `json:"is_repo"`
	Available    bool                   `json:"available"`
	CodeHost     string                 `json:"code_host,omitempty"`
	CurrentPR    *FSGitPullRequestItem  `json:"current_pr,omitempty"`
	PullRequests []FSGitPullRequestItem `json:"pull_requests,omitempty"`
}

type FSUploadAttachmentOutput struct {
	UploadID  string `json:"upload_id"`
	Path      string `json:"path"`
	Size      int64  `json:"size"`
	Completed bool   `json:"completed"`
}
