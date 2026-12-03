package workspace

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

type fakeWorkspaceHost struct {
	Host

	viewport        kit.ViewportProfile
	layout          *kit.WorkspaceLayout
	sessions        map[string]agentproto.Session
	projects        map[string]agentproto.Project
	selectedProjID  string
	syncedAttach    int
	navRecorded     int
	invalidated     int
	terminalInited    []string
	terminalFocused   []string
	ensuredEngineProj []string
}

func newFakeWorkspaceHost() *fakeWorkspaceHost {
	return &fakeWorkspaceHost{
		layout:   kit.NewWorkspaceLayout(),
		sessions: make(map[string]agentproto.Session),
		projects: make(map[string]agentproto.Project),
	}
}

func (h *fakeWorkspaceHost) Viewport() kit.ViewportProfile     { return h.viewport }
func (h *fakeWorkspaceHost) Layout() *kit.WorkspaceLayout      { return h.layout }
func (h *fakeWorkspaceHost) SetLayout(wl *kit.WorkspaceLayout) { h.layout = wl }
func (h *fakeWorkspaceHost) Msg() locales.Messages             { return locales.In("en") }
func (h *fakeWorkspaceHost) SyncAgentAttachments()             { h.syncedAttach++ }
func (h *fakeWorkspaceHost) RecordWorkspaceNav()               { h.navRecorded++ }
func (h *fakeWorkspaceHost) InvalidateAllWindows()             { h.invalidated++ }
func (h *fakeWorkspaceHost) SelectedProjectID() string         { return h.selectedProjID }
func (h *fakeWorkspaceHost) DefaultProject() (agentproto.Project, bool) {
	return agentproto.Project{}, false
}
func (h *fakeWorkspaceHost) PaneTargetProjectID(blockID string) string { return "" }
func (h *fakeWorkspaceHost) FindSession(id string) (agentproto.Session, bool) {
	s, ok := h.sessions[id]
	return s, ok
}
func (h *fakeWorkspaceHost) FindProject(id string) (agentproto.Project, bool) {
	p, ok := h.projects[id]
	return p, ok
}
func (h *fakeWorkspaceHost) PaneProject(blk *kit.UIBlock) (agentproto.Project, bool) {
	if blk != nil && blk.ProjectID != "" {
		return h.FindProject(blk.ProjectID)
	}
	return agentproto.Project{}, false
}
func (h *fakeWorkspaceHost) BlockWorkspaceServerID(blk *kit.UIBlock) string { return kit.LocalServerID }
func (h *fakeWorkspaceHost) TerminalBlockCwd(blk *kit.UIBlock) string       { return "" }
func (h *fakeWorkspaceHost) PrimaryChatBlockInWindow(win *kit.WorkspaceWindow) *kit.UIBlock {
	if win == nil || h.layout == nil {
		return nil
	}
	for _, id := range kit.LeafBlockIDsInWindow(win) {
		if b := h.layout.Blocks[id]; b != nil && b.Kind == kit.BlockKindAgentChat && !b.Companion {
			return b
		}
	}
	return nil
}
func (h *fakeWorkspaceHost) InitTerminalBlockDefaults(dst, src *kit.UIBlock) {
	if dst != nil {
		h.terminalInited = append(h.terminalInited, dst.ID)
	}
}
func (h *fakeWorkspaceHost) TerminalMarkPendingFocus(blockID string, userInitiated bool) {
	h.terminalFocused = append(h.terminalFocused, blockID)
}
func (h *fakeWorkspaceHost) RootCompanionParentID(sessionID string) string { return "" }
func (h *fakeWorkspaceHost) MobilePendingApprovalItems(locales.Messages) []kit.MobileApprovalCardItem {
	return nil
}
func (h *fakeWorkspaceHost) MobileTotalPendingCount() int { return 0 }
func (h *fakeWorkspaceHost) MobileRespondApproval(string, string, agentproto.RequestDecision) {}
func (h *fakeWorkspaceHost) MobileHostCards(locales.Messages) []kit.MobileHostCardItem {
	return nil
}
func (h *fakeWorkspaceHost) MobileResidentRemoteDesktops() []kit.MobileResidentRDInfo { return nil }
func (h *fakeWorkspaceHost) MobileOpenRemoteDesktopHost(string, string)               {}
func (h *fakeWorkspaceHost) MobileToggleRemoteDesktopPiP(string)                      {}
func (h *fakeWorkspaceHost) MobileDisconnectRemoteDesktop(string)                     {}
func (h *fakeWorkspaceHost) MobileOpenPairHostEntry()                                 {}
func (h *fakeWorkspaceHost) MobileUserProjects() []agentproto.Project                 { return nil }
func (h *fakeWorkspaceHost) MobileVisibleSessions() []agentproto.Session              { return nil }
func (h *fakeWorkspaceHost) MobileServerLabel(serverID string) string                 { return serverID }
func (h *fakeWorkspaceHost) MobileEngineDisplayLabel(_ locales.Messages, engine string) string {
	return engine
}
func (h *fakeWorkspaceHost) MobileAvailableEngines(locales.Messages, string) []kit.MobileEngineOption {
	return nil
}
func (h *fakeWorkspaceHost) MobileEnsureEnginesForProject(projectID string) {
	h.ensuredEngineProj = append(h.ensuredEngineProj, projectID)
}
func (h *fakeWorkspaceHost) MobileOpenSessionInThread(string) {}
func (h *fakeWorkspaceHost) MobileCreateCrossDeviceSession(string, string, string, string, bool) string {
	return ""
}
func (h *fakeWorkspaceHost) MobileSideChatsFor(string) []agentproto.Session { return nil }
func (h *fakeWorkspaceHost) MobileStartSideChatWithPrompt(string, string)    {}
func (h *fakeWorkspaceHost) MobilePromoteSideChat(string)                    {}
func (h *fakeWorkspaceHost) MobileToggleAppearance(*ui.Context)              {}
func (h *fakeWorkspaceHost) RDRenderCompactStage(*ui.Context, kit.Palette, float32, float32) bool {
	return false
}

func TestToggleWorkspaceTerminalSplitOpensAndClosesOwnedTerminal(t *testing.T) {
	host := newFakeWorkspaceHost()
	ctrl := New(host)
	wl := ctrl.EnsureLayout()
	win := wl.ActiveWindow()
	if win == nil {
		t.Fatal("expected active workspace window")
	}
	chatBlk := host.PrimaryChatBlockInWindow(win)
	if chatBlk == nil {
		t.Fatal("expected initial primary chat block")
	}
	chatBlk.SessionID = "sess-main"

	if !ctrl.ToggleWorkspaceTerminalSplit(chatBlk.ID) {
		t.Fatal("expected ToggleWorkspaceTerminalSplit to open a terminal split")
	}
	termBlk := ctrl.FindOwnedTerminalBlock(win, chatBlk)
	if termBlk == nil {
		t.Fatal("expected FindOwnedTerminalBlock to locate newly split terminal")
	}
	if len(host.terminalInited) != 1 || host.terminalInited[0] != termBlk.ID {
		t.Fatalf("expected InitTerminalBlockDefaults called for %q, got %v", termBlk.ID, host.terminalInited)
	}
	if len(host.terminalFocused) != 1 || host.terminalFocused[0] != termBlk.ID {
		t.Fatalf("expected TerminalMarkPendingFocus called for %q, got %v", termBlk.ID, host.terminalFocused)
	}

	// Second toggle closes the owned terminal and returns focus to the chat block.
	if !ctrl.ToggleWorkspaceTerminalSplit(chatBlk.ID) {
		t.Fatal("expected second ToggleWorkspaceTerminalSplit to close terminal split")
	}
	if ctrl.FindOwnedTerminalBlock(win, chatBlk) != nil {
		t.Fatal("expected terminal split closed")
	}
	if win.FocusedBlockID != chatBlk.ID {
		t.Fatalf("expected focus returned to chat block %q, got %q", chatBlk.ID, win.FocusedBlockID)
	}
}

func TestCloseBlockInWindowRespawnsDefaultChatOnLastTiledBlock(t *testing.T) {
	host := newFakeWorkspaceHost()
	ctrl := New(host)
	wl := ctrl.EnsureLayout()
	win := wl.ActiveWindow()
	origID := win.FocusedBlockID
	win.ZoomedBlockID = origID

	var deleted []string
	wl.OnDeleteBlock = func(id string) { deleted = append(deleted, id) }

	ctrl.CloseBlockInWindow(win, origID)

	if len(deleted) != 1 || deleted[0] != origID {
		t.Fatalf("expected OnDeleteBlock(%q), got %v", origID, deleted)
	}
	if win.ZoomedBlockID != "" {
		t.Fatalf("expected ZoomedBlockID cleared, got %q", win.ZoomedBlockID)
	}
	if win.FocusedBlockID == "" || win.FocusedBlockID == origID {
		t.Fatalf("expected replacement chat block focused, got %q", win.FocusedBlockID)
	}
	if repl := wl.Blocks[win.FocusedBlockID]; repl == nil || repl.Kind != kit.BlockKindAgentChat {
		t.Fatalf("expected respawned AgentChat block, got %+v", repl)
	}
}

func TestCompanionClassificationAndHiddenBlockLookup(t *testing.T) {
	host := newFakeWorkspaceHost()
	host.sessions["sess-sub"] = agentproto.Session{
		ID:      "sess-sub",
		Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindSubagent, ParentSessionID: "sess-main"},
	}
	ctrl := New(host)
	wl := ctrl.EnsureLayout()

	mainBlk := host.PrimaryChatBlockInWindow(wl.ActiveWindow())
	if ctrl.IsCompanionBlock(mainBlk) {
		t.Fatal("primary chat block must not be classified as companion")
	}
	if !ctrl.IsCompanionBlock(&kit.UIBlock{Kind: kit.BlockKindAgentChat, Companion: true}) {
		t.Fatal("explicit Companion chat block must be classified as companion")
	}
	if !ctrl.IsCompanionBlock(&kit.UIBlock{Kind: kit.BlockKindAgentChat, SideChatTabs: []string{"s1"}}) {
		t.Fatal("chat block with SideChatTabs must be classified as companion")
	}
	if !ctrl.IsCompanionBlock(&kit.UIBlock{Kind: kit.BlockKindAgentChat, SessionID: "sess-sub"}) {
		t.Fatal("chat block bound to hidden subagent session must be classified as companion")
	}

	hiddenRP := &kit.UIBlock{ID: "rp-hidden", Kind: kit.BlockKindRightPanel}
	hiddenSub := &kit.UIBlock{ID: "sub-hidden", Kind: kit.BlockKindTerminal}
	ctrl.HiddenRightPanels["owner-1"] = &HiddenRightPanel{
		Block:     hiddenRP,
		SubBlocks: map[string]*kit.UIBlock{"sub-hidden": hiddenSub},
	}
	stashedBlk := &kit.UIBlock{ID: "stashed-1", Kind: kit.BlockKindFilePreview}
	ctrl.SessionLayouts["owner-2"] = &kit.SessionPaneLayout{
		Blocks: map[string]*kit.UIBlock{"stashed-1": stashedBlk},
	}

	if got := ctrl.FindBlockIncludingHidden("rp-hidden"); got != hiddenRP {
		t.Fatalf("expected hidden right panel block, got %+v", got)
	}
	if got := ctrl.FindBlockIncludingHidden("sub-hidden"); got != hiddenSub {
		t.Fatalf("expected hidden right panel sub-block, got %+v", got)
	}
	if got := ctrl.FindBlockIncludingHidden("stashed-1"); got != stashedBlk {
		t.Fatalf("expected stashed session block, got %+v", got)
	}
}

func TestPhoneSessionRootNavigationState(t *testing.T) {
	host := newFakeWorkspaceHost()
	ctrl := New(host)
	nonDesktop := false
	ctrl.NavB.PlatformDesktopOverride = &nonDesktop
	host.viewport.PhoneLayout = true
	ctrl.NavA.PhoneOnSessionList = true
	ctrl.NavA.CompactSidebarOpen = true

	if ctrl.IsDesktopPlatform() {
		t.Fatal("expected IsDesktopPlatform override false")
	}
	if !ctrl.UsesPhoneSessionRoot() {
		t.Fatal("expected UsesPhoneSessionRoot true on non-desktop phone viewport")
	}

	ctrl.EnterPhoneThreadView()
	if ctrl.NavA.PhoneOnSessionList || ctrl.NavA.CompactSidebarOpen {
		t.Fatalf("EnterPhoneThreadView did not transition to thread view: %+v", ctrl.NavA)
	}

	ctrl.ReturnToPhoneSessionList(nil)
	if !ctrl.NavA.PhoneOnSessionList || host.invalidated != 1 {
		t.Fatalf("ReturnToPhoneSessionList did not pop back to session list: onList=%v inv=%d", ctrl.NavA.PhoneOnSessionList, host.invalidated)
	}
}

func TestPhoneNewTaskSheetEnsuresRemoteEngineCatalogs(t *testing.T) {
	host := newFakeWorkspaceHost()
	ctrl := New(host)
	projects := []agentproto.Project{
		{ID: "@mac-studio/proj-1", Name: "Studio"},
		{ID: "proj-local", Name: "Local"},
	}

	ctrl.syncNewTaskDraftDefaults(&ctrl.PhoneShell.NewTask, projects, locales.In("en"))
	if ctrl.PhoneShell.NewTask.ProjectID != "@mac-studio/proj-1" {
		t.Fatalf("expected default project @mac-studio/proj-1, got %q", ctrl.PhoneShell.NewTask.ProjectID)
	}
	if len(host.ensuredEngineProj) != 1 || host.ensuredEngineProj[0] != "@mac-studio/proj-1" {
		t.Fatalf("expected MobileEnsureEnginesForProject called for @mac-studio/proj-1, got %v", host.ensuredEngineProj)
	}
}
