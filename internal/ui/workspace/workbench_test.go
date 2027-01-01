package workspace

import (
	"testing"

	"kong/internal/agentproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
)

type workbenchTestHost struct {
	*fakeWorkspaceHost
	parkedDrafts  []string
	detachedTerms []string
	pausedRDs     []string
	deletedBlocks []string
	focusedChats  []string
}

func newWorkbenchTestHost() *workbenchTestHost {
	return &workbenchTestHost{fakeWorkspaceHost: newFakeWorkspaceHost()}
}

func (h *workbenchTestHost) ParkAndSavePaneDraft(blk *kit.UIBlock) {
	if blk != nil {
		h.parkedDrafts = append(h.parkedDrafts, blk.ID)
	}
}
func (h *workbenchTestHost) TerminalDetachView(blockID string) {
	h.detachedTerms = append(h.detachedTerms, blockID)
}
func (h *workbenchTestHost) DetachPreviewMedia(string)             {}
func (h *workbenchTestHost) FocusChatComposer(blockID string)      { h.focusedChats = append(h.focusedChats, blockID) }
func (h *workbenchTestHost) DeletePaneBlock(blockID string)        { h.deletedBlocks = append(h.deletedBlocks, blockID) }
func (h *workbenchTestHost) RDCanQuickOpen(string) bool            { return false }
func (h *workbenchTestHost) RDTooltipForBlock(locales.Messages, string) string { return "" }
func (h *workbenchTestHost) RDPauseIfEmbedded(rpID, surfID string) {
	h.pausedRDs = append(h.pausedRDs, rpID+":"+surfID)
}
func (h *workbenchTestHost) RDCloseIfEmbedded(string, string, bool)       {}
func (h *workbenchTestHost) SideChatDisabledReason(locales.Messages, string) string { return "disabled" }
func (h *workbenchTestHost) WireSupportsEngine(string) bool               { return false }
func (h *workbenchTestHost) CloseWireInspectorBlock(*kit.UIBlock)         {}
func (h *workbenchTestHost) GitSummary(string, string, string, bool) (kongrpc.FSGitSummaryOutput, bool, string) {
	return kongrpc.FSGitSummaryOutput{}, false, ""
}
func (h *workbenchTestHost) LastGitSummary(string, string, string) kongrpc.FSGitSummaryOutput {
	return kongrpc.FSGitSummaryOutput{}
}
func (h *workbenchTestHost) GitPanelInitDiff(string, string, string, string) {}
func (h *workbenchTestHost) GitPanelRefreshPane(string, bool)                {}
func (h *workbenchTestHost) BrowserDestroyPage(any)                          {}
func (h *workbenchTestHost) BrowserNewPage(string, string, string) any       { return nil }
func (h *workbenchTestHost) BrowserNavigate(any, string)                     {}
func (h *workbenchTestHost) BrowserPageURL(any) string                       { return "" }
func (h *workbenchTestHost) BrowserPageTitle(any) string                     { return "" }
func (h *workbenchTestHost) SimDevEnsureLoaded(string)                       {}
func (h *workbenchTestHost) SimDevInitUnassignedView(*any, string)           {}
func (h *workbenchTestHost) SimDevDetachView(*any)                           {}
func (h *workbenchTestHost) SimDevPauseView(any)                             {}
func (h *workbenchTestHost) DestroyPanelSelection(string)                    {}
func (h *workbenchTestHost) PruneSideChatTabs(string) bool                   { return false }

func TestWorkbenchDirAndHostIsolation(t *testing.T) {
	h := newWorkbenchTestHost()
	h.selectedProjID = "p-unrelated"
	h.projects["p-unrelated"] = agentproto.Project{ID: "p-unrelated", Name: "Unrelated", RootPath: "/tmp/unrelated"}
	ctrl := New(h)

	wl := ctrl.EnsureLayout()
	win := wl.ActiveWindow()
	origChatID := win.FocusedBlockID
	wl.Blocks[origChatID].SessionID = "sess-1"

	// Open an unregistered folder in standalone workbench mode.
	rpID := ctrl.OpenDirWorkbench(kit.LocalServerID, "/tmp/demo-folder/", "")
	if rpID == "" {
		t.Fatal("expected standalone workbench block ID")
	}
	rpBlk := wl.Blocks[rpID]
	if !kit.IsStandaloneWorkbenchBlock(rpBlk) || rpBlk.WorkbenchMode != kit.WorkbenchModeDir {
		t.Fatalf("unexpected workbench block metadata: %+v", rpBlk)
	}
	if ctrl.ResolveRightPanelOwnerChat(wl, rpBlk) != nil {
		t.Fatal("standalone workbench RightPanel must not bind to an owning chat block")
	}
	sid, root, proj, hasProj := ctrl.resolveRightPanelContext(wl, rpBlk, nil)
	if sid != kit.LocalServerID || root != "/tmp/demo-folder" || hasProj || proj.ID != "" {
		t.Fatalf("unexpected resolved context for unregistered dir workbench: sid=%q root=%q hasProj=%v proj=%+v", sid, root, hasProj, proj)
	}

	// Default dir launcher must open Files tab and keep Diff enabled when repo exists (no AI thread needed).
	rp := ctrl.RightPanels[rpID]
	if rp == nil || len(rp.Surfaces) != 1 || rp.Surfaces[0].Kind != RPKindFiles {
		t.Fatalf("expected Files tab by default, got %+v", rp)
	}
	opts := ctrl.buildRightPanelLauncherOptions(rpLauncherArgs{
		tx:   locales.In("en"),
		rpID: rpID,
		rp:   rp,
		sum:  kongrpc.FSGitSummaryOutput{IsRepo: true, ChangedFiles: 3},
		sid:  sid,
		root: root,
	})
	var diffOpt, sideOpt, wireOpt *rpLauncherOption
	for i := range opts {
		switch opts[i].kind {
		case RPKindDiff:
			diffOpt = &opts[i]
		case RPKindSideChat:
			sideOpt = &opts[i]
		case RPKindWire:
			wireOpt = &opts[i]
		}
	}
	if diffOpt == nil || !diffOpt.available || diffOpt.badge != "3" {
		t.Fatalf("expected Diff available with badge=3 without AI session, got %+v", diffOpt)
	}
	if sideOpt != nil || wireOpt != nil {
		t.Fatalf("SideChat and Wire must be excluded in standalone workbench launcher")
	}

	// Closing last tab keeps standalone workbench open on empty launcher.
	ctrl.CloseRightPanelSurface(rpID, rp, rp.Surfaces[0].ID)
	if len(rp.Surfaces) != 0 {
		t.Fatalf("expected 0 surfaces after closing last tab, got %d", len(rp.Surfaces))
	}
	if wl.Blocks[rpID] == nil || ctrl.ActiveWorkbench(win) == nil {
		t.Fatal("closing last tab must keep standalone workbench open on empty launcher")
	}

	// Open a host workbench and verify Files/Terminal enabled while Diff explains directory requirement.
	hostRPID := ctrl.OpenHostWorkbench("@srv-1", "")
	if hostRPID == "" || hostRPID == rpID {
		t.Fatalf("expected distinct host workbench block, got %q", hostRPID)
	}
	hostRP := ctrl.RightPanels[hostRPID]
	hostOpts := ctrl.buildRightPanelLauncherOptions(rpLauncherArgs{
		tx:   locales.In("en"),
		rpID: hostRPID,
		rp:   hostRP,
		sid:  "@srv-1",
	})
	var filesOpt, hostDiffOpt *rpLauncherOption
	for i := range hostOpts {
		switch hostOpts[i].kind {
		case RPKindFiles:
			filesOpt = &hostOpts[i]
		case RPKindDiff:
			hostDiffOpt = &hostOpts[i]
		}
	}
	if filesOpt == nil || !filesOpt.available {
		t.Fatalf("expected Files available in host workbench mode, got %+v", filesOpt)
	}
	if hostDiffOpt == nil || hostDiffOpt.available || hostDiffOpt.disabledReason != locales.In("en").WorkbenchDiffNeedsDir() {
		t.Fatalf("expected Diff disabled with WorkbenchDiffNeedsDir in host mode, got %+v", hostDiffOpt)
	}
}

func TestWorkbenchSummonHideSplitAndKeepAlive(t *testing.T) {
	h := newWorkbenchTestHost()
	ctrl := New(h)
	wl := ctrl.EnsureLayout()
	win := wl.ActiveWindow()
	origChatID := win.FocusedBlockID
	wl.Blocks[origChatID].SessionID = "sess-primary"

	// Open Workbench A with an extra Terminal tab.
	rpA := ctrl.OpenDirWorkbench(kit.LocalServerID, "/tmp/proj-a", "")
	wbA := ctrl.WorkbenchContainingBlock(rpA)
	if wbA == nil {
		t.Fatal("missing workbench A")
	}
	ctrl.OpenRightPanelSurface(rpA, RPKindTerminal, "")
	var termSubID string
	for _, s := range ctrl.RightPanels[rpA].Surfaces {
		if s.Kind == RPKindTerminal {
			termSubID = s.SubBlockID
		}
	}
	if termSubID == "" || ctrl.FindBlockIncludingHidden(termSubID) == nil {
		t.Fatalf("expected terminal sub-block %q", termSubID)
	}

	// Summon AI split on the right -> default GoldenSplitPct.
	dockID := ctrl.SummonWorkbenchChat(wbA.Key)
	if dockID == "" || !wbA.ChatOpen {
		t.Fatalf("expected docked chat summoned, got id=%q open=%v", dockID, wbA.ChatOpen)
	}
	dockBlk := wl.Blocks[dockID]
	if !kit.IsWorkbenchDockedChatBlock(dockBlk) {
		t.Fatalf("expected IsWorkbenchDockedChatBlock true for %+v", dockBlk)
	}
	if h.PrimaryChatBlockInWindow(win) != nil {
		t.Fatal("PrimaryChatBlockInWindow must skip docked workbench chat")
	}
	if ctrl.CountPrimaryChatBlocksInWindow(win) != 0 {
		t.Fatalf("expected 0 primary chats in standalone workbench window, got %d", ctrl.CountPrimaryChatBlocksInWindow(win))
	}

	// Simulate user resizing split to 54% and hiding AI -> ChatSplitPct persists across hide & re-summon.
	parent := kit.FindSplitParent(win.Layers[0].Layout, dockID)
	if parent == nil || parent.Direction != "horizontal" {
		t.Fatalf("expected horizontal parent split for docked chat, got %+v", parent)
	}
	parent.Percent = 54
	if !ctrl.HideWorkbenchChat(wbA.Key) {
		t.Fatal("HideWorkbenchChat failed")
	}
	if wbA.ChatOpen || wbA.ChatSplitPct != 54 {
		t.Fatalf("expected ChatOpen=false ChatSplitPct=54, got open=%v pct=%v", wbA.ChatOpen, wbA.ChatSplitPct)
	}
	if wl.Blocks[dockID] != nil || wbA.ParkedDockedChat == nil {
		t.Fatal("expected docked chat removed from layout and preserved on ParkedDockedChat")
	}

	// Re-summon -> restores same dockID and 54% split.
	if got := ctrl.SummonWorkbenchChat(wbA.Key); got != dockID {
		t.Fatalf("re-summon returned %q, want %q", got, dockID)
	}
	parent2 := kit.FindSplitParent(win.Layers[0].Layout, dockID)
	if parent2 == nil || parent2.Percent != 54 {
		t.Fatalf("expected restored split percent 54, got %+v", parent2)
	}

	// PromoteDraftPanesToSession must leave workbench blocks untouched.
	ctrl.PromoteDraftPanesToSession(dockBlk, "sess-new-from-wb")
	if len(ctrl.SessionLayouts) != 0 {
		t.Fatalf("PromoteDraftPanesToSession must not park/create SessionLayouts for docked chat, got %v", ctrl.SessionLayouts)
	}

	// Switch to Workbench B -> parks A (including its terminal sub-block) without destroying it.
	rpB := ctrl.OpenDirWorkbench(kit.LocalServerID, "/tmp/proj-b", "")
	if rpB == "" || wbA.Layout == nil {
		t.Fatalf("expected Workbench A parked when switching to B, got Layout=%v", wbA.Layout)
	}
	if ctrl.FindBlockIncludingHidden(termSubID) == nil {
		t.Fatal("expected parked terminal sub-block of Workbench A to stay searchable via FindBlockIncludingHidden")
	}
	if len(h.detachedTerms) == 0 {
		t.Fatal("expected TerminalDetachView to be called when parking Workbench A (keeping PTY alive)")
	}
	for _, deletedID := range h.deletedBlocks {
		if deletedID == termSubID {
			t.Fatalf("terminal %q must NOT be deleted when parking workbench", termSubID)
		}
	}

	// Switch back to primary session view -> parks B and restores sess-primary.
	if !ctrl.ParkActiveWorkbenchForSessionSwitch(win) {
		t.Fatal("expected ParkActiveWorkbenchForSessionSwitch to park Workbench B")
	}
	if wl.Blocks[origChatID] == nil || wl.Blocks[origChatID].SessionID != "sess-primary" {
		t.Fatalf("expected original session %q restored, got %+v", origChatID, wl.Blocks[origChatID])
	}

	// Reactivate Workbench A -> restores dockID & termSubID cleanly.
	if !ctrl.ActivateWorkbench(wbA.Key) {
		t.Fatal("ActivateWorkbench(A) failed")
	}
	if !wbA.ChatOpen || wl.Blocks[dockID] == nil || wl.Blocks[termSubID] == nil {
		t.Fatal("expected Workbench A blocks (RightPanel, Terminal, DockedChat) restored into layout")
	}

	// Close Workbench B explicitly (while parked) and Workbench A (while active).
	wbB := ctrl.WorkbenchContainingBlock(rpB)
	if wbB == nil || !ctrl.CloseWorkbench(wbB.Key) {
		t.Fatal("failed closing parked Workbench B")
	}
	if len(ctrl.Workbenches) != 1 {
		t.Fatalf("expected 1 workbench left, got %d", len(ctrl.Workbenches))
	}
	if !ctrl.CloseWorkbench(wbA.Key) {
		t.Fatal("failed closing active Workbench A")
	}
	if len(ctrl.Workbenches) != 0 || ctrl.ActiveWorkbench(win) != nil {
		t.Fatalf("expected all workbenches cleaned up")
	}
	if wl.Blocks[origChatID] == nil || wl.Blocks[origChatID].SessionID != "sess-primary" {
		t.Fatal("expected primary session view restored after closing last workbench")
	}
}
