package main

import (
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
)

func setupWorkspaceSplitChats(t *testing.T, env *sidebarTestEnv) (*WorkspaceWindow, *UIBlock, *UIBlock) {
	t.Helper()
	a := env.a
	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	left := wl.Blocks[win.FocusedBlockID]
	rightID := wl.SplitBlockSideWithPercent(left.ID, "right", blockKindAgentChat, 50)
	a.chatCtrl().BindActivePaneToSession(env.s2.ID)
	right := wl.Blocks[rightID]
	if left.SessionID != env.s1.ID || right == nil || right.SessionID != env.s2.ID {
		t.Fatal("setup failed to open A and B in two panes")
	}
	return win, left, right
}

func openWorkspaceTestSideChat(t *testing.T, env *sidebarTestEnv, main *UIBlock) (agentproto.Session, string) {
	t.Helper()
	side, snap, err := env.svc.CreateSideChat(agentproto.CreateSideChatOptions{
		ParentSessionID: main.SessionID,
		Title:           "Workspace side chat",
	})
	if err != nil {
		t.Fatal(err)
	}
	env.a.chatCtrl().ApplyAgentIndex(snap)
	sideID := env.a.companion().OpenSideChatPane(side.ID, main.ID)
	if sideID == "" {
		t.Fatal("setup failed to open side chat")
	}
	return side, sideID
}

func TestWorkspaceClosingChatPaneKeepsCurrentDraft(t *testing.T) {
	env := setupSidebarTestWorkspace(t, "en")
	a, tt := env.a, env.tt
	win, left, right := setupWorkspaceSplitChats(t, env)
	tt.Frame()
	const draft = "An unsent draft in B"
	attachment := filepath.Join(env.proj1.RootPath, "draft.txt")
	if err := os.WriteFile(attachment, []byte(draft), 0o600); err != nil {
		t.Fatal(err)
	}
	pane := a.chatCtrl().State.EnsurePaneView(right.ID)
	pane.Draft = draft
	pane.Attachments = []string{attachment}
	if !a.closeFocusedPane() {
		t.Fatal("close shortcut did not close the focused split")
	}
	tt.Frame()
	click(t, tt, env.s2.Title)
	tt.Frame()
	if left.SessionID != env.s2.ID || win.FocusedBlockID != left.ID {
		t.Fatal("could not reopen the same session")
	}
	reopened := a.chatCtrl().State.EnsurePaneView(left.ID)
	if reopened.Draft != draft || !slices.Equal(reopened.Attachments, []string{attachment}) {
		t.Fatalf("reopening the same session lost draft or attachments: %q, %v", reopened.Draft, reopened.Attachments)
	}
}

func TestWorkspaceTerminalFocusSwitchesItsOwner(t *testing.T) {
	env := setupSidebarTestWorkspace(t, "en")
	a := env.a
	win, left, right := setupWorkspaceSplitChats(t, env)
	wl := a.wsCtrl().EnsureLayout()
	termID := wl.SplitBlockSideWithPercent(right.ID, "down", blockKindTerminal, 50)
	terminal := wl.Blocks[termID]
	a.bindTerminalBlockOwnerFromAnchor(terminal, right)
	if terminal.AgentSessionID != env.s2.ID || win.FocusedBlockID != termID {
		t.Fatal("setup failed to focus B's bound terminal")
	}
	a.chatCtrl().BindActivePaneToSession(env.s3.ID)
	if left.SessionID != env.s1.ID || right.SessionID != env.s3.ID {
		t.Fatalf("selecting C while focused in B's terminal: left replaced by C=%t, right still B=%t",
			left.SessionID == env.s3.ID, right.SessionID == env.s2.ID)
	}
	parked := a.wsCtrl().SessionLayouts[kit.SessionPaneOwnerKey(env.s2.ID, "", "")]
	if wl.Blocks[termID] != nil || parked == nil || parked.Blocks[termID] != terminal {
		t.Fatal("the terminal did not remain with its owning session")
	}
}

func TestWorkspaceHistoryRestoresOriginalSplit(t *testing.T) {
	env := setupSidebarTestWorkspace(t, "en")
	a, tt := env.a, env.tt
	win, left, right := setupWorkspaceSplitChats(t, env)
	tt.SetSize(1440, 860)
	tt.Frame()
	click(t, tt, env.s3.Title)
	if right.SessionID != env.s3.ID {
		t.Fatal("setup failed to select C in the right pane")
	}
	tt.Frame()
	bounds, _ := splitPaneBounds(t, tt, a.msg().ContentPaneLabel())
	tt.ClickAt(bounds.X+12, bounds.Y+105)
	tt.Frame()
	if win.FocusedBlockID != left.ID {
		t.Fatal("setup failed to focus left pane without selecting a session")
	}
	tt.Key(ui.Super, ui.KeyBracketLeft)
	tt.Frame()
	if left.SessionID != env.s1.ID || right.SessionID != env.s2.ID {
		t.Fatalf("Back to B: left replaced by B=%t, right still C=%t",
			left.SessionID == env.s2.ID, right.SessionID == env.s3.ID)
	}
}

func TestWorkspaceHistoryRestoresSideChatUnderParent(t *testing.T) {
	env := setupSidebarTestWorkspace(t, "en")
	a, tt := env.a, env.tt
	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	main := wl.Blocks[win.FocusedBlockID]
	side, sideID := openWorkspaceTestSideChat(t, env, main)
	wl.AddWindow(blockKindAgentChat)
	a.chatCtrl().BindActivePaneToSession(env.s3.ID)
	if !(&shortcutsHost{a: a}).CycleWorkspaceTab(-1) || wl.ActiveWindow() != win || a.chatCtrl().State.PaletteNav.NavHistory[a.chatCtrl().State.PaletteNav.NavIndex].SessionID != side.ID {
		t.Fatal("setup failed to record side chat in workspace history")
	}
	tt.SetSize(1440, 860)
	tt.Frame()
	click(t, tt, env.s2.Title)
	if main.SessionID != env.s2.ID || wl.Blocks[sideID] != nil {
		t.Fatal("setup failed to park the side chat")
	}
	tt.Key(ui.Super, ui.KeyBracketLeft)
	tt.Frame()
	rpBlk := a.wsCtrl().FindOwnedRightPanelBlock(win, main)
	if main.SessionID != env.s1.ID || rpBlk == nil || wl.Blocks[sideID] == nil || win.FocusedBlockID != rpBlk.ID || a.wsCtrl().ActiveRightPanelSideChatBlock(rpBlk) != wl.Blocks[sideID] {
		t.Fatalf("Back to side chat: side chat replaced main=%t, original side pane still parked=%t",
			main.SessionID == side.ID, wl.Blocks[sideID] == nil)
	}
}

func TestWorkspaceSelectingMinimizedSessionRestoresExistingFloat(t *testing.T) {
	env := setupSidebarTestWorkspace(t, "en")
	a, tt := env.a, env.tt
	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	main := wl.Blocks[win.FocusedBlockID]
	floatID := wl.AddFloatingLayer(blockKindAgentChat)
	a.chatCtrl().BindActivePaneToSession(env.s2.ID)
	floatLayer := win.Layers[len(win.Layers)-1]
	if wl.Blocks[floatID].SessionID != env.s2.ID || !wl.MinimizeFocusedFloating() {
		t.Fatal("setup failed to minimize B's floating pane")
	}
	tt.Frame()
	click(t, tt, env.s2.Title)
	tt.Frame()
	if floatLayer.Minimized || win.FocusedBlockID != floatID || main.SessionID != env.s1.ID {
		t.Fatalf("selecting B from sidebar: float stayed minimized=%t, B duplicated into main=%t",
			floatLayer.Minimized, main.SessionID == env.s2.ID && wl.Blocks[floatID].SessionID == env.s2.ID)
	}
}

func TestWorkspaceClosingOnlyTiledPaneKeepsItsFloatingPane(t *testing.T) {
	env := setupSidebarTestWorkspace(t, "en")
	a := env.a
	wl := a.wsCtrl().EnsureLayout()
	win := wl.AddWindow(blockKindAgentChat)
	tiledID := win.FocusedBlockID
	a.chatCtrl().BindActivePaneToSession(env.s2.ID)
	floatID := wl.AddFloatingLayer(blockKindAgentChat)
	a.chatCtrl().BindActivePaneToSession(env.s3.ID)
	if wl.Blocks[floatID].SessionID != env.s3.ID {
		t.Fatal("setup failed to open C in the floating pane")
	}
	win.FocusedBlockID = tiledID
	if !a.closeFocusedPane() {
		t.Fatal("close shortcut did not close the tiled pane")
	}
	if got := wl.WindowContainingBlock(floatID); got == nil {
		t.Fatalf("closing tiled pane discarded floating pane; workspace itself removed=%t", wl.ActiveWindow() != win)
	}
}

func TestWorkspaceClosingParentDoesNotStrandSideChat(t *testing.T) {
	env := setupSidebarTestWorkspace(t, "en")
	a, tt := env.a, env.tt
	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	main := wl.Blocks[win.FocusedBlockID]
	side, sideID := openWorkspaceTestSideChat(t, env, main)
	const draft = "Unsent side question"
	a.chatCtrl().State.EnsurePaneView(sideID).Draft = draft
	win.FocusedBlockID = main.ID
	if !a.closeFocusedPane() {
		t.Fatal("close shortcut did not close the parent")
	}
	tt.Frame()
	if wl.Blocks[sideID] != nil {
		t.Fatal("closing the parent left the side chat visible")
	}
	if _, ok := a.chatCtrl().AgentFindSession(side.ID); !ok {
		t.Fatal("closing the parent discarded its unused side chat")
	}
	a.chatCtrl().BindActivePaneToSession(env.s1.ID)
	reopenedID := a.companion().OpenSideChatPane(side.ID, win.FocusedBlockID)
	if reopenedID == "" || a.chatCtrl().State.EnsurePaneView(reopenedID).Draft != draft {
		t.Fatal("reopening the parent and side chat lost the side draft")
	}
}

func TestWorkspaceClosingExistingOrphanSideChatReturnsToDraft(t *testing.T) {
	env := setupSidebarTestWorkspace(t, "en")
	a, tt := env.a, env.tt
	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	main := wl.Blocks[win.FocusedBlockID]
	side, sideID := openWorkspaceTestSideChat(t, env, main)
	layer := win.Layers[0]
	layer.Layout, _ = kit.RemoveTreeLeaf(layer.Layout, main.ID)
	delete(wl.Blocks, main.ID)
	tt.Frame()
	if !a.closeFocusedPane() {
		t.Fatal("closing the orphaned side chat Right Panel failed")
	}
	tt.Frame()
	if wl.Blocks[sideID] != nil {
		t.Fatal("the orphaned side chat remained visible after closing")
	}
	if _, ok := a.chatCtrl().AgentFindSession(side.ID); !ok {
		t.Fatal("closing the orphaned pane discarded its unused side chat")
	}
	if blk := wl.Blocks[win.FocusedBlockID]; blk == nil || blk.Kind != blockKindAgentChat || blk.SessionID != "" {
		t.Fatalf("closing the last side chat did not return to a draft: %+v", blk)
	}
}

func TestWorkspaceClosingOtherPanesKeepsFocusedSideChatAndParent(t *testing.T) {
	env := setupSidebarTestWorkspace(t, "en")
	a := env.a
	wl := a.wsCtrl().EnsureLayout()
	win, parent, peer := setupWorkspaceSplitChats(t, env)
	_, sideID := openWorkspaceTestSideChat(t, env, parent)
	rpBlk := a.wsCtrl().FindOwnedRightPanelBlock(win, parent)
	if !a.executeShortcut("pane.close_others") {
		t.Fatal("close other panes did not close the independent split")
	}
	if wl.Blocks[peer.ID] != nil || wl.Blocks[parent.ID] != parent || rpBlk == nil || wl.Blocks[rpBlk.ID] != rpBlk || wl.Blocks[sideID] == nil || win.FocusedBlockID != rpBlk.ID {
		t.Fatal("close other panes did not leave the focused side chat beside its parent")
	}
}

func TestWorkspaceHistoryKeepsFileHost(t *testing.T) {
	env := setupSidebarTestWorkspace(t, "en")
	a := env.a
	win, left, right := setupWorkspaceSplitChats(t, env)
	wl := a.wsCtrl().EnsureLayout()
	const host = "workspace-audit-remote"
	right.SessionID = qualifyServerEntityID(host, "remote-session")
	right.ServerID = host
	root := t.TempDir()
	filename := filepath.Join(root, "shared-path.md")
	if err := os.WriteFile(filename, []byte("# Local file with the same path"), 0o600); err != nil {
		t.Fatal(err)
	}
	target := kit.FilePreviewTarget{Path: filename, Line: 1, Col: 3}
	a.explorer().OpenFilePreviewFromBlock(right.ID, root, target)
	preview := wl.Blocks[win.FocusedBlockID]
	if preview.Kind != blockKindFilePreview || preview.ServerID != host {
		t.Fatal("setup failed to open a remote file preview")
	}
	a.explorer().OpenFilePreviewFromBlock(left.ID, root, target)
	if preview.ServerID != localServerID {
		t.Fatal("setup failed to open the same path on the local host")
	}
	if !a.chatCtrl().NavigateHistory(-1) {
		t.Fatal("Back did not reach the file preview")
	}
	restored := wl.Blocks[win.FocusedBlockID]
	if restored.Kind != blockKindFilePreview || restored.ServerID != host {
		t.Fatalf("Back reopened remote file using host %q, want %q", restored.ServerID, host)
	}
	snap, ok := a.explorer().PreviewSnapshot(restored.ID)
	if !ok || snap.ServerID != host || snap.ProjectRoot != root || snap.TargetCol != target.Col {
		t.Fatalf("Back lost preview context: host=%q, root=%q, column=%d (ok=%v)", snap.ServerID, snap.ProjectRoot, snap.TargetCol, ok)
	}
	if !a.chatCtrl().NavigateHistory(1) || wl.Blocks[win.FocusedBlockID].ServerID != localServerID {
		t.Fatal("Forward did not reselect the local file preview")
	}
}
