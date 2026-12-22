package main

import (
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	chat "kong/internal/ui/chat"
	"kong/internal/ui/kit"
)

// openDraftSideChat opens an unsent side chat beside the harness session.
func openDraftSideChat(t *testing.T, a *app, parent agentproto.Session, parentBlockID string) (*kit.UIBlock, *kit.UIBlock) {
	t.Helper()
	parentBlock := a.wsCtrl().EnsureLayout().Blocks[parentBlockID]
	parentBlock.SessionID = parent.ID
	a.chatCtrl().State.EnsureSessionView(parent.ID).Items = []*chat.AgentRenderItem{
		{ID: "parent-u1", TurnID: "t1", Kind: "user", Text: "Main message"},
	}
	if id := a.wsCtrl().OpenRightPanelSurface(parentBlockID, rpKindSideChat, ""); id == "" {
		t.Fatal("failed to open draft side chat")
	}
	rpBlk := a.wsCtrl().FindOwnedRightPanelBlock(a.wsCtrl().EnsureLayout().ActiveWindow(), parentBlock)
	return a.wsCtrl().ActiveRightPanelSideChatBlock(rpBlk), rpBlk
}

func TestDraftSideChatKeepsFollowingTheMainComposer(t *testing.T) {
	_, a, tt, _, parent, parentBlockID := newM2AppHarness(t, nil)
	sub, _ := openDraftSideChat(t, a, parent, parentBlockID)
	tt.Frame()

	// The main composer changes agent while the side chat is still unsent.
	a.chatCtrl().State.EnsurePaneView(parentBlockID).PickerUI.EngineOverride = agentproto.EngineClaude
	tt.Frame()

	got, _ := a.chatCtrl().PaneShownSelection(sub, a.chatCtrl().State.EnsurePaneView(sub.ID))
	if agentproto.EngineForProfile(got) != agentproto.EngineClaude || got.Model != "" {
		t.Fatalf("side chat kept the old agent's model: %+v", got)
	}
}

func TestReopenedDraftSideChatKeepsItsAgent(t *testing.T) {
	_, a, tt, _, parent, parentBlockID := newM2AppHarness(t, nil)
	sub, rpBlk := openDraftSideChat(t, a, parent, parentBlockID)
	tt.Frame()
	pv := a.chatCtrl().State.EnsurePaneView(sub.ID)
	a.chatCtrl().SelectComposerEngineAndModel(a.msg(), sub, pv, "", agentproto.EngineClaude, "claude-opus-5-5", true)
	pv.Draft = "Keep this"
	tt.Frame()

	rp := a.wsCtrl().RightPanels[rpBlk.ID]
	a.wsCtrl().CloseRightPanelSurface(rpBlk.ID, rp, rp.ActiveSurfaceID)
	tt.Frame()
	if !a.wsCtrl().ReopenLastClosedRightPanelTab(parentBlockID) {
		t.Fatal("reopen failed")
	}
	tt.Frame()
	parentBlock := a.wsCtrl().EnsureLayout().Blocks[parentBlockID]
	rpBlk = a.wsCtrl().FindOwnedRightPanelBlock(a.wsCtrl().EnsureLayout().ActiveWindow(), parentBlock)
	sub = a.wsCtrl().ActiveRightPanelSideChatBlock(rpBlk)
	got, _ := a.chatCtrl().PaneShownSelection(sub, a.chatCtrl().State.EnsurePaneView(sub.ID))
	if agentproto.EngineForProfile(got) != agentproto.EngineClaude || got.Model != "claude-opus-5-5" {
		t.Fatalf("reopened side chat lost its agent: %+v", got)
	}
}

func TestUIReloadKeepsThePaneAgent(t *testing.T) {
	_, a, tt, _, parent, parentBlockID := newM2AppHarness(t, nil)
	a.wsCtrl().EnsureLayout().Blocks[parentBlockID].SessionID = parent.ID
	tt.Frame()
	pv := a.chatCtrl().State.EnsurePaneView(parentBlockID)
	pv.PickerUI.EngineOverride = agentproto.EngineClaude
	pv.PickerUI.ModelOverride = "claude-opus-5-5"

	path := filepath.Join(t.TempDir(), "ui.json")
	if err := a.saveCreationUISnapshot(path); err != nil {
		t.Fatal(err)
	}
	pv.PickerUI.EngineOverride, pv.PickerUI.ModelOverride = "", ""
	a.restoreCreationUISnapshot(path)
	pv = a.chatCtrl().State.EnsurePaneView(parentBlockID)
	if pv.PickerUI.EngineOverride != agentproto.EngineClaude || pv.PickerUI.ModelOverride != "claude-opus-5-5" {
		t.Fatalf("reload kept the model but not the agent: engine=%q model=%q", pv.PickerUI.EngineOverride, pv.PickerUI.ModelOverride)
	}
}

func TestSideChatPickerDoesNotOfferOrchestration(t *testing.T) {
	_, a, tt, _, parent, parentBlockID := newM2AppHarness(t, nil)
	sub, _ := openDraftSideChat(t, a, parent, parentBlockID)
	pv := a.chatCtrl().State.EnsurePaneView(sub.ID)
	pv.PickerUI.ModelPickerOpen = true
	pv.PickerUI.ModelListOpen = true
	tt.Frame()
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleButton, a.msg().ComposerEngineCodex()); !ok {
		t.Fatal("picker is not open")
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, a.msg().ComposerPickerOrchestration()); ok {
		t.Fatal("a side chat cannot run orchestration, so it must not be offered")
	}
}
