package agentproto

import (
	"encoding/json"
	"maps"
	"strings"

	"kong/internal/kongproto"
)

// A chat lives on the computer that runs its agent. When its project is on
// another computer, that computer lends the folder. See docs/specs/chat-home.md.

// ProjectHost says which computer holds a project that a chat here works on.
// A project with one is a reference: a name for that computer's project, never
// a project of this computer.
type ProjectHost struct {
	Device string `json:"device"`
	OS     string `json:"os,omitempty"`
	// RootPath is where the project's folder is on that computer.
	RootPath string `json:"root_path,omitempty"`
	// Hooks is what the user decided on this computer about hooks of the
	// project, for an agent that wants each approved before it runs. The key is
	// the ID of the hook, which changes with what the hook says.
	Hooks map[string]HookChoice `json:"hooks,omitempty"`
}

// HookChoice is what the user decided about one hook of a project.
type HookChoice struct {
	Approved bool `json:"approved,omitempty"`
	Off      bool `json:"off,omitempty"`
}

// Clone returns a copy that shares nothing with h.
func (h *ProjectHost) Clone() *ProjectHost {
	if h == nil {
		return nil
	}
	out := *h
	out.Hooks = maps.Clone(h.Hooks)
	return &out
}

// IsElsewhere reports whether another computer holds the project.
func (p Project) IsElsewhere() bool {
	return p.Host != nil && p.Host.Device != ""
}

// OwnRoot is the project's folder on the computer that holds it, which is what
// people and other chats know it by. RootPath can be a mount of it.
func (p Project) OwnRoot() string {
	if p.IsElsewhere() {
		return p.Host.RootPath
	}
	return p.RootPath
}

// BorrowsProject reports whether the agent of this session works in a folder
// that another computer lends. Commands, searches and Git run there.
func (s Session) BorrowsProject() bool {
	return s.ProjectHost != ""
}

// Lent workspace states, as the project's computer keeps them for a chat that
// lives on another one.
const (
	LentWorkspaceInUse    = "in_use"
	LentWorkspaceSettled  = "settled"
	LentWorkspaceArchived = "archived"
)

// LentWorkspace is one chat on another computer that works on a project of
// this one. Every rule here that asks who uses a checkout or a service counts
// it like a chat of this computer.
type LentWorkspace struct {
	ChatHost     string `json:"chat_host"`
	SessionID    string `json:"session_id"`
	ProjectID    string `json:"project_id"`
	Title        string `json:"title,omitempty"`
	RuntimeMode  string `json:"runtime_mode,omitempty"`
	WorktreePath string `json:"worktree_path,omitempty"`
	// WorktreeLeaseID is the worktree that was made for the chat here.
	WorktreeLeaseID string `json:"worktree_lease_id,omitempty"`
	Branch          string `json:"branch,omitempty"`
	State           string `json:"state"`
	// SinceMs is when the chat got into that state, and SettledAtMs when it
	// was last settled, which stays when it is archived after that.
	SinceMs     int64 `json:"since_ms,omitempty"`
	SettledAtMs int64 `json:"settled_at_ms,omitempty"`
	// ToldAtMs is when the chat's computer said so, by its own clock. Older
	// news is ignored.
	ToldAtMs int64 `json:"told_at_ms,omitempty"`
	// Services is how many services of the chat run here.
	Services int `json:"services,omitempty"`
	// Working tells whether the chat had a running turn or background work
	// when it was last heard of.
	Working     bool  `json:"working,omitempty"`
	CreatedAtMs int64 `json:"created_at_ms"`
	SeenAtMs    int64 `json:"seen_at_ms"`
}

// SetState notes that the chat has been in state since sinceMs.
func (l *LentWorkspace) SetState(state string, sinceMs int64) {
	l.State, l.SinceMs = state, sinceMs
	switch state {
	case LentWorkspaceSettled:
		l.SettledAtMs = sinceMs
	case LentWorkspaceInUse:
		l.SettledAtMs = 0
	}
}

// Gone reports whether the chat is archived. Its folder is kept only for
// opening it again.
func (l LentWorkspace) Gone() bool { return l.State == LentWorkspaceArchived }

// AttachWorkspaceInput asks the project's computer for the folder a chat on
// the caller's computer works in. Asking again returns the same folder.
type AttachWorkspaceInput struct {
	// ChatHost is the device ID of the caller's computer.
	ChatHost    string `json:"chat_host"`
	SessionID   string `json:"session_id"`
	ProjectID   string `json:"project_id"`
	Title       string `json:"title,omitempty"`
	RuntimeMode string `json:"runtime_mode,omitempty"`
	// RepoName keeps the folder's name, and so its path on the caller's
	// computer, when the project was renamed since.
	RepoName string `json:"repo_name,omitempty"`
	// WorktreePath and WorktreeLeaseID choose a checkout other than the
	// project's own folder.
	WorktreePath    string `json:"worktree_path,omitempty"`
	WorktreeLeaseID string `json:"worktree_lease_id,omitempty"`
	Branch          string `json:"branch,omitempty"`
	ToldAtMs        int64  `json:"told_at_ms,omitempty"`
	// Engine is the agent that starts in the folder, if one is about to. The
	// answer then says what the project sets up for it, with the paths it has
	// below MountRoot on the caller's computer.
	Engine    string `json:"engine,omitempty"`
	MountRoot string `json:"mount_root,omitempty"`
}

// AttachWorkspaceOutput is the lent folder and what the chat's computer has to
// know about the project.
type AttachWorkspaceOutput struct {
	Attachment kongproto.WorkspaceAttachment `json:"attachment"`
	Project    Project                       `json:"project"`
	// Checkout is the folder's real path, and Branch what is checked out.
	Checkout string `json:"checkout"`
	Branch   string `json:"branch,omitempty"`
	// Git tells whether the checkout belongs to a Git repository.
	Git bool `json:"git,omitempty"`
	// Services is how many services of the chat run there.
	Services int `json:"services,omitempty"`
	// Setup is for the agent that the caller named.
	Setup *kongproto.ProjectSetup `json:"setup,omitempty"`
}

// LoanCheckInput asks the chat's computer whether a chat still needs the
// folder it was lent. It answers with a LentStateInput.
type LoanCheckInput struct {
	SessionID string `json:"session_id"`
}

// LentStateInput tells the project's computer what became of a chat that works
// on one of its projects.
type LentStateInput struct {
	SessionID string `json:"session_id"`
	// State is one of the lent workspace states, or "deleted".
	State   string `json:"state"`
	SinceMs int64  `json:"since_ms,omitempty"`
	Working bool   `json:"working,omitempty"`
	Title   string `json:"title,omitempty"`
	// ToldAtMs is when the chat's computer said this.
	ToldAtMs int64 `json:"told_at_ms,omitempty"`
	// RemoveWorktree goes with a deleted chat whose worktree the user wants
	// gone too, with what was not committed.
	RemoveWorktree bool `json:"remove_worktree,omitempty"`
}

// LentWorkspaceDeleted ends a loan: the chat was deleted or left the project.
const LentWorkspaceDeleted = "deleted"

// NewProjectReference makes the reference that a chat on this computer keeps
// of project, which the computer device holds.
func NewProjectReference(project Project, device, os string) Project {
	return Project{
		ID:            project.ID,
		Name:          project.Name,
		RootPath:      project.RootPath,
		CreatedAt:     project.CreatedAt,
		UpdatedAt:     project.UpdatedAt,
		Scripts:       project.Scripts,
		ApprovalRules: CloneProjectApprovalRules(project.ApprovalRules),
		ExtraRoots:    project.ExtraRoots,
		IssueStages:   project.IssueStages,
		Host: &ProjectHost{
			Device:   strings.TrimSpace(device),
			OS:       strings.TrimSpace(os),
			RootPath: project.RootPath,
		},
	}
}

// What a chat can ask the computer that holds its project to do with a
// checkout.
const (
	// CheckoutUse notes that the chat works in the checkout that Chat names,
	// and returns its branch.
	CheckoutUse = "use"
	// CheckoutSettings returns the worktree settings of the project.
	CheckoutSettings = "settings"
	// CheckoutStatus returns the branch and the changed files of Path.
	CheckoutStatus = "status"
	// CheckoutMerged returns whether all work in Path is merged somewhere.
	CheckoutMerged = "merged"
	// CheckoutRename renames the branch of the chat's worktree from Branch to
	// NewBranch.
	CheckoutRename = "rename_branch"
	// CheckoutRemove removes the worktree that was made for the chat, and
	// Branch with it when it is set.
	CheckoutRemove = "remove"
	// CheckoutSetupStart runs the project's setup script in Path,
	// CheckoutSetupRead waits for its next lines, and CheckoutSetupStop
	// closes its terminal.
	CheckoutSetupStart = "setup_start"
	CheckoutSetupRead  = "setup_read"
	CheckoutSetupStop  = "setup_stop"
)

// CheckoutInput asks the computer that holds a project to do something with a
// checkout for a chat on the caller's computer.
type CheckoutInput struct {
	Do   string               `json:"do"`
	Chat AttachWorkspaceInput `json:"chat"`

	Path      string `json:"path,omitempty"`
	LeaseID   string `json:"lease_id,omitempty"`
	Branch    string `json:"branch,omitempty"`
	NewBranch string `json:"new_branch,omitempty"`
	// ExactName refuses a branch name that is taken instead of numbering it.
	ExactName bool   `json:"exact_name,omitempty"`
	BaseRef   string `json:"base_ref,omitempty"`

	TerminalID string `json:"terminal_id,omitempty"`
	// After is how many lines of the setup script the caller has.
	After int `json:"after,omitempty"`
}

// CheckoutOutput is the answer to a CheckoutInput.
type CheckoutOutput struct {
	Branch string `json:"branch,omitempty"`
	// Git tells whether the project is a Git repository, once it is used.
	Git      bool                      `json:"git,omitempty"`
	Changed  []string                  `json:"changed,omitempty"`
	Merged   bool                      `json:"merged,omitempty"`
	Settings *ResolvedWorktreeSettings `json:"settings,omitempty"`

	Setup *WorktreeSetupScriptMeta `json:"setup,omitempty"`
	Lines []string                 `json:"lines,omitempty"`
	// Next is the After of the next read.
	Next     int  `json:"next,omitempty"`
	Done     bool `json:"done,omitempty"`
	ExitCode *int `json:"exit_code,omitempty"`
}

// What a chat can ask the computer that holds its project to do with the record
// of its files. See docs/specs/rollback.md 4.5.
const (
	// WorkspaceFilesBegin records the worktree before a turn,
	// WorkspaceFilesName links that record to TurnID, and WorkspaceFilesEnd
	// records the worktree after the turn.
	WorkspaceFilesBegin = "begin"
	WorkspaceFilesName  = "name"
	WorkspaceFilesEnd   = "end"
	// WorkspaceFilesPreview says what taking back the files of Removed would
	// do, and WorkspaceFilesRestore does it if they are still as Token says.
	WorkspaceFilesPreview = "preview"
	WorkspaceFilesRestore = "restore"
	// WorkspaceFilesPlanUndo works out how to bring the files of Mark back, and
	// WorkspaceFilesUndo does it.
	WorkspaceFilesPlanUndo = "plan_undo"
	WorkspaceFilesUndo     = "undo"
	// WorkspaceFilesSettle makes the files agree with the messages, which Mark
	// describes.
	WorkspaceFilesSettle = "settle"

	// More values of Refused, next to those of RollbackFiles.
	WorkspaceFilesChanged     = "changed"      // the files are not as Token says
	WorkspaceFilesNothingHeld = "nothing_held" // the files of Mark cannot come back any more
	WorkspaceFilesFailed      = "failed"
)

// WorkspaceFilesInput asks the computer that holds a project to record or take
// back the files of a chat on the caller's computer.
type WorkspaceFilesInput struct {
	Do   string               `json:"do"`
	Chat AttachWorkspaceInput `json:"chat"`

	TurnID  string           `json:"turn_id,omitempty"`
	Removed []string         `json:"removed,omitempty"` // turn IDs
	Token   string           `json:"token,omitempty"`
	Mark    *SessionRollback `json:"mark,omitempty"`
}

// WorkspaceFilesOutput is the answer to a WorkspaceFilesInput.
type WorkspaceFilesOutput struct {
	Preview  RollbackFiles   `json:"preview,omitzero"`
	Restored SessionRollback `json:"restored,omitzero"` // only its Files and FilesID
	// Refused is why nothing was done, and Path the file that is in the way.
	Refused string `json:"refused,omitempty"`
	Path    string `json:"path,omitempty"`
	Error   string `json:"error,omitempty"` // with WorkspaceFilesFailed
	// Held tells that the files of Mark are still rolled back.
	Held bool `json:"held,omitempty"`
}

// CreateWorktreeInput asks the computer that holds a project for a new
// worktree for a chat on the caller's computer.
type CreateWorktreeInput struct {
	Chat            AttachWorkspaceInput `json:"chat"`
	Branch          string               `json:"branch"`
	BaseRef         string               `json:"base_ref,omitempty"`
	StartFromOrigin bool                 `json:"start_from_origin,omitempty"`
}

// CreateWorktreeOutput is the worktree that was made.
type CreateWorktreeOutput struct {
	Path    string `json:"path"`
	LeaseID string `json:"lease_id"`
	Branch  string `json:"branch"`
	// NewBranch tells whether the branch was made with it.
	NewBranch bool `json:"new_branch,omitempty"`
}

// PeerNote is a message between two of the user's computers that must arrive,
// also when one of them is off when it is written.
type PeerNote struct {
	Seq  int64           `json:"seq"`
	Kind string          `json:"kind"`
	Body json.RawMessage `json:"body,omitempty"`
	AtMs int64           `json:"at_ms,omitempty"`
}

// DeliverPeerNotesInput hands over notes in the order they were written.
type DeliverPeerNotesInput struct {
	// From is the device ID of the computer that wrote them.
	From  string     `json:"from"`
	Notes []PeerNote `json:"notes"`
}

// DeliverPeerNotesOutput confirms every note up to AppliedSeq.
type DeliverPeerNotesOutput struct {
	AppliedSeq int64 `json:"applied_seq"`
}

// Kinds of notes.
const (
	// PeerNoteLoanState tells the project's computer what became of a chat.
	PeerNoteLoanState = "loan_state"
	// PeerNoteLoanChanged tells the chat's computer about its checkout.
	PeerNoteLoanChanged = "loan_changed"
	// PeerNoteProjectRemoved tells a computer that a project its chats work
	// on was removed.
	PeerNoteProjectRemoved = "project_removed"
	// PeerNoteAskAnswered brings an answer to the chat that asked.
	PeerNoteAskAnswered = "ask_answered"
	// PeerNoteSessionWaits tells a chat that one it started waits for an
	// approval or an answer, or no longer does.
	PeerNoteSessionWaits = "session_waits"
	// PeerNoteWorkEnded tells the chat that started work how it ended.
	PeerNoteWorkEnded = "work_ended"
	// PeerNoteWorkProgress brings what work of a Bot has reached to its chat.
	PeerNoteWorkProgress = "work_progress"
)

// LoanChanged is what the project's computer tells a chat about its checkout,
// after a worktree was renamed or removed there or a service started or ended.
type LoanChanged struct {
	SessionID       string `json:"session_id"`
	WorktreePath    string `json:"worktree_path"`
	WorktreeLeaseID string `json:"worktree_lease_id,omitempty"`
	Branch          string `json:"branch,omitempty"`
	Services        int    `json:"services,omitempty"`
}

// ProjectRemoved names a project that its computer removed.
type ProjectRemoved struct {
	ProjectID string `json:"project_id"`
}

// SessionRef names a chat on any of the user's computers.
type SessionRef struct {
	// Device is the ID of the computer that holds the chat, empty for this one.
	Device    string `json:"device,omitempty"`
	SessionID string `json:"session_id"`
}

// SessionCaller is the chat that uses a session tool on a chat of another
// computer. That computer applies the same rules to it as to a chat of its own.
type SessionCaller struct {
	// Device is the ID of the computer that holds the caller.
	Device string `json:"device"`
	// Session is what the rules and the message need of the caller, or nil when
	// the user calls.
	Session *Session `json:"session,omitempty"`
	// Home is the chat that hears how work the caller starts ends. It is not
	// always the caller: a Bot's check-in reports to the Bot's chat.
	Home string `json:"home,omitempty"`
	// Ask goes with a message or a new chat whose answer the caller waits for.
	Ask *LentAsk `json:"ask,omitempty"`
	// ForUser tells that the user themselves asked for the turn that calls.
	ForUser bool `json:"for_user,omitempty"`
	// Talk goes with the start of a Bot's work: the conversation it came from.
	Talk string `json:"talk,omitempty"`
	// Said is the word of the user that the call shows, as the caller's
	// computer found it in what they wrote.
	Said *IssueQuote `json:"said,omitempty"`
}

// LentAsk is an ask that goes to a chat on another computer. That computer
// keeps it until the chat answers, and sends the answer as a note.
type LentAsk struct {
	ID    string `json:"id"`
	Tree  string `json:"tree"`
	Lent  int    `json:"lent"` // how many asks the answerer may still make
	Check bool   `json:"check,omitempty"`
}

// SessionWaits tells the chat that leads another one what that one waits for.
type SessionWaits struct {
	Lead      string `json:"lead"` // the chat to tell
	SessionID string `json:"session_id"`
	RequestID string `json:"request_id"`
	Title     string `json:"title,omitempty"`
	Text      string `json:"text,omitempty"`
	// Settled tells that the request is no longer open.
	Settled bool `json:"settled,omitempty"`
}

// WorkEnded tells a chat that work it started on another computer, and wanted
// to hear of, has ended.
type WorkEnded struct {
	Home      string `json:"home"` // the chat to tell
	SessionID string `json:"session_id"`
	Title     string `json:"title,omitempty"`
	Status    string `json:"status"`
	Summary   string `json:"summary,omitempty"`
	// Lost tells that nobody stopped interrupted work: Kong restarted.
	Lost bool `json:"lost,omitempty"`
}

// WorkProgress is a milestone of a Bot's work, a line for its user.
type WorkProgress struct {
	Home      string `json:"home"` // the Bot's chat
	SessionID string `json:"session_id"`
	Title     string `json:"title,omitempty"`
	Text      string `json:"text"`
}

// AskAnswered brings the end of a lent ask back.
type AskAnswered struct {
	AskID  string `json:"ask_id"`
	State  string `json:"state"`
	Result string `json:"result,omitempty"`
	// Unused is how many of the lent asks the answerer did not make.
	Unused int `json:"unused,omitempty"`
}

// CallerRecord is the part of a session that its own computer sends along when
// the session uses a tool on a chat of another computer.
func CallerRecord(sess Session) *Session {
	return &Session{
		ID:            sess.ID,
		ProjectID:     sess.ProjectID,
		ProjectHost:   sess.ProjectHost,
		Title:         sess.Title,
		Status:        sess.Status,
		RuntimeMode:   sess.RuntimeMode,
		UserSelection: sess.UserSelection.Clone(),
		Lineage:       sess.Lineage,
		BotID:         sess.BotID,
		BotHost:       sess.BotHost,
		Issue:         sess.Issue.Clone(),
		Schedulers:    SessionSchedulers{Room: sess.Schedulers.Room.Clone(), Flow: sess.Schedulers.Flow.Clone()},
	}
}

// SessionToolInput has the computer that holds a chat run a session tool for a
// caller on another computer.
type SessionToolInput struct {
	Tool   string          `json:"tool"`
	Args   json.RawMessage `json:"args,omitempty"`
	Caller SessionCaller   `json:"caller"`
	// Files are those on the caller's computer that Args names.
	Files []string `json:"files,omitempty"`
	// Approved tells that the user agreed to this call on the caller's computer.
	Approved bool `json:"approved,omitempty"`
}
