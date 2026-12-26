// Package worktree renders worktree setup, branch, and removal UI for chat sessions.
// Active spec: docs/specs/worktrees.md
package worktree

import (
	"context"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
)

// AdaptivePanelOpts configures adaptive dialog/sheet panel styling without importing root helpers.
type AdaptivePanelOpts struct {
	Sheet         bool
	BorderColor   ui.Color
	DesktopRadius float32
	TopPad        float32
	HorizPad      float32
	BottomPad     float32
}

// BranchList is what a pane knows of its project's local branches, the most
// recently committed first.
type BranchList struct {
	Branches []kongrpc.FSGitBranchItem
	Loading  bool
	Err      string
}

// Host supplies workspace, session, branch, terminal, RPC, and overlay primitives to worktree UI.
type Host interface {
	LocalServerID() string
	SplitServerEntityID(id string) (serverID, rawID string)
	DraftState() *DraftState
	OrphanConfirm() *OrphanConfirm
	SelectedRepos(projectID string) []string
	SetSelectedRepos(projectID string, repos []string)
	FindSession(sessionID string) (agentproto.Session, bool)
	FindSessionAny(sessionID string) (agentproto.Session, bool)
	AllSessions() (active []agentproto.Session, archived []agentproto.Session)
	SidebarSessionGroups() map[string]string
	FindProject(projectID string) (agentproto.Project, bool)
	PaneBranches(blockID, rootPath string) BranchList
	OpenBranchesPopover(c *ui.Context, blockID string)
	LoadBranches(blockID, rootPath string)
	OnCheckoutPRResult(blockID, projectID, branch, wtPath string, err error)
	OnRebindPane(blockID, wtPath, branch string)
	RestoreSetupDraft(blockID, prompt string, atts []string)
	ActivateOrOpenTerminalByID(terminalID string)
	ArchiveSession(sessionID string)
	ArchiveSessions(sessionIDs []string)
	DeleteSession(sessionID string)
	CallAgentRPCWithGeneration(ctx context.Context, serverID, method string, params, out any) error
	BeginSettingsFetch() (alreadyLoading bool)
	EndSettingsFetch()
	SyncHydratedWorktreeDraft(serverID string, settings agentproto.WorktreeSettings)
	RunOnMain(fn func())
	MonoFontFamily() string
	MotionDisabled(c *ui.Context) bool
	TouchHapticSelection(c *ui.Context)
	Msg() locales.Messages
	QueueToast(kind, title, body string)
	QueueErrorToast(err error)
	ConfigureAdaptiveDialog(c *ui.Context, backdrop, panel ui.Element, desktopMaxW float32) (sheet bool)
	StyleAdaptiveDialogPanel(c *ui.Context, panel ui.Element, opts AdaptivePanelOpts)
	BindAdaptiveSheetGesture(c *ui.Context, backdrop, panel ui.Element, opts kit.AdaptiveSheetGestureOpts) (dismissed bool)
	InvalidateAllWindows()
}

// Controller owns composer worktree controls, setup progress cards, and orphan delete modals.
type Controller struct {
	host Host
}

// NewController constructs a worktree UI controller backed by host.
func NewController(host Host) *Controller {
	return &Controller{host: host}
}
