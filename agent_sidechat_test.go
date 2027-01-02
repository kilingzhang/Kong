package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/client/agentchat"
	"kong/internal/client/gateway"
	chat "kong/internal/ui/chat"
	companionui "kong/internal/ui/chat/companion"
	settingsui "kong/internal/ui/settings"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
	"kong/internal/testpreview"
	"kong/internal/ui/kit"
)

func TestParseAgentSideChatCommand(t *testing.T) {
	cases := []struct {
		text   string
		prompt string
		ok     bool
	}{
		{"/btw", "", true},
		{"  /BTW  why does this fail?\nline two ", "why does this fail?\nline two", true},
		{"/btw check @src/a.ts", "check @src/a.ts", true},
		{"\ufeff/btw\u00a0check this\u00a0", "check this", true},
		{"/btw\ufeffcheck this", "check this", true},
		{"/btw\u0085check this", "", false},
		{"/side", "", false},
		{"/side check this", "", false},
		{"/btwx", "", false},
		{"ask /btw later", "", false},
	}
	for _, tc := range cases {
		prompt, ok := companionui.ParseSideChatCommand(tc.text)
		if ok != tc.ok || prompt != tc.prompt {
			t.Fatalf("parse(%q) = (%q, %v), want (%q, %v)", tc.text, prompt, ok, tc.prompt, tc.ok)
		}
	}
}

func TestSidebarHidesSideChats(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.setTestAgentService(h.svc)
	proj, snap, err := h.svc.AddProject("Sidechat", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	parent, snap, err := h.svc.CreateSession(proj.ID, "Parent", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	side, snap, err := h.svc.CreateSideChat(agentproto.CreateSideChatOptions{ParentSessionID: parent.ID})
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	working, pinned, recents, settled, _ := a.agentSidebarShelfBuckets()
	for _, list := range [][]agentproto.Session{working, pinned, recents, settled} {
		for _, sess := range list {
			if sess.ID == side.ID {
				t.Fatalf("side chat appeared in the sidebar shelves")
			}
		}
	}
	for _, sess := range a.chatCtrl().AgentMatchingSessions("side") {
		if sess.ID == side.ID {
			t.Fatalf("side chat appeared in sidebar search")
		}
	}
}

func TestSideChatPaneRendersToolbar(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.setTestAgentService(h.svc)
	proj, snap, err := h.svc.AddProject("Sidechat", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	parent, snap, err := h.svc.CreateSession(proj.ID, "Parent thread", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	side, snap, err := h.svc.CreateSideChat(agentproto.CreateSideChatOptions{ParentSessionID: parent.ID, Title: "Why is it slow?"})
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	parentBlock := wl.Blocks[win.FocusedBlockID]
	parentBlock.SessionID = parent.ID
	if id := a.companion().OpenSideChatPane(side.ID, parentBlock.ID); id == "" {
		t.Fatalf("side chat pane was not created")
	}
	if a.companion().FindCompanionSplitInWindow(win.ID, parentBlock.ID, parent.ID) != "" {
		t.Fatal("side chat opened in legacy standalone split instead of Right Panel")
	}
	if rpBlk := a.wsCtrl().FindOwnedRightPanelBlock(win, parentBlock); rpBlk == nil || a.wsCtrl().ActiveRightPanelSideChatBlock(rpBlk) == nil {
		t.Fatal("side chat did not open as active Right Panel tab")
	}

	tt := testpreview.NewTester(t, a.inWindow(), 1120, 740)
	tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
	tt.Frame()

	for _, label := range []string{a.tx().AgentSideChatFromLabel(), "Parent thread", "Bring back", "Delete side chat", a.tx().AgentSideChatPromote()} {
		if !tt.HasText(label) {
			t.Fatalf("missing side chat toolbar label %q", label)
		}
	}
	if tt.HasText(a.tx().AgentSideChatContextFrom()) {
		t.Fatal("side chat timeline repeats the parent context already shown in the header")
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, side.Title); !ok {
		t.Fatalf("missing Right Panel tab button for %q", side.Title)
	}
	for _, info := range tt.AccessAll() {
		if info.Name == side.Title && info.Role == ui.RoleText {
			t.Fatalf("side chat title %q should not be duplicated outside the Right Panel tab: %+v", side.Title, info)
		}
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, a.tx().RpTabClose()+" "+side.Title); !ok {
		t.Fatalf("missing Right Panel tab close button for %q", side.Title)
	}
	if action, ok := tt.AccessByRole(ui.RoleButton, a.tx().AgentSideChatBringBack()); !ok || !action.Disabled {
		t.Fatal("bring back should require a completed side chat reply")
	}
	for i := range snap.Sessions {
		switch snap.Sessions[i].ID {
		case parent.ID:
			snap.Sessions[i].Status = "running"
		case side.ID:
			snap.Sessions[i].EnsureSideChatState().CompletedTurnID = "completed-side-turn"
		}
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	tt.Frame()
	if action, ok := tt.AccessByRole(ui.RoleButton, a.tx().AgentSideChatBringBack()); !ok || action.Disabled {
		t.Fatal("bring back should be available while the main thread is running")
	}
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		writeRender(t, dir, "side-chat-bring-back.png", tt)
	}
	if err := tt.Click(a.tx().AgentSideChatPromote()); err != nil {
		t.Fatalf("click promote to standalone thread: %v", err)
	}
	tt.Frame()
	promoted, ok := a.chatCtrl().AgentFindSession(side.ID)
	if !ok || promoted.IsSideChat() || promoted.IsHiddenChild() || promoted.Lineage.ForkedFromID != parent.ID {
		t.Fatalf("promoting side chat should detach into standalone session: ok=%v sess=%+v", ok, promoted)
	}
	if _, _, _, _, subInRP := a.wsCtrl().FindRightPanelSideChat(side.ID); subInRP != nil {
		t.Fatal("promoted side chat should close its Right Panel tab")
	}
	if focused := wl.Blocks[wl.ActiveWindow().FocusedBlockID]; focused == nil || focused.SessionID != side.ID {
		t.Fatalf("promoting side chat should open it in the main pane, got %+v", focused)
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, a.tx().AgentSideChatPromote()); ok {
		t.Fatal("promote button should disappear after side chat becomes a standalone thread")
	}
}

func TestSideChatTabsShareWidthUntilThreeTabs(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)

	proj, snap, err := h.svc.AddProject("Sidechat tabs", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	parent, snap, err := h.svc.CreateSession(proj.ID, "Parent thread", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	active, snap, err := h.svc.CreateSideChat(agentproto.CreateSideChatOptions{
		ParentSessionID: parent.ID, Title: "Why is it slow?",
	})
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	background, snap, err := h.svc.CreateSideChat(agentproto.CreateSideChatOptions{
		ParentSessionID: parent.ID, Title: "Check the CI fixture",
	})
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	parentBlock := wl.Blocks[win.FocusedBlockID]
	parentBlock.SessionID = parent.ID
	if id := a.companion().OpenSideChatPane(background.ID, parentBlock.ID); id == "" {
		t.Fatal("background side chat pane was not created")
	}
	if id := a.companion().OpenSideChatPane(active.ID, parentBlock.ID); id == "" {
		t.Fatal("active side chat pane was not created")
	}

	tt := testpreview.NewTester(t, a.inWindow(), 1120, 740)
	tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
	tt.Frame()

	rpBlk := a.wsCtrl().FindOwnedRightPanelBlock(win, parentBlock)
	if rpBlk == nil {
		t.Fatal("expected an open Right Panel")
	}
	rp := a.wsCtrl().RightPanels[rpBlk.ID]
	if rp == nil || len(rp.Surfaces) != 2 {
		t.Fatalf("expected two Right Panel tabs, got %+v", rp)
	}
	if rp.TabScroll.X() > 2 || rp.TabScroll.MaxX() > 2 {
		t.Fatalf("two tabs should share the strip without horizontal scrolling, got %+v", rp.TabScroll)
	}

	activeTab, ok := tt.AccessByRole(ui.RoleButton, active.Title)
	if !ok {
		t.Fatalf("missing active tab button for %q", active.Title)
	}
	backgroundTab, ok := tt.AccessByRole(ui.RoleButton, background.Title)
	if !ok {
		t.Fatalf("missing background tab button for %q", background.Title)
	}
	for _, tab := range []struct {
		title string
		info  ui.AccessInfo
	}{{active.Title, activeTab}, {background.Title, backgroundTab}} {
		if tab.info.Bounds.W <= 0 || tab.info.Bounds.H <= 0 {
			t.Fatalf("tab %q should be visible, got bounds %+v", tab.title, tab.info.Bounds)
		}
		if tab.info.Bounds.X < 0 || tab.info.Bounds.X+tab.info.Bounds.W > 1120 {
			t.Fatalf("tab %q should stay inside the window, got bounds %+v", tab.title, tab.info.Bounds)
		}
	}
	if activeTab.Bounds.X < backgroundTab.Bounds.X+backgroundTab.Bounds.W &&
		backgroundTab.Bounds.X < activeTab.Bounds.X+activeTab.Bounds.W {
		t.Fatalf("tab buttons should not overlap, got active=%+v background=%+v", activeTab.Bounds, backgroundTab.Bounds)
	}
	tt.MoveTo(ui.Point{X: backgroundTab.Bounds.X + 20, Y: backgroundTab.Bounds.Y + backgroundTab.Bounds.H/2})
	tt.Advance(2 * time.Second)
	if _, ok := tt.AccessByRole(ui.RoleTooltip, background.Title); !ok {
		t.Fatalf("the tip of a compressed tab should keep the full title, tips=%v", tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, a.tx().RpTabClose()+" "+background.Title); ok {
		t.Fatal("background tab should not spend width on a close button while two tabs share the strip")
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, a.tx().RpTabClose()+" "+active.Title); !ok {
		t.Fatal("active tab should keep its close button while two tabs share the strip")
	}

	third, snap, err := h.svc.CreateSideChat(agentproto.CreateSideChatOptions{
		ParentSessionID: parent.ID, Title: "Inspect the retry budget",
	})
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	if id := a.companion().OpenSideChatPane(third.ID, parentBlock.ID); id == "" {
		t.Fatal("third side chat pane was not created")
	}
	tt.Frame()
	if len(rp.Surfaces) != 3 {
		t.Fatalf("expected three Right Panel tabs, got %d", len(rp.Surfaces))
	}
	if rp.TabScroll.MaxX() <= 2 {
		t.Fatalf("three tabs should restore horizontal scrolling, got %+v", rp.TabScroll)
	}
}

func TestSideChatComposerAlignsWithMainComposer(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)

	proj, snap, err := h.svc.AddProject("Sidechat alignment", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	parent, snap, err := h.svc.CreateSession(proj.ID, "Parent thread", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	side, snap, err := h.svc.CreateSideChat(agentproto.CreateSideChatOptions{
		ParentSessionID: parent.ID, Title: "Why is it slow?",
	})
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	wl := a.wsCtrl().EnsureLayout()
	parentBlock := wl.Blocks[wl.ActiveWindow().FocusedBlockID]
	parentBlock.SessionID = parent.ID
	a.chatCtrl().State.EnsureSessionView(parent.ID).Items = []*chat.AgentRenderItem{
		{ID: "parent-user", TurnID: "parent-turn", Kind: "user", Text: "The login test fails on CI."},
	}
	if id := a.companion().OpenSideChatPane(side.ID, parentBlock.ID); id == "" {
		t.Fatal("side chat pane was not created")
	}
	tt := testpreview.NewTester(t, a.inWindow(), 1120, 740)
	tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
	tt.Frame()

	rpBlk := a.wsCtrl().FindOwnedRightPanelBlock(wl.ActiveWindow(), parentBlock)
	if rpBlk == nil {
		t.Fatal("expected an open Right Panel")
	}
	sideBlock := a.wsCtrl().ActiveRightPanelSideChatBlock(rpBlk)
	if sideBlock == nil {
		t.Fatal("missing side chat block")
	}

	mainInput, ok := tt.AccessByRole(ui.RoleTextField, a.tx().AgentComposerPlaceholder())
	if !ok {
		t.Fatal("missing main composer input")
	}
	sideInput, ok := tt.AccessByRole(ui.RoleTextField, a.tx().AgentSideChatComposerPlaceholder())
	if !ok {
		t.Fatal("missing side chat composer input")
	}
	if math.Abs(float64(mainInput.Bounds.Y-sideInput.Bounds.Y)) > 0.01 {
		t.Fatalf("side chat composer should align with the main composer: main=%+v side=%+v",
			mainInput.Bounds, sideInput.Bounds)
	}
	if math.Abs(float64(mainInput.Bounds.H-sideInput.Bounds.H)) > 0.01 {
		t.Fatalf("composer inputs should share height: main=%+v side=%+v", mainInput.Bounds, sideInput.Bounds)
	}

	mainPane := a.chatCtrl().State.Panes[parentBlock.ID]
	sidePane := a.chatCtrl().State.Panes[sideBlock.ID]
	if mainPane == nil || sidePane == nil {
		t.Fatalf("missing composer pane state: main=%v side=%v", mainPane != nil, sidePane != nil)
	}
	mainCard, sideCard := mainPane.ComposerPlace(), sidePane.ComposerPlace()
	if mainCard.W <= 0 || mainCard.H <= 0 || sideCard.W <= 0 || sideCard.H <= 0 {
		t.Fatalf("missing composer card bounds: main=%+v side=%+v", mainCard, sideCard)
	}
	if math.Abs(float64(mainCard.Y-sideCard.Y)) > 0.01 {
		t.Fatalf("composer card tops should align: main=%+v side=%+v", mainCard, sideCard)
	}
	if math.Abs(float64(mainCard.Y+mainCard.H-sideCard.Y-sideCard.H)) > 0.01 {
		t.Fatalf("composer card bottoms should align: main=%+v side=%+v", mainCard, sideCard)
	}
}

func TestSideChatForkButtonCreatesStandaloneSession(t *testing.T) {
	const sideThread, forkThread, turnID = "thr-side", "thr-standalone-fork", "turn-side"
	var h *agentTestHarness
	h = newAgentTestHarness(t, func(_ *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		var result any
		switch req.Method {
		case "thread/start", "thread/fork":
			threadID := sideThread
			if req.Method == "thread/fork" {
				var params struct {
					ThreadID   string `json:"threadId"`
					LastTurnID string `json:"lastTurnId"`
				}
				if err := json.Unmarshal(req.Params, &params); err != nil {
					return agentsvc.MockJSONRPCResponse{}, err
				}
				if params.ThreadID != sideThread || params.LastTurnID != turnID {
					return agentsvc.MockJSONRPCResponse{}, fmt.Errorf("unexpected fork params: %s", req.Params)
				}
				threadID = forkThread
			}
			result = map[string]any{
				"thread": mockThreadPayload(threadID, h.repoDir), "cwd": h.repoDir, "model": "gpt-5.4",
				"modelProvider": "openai", "approvalPolicy": "on-request", "approvalsReviewer": "user",
				"sandbox": map[string]any{"type": "workspaceWrite"},
			}
		case "turn/start":
			result = map[string]any{"turn": map[string]any{"id": turnID, "status": "inProgress", "items": []any{}}}
		case "thread/read":
			result = map[string]any{"thread": mockThreadPayload(forkThread, h.repoDir)}
		default:
			result = struct{}{}
		}
		body, err := json.Marshal(result)
		return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: body}, err
	})
	proj, _, err := h.svc.AddProject("Side chat", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	parent, _, err := h.svc.CreateSession(proj.ID, "Parent thread", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	side, _, err := h.svc.CreateSideChat(agentproto.CreateSideChatOptions{ParentSessionID: parent.ID, Title: "Side question"})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, _, err := h.svc.StartTurnWithOptions(ctx, side.ID, "Side question", agentproto.TurnOptions{}); err != nil {
		t.Fatal(err)
	}
	h.tr.emitNotify(ctx, "turn/completed", map[string]any{
		"threadId": sideThread, "turn": map[string]any{"id": turnID, "status": "completed", "items": []any{}},
	})

	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)
	a.chatCtrl().BindActivePaneToSession(side.ID)
	sideView := a.chatCtrl().State.EnsureSessionView(side.ID)
	sideView.Hydration.Hydrated = true
	sideView.Items = []*chat.AgentRenderItem{
		{ID: "side-question", TurnID: turnID, Kind: "user", Text: "Side question", Completed: true},
		{ID: "side-answer", TurnID: turnID, Kind: "assistant", Text: "Side answer", Completed: true, Status: "completed"},
	}
	tt := newTester(t, a)
	tt.Frame()
	fork := requireButtonByAccessOrText(t, tt, a.tx().AgentTurnForkAction())
	tt.ClickAt(ui.Point{X: fork.X + fork.W/2, Y: fork.Y + fork.H/2})
	tt.Frame()
	wl := a.wsCtrl().EnsureLayout()
	active := wl.Blocks[wl.ActiveWindow().FocusedBlockID]
	if active == nil {
		t.Fatal("fork did not open a session")
	}
	forked, ok := a.chatCtrl().AgentFindSession(active.SessionID)
	if !ok || forked.IsSideChat() || forked.Lineage.ForkedFromID != side.ID || forked.ActiveNativeThreadID() != forkThread {
		t.Fatalf("active session is not the standalone fork: %+v", forked)
	}
	origin := requireButtonByAccessOrText(t, tt, a.tx().AgentForkedFrom()+" "+side.Title)
	tt.ClickAt(ui.Point{X: origin.X + origin.W/2, Y: origin.Y + origin.H/2})
	tt.Frame()
	focused := wl.Blocks[wl.ActiveWindow().FocusedBlockID]
	reopened := a.wsCtrl().ActiveRightPanelSideChatBlock(focused)
	if reopened == nil || reopened.SessionID != side.ID {
		t.Fatalf("fork origin did not reopen the source side chat in Right Panel: focused=%+v reopened=%+v", focused, reopened)
	}
}

func TestParentChatListsSideChats(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.setTestAgentService(h.svc)
	proj, snap, err := h.svc.AddProject("Sidechat", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	parent, snap, err := h.svc.CreateSession(proj.ID, "Parent thread", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	if _, snap, err = h.svc.CreateSideChat(agentproto.CreateSideChatOptions{ParentSessionID: parent.ID, Title: "Why is it slow?"}); err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	parentBlock := wl.Blocks[win.FocusedBlockID]
	parentBlock.SessionID = parent.ID
	// A real parent has at least one message; the row belongs to that surface,
	// not to the empty new-session pane.
	sv := a.chatCtrl().State.EnsureSessionView(parent.ID)
	sv.Items = append(sv.Items, &chat.AgentRenderItem{ID: "parent-user", TurnID: "parent-turn", Kind: "user", Text: "hello"})
	a.prefs.Interface.ThreadDetailsOpen = true

	tt := testpreview.NewTester(t, a.inWindow(), 1360, 740)
	tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
	tt.Frame()

	for _, label := range []string{"Side chats", "Why is it slow?"} {
		if !tt.HasText(label) {
			t.Fatalf("missing side chat row label %q", label)
		}
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, a.tx().TdOpenSideChat()); !ok {
		t.Fatal("missing add side chat button in ThreadDetails")
	}
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		writeRender(t, dir, "thread-details-side-chats.png", tt)
	}
}

func TestSlashBtwIsOnlySideChatSuggestion(t *testing.T) {
	_, a, tt, _, parent, blockID := newM2AppHarness(t, nil)
	pv := a.chatCtrl().State.EnsurePaneView(blockID)
	items := a.chatCtrl().BuildAgentComposerPopupItems(chat.AgentComposerTriggerArgs{Pv: pv, Tx: a.tx(), Trig: chat.AgentComposerTrigger{Kind: "/", Query: "side"}})
	if len(items) != 0 {
		t.Fatalf("/side matched a command in an empty draft: %v", items)
	}
	click(t, tt, a.tx().AgentComposerPlaceholder())
	tt.Type("/")
	tt.Frame()
	if !tt.HasText("/btw") || tt.HasText("/side") {
		t.Fatal("slash menu should show /btw as the only side chat command")
	}

	tt.Type("side")
	tt.Frame()
	if pv.Draft != "/side" || pv.TriggerUI.ComposerTriggerKind != "" {
		t.Fatalf("/side should stay plain text, draft=%q trigger=%q", pv.Draft, pv.TriggerUI.ComposerTriggerKind)
	}

	tt.Key(ui.Super, ui.KeyA)
	tt.Type("/bt")
	tt.Frame()
	if !tt.HasText(a.tx().AgentSlashBtwDesc()) {
		t.Fatal("missing /btw command description")
	}
	tt.Key(0, ui.KeyTab)
	tt.Frame()
	if pv.Draft != "/btw " {
		t.Fatalf("completing /btw changed the draft to %q", pv.Draft)
	}
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if chats := a.companion().SideChatsFor(parent.ID); len(chats) != 0 {
		t.Fatalf("submitting bare /btw should not create a real side chat session yet, got %+v", chats)
	}
	wl := a.wsCtrl().EnsureLayout()
	rpBlk := a.wsCtrl().FindOwnedRightPanelBlock(wl.ActiveWindow(), wl.Blocks[blockID])
	if rpBlk == nil {
		t.Fatal("submitting bare /btw did not open a draft side chat pane in Right Panel")
	}
	sub := a.wsCtrl().ActiveRightPanelSideChatBlock(rpBlk)
	if !kit.IsDraftSideChatBlock(sub) || sub.OwnerSessionID != parent.ID {
		t.Fatalf("expected active draft fleeting side chat owned by %q, got %+v", parent.ID, sub)
	}
}

func TestSlashBtwCreatesSideChatPane(t *testing.T) {
	for _, tc := range []struct {
		name   string
		reject bool
	}{
		{name: "accepted"},
		{name: "rejected", reject: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testSlashBtwStart(t, tc.reject)
		})
	}
}

func testSlashBtwStart(t *testing.T, reject bool) {
	t.Helper()
	const command = "/btw why is it slow?"
	var parentPane *chat.PaneView
	var draftAtTurnStart string
	var h *agentTestHarness
	h = newAgentTestHarness(t, func(_ *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		switch req.Method {
		case "thread/start":
			b, _ := json.Marshal(map[string]any{
				"approvalPolicy": "on-request", "approvalsReviewer": "user",
				"cwd": h.repoDir, "model": "gpt-5.4", "modelProvider": "openai",
				"sandbox": map[string]any{"type": "workspaceWrite"},
				"thread": map[string]any{
					"id": "thr-side-ui", "projectId": nil, "sessionId": "sess-wire", "cliVersion": "1.0.0",
					"createdAt": 1700000000, "cwd": h.repoDir, "modelProvider": "openai", "preview": "",
					"source": "exec", "status": map[string]any{"type": "idle"}, "turns": []any{},
					"updatedAt": 1700000000, "ephemeral": false,
				},
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "turn/start":
			draftAtTurnStart = parentPane.Draft
			if reject {
				return agentsvc.MockJSONRPCResponse{}, errors.New("first side chat turn rejected")
			}
			b, _ := json.Marshal(map[string]any{"turn": map[string]any{"id": "turn-side-ui", "status": "inProgress", "items": []any{}}})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		}
		return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
	})
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.setTestAgentService(h.svc)
	proj, snap, err := h.svc.AddProject("Sidechat", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	parent, snap, err := h.svc.CreateSession(proj.ID, "Parent thread", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	parentBlock := wl.Blocks[win.FocusedBlockID]
	parentBlock.SessionID = parent.ID
	a.chatCtrl().State.EnsureSessionView(parent.ID).Items = []*chat.AgentRenderItem{
		{ID: "parent-message", TurnID: "parent-turn", Kind: "user", Text: "Look at this project"},
	}
	parentPane = a.chatCtrl().State.EnsurePaneView(parentBlock.ID)
	parentPane.Draft = command

	a.chatCtrl().AgentSubmitOrSteer(parentBlock.ID, command)
	if draftAtTurnStart != command {
		t.Fatalf("draft while the first side chat turn awaited acceptance = %q, want %q", draftAtTurnStart, command)
	}
	if reject {
		if parentPane.Draft != command {
			t.Fatalf("rejected side chat turn changed parent draft to %q", parentPane.Draft)
		}
		if chats := a.companion().SideChatsFor(parent.ID); len(chats) != 0 {
			t.Fatalf("rejected side chat turn left unused sessions: %+v", chats)
		}
		if win.FocusedBlockID != parentBlock.ID {
			t.Fatal("rejected side chat turn changed the active pane")
		}
		return
	}

	var side agentproto.Session
	for _, sess := range a.chatCtrl().State.Index.Sessions {
		if sess.IsSideChat() {
			side = sess
			break
		}
	}
	if side.ID == "" {
		t.Fatalf("slash command did not create a side chat")
	}
	if side.Lineage.ParentSessionID != parent.ID {
		t.Fatalf("side chat linked to %q, want %q", side.Lineage.ParentSessionID, parent.ID)
	}
	if parentPane.Draft != "" {
		t.Fatalf("parent draft was not cleared: %q", parentPane.Draft)
	}
	if a.companion().SideChatBlockFor(side.ID) == "" {
		t.Fatalf("side chat pane was not opened")
	}
}

func TestThreadDetailsSideChatAddButtonCreatesChat(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.setTestAgentService(h.svc)
	proj, snap, err := h.svc.AddProject("Sidechat", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	parent, snap, err := h.svc.CreateSession(proj.ID, "Parent thread", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	if _, snap, err = h.svc.CreateSideChat(agentproto.CreateSideChatOptions{ParentSessionID: parent.ID, Title: "Why is it slow?"}); err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	parentBlock := wl.Blocks[win.FocusedBlockID]
	parentBlock.SessionID = parent.ID
	sv := a.chatCtrl().State.EnsureSessionView(parent.ID)
	sv.Items = append(sv.Items, &chat.AgentRenderItem{ID: "parent-user", TurnID: "parent-turn", Kind: "user", Text: "hello"})
	pv := a.chatCtrl().State.EnsurePaneView(parentBlock.ID)
	pv.Draft = "A draft for the main thread"
	pv.Attachments = []string{"parent-notes.md"}
	a.prefs.Interface.ThreadDetailsOpen = true

	tt := testpreview.NewTester(t, a.inWindow(), 1360, 740)
	tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
	tt.Frame()
	if err := tt.Click("New side chat"); err != nil {
		t.Fatalf("click add side chat: %v", err)
	}
	tt.Frame()

	count := 0
	for _, sess := range a.chatCtrl().State.Index.Sessions {
		if sess.IsSideChat() && sess.Lineage.ParentSessionID == parent.ID {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("opening an empty side chat should not create a real session yet, got %d side chats", count)
	}
	if pv.Draft != "A draft for the main thread" || !slices.Equal(pv.Attachments, []string{"parent-notes.md"}) {
		t.Fatalf("opening a side chat changed the parent's composer: draft %q, attachments %v", pv.Draft, pv.Attachments)
	}
	rpBlk := a.wsCtrl().FindOwnedRightPanelBlock(win, parentBlock)
	if rpBlk == nil {
		t.Fatal("new side chat did not open in the right panel")
	}
	rp := a.wsCtrl().EnsureRightPanelPane(rpBlk.ID)
	var sideBlk *UIBlock
	var sidePane *chat.PaneView
	for _, surf := range rp.Surfaces {
		if surf.Kind != rpKindSideChat || surf.SubBlockID == "" {
			continue
		}
		if blk := wl.Blocks[surf.SubBlockID]; kit.IsDraftSideChatBlock(blk) && blk.OwnerSessionID == parent.ID {
			sideBlk = blk
			sidePane = a.chatCtrl().State.EnsurePaneView(surf.SubBlockID)
			break
		}
	}
	if sideBlk == nil || sidePane == nil || sidePane.Draft != "" || len(sidePane.Attachments) != 0 {
		t.Fatalf("new draft side chat did not get its own empty composer: blk=%+v pane=%+v", sideBlk, sidePane)
	}
}

func TestSideChatClosePanePreservesUnused(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.setTestAgentService(h.svc)
	proj, snap, err := h.svc.AddProject("Sidechat", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	parent, snap, err := h.svc.CreateSession(proj.ID, "Parent thread", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	side, snap, err := h.svc.CreateSideChat(agentproto.CreateSideChatOptions{ParentSessionID: parent.ID})
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	parentBlock := wl.Blocks[win.FocusedBlockID]
	parentBlock.SessionID = parent.ID
	sideBlock := a.companion().OpenSideChatPane(side.ID, parentBlock.ID)
	if sideBlock == "" {
		t.Fatalf("side chat pane was not created")
	}

	tt := testpreview.NewTester(t, a.inWindow(), 1120, 740)
	tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
	tt.Frame()
	if err := tt.Click(a.tx().RpTabClose() + " " + a.tx().RpSurfaceSideChat()); err != nil {
		t.Fatalf("click close side chat tab: %v", err)
	}
	tt.Frame()

	if _, ok := a.chatCtrl().AgentFindSession(side.ID); !ok {
		t.Fatal("closing the pane discarded the unused side chat")
	}
	if a.companion().SideChatBlockFor(side.ID) != "" {
		t.Fatalf("closed side chat pane survived")
	}
}

func TestParentShowsPendingMergeBackNotice(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.setTestAgentService(h.svc)
	proj, snap, err := h.svc.AddProject("Sidechat", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	parent, snap, err := h.svc.CreateSession(proj.ID, "Parent thread", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	parentBlock := wl.Blocks[win.FocusedBlockID]
	parentBlock.SessionID = parent.ID
	sv := a.chatCtrl().State.EnsureSessionView(parent.ID)
	sv.Items = append(sv.Items, &chat.AgentRenderItem{ID: "parent-user", TurnID: "parent-turn", Kind: "user", Text: "hello"})
	index := a.chatCtrl().State.Index
	for i := range index.Sessions {
		if index.Sessions[i].ID == parent.ID {
			index.Sessions[i].EnsureSideChatState().MergeBackPending = true
		}
	}
	a.chatCtrl().ApplyAgentIndex(index)

	tt := testpreview.NewTester(t, a.inWindow(), 1120, 740)
	tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
	tt.Frame()

	if !tt.HasText("Queued for the main thread’s next message.") {
		t.Fatalf("missing pending merge-back notice")
	}
}

func TestSideChatToolbarFitsNarrowWindow(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.setTestAgentService(h.svc)
	proj, snap, err := h.svc.AddProject("Sidechat", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	parent, snap, err := h.svc.CreateSession(proj.ID, "Parent thread", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	side, snap, err := h.svc.CreateSideChat(agentproto.CreateSideChatOptions{ParentSessionID: parent.ID, Title: "Why is it slow?"})
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	parentBlock := wl.Blocks[win.FocusedBlockID]
	parentBlock.SessionID = parent.ID
	if id := a.companion().OpenSideChatPane(side.ID, parentBlock.ID); id == "" {
		t.Fatalf("side chat pane was not created")
	}

	tt := testpreview.NewTester(t, a.inWindow(), 1024, 740)
	tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
	tt.Frame()
	for _, label := range []string{"Bring back", "Delete side chat", a.tx().AgentSideChatPromote()} {
		if !tt.HasText(label) {
			t.Fatalf("missing narrow toolbar label %q", label)
		}
	}
	if err := tt.Click(a.tx().RpTabClose() + " " + side.Title); err != nil {
		t.Fatalf("close side chat tab in narrow window: %v", err)
	}
}

func TestRemoteSideChatParentIDRoundTrip(t *testing.T) {
	a := newApp()
	const host = "workstation"
	const parentID = "@workstation/parent"
	const sideID = "@workstation/side"
	serverID, wire := a.gwMgr().RouteAgentRPC(localServerID, agentproto.CreateSideChatOptions{ParentSessionID: parentID})
	params, ok := wire.(json.RawMessage)
	if !ok {
		t.Fatalf("expected serialized RPC params, got %T", wire)
	}
	var opts agentproto.CreateSideChatOptions
	if err := json.Unmarshal(params, &opts); err != nil {
		t.Fatal(err)
	}
	if serverID != host || opts.ParentSessionID != "parent" {
		t.Fatalf("create routed to %q with parent %q", serverID, opts.ParentSessionID)
	}

	var response struct {
		Session agentproto.Session       `json:"session"`
		Index   agentproto.IndexSnapshot `json:"index"`
	}
	raw := json.RawMessage(`{"session":{"id":"side","lineage":{"kind":"sidechat_fleeting","parent_session_id":"parent"}},"index":{"sessions":[{"id":"parent","lineage":{"kind":"root"}},{"id":"side","lineage":{"kind":"sidechat_fleeting","parent_session_id":"parent"}}]}}`)
	if err := json.Unmarshal(gateway.QualifyAgentRawPayload(host, raw), &response); err != nil {
		t.Fatal(err)
	}
	if response.Session.ID != sideID || response.Session.Lineage.ParentSessionID != parentID {
		t.Fatalf("remote create response lost the parent link: %+v", response.Session)
	}
	a.chatCtrl().ApplyAgentIndex(response.Index)
	assertListed := func() {
		t.Helper()
		chats := a.companion().SideChatsFor(parentID)
		if len(chats) != 1 || chats[0].ID != sideID {
			t.Fatalf("remote side chat not listed under its parent: %+v", chats)
		}
	}
	assertListed()

	// Broadcasts arrive as Go structs; verify the link survives that path too.
	a.chatCtrl().ApplyAgentIndex(gateway.QualifyAgentIndex(host, agentproto.IndexSnapshot{
		Sessions: []agentproto.Session{{ID: "parent"}, {ID: "side", Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindSideChatFleeting, ParentSessionID: "parent"}}},
	}))
	assertListed()
}

func TestArchivedSideChatIsHidden(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.motion = int(kit.MotionOff)
	archivedAt := int64(42)
	a.chatCtrl().ApplyAgentIndex(agentproto.IndexSnapshot{
		Projects: []agentproto.Project{{ID: "project", Name: "Project", RootPath: t.TempDir()}},
		Sessions: []agentproto.Session{
			{
				ID:        "parent",
				ProjectID: "project",
				Title:     "Parent",
				ProviderThreads: []agentproto.ProviderThreadBinding{{
					Ref:                "pt-1",
					Driver:             agentproto.DriverCodex,
					ProviderInstanceID: "codex:default",
					NativeThreadID:     "parent-thread",
				}},
				ActiveThreadRef: "pt-1",
			},
			{ID: "visible", ProjectID: "project", Title: "Current side chat", Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindSideChatFleeting, ParentSessionID: "parent"}},
		},
		ArchivedSessions: []agentproto.Session{
			{ID: "archived", ProjectID: "project", Title: "Archived main thread", ArchivedAt: &archivedAt},
			{ID: "hidden", ProjectID: "project", Title: "Archived side chat", ArchivedAt: &archivedAt, Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindSideChatFleeting, ParentSessionID: "parent"}},
		},
	})
	wl := a.wsCtrl().EnsureLayout()
	wl.Blocks[wl.ActiveWindow().FocusedBlockID].SessionID = "parent"
	a.prefs.Interface.ThreadDetailsOpen = true
	tt := newTester(t, a)
	tt.Resize(1360, 760)
	tt.Frame()
	if !tt.HasText("Current side chat") {
		t.Fatal("missing current side chat from rendered UI")
	}
	if tt.HasText("Archived main thread") {
		t.Fatal("archived thread appeared in the sidebar")
	}
	if tt.HasText("Archived side chat") {
		t.Fatal("archived side chat appeared in a list")
	}

	archiveSettingsTester := testpreview.NewTester(t, a.settingsView, 900, 580)
	a.settings.Navigate(settingsui.CategoryIndex("sessions"))
	a.settings.NavigateSubpage("archive")
	archiveSettingsTester.Frame()
	if !archiveSettingsTester.HasText("Archived main thread") {
		t.Fatalf("missing archived main thread from settings (texts=%v)", archiveSettingsTester.Texts())
	}
	if archiveSettingsTester.HasText("Archived side chat") {
		t.Fatal("archived side chat appeared in settings")
	}
}

type mockTurnInput struct {
	Type string `json:"type"`
	Text string `json:"text"`
	Name string `json:"name"`
	Path string `json:"path"`
}

type mockTurnStartParams struct {
	ThreadID string          `json:"threadId"`
	Input    []mockTurnInput `json:"input"`
}

func TestSideChatComposerCommandForwardsContextAndCitations(t *testing.T) {
	var (
		h            *agentTestHarness
		turnRequests []mockTurnStartParams
		rejectNext   bool
	)
	h = newAgentTestHarness(t, func(_ *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		switch req.Method {
		case "thread/start":
			b, _ := json.Marshal(map[string]any{
				"approvalPolicy": "on-request", "approvalsReviewer": "user",
				"cwd": h.repoDir, "model": "gpt-5.4", "modelProvider": "openai",
				"sandbox": map[string]any{"type": "workspaceWrite"},
				"thread": map[string]any{
					"id": fmt.Sprintf("thr-side-ctx-%d", len(turnRequests)+1), "projectId": nil, "sessionId": "sess-wire", "cliVersion": "1.0.0",
					"createdAt": 1700000000, "cwd": h.repoDir, "modelProvider": "openai", "preview": "",
					"source": "exec", "status": map[string]any{"type": "idle"}, "turns": []any{},
					"updatedAt": 1700000000, "ephemeral": false,
				},
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "turn/start":
			var params mockTurnStartParams
			if err := json.Unmarshal(req.Params, &params); err != nil {
				t.Fatalf("unmarshal turn/start params: %v", err)
			}
			if rejectNext {
				return agentsvc.MockJSONRPCResponse{}, errors.New("rejected side chat turn")
			}
			turnRequests = append(turnRequests, params)
			b, _ := json.Marshal(map[string]any{
				"turn": map[string]any{"id": fmt.Sprintf("turn-side-ctx-%d", len(turnRequests)), "status": "inProgress", "items": []any{}},
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		}
		return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
	})
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("Sidechat", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	parent, snap, err := h.svc.CreateSession(proj.ID, "Parent thread", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	wl := a.wsCtrl().EnsureLayout()
	blk := wl.Blocks[wl.ActiveWindow().FocusedBlockID]
	blk.SessionID = parent.ID
	a.chatCtrl().State.EnsureSessionView(parent.ID).Items = []*chat.AgentRenderItem{
		{ID: "message", TurnID: "parent-turn", Kind: "user", Text: "Review the project"},
	}

	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
	tracePath := filepath.Join(h.repoDir, "trace.txt")
	skill := agentproto.SkillInput{Name: "debug", Path: filepath.Join(h.repoDir, "skills", "debug", "SKILL.md")}
	mention := agentproto.MentionInput{Name: "main.go", Path: filepath.Join(h.repoDir, "main.go")}
	cit := assistantCitationTestValue()
	commandWithContext := "/btw why is @main.go slow? " + citation.Serialize(cit)

	// When turn/start fails, keep the parent composer draft and attached context intact.
	rejectNext = true
	pv.Draft = commandWithContext
	pv.Attachments = []string{tracePath}
	pv.SelectedSkills = []agentproto.SkillInput{skill}
	pv.Mentions = []agentproto.MentionInput{mention}
	a.chatCtrl().AgentSubmitOrSteer(blk.ID, commandWithContext)
	if pv.Draft != commandWithContext || !slices.Equal(pv.Attachments, []string{tracePath}) || !slices.Equal(pv.SelectedSkills, []agentproto.SkillInput{skill}) || !slices.Equal(pv.Mentions, []agentproto.MentionInput{mention}) {
		t.Fatalf("failed side chat command altered parent composer state: draft=%q atts=%v skills=%v mentions=%v", pv.Draft, pv.Attachments, pv.SelectedSkills, pv.Mentions)
	}
	if chats := a.companion().SideChatsFor(parent.ID); len(chats) != 0 {
		t.Fatalf("failed side chat command left unused side chats: %+v", chats)
	}

	// When accepted, forward attachments, skills, mentions, and expanded citations, then clear parent composer.
	rejectNext = false
	a.chatCtrl().AgentSubmitOrSteer(blk.ID, commandWithContext)
	a.chatCtrl().ApplyAgentIndex(h.svc.Index())
	chats := a.companion().SideChatsFor(parent.ID)
	if len(chats) != 1 {
		t.Fatalf("expected 1 side chat, got %d", len(chats))
	}
	if pv.Draft != "" || len(pv.Attachments) != 0 || len(pv.Media) != 0 || len(pv.SelectedSkills) != 0 || len(pv.Mentions) != 0 {
		t.Fatalf("accepted side chat command did not clear parent composer: draft=%q atts=%v media=%v skills=%v mentions=%v", pv.Draft, pv.Attachments, pv.Media, pv.SelectedSkills, pv.Mentions)
	}
	if len(turnRequests) != 1 {
		t.Fatalf("expected 1 turn/start request, got %d", len(turnRequests))
	}
	var gotText string
	var gotSkill mockTurnInput
	var gotMentions []string
	for _, inp := range turnRequests[0].Input {
		switch inp.Type {
		case "text":
			gotText = inp.Text
		case "skill":
			gotSkill = inp
		case "mention":
			gotMentions = append(gotMentions, inp.Path)
		}
	}
	wantPrompt := "why is @main.go slow? " + citation.Serialize(cit)
	if !strings.Contains(gotText, "<"+citation.ProviderTag+">") || !strings.Contains(gotText, "[assistant-quote-1]") {
		t.Fatalf("side chat turn prompt missing expanded assistant citation: %q", gotText)
	}
	if restored := chat.AgentUserMessageText(gotText, chats[0]); restored != wantPrompt {
		t.Fatalf("side chat turn prompt round-trip = %q, want %q", restored, wantPrompt)
	}
	if gotSkill.Name != skill.Name || gotSkill.Path != skill.Path {
		t.Fatalf("side chat turn missing forwarded skill: got %+v, want %+v", gotSkill, skill)
	}
	if !slices.Contains(gotMentions, tracePath) || !slices.Contains(gotMentions, mention.Path) {
		t.Fatalf("side chat turn missing forwarded file/mention inputs: %v", gotMentions)
	}

	// Bare /btw with only an attachment still starts the first side chat turn instead of opening empty.
	pv.Draft = "/btw"
	pv.Attachments = []string{tracePath}
	a.chatCtrl().AgentSubmitOrSteer(blk.ID, "/btw")
	if len(turnRequests) != 2 {
		t.Fatalf("bare /btw with attachment did not start first turn (turnRequests=%d)", len(turnRequests))
	}
	if pv.Draft != "" || len(pv.Attachments) != 0 {
		t.Fatalf("bare /btw with attachment did not clear parent composer: draft=%q atts=%v", pv.Draft, pv.Attachments)
	}
}

func TestSideChatMergeBackUserEventReconcilesOptimisticItem(t *testing.T) {
	const prompt = "Apply the small fix"
	const digest = "Use the existing cache."
	const prefix = "Merge-back context from a side chat.\n\nSide chat delta:\n" + digest
	const wireText = prefix + "\n\nUser message:\n" + prompt
	a := newApp()
	parent := agentproto.Session{ID: "parent", SideChat: &agentproto.SideChatState{MergeBackPending: true, MergeBackDigest: digest}}
	a.chatCtrl().ApplyAgentIndex(agentproto.IndexSnapshot{Sessions: []agentproto.Session{parent}})
	sv := a.chatCtrl().State.EnsureSessionView(parent.ID)
	optimistic := a.chatCtrl().NewOptimisticAgentUserItem(prompt, prompt, nil, nil, nil, nil)
	sv.Items = append(sv.Items, optimistic)
	sv.IndexRenderItem(optimistic)
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{SessionID: parent.ID, Type: "turn_started", TurnID: "turn"})

	item := &agentproto.TurnItem{ID: "wire-user", Kind: "user", Text: wireText}
	event := agentproto.SessionEvent{
		SessionID: parent.ID, Type: "item_started", TurnID: "turn",
		ItemID: item.ID, Text: wireText, Item: item,
	}
	a.chatCtrl().ApplyAgentSessionEvent(event)
	if len(sv.Items) != 1 || sv.Items[0] != optimistic || optimistic.ID != item.ID || optimistic.Text != prompt {
		t.Fatalf("live event did not reconcile the optimistic item: snapshot %+v, timeline length %d", optimistic, len(sv.Items))
	}

	parent.SideChat.MergeBackPending = false
	parent.SideChat.MergeBackDigest = ""
	parent.SideChat.MergeBackPrefixes = []string{prefix}
	a.chatCtrl().ApplyAgentIndex(agentproto.IndexSnapshot{Sessions: []agentproto.Session{parent}})
	event.Type = "item_completed"
	a.chatCtrl().ApplyAgentSessionEvent(event)
	if len(sv.Items) != 1 || optimistic.Optimistic || !optimistic.Completed || optimistic.Text != prompt {
		t.Fatalf("completion duplicated the user bubble or exposed merge-back context: snapshot %+v, timeline length %d", optimistic, len(sv.Items))
	}
	if item.Text != wireText {
		t.Fatal("the original event payload was modified")
	}
}

func TestSideChatDeleteRequiresConfirmation(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("Sidechat", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	parent, _, err := h.svc.CreateSession(proj.ID, "Parent thread", "", "")
	if err != nil {
		t.Fatal(err)
	}
	side, snap, err := h.svc.CreateSideChat(agentproto.CreateSideChatOptions{ParentSessionID: parent.ID, Title: "Investigate latency"})
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	wl := a.wsCtrl().EnsureLayout()
	parentPane := wl.Blocks[wl.ActiveWindow().FocusedBlockID]
	parentPane.SessionID = parent.ID
	sidePane := a.companion().OpenSideChatPane(side.ID, parentPane.ID)
	tt := newTester(t, a)
	tx := a.tx()
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("click %q: %v", label, err)
		}
		tt.Frame()
	}
	click(tx.AgentSideChatDelete())
	if !tt.HasText(tx.AgentSideChatDeleteConfirmTitle(side.Title)) {
		t.Fatal("deletion did not display a confirmation naming the side chat")
	}
	if _, ok := a.chatCtrl().AgentFindSession(side.ID); !ok {
		t.Fatal("side chat was deleted before confirmation")
	}
	click(tx.AgentRollbackCancelAction())
	if a.chatCtrl().State.MediaModals.SideChatDeleteConfirm.Open || wl.Blocks[sidePane] == nil {
		t.Fatal("cancel did not dismiss the dialog and keep the side chat pane")
	}

	click(tx.AgentSideChatDelete())
	click(tx.AgentSideChatDeleteConfirmAction())
	if _, ok := a.chatCtrl().AgentFindSession(side.ID); ok || wl.Blocks[sidePane] != nil {
		t.Fatal("confirmed deletion did not remove the side chat and its pane")
	}
	if wl.Blocks[parentPane.ID] != parentPane || parentPane.SessionID != parent.ID {
		t.Fatal("confirmed side-chat deletion changed its parent pane")
	}
}

func TestSideChatWaitingBannerOpensMatchingPane(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.chatCtrl().ApplyAgentIndex(agentproto.IndexSnapshot{
		Projects: []agentproto.Project{{ID: "project", Name: "Project", RootPath: t.TempDir()}},
		Sessions: []agentproto.Session{
			{
				ID:        "parent",
				ProjectID: "project",
				Title:     "Parent thread",
				ProviderThreads: []agentproto.ProviderThreadBinding{{
					Ref:                "pt-1",
					Driver:             agentproto.DriverCodex,
					ProviderInstanceID: "codex:default",
					NativeThreadID:     "parent-thread",
				}},
				ActiveThreadRef: "pt-1",
			},
			{ID: "question", ProjectID: "project", Title: "First child", Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindSideChatFleeting, ParentSessionID: "parent"}, CreatedAt: 1},
			{ID: "approval", ProjectID: "project", Title: "Second child", Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindSideChatFleeting, ParentSessionID: "parent"}, CreatedAt: 2},
		},
	})
	question := a.chatCtrl().State.EnsureSessionView("question")
	question.PendingRequests = []agentproto.PendingRequest{{
		ID: "question-request", SessionID: "question", Kind: agentproto.PendingRequestUserInput,
		Questions: []agentproto.PendingQuestion{{ID: "question", Question: "Which cache should I use?"}},
	}}
	approval := a.chatCtrl().State.EnsureSessionView("approval")
	approval.PendingRequests = []agentproto.PendingRequest{{
		ID: "approval-request", SessionID: "approval", Kind: agentproto.PendingRequestCommandExecution, Command: "go test",
	}}
	wl := a.wsCtrl().EnsureLayout()
	parentBlock := wl.Blocks[wl.ActiveWindow().FocusedBlockID]
	parentBlock.SessionID = "parent"
	parent := a.chatCtrl().State.EnsureSessionView("parent")
	parent.Items = []*chat.AgentRenderItem{{ID: "parent-message", TurnID: "parent-turn", Kind: "user", Text: "Review the project"}}
	tt := newTester(t, a)
	tx := a.tx()
	if !tt.HasText(tx.AgentSideChatsWaitingMixed(2)) || tt.HasText(tx.AgentSideChatOpenApproval()) {
		t.Fatalf("banner did not use the first waiting child's request kind: %v", tt.Texts())
	}
	if err := tt.Click(tx.AgentSideChatOpenQuestion()); err != nil {
		t.Fatal(err)
	}
	if focused := wl.Blocks[wl.ActiveWindow().FocusedBlockID]; a.wsCtrl().ActiveRightPanelSideChatBlock(focused) == nil || a.wsCtrl().ActiveRightPanelSideChatBlock(focused).SessionID != "question" {
		t.Fatalf("Open question focused %+v", focused)
	}

	question.PendingRequests = nil
	parent.PendingRequests = []agentproto.PendingRequest{{
		ID: "parent-request", SessionID: "parent", Kind: agentproto.PendingRequestUserInput,
		Questions: []agentproto.PendingQuestion{{ID: "parent-question", Question: "Should I continue?"}},
	}}
	a.companion().FocusSessionBlock("parent")
	tt.Frame()
	if tt.HasText(tx.AgentSideChatOpenApproval()) {
		t.Fatal("child banner competed with the parent's pending request")
	}

	parent.PendingRequests = nil
	tt.Frame()
	if !tt.HasText(tx.AgentSideChatWaitingApproval()) {
		t.Fatal("missing approval banner after the parent's request cleared")
	}
	if err := tt.Click(tx.AgentSideChatOpenApproval()); err != nil {
		t.Fatal(err)
	}
	if focused := wl.Blocks[wl.ActiveWindow().FocusedBlockID]; a.wsCtrl().ActiveRightPanelSideChatBlock(focused) == nil || a.wsCtrl().ActiveRightPanelSideChatBlock(focused).SessionID != "approval" {
		t.Fatalf("Open approval focused %+v", focused)
	}
}

func TestSideChatPaneTargetsParentWindowAndReusesExistingPane(t *testing.T) {
	a := newApp()
	wl := a.wsCtrl().EnsureLayout()
	parentWindow := wl.ActiveWindow()
	parentID := parentWindow.FocusedBlockID
	wl.Blocks[parentID].SessionID = "parent"
	otherWindow := wl.AddWindow(blockKindAgentChat)
	otherID := otherWindow.FocusedBlockID
	wl.Blocks[otherID].SessionID = "unrelated"

	sidePane := a.companion().OpenSideChatPane("side", parentID)
	rpBlk := a.wsCtrl().FindOwnedRightPanelBlock(parentWindow, wl.Blocks[parentID])
	if sidePane == "" || rpBlk == nil || wl.ActiveWindow() != parentWindow || parentWindow.FocusedBlockID != rpBlk.ID {
		t.Fatalf("side chat was not focused in its parent window's Right Panel: pane %q, rp %+v, window %q", sidePane, rpBlk, wl.ActiveWindowID)
	}
	split := kit.FindSplitParent(parentWindow.Layers[0].Layout, parentID)
	if split == nil || split.Direction != "horizontal" || split.First.BlockID != parentID || split.Second.BlockID != rpBlk.ID {
		t.Fatalf("side chat Right Panel was not placed to its parent's right: %+v", split)
	}
	if otherWindow.FocusedBlockID != otherID || wl.Blocks[otherID].SessionID != "unrelated" {
		t.Fatal("opening the side chat changed the unrelated window")
	}

	sideView := a.chatCtrl().State.EnsurePaneView(sidePane)
	sideView.Draft = "An unfinished side question"
	blockCount := len(wl.Blocks)
	wl.ActiveWindowID = otherWindow.ID
	if reopened := a.companion().OpenSideChatPane("side", otherID); reopened != sidePane || len(wl.Blocks) != blockCount || wl.ActiveWindow() != parentWindow {
		t.Fatalf("reopening did not focus the existing side chat pane: reopened %q, window %q", reopened, wl.ActiveWindowID)
	}
	if sideView.Draft != "An unfinished side question" {
		t.Fatal("refocusing the side chat changed its composer draft")
	}
}

func TestSideChatPaneFollowsParentSessionSwitch(t *testing.T) {
	a := newApp()
	parent := agentproto.Session{ID: "parent", Title: "Parent"}
	side := agentproto.Session{ID: "side", Title: "Side", Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindSideChatFleeting, ParentSessionID: parent.ID}}
	other := agentproto.Session{ID: "other", Title: "Other"}
	peer := agentproto.Session{ID: "peer", Title: "Independent chat"}
	a.chatCtrl().ApplyAgentIndex(agentproto.IndexSnapshot{Sessions: []agentproto.Session{parent, side, other, peer}})
	a.chatCtrl().BindActivePaneToSession(parent.ID)
	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	parentBlock := wl.Blocks[win.FocusedBlockID]
	peerBlockID := wl.SplitBlockSideWithPercent(parentBlock.ID, "left", blockKindAgentChat, 65)
	if peerBlockID == "" {
		t.Fatal("independent chat pane did not open")
	}
	wl.Blocks[peerBlockID].SessionID = peer.ID
	sideBlockID := a.companion().OpenSideChatPane(side.ID, parentBlock.ID)
	if sideBlockID == "" {
		t.Fatal("side chat did not open")
	}
	rpBlk := a.wsCtrl().FindOwnedRightPanelBlock(win, parentBlock)
	if rpBlk == nil {
		t.Fatal("side chat did not open inside Right Panel")
	}
	sidePane := a.chatCtrl().State.EnsurePaneView(sideBlockID)
	sidePane.Draft = "Side draft to keep"
	split := kit.FindSplitParent(win.Layers[0].Layout, parentBlock.ID)
	if split == nil {
		t.Fatal("missing parent split")
	}
	splitPercent := split.Percent
	a.chatCtrl().BindActivePaneToSession(other.ID)

	key := kit.SessionPaneOwnerKey(parent.ID, "", "")
	parked := a.wsCtrl().SessionLayouts[key]
	if parentBlock.SessionID != other.ID || wl.Blocks[rpBlk.ID] != nil || wl.Blocks[sideBlockID] != nil || parked == nil || parked.Blocks[rpBlk.ID] == nil || parked.Blocks[sideBlockID] == nil {
		t.Fatalf("switching away from parent did not park the Right Panel side chat: live blocks %v, parked layout %+v", kit.LeafBlockIDsInWindow(win), parked)
	}
	if _, ok := a.chatCtrl().AgentFindSession(side.ID); !ok {
		t.Fatal("switching away deleted the unused side chat")
	}
	if wl.Blocks[peerBlockID].SessionID != peer.ID {
		t.Fatal("switching from the focused side chat changed an unrelated chat pane")
	}

	a.chatCtrl().BindActivePaneToSession(parent.ID)
	restored := wl.Blocks[sideBlockID]
	if parentBlock.SessionID != parent.ID || wl.Blocks[rpBlk.ID] == nil || restored == nil || restored.SessionID != side.ID ||
		a.chatCtrl().State.Panes[sideBlockID] != sidePane || sidePane.Draft != "Side draft to keep" {
		t.Fatal("switching back did not restore the same side chat and composer draft")
	}
	restoredSplit := kit.FindSplitParent(win.Layers[0].Layout, parentBlock.ID)
	if restoredSplit == nil || restoredSplit.Percent != splitPercent || restoredSplit.Second.BlockID != rpBlk.ID {
		t.Fatalf("side chat Right Panel split was not restored: %+v", restoredSplit)
	}

	a.chatCtrl().BindActivePaneToSession(other.ID)
	a.chatCtrl().ApplyAgentIndex(agentproto.IndexSnapshot{Sessions: []agentproto.Session{parent, other, peer}})
	a.chatCtrl().PruneStaleBlockSessions()
	if a.wsCtrl().SessionLayouts[key] != nil || a.chatCtrl().State.Panes[sideBlockID] != nil {
		t.Fatal("removing a parked side chat from the index left its pane allocated")
	}
	a.chatCtrl().BindActivePaneToSession(parent.ID)
	if wl.Blocks[sideBlockID] != nil {
		t.Fatal("switching back restored a deleted side chat pane")
	}
}

func TestDraftSideChatDoesNotCreateSessionUntilFirstMessage(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	var (
		rejectNext   bool
		turnRequests []mockTurnStartParams
	)
	var h *agentTestHarness
	h = newAgentTestHarness(t, func(_ *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		switch req.Method {
		case "thread/start":
			b, _ := json.Marshal(map[string]any{
				"approvalPolicy": "on-request", "approvalsReviewer": "user",
				"cwd": h.repoDir, "model": "gpt-5.4", "modelProvider": "openai",
				"sandbox": map[string]any{"type": "workspaceWrite"},
				"thread": map[string]any{
					"id": "thr-draft-side", "projectId": nil, "sessionId": "sess-wire", "cliVersion": "1.0.0",
					"createdAt": 1700000000, "cwd": h.repoDir, "modelProvider": "openai", "preview": "",
					"source": "exec", "status": map[string]any{"type": "idle"}, "turns": []any{},
					"updatedAt": 1700000000, "ephemeral": false,
				},
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "turn/start":
			if rejectNext {
				return agentsvc.MockJSONRPCResponse{}, errors.New("rejected first turn")
			}
			var params mockTurnStartParams
			_ = json.Unmarshal(req.Params, &params)
			turnRequests = append(turnRequests, params)
			b, _ := json.Marshal(map[string]any{"turn": map[string]any{"id": "turn-draft-side", "status": "inProgress", "items": []any{}}})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		}
		return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
	})
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("DraftSideChat", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	parent, _, err := h.svc.CreateSession(proj.ID, "Parent thread", "gpt-5.4", "high")
	if err != nil {
		t.Fatal(err)
	}
	other, snap, err := h.svc.CreateSession(proj.ID, "Other thread", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	parentBlock := wl.Blocks[win.FocusedBlockID]
	parentBlock.SessionID = parent.ID
	a.chatCtrl().State.EnsureSessionView(parent.ID).Items = []*chat.AgentRenderItem{
		{ID: "parent-u1", TurnID: "t1", Kind: "user", Text: "Main message"},
	}

	tt := testpreview.NewTester(t, a.inWindow(), 1280, 760)
	tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
	tt.Frame()

	// 1. Opening a fleeting side chat in Right Panel creates NO real session yet.
	if surfID := a.wsCtrl().OpenRightPanelSurface(parentBlock.ID, rpKindSideChat, ""); surfID == "" {
		t.Fatal("failed to open draft fleeting side chat surface")
	}
	tt.Frame()

	if chats := a.companion().SideChatsFor(parent.ID); len(chats) != 0 {
		t.Fatalf("opening fleeting side chat created real sessions prematurely: %+v", chats)
	}
	for _, s := range h.svc.Index().Sessions {
		if s.IsSideChat() {
			t.Fatalf("backend store contains premature side chat session: %+v", s)
		}
	}
	rpBlk := a.wsCtrl().FindOwnedRightPanelBlock(win, parentBlock)
	if rpBlk == nil {
		t.Fatal("expected Right Panel open for draft fleeting side chat")
	}
	subBlk := a.wsCtrl().ActiveRightPanelSideChatBlock(rpBlk)
	if !kit.IsDraftSideChatBlock(subBlk) {
		t.Fatalf("expected draft side chat sub-block, got %+v", subBlk)
	}
	if !tt.HasText(a.tx().AgentSideChatFleeting()) || !tt.HasText(a.tx().AgentSideChatEmpty()) {
		t.Fatalf("draft fleeting side chat missing badge or empty prompt; texts=%v", tt.Texts())
	}
	if promote, ok := tt.AccessByRole(ui.RoleButton, a.tx().AgentSideChatPromote()); !ok || !promote.Disabled {
		t.Fatalf("Keep as branch should be disabled before the first message is sent: ok=%v btn=%+v", ok, promote)
	}
	if bringBack, ok := tt.AccessByRole(ui.RoleButton, a.tx().AgentSideChatBringBack()); !ok || !bringBack.Disabled {
		t.Fatalf("Bring back should be disabled before a reply exists: ok=%v btn=%+v", ok, bringBack)
	}

	// 2. Typing a draft survives hiding/reopening the Right Panel and switching sessions,
	//    without touching the project's unbound New Session draft or creating a real session.
	subPV := a.chatCtrl().State.EnsurePaneView(subBlk.ID)
	subPV.Draft = "Unsent fleeting question"
	a.chatCtrl().SyncComposerDraftForPane(subBlk, subPV)
	if _, leaked := a.chatCtrl().State.ComposerDrafts.Entries[agentchat.UnboundDraftKey(proj.ID)]; leaked {
		t.Fatal("draft fleeting side chat leaked into the project's unbound New Session draft")
	}

	a.wsCtrl().ToggleWorkspaceRightPanel(rpBlk.ID)
	tt.Frame()
	if a.wsCtrl().FindOwnedRightPanelBlock(win, parentBlock) != nil {
		t.Fatal("expected Right Panel hidden")
	}
	a.wsCtrl().ToggleWorkspaceRightPanel(parentBlock.ID)
	tt.Frame()
	rpBlk = a.wsCtrl().FindOwnedRightPanelBlock(win, parentBlock)
	subBlk = a.wsCtrl().ActiveRightPanelSideChatBlock(rpBlk)
	if !kit.IsDraftSideChatBlock(subBlk) || a.chatCtrl().State.EnsurePaneView(subBlk.ID).Draft != "Unsent fleeting question" {
		t.Fatalf("hide/reopen did not preserve draft fleeting side chat: blk=%+v", subBlk)
	}

	a.chatCtrl().BindActivePaneToSession(other.ID)
	tt.Frame()
	a.chatCtrl().BindActivePaneToSession(parent.ID)
	tt.Frame()
	rpBlk = a.wsCtrl().FindOwnedRightPanelBlock(win, parentBlock)
	subBlk = a.wsCtrl().ActiveRightPanelSideChatBlock(rpBlk)
	if !kit.IsDraftSideChatBlock(subBlk) || a.chatCtrl().State.EnsurePaneView(subBlk.ID).Draft != "Unsent fleeting question" {
		t.Fatalf("session switch round-trip did not preserve draft fleeting side chat: blk=%+v", subBlk)
	}

	// 3. Clicking Trash on an unsent draft closes the tab directly (and closes the Right Panel) with 0 sessions created.
	if err := tt.Click(a.tx().AgentSideChatDelete()); err != nil {
		t.Fatalf("click delete on unsent draft side chat: %v", err)
	}
	tt.Frame()
	if a.wsCtrl().FindOwnedRightPanelBlock(win, parentBlock) != nil {
		t.Fatal("deleting the sole unsent draft side chat tab should close the Right Panel")
	}
	if len(a.companion().SideChatsFor(parent.ID)) != 0 {
		t.Fatal("discarding unsent draft side chat should leave 0 real side chat sessions")
	}

	// 4. If the very first turn fails, discard the unused session, stay in draft mode, and restore the prompt.
	if surfID := a.wsCtrl().OpenRightPanelSurface(parentBlock.ID, rpKindSideChat, ""); surfID == "" {
		t.Fatal("failed to reopen draft fleeting side chat")
	}
	tt.Frame()
	rpBlk = a.wsCtrl().FindOwnedRightPanelBlock(win, parentBlock)
	subBlk = a.wsCtrl().ActiveRightPanelSideChatBlock(rpBlk)
	subPV = a.chatCtrl().State.EnsurePaneView(subBlk.ID)

	rejectNext = true
	a.chatCtrl().AgentSubmitOrSteer(subBlk.ID, "Why is this slow?")
	tt.Frame()
	if !kit.IsDraftSideChatBlock(subBlk) {
		t.Fatalf("rejected first turn should leave side chat in draft state, got sessionID=%q", subBlk.SessionID)
	}
	if len(a.companion().SideChatsFor(parent.ID)) != 0 {
		t.Fatalf("rejected first turn left unused real side chat sessions: %+v", a.companion().SideChatsFor(parent.ID))
	}
	if subPV.Draft != "Why is this slow?" {
		t.Fatalf("rejected first turn did not restore draft, got %q", subPV.Draft)
	}
	if said, _, _ := strings.Cut(a.tx().ChatSendFailedFmt("|"), "|"); !strings.Contains(strings.Join(tt.Texts(), "\n"), said) {
		t.Fatalf("the side chat does not say why its first message did not go out; texts=%v", tt.Texts())
	}

	// 5. Submitting a message creates the real fleeting side chat session, binds it to the tab, and starts the turn.
	rejectNext = false
	a.chatCtrl().AgentSubmitOrSteer(subBlk.ID, "Why is this slow?")
	tt.Frame()
	chats := a.companion().SideChatsFor(parent.ID)
	if len(chats) != 1 {
		t.Fatalf("expected 1 real side chat after sending first message, got %d", len(chats))
	}
	if subBlk.SessionID != chats[0].ID {
		t.Fatalf("side chat tab bound to %q, want %q", subBlk.SessionID, chats[0].ID)
	}
	if len(turnRequests) != 1 {
		t.Fatalf("expected 1 turn/start request, got %d", len(turnRequests))
	}
	if promote, ok := tt.AccessByRole(ui.RoleButton, a.tx().AgentSideChatPromote()); !ok || promote.Disabled {
		t.Fatalf("Keep as branch should be enabled once the real session exists: ok=%v btn=%+v", ok, promote)
	}
}

func TestDraftSideChatReuseEscDismissAndReopen(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("DraftPolish", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	parent, snap, err := h.svc.CreateSession(proj.ID, "Parent thread", "gpt-5.4", "high")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	parentBlock := wl.Blocks[win.FocusedBlockID]
	parentBlock.SessionID = parent.ID
	a.chatCtrl().State.EnsureSessionView(parent.ID).Items = []*chat.AgentRenderItem{
		{ID: "parent-u1", TurnID: "t1", Kind: "user", Text: "Main message"},
	}

	tt := testpreview.NewTester(t, a.inWindow(), 1280, 760)
	tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
	tt.Frame()

	// 1. Opening fleeting side chat twice while untouched reuses the same blank draft tab.
	firstSurfID := a.wsCtrl().OpenRightPanelSurface(parentBlock.ID, rpKindSideChat, "")
	tt.Frame()
	secondSurfID := a.wsCtrl().OpenRightPanelSurface(parentBlock.ID, rpKindSideChat, "")
	tt.Frame()
	if firstSurfID == "" || secondSurfID != firstSurfID {
		t.Fatalf("expected untouched blank draft side chat to be reused: first=%q second=%q", firstSurfID, secondSurfID)
	}
	rpBlk := a.wsCtrl().FindOwnedRightPanelBlock(win, parentBlock)
	rp := a.wsCtrl().RightPanels[rpBlk.ID]
	if len(rp.Surfaces) != 1 {
		t.Fatalf("expected 1 draft side chat tab, got %d", len(rp.Surfaces))
	}

	// 2. Typing into the draft allows opening a second blank draft tab beside it.
	firstSub := a.wsCtrl().ActiveRightPanelSideChatBlock(rpBlk)
	a.chatCtrl().State.EnsurePaneView(firstSub.ID).Draft = "Keep this thought"
	tt.Frame()
	blankSurfID := a.wsCtrl().OpenRightPanelSurface(parentBlock.ID, rpKindSideChat, "")
	tt.Frame()
	if blankSurfID == "" || blankSurfID == firstSurfID || len(rp.Surfaces) != 2 {
		t.Fatalf("expected a second draft tab when first has text: first=%q blank=%q count=%d", firstSurfID, blankSurfID, len(rp.Surfaces))
	}

	// 3. Pressing Esc inside the blank untouched draft side chat closes it immediately
	//    without pushing an empty tab into reopen history, and falls back to the first draft.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if len(rp.Surfaces) != 1 || rp.ActiveSurfaceID != firstSurfID {
		t.Fatalf("expected Esc to close blank draft side chat and select first draft: len=%d active=%q", len(rp.Surfaces), rp.ActiveSurfaceID)
	}
	if a.wsCtrl().HasClosedRightPanelTabs(win, rpBlk) {
		t.Fatal("closing an untouched blank draft side chat must not clutter reopen history")
	}

	// 4. Pressing Esc inside the non-empty draft side chat must NOT close it.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if len(rp.Surfaces) != 1 || a.chatCtrl().State.EnsurePaneView(firstSub.ID).Draft != "Keep this thought" {
		t.Fatal("Esc must not close a draft side chat that contains unsent text")
	}

	// 5. Explicitly closing the non-empty draft side chat closes the Right Panel,
	//    and Cmd+Shift+T restores the draft side chat with its unsent text and 0 real sessions.
	a.wsCtrl().CloseRightPanelSurface(rpBlk.ID, rp, firstSurfID)
	tt.Frame()
	if a.wsCtrl().FindOwnedRightPanelBlock(win, parentBlock) != nil {
		t.Fatal("expected Right Panel closed after closing final draft side chat")
	}
	tt.Key(ui.Cmd|ui.Shift, ui.KeyT)
	tt.Frame()
	reopenedRP := a.wsCtrl().FindOwnedRightPanelBlock(win, parentBlock)
	if reopenedRP == nil {
		t.Fatal("expected Cmd+Shift+T to reopen closed non-empty draft side chat")
	}
	reopenedSub := a.wsCtrl().ActiveRightPanelSideChatBlock(reopenedRP)
	if !kit.IsDraftSideChatBlock(reopenedSub) || a.chatCtrl().State.EnsurePaneView(reopenedSub.ID).Draft != "Keep this thought" {
		t.Fatalf("expected reopened draft side chat to preserve unsent text, got sub=%+v draft=%q", reopenedSub, a.chatCtrl().State.EnsurePaneView(reopenedSub.ID).Draft)
	}
	if len(a.companion().SideChatsFor(parent.ID)) != 0 {
		t.Fatal("reopening draft side chat must not create a real backend session")
	}
}

func TestRightPanelTopBarAlignsWithSidebarAndChatHeader(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)

	proj, snap, err := h.svc.AddProject("AlignTest", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	parent, snap, err := h.svc.CreateSession(proj.ID, "Parent thread", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	side, snap, err := h.svc.CreateSideChat(agentproto.CreateSideChatOptions{ParentSessionID: parent.ID, Title: "Deployment latency"})
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	parentBlock := wl.Blocks[win.FocusedBlockID]
	parentBlock.SessionID = parent.ID
	if id := a.companion().OpenSideChatPane(side.ID, parentBlock.ID); id == "" {
		t.Fatal("side chat pane was not created")
	}

	tt := testpreview.NewTester(t, a.inWindow(), 1280, 740)
	tx := a.tx()

	checkAlignment := func(barH float32, label string) {
		t.Helper()
		tt.SetTitleBar(ui.TitleBar{Height: barH, Left: 74, Bottom: 32})
		tt.Frame()

		hideBtn, ok := tt.AccessByRole(ui.RoleButton, tx.HideSidebar())
		if !ok {
			t.Fatalf("[%s] missing sidebar toggle %q", label, tx.HideSidebar())
		}
		chatMenuBtn, ok := tt.AccessByRole(ui.RoleButton, tx.WorkspaceMenuTooltip())
		if !ok {
			t.Fatalf("[%s] missing center chat header menu button %q", label, tx.WorkspaceMenuTooltip())
		}
		rpTabBtn, ok := tt.AccessByRole(ui.RoleButton, side.Title)
		if !ok {
			t.Fatalf("[%s] missing Right Panel tab button %q", label, side.Title)
		}
		rpCloseBtn, ok := tt.AccessByRole(ui.RoleButton, tx.WorkspaceToggleChangesTooltip())
		if !ok {
			t.Fatalf("[%s] missing Right Panel close button %q", label, tx.WorkspaceToggleChangesTooltip())
		}

		centerY := func(r ui.Rect) float32 { return r.Y + r.H/2 }
		expectedCY := barH / 2
		for name, rect := range map[string]ui.Rect{
			"sidebarToggle": hideBtn.Bounds,
			"chatMenuBtn":   chatMenuBtn.Bounds,
			"rpTabBtn":      rpTabBtn.Bounds,
			"rpCloseBtn":    rpCloseBtn.Bounds,
		} {
			cy := centerY(rect)
			if math.Abs(float64(cy-expectedCY)) > 1.0 {
				t.Fatalf("[%s] %s centerY=%.2f, want %.2f (bounds=%+v)", label, name, cy, expectedCY, rect)
			}
		}
		if math.Abs(float64(rpCloseBtn.Bounds.Y-chatMenuBtn.Bounds.Y)) > 0.5 {
			t.Fatalf("[%s] Right Panel action Y=%.2f != center chat action Y=%.2f (rp=%+v chat=%+v)",
				label, rpCloseBtn.Bounds.Y, chatMenuBtn.Bounds.Y, rpCloseBtn.Bounds, chatMenuBtn.Bounds)
		}
	}

	checkAlignment(defaultTitleBarHeight, "bar36")
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		writeRender(t, dir, "right-panel-topbar-alignment.png", tt)
	}
	checkAlignment(44, "bar44")
}

func TestPromoteSideChatMovesToMainPaneAndSidebar(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)

	proj, snap, err := h.svc.AddProject("PromoteTest", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	parent, snap, err := h.svc.CreateSession(proj.ID, "Parent thread", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	side, snap, err := h.svc.CreateSideChat(agentproto.CreateSideChatOptions{ParentSessionID: parent.ID, Title: "Promoted side thread"})
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	parentBlock := wl.Blocks[win.FocusedBlockID]
	parentBlock.SessionID = parent.ID
	if id := a.companion().OpenSideChatPane(side.ID, parentBlock.ID); id == "" {
		t.Fatal("side chat pane was not created")
	}
	sideView := a.chatCtrl().State.EnsureSessionView(side.ID)
	sideView.Hydration.Hydrated = true
	sideView.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "turn-1", Kind: "user", Text: "Quick question", Completed: true},
		{ID: "a1", TurnID: "turn-1", Kind: "assistant", Text: "Quick answer", Completed: true, Status: "completed"},
	}

	tt := testpreview.NewTester(t, a.inWindow(), 1280, 740)
	tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
	tt.Frame()

	promoteBtn := requireButtonByAccessOrText(t, tt, a.tx().AgentSideChatPromote())
	tt.ClickAt(ui.Point{X: promoteBtn.X + promoteBtn.W/2, Y: promoteBtn.Y + promoteBtn.H/2})
	tt.Frame()

	promoted, ok := a.chatCtrl().AgentFindSession(side.ID)
	if !ok || promoted.IsSideChat() || promoted.IsHiddenChild() ||
		promoted.Lineage.Kind != agentproto.LineageKindRoot ||
		promoted.Lineage.ParentSessionID != "" ||
		promoted.Lineage.ForkedFromID != parent.ID {
		t.Fatalf("expected side chat to be promoted in place to standalone session, got ok=%v sess=%+v", ok, promoted)
	}
	if _, _, _, _, subInRP := a.wsCtrl().FindRightPanelSideChat(side.ID); subInRP != nil {
		t.Fatal("promoted side chat should be removed from Right Panel")
	}
	focused := wl.Blocks[wl.ActiveWindow().FocusedBlockID]
	if focused == nil || focused.SessionID != side.ID {
		t.Fatalf("expected active main pane to switch to promoted session %q, got %+v", side.ID, focused)
	}
	requireButtonByAccessOrText(t, tt, a.tx().AgentForkedFrom()+" "+parent.Title)
	if !tt.HasText(side.Title) {
		t.Fatalf("expected promoted session title %q to appear in UI/sidebar", side.Title)
	}
}

func TestSideChatHeaderShowsParentContextInsteadOfBadge(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)
	proj, snap, err := h.svc.AddProject("Sidechat", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	parent, snap, err := h.svc.CreateSession(proj.ID, "Parent thread", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	side, snap, err := h.svc.CreateSideChat(agentproto.CreateSideChatOptions{ParentSessionID: parent.ID, Title: "Why is it slow?"})
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	wl := a.wsCtrl().EnsureLayout()
	parentBlock := wl.Blocks[wl.ActiveWindow().FocusedBlockID]
	parentBlock.SessionID = parent.ID
	if id := a.companion().OpenSideChatPane(side.ID, parentBlock.ID); id == "" {
		t.Fatal("side chat pane was not created")
	}
	tt := testpreview.NewTester(t, a.inWindow(), 1120, 740)
	tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
	tt.Frame()
	if !tt.HasText(a.tx().AgentSideChatFromLabel()) || !tt.HasText(parent.Title) {
		t.Fatalf("side chat header does not identify its parent: texts=%v", tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, a.tx().AgentSideChatFromParent(parent.Title)); !ok {
		t.Fatalf("missing clickable parent context button %q", a.tx().AgentSideChatFromParent(parent.Title))
	}
	for _, text := range tt.Texts() {
		if text == a.tx().AgentSideChatFleeting() {
			t.Fatalf("side chat header still renders the redundant badge: texts=%v", tt.Texts())
		}
	}
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		writeRender(t, dir, "side-chat-header-context.png", tt)
	}
}

func TestPhoneSideChatHeaderKeepsParentContextAndActions(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)
	proj, snap, err := h.svc.AddProject("Sidechat", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	parent, snap, err := h.svc.CreateSession(proj.ID, "Parent thread", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	side, snap, err := h.svc.CreateSideChat(agentproto.CreateSideChatOptions{ParentSessionID: parent.ID, Title: "Why is it slow?"})
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	wl := a.wsCtrl().EnsureLayout()
	parentBlock := wl.Blocks[wl.ActiveWindow().FocusedBlockID]
	parentBlock.SessionID = parent.ID
	if id := a.companion().OpenSideChatPane(side.ID, parentBlock.ID); id == "" {
		t.Fatal("side chat pane was not created")
	}
	tt := ui.NewTesterWith(a.inWindow(), 390, 844, ui.TesterOptions{Now: time.Now()})
	t.Cleanup(tt.Close)
	tt.SetInsets(59, 0, 34, 0)
	tt.Frame()
	tt.Frame()
	if !a.wsCtrl().NavA.PhoneWorkspace {
		t.Fatal("expected the phone workspace layout")
	}
	if !tt.HasText(a.tx().AgentSideChatFromLabel()) || !tt.HasText(parent.Title) {
		t.Fatalf("phone side chat header lost its parent context: texts=%v", tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, a.tx().AgentSideChatPromote()); !ok {
		t.Fatal("phone side chat header lost its actions")
	}
	if tt.HasText(a.tx().AgentSideChatContextFrom()) {
		t.Fatal("phone side chat timeline repeats the parent context already shown in the header")
	}
}

func TestDraftSideChatFollowsTheParentComposerAndCanSwitchAgents(t *testing.T) {
	_, a, tt, _, parent, parentBlockID := newM2AppHarness(t, nil)
	parentBlock := a.wsCtrl().EnsureLayout().Blocks[parentBlockID]
	parentBlock.SessionID = parent.ID
	a.chatCtrl().State.EnsureSessionView(parent.ID).Items = []*chat.AgentRenderItem{
		{ID: "parent-u1", TurnID: "t1", Kind: "user", Text: "Main message"},
	}
	// Picked in the main composer, not sent yet.
	parentPV := a.chatCtrl().State.EnsurePaneView(parentBlockID)
	parentPV.PickerUI.EngineOverride = agentproto.EngineAntigravity
	parentPV.PickerUI.ModelOverride = "gemini-4-neon"

	if id := a.wsCtrl().OpenRightPanelSurface(parentBlockID, rpKindSideChat, ""); id == "" {
		t.Fatal("failed to open draft side chat")
	}
	rpBlk := a.wsCtrl().FindOwnedRightPanelBlock(a.wsCtrl().EnsureLayout().ActiveWindow(), parentBlock)
	subBlk := a.wsCtrl().ActiveRightPanelSideChatBlock(rpBlk)
	tt.Frame()

	draft, ok := a.companion().DraftSideChatPreviewSession(subBlk.ID)
	if !ok || draft.EffectiveEngine() != agentproto.EngineAntigravity || draft.UserSelection.Model != "gemini-4-neon" {
		t.Fatalf("draft must show the main composer's agent and model: %+v", draft.UserSelection)
	}
	if !a.chatCtrl().CanSwitchPaneEngine(subBlk) {
		t.Fatal("an unsent side chat must allow switching agents")
	}

	subPV := a.chatCtrl().State.EnsurePaneView(subBlk.ID)
	a.chatCtrl().SelectComposerEngineAndModel(a.tx(), subBlk, subPV, "", agentproto.EngineClaude, "", true)
	tt.Frame()
	selection, _ := a.chatCtrl().PaneShownSelection(subBlk, subPV)
	if agentproto.EngineForProfile(selection) != agentproto.EngineClaude || selection.Model != "" {
		t.Fatalf("the side chat's own pick must win without the other agent's model: %+v", selection)
	}

	subPV.PickerUI.Models.Open = true
	subPV.PickerUI.Models.ListOpen = true
	tt.Frame()
	tt.Frame()
	other, ok := tt.AccessByRole(ui.RoleButton, a.tx().ComposerEngineCodex())
	if !ok || other.Disabled {
		t.Fatalf("other agents must be selectable: ok=%v %+v", ok, other)
	}
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		writeRender(t, dir, "side-chat-agent-picker.png", tt)
	}

	// Sending creates the side chat on the picked agent, not the main chat's.
	a.chatCtrl().SelectComposerEngineAndModel(a.tx(), subBlk, subPV, "", agentproto.EngineCodex, "gpt-5.4-mini", true)
	a.chatCtrl().AgentSubmitOrSteer(subBlk.ID, "What changed?")
	tt.Frame()
	chats := a.companion().SideChatsFor(parent.ID)
	if len(chats) != 1 || chats[0].EffectiveEngine() != agentproto.EngineCodex || chats[0].UserSelection.Model != "gpt-5.4-mini" {
		t.Fatalf("side chat was not created on the picked agent: %+v", chats)
	}
	if a.chatCtrl().CanSwitchPaneEngine(subBlk) {
		t.Fatal("a started side chat keeps its agent")
	}
}

func TestSlashBtwUsesTheAgentShownInTheMainComposer(t *testing.T) {
	h, a, tt, _, parent, parentBlockID := newM2AppHarness(t, nil)
	parentBlock := a.wsCtrl().EnsureLayout().Blocks[parentBlockID]
	parentBlock.SessionID = parent.ID
	// The parent is saved as Claude Code, and its composer has Codex picked.
	_, snap, err := h.svc.UpdateSessionWithIndex(parent.ID, func(st *agentproto.Session) {
		st.UserSelection.Driver, st.UserSelection.ProviderInstanceID = agentproto.DriverAndInstanceForEngine(agentproto.EngineClaude)
		st.UserSelection.Model = "claude-opus-5-5"
		st.MessageCount = 1
	})
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	pv := a.chatCtrl().State.EnsurePaneView(parentBlockID)
	pv.PickerUI.EngineOverride = agentproto.EngineCodex
	pv.PickerUI.ModelOverride = "gpt-5.4-mini"

	a.chatCtrl().AgentSubmitOrSteer(parentBlockID, "/btw why is it slow?")
	tt.Frame()
	chats := a.companion().SideChatsFor(parent.ID)
	if len(chats) != 1 || chats[0].EffectiveEngine() != agentproto.EngineCodex || chats[0].UserSelection.Model != "gpt-5.4-mini" {
		t.Fatalf("/btw must start on the agent the main composer shows: %+v", chats)
	}
}

func TestSideChatEmptyStateSuggestionStartsFirstTurn(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	var turnRequests []mockTurnStartParams
	var h *agentTestHarness
	h = newAgentTestHarness(t, func(_ *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		switch req.Method {
		case "thread/start":
			b, _ := json.Marshal(map[string]any{
				"approvalPolicy": "on-request", "approvalsReviewer": "user",
				"cwd": h.repoDir, "model": "gpt-5.4", "modelProvider": "openai",
				"sandbox": map[string]any{"type": "workspaceWrite"},
				"thread": map[string]any{
					"id": "thr-suggest-side", "projectId": nil, "sessionId": "sess-wire", "cliVersion": "1.0.0",
					"createdAt": 1700000000, "cwd": h.repoDir, "modelProvider": "openai", "preview": "",
					"source": "exec", "status": map[string]any{"type": "idle"}, "turns": []any{},
					"updatedAt": 1700000000, "ephemeral": false,
				},
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "turn/start":
			var params mockTurnStartParams
			_ = json.Unmarshal(req.Params, &params)
			turnRequests = append(turnRequests, params)
			b, _ := json.Marshal(map[string]any{"turn": map[string]any{"id": "turn-suggest-side", "status": "inProgress", "items": []any{}}})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		}
		return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
	})
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)
	proj, snap, err := h.svc.AddProject("Sidechat", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	parent, snap, err := h.svc.CreateSession(proj.ID, "Parent thread", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	wl := a.wsCtrl().EnsureLayout()
	parentBlock := wl.Blocks[wl.ActiveWindow().FocusedBlockID]
	parentBlock.SessionID = parent.ID
	a.chatCtrl().State.EnsureSessionView(parent.ID).Items = []*chat.AgentRenderItem{
		{ID: "parent-u1", TurnID: "parent-t1", Kind: "user", Text: "The login test fails on CI."},
	}
	if id := a.wsCtrl().OpenRightPanelSurface(parentBlock.ID, rpKindSideChat, ""); id == "" {
		t.Fatal("failed to open draft side chat")
	}
	rpBlk := a.wsCtrl().FindOwnedRightPanelBlock(wl.ActiveWindow(), parentBlock)
	subBlk := a.wsCtrl().ActiveRightPanelSideChatBlock(rpBlk)
	if subBlk == nil {
		t.Fatal("missing draft side chat block")
	}
	subView := a.chatCtrl().State.EnsurePaneView(subBlk.ID)

	tt := testpreview.NewTester(t, a.inWindow(), 1120, 740)
	tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
	tt.Frame()
	suggestion := a.tx().AgentSideChatSuggestSummary()
	if !tt.HasText(suggestion) || !tt.HasText(a.tx().AgentSideChatRunsBeside()) {
		t.Fatalf("draft side chat is missing suggestions: texts=%v", tt.Texts())
	}
	if tt.HasText(a.tx().AgentModelDefault()) {
		t.Errorf("the draft side chat does not name the model it takes over: %v", tt.Texts())
	}
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		writeRender(t, dir, "side-chat-empty-suggestions.png", tt)
	}
	subView.Draft = "A typed question"
	tt.Frame()
	if tt.HasText(suggestion) {
		t.Fatal("suggestions should hide while the composer has a draft")
	}
	subView.Draft = ""
	tt.Frame()
	if err := tt.Click(suggestion); err != nil {
		t.Fatalf("click suggestion: %v", err)
	}
	tt.Frame()
	chats := a.companion().SideChatsFor(parent.ID)
	if len(chats) != 1 {
		t.Fatalf("expected the suggestion to create one side chat, got %d", len(chats))
	}
	if len(turnRequests) != 1 {
		t.Fatalf("expected one turn request, got %d", len(turnRequests))
	}
	var sentText string
	for _, input := range turnRequests[0].Input {
		if input.Type == "text" {
			sentText = input.Text
			break
		}
	}
	if !strings.HasSuffix(sentText, "User message:\n"+suggestion) {
		t.Fatalf("suggestion sent %q, want %q", sentText, suggestion)
	}
}

func TestSideChatMergeBackNoticeOffersUndo(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)
	proj, snap, err := h.svc.AddProject("Sidechat", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	parent, snap, err := h.svc.CreateSession(proj.ID, "Parent thread", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	side, snap, err := h.svc.CreateSideChat(agentproto.CreateSideChatOptions{ParentSessionID: parent.ID, Title: "Why is it slow?"})
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	wl := a.wsCtrl().EnsureLayout()
	parentBlock := wl.Blocks[wl.ActiveWindow().FocusedBlockID]
	parentBlock.SessionID = parent.ID
	a.chatCtrl().State.EnsureSessionView(parent.ID).Items = []*chat.AgentRenderItem{
		{ID: "parent-u1", TurnID: "parent-t1", Kind: "user", Text: "Keep working"},
	}
	index := a.chatCtrl().State.Index
	for i := range index.Sessions {
		if index.Sessions[i].ID == parent.ID {
			sc := index.Sessions[i].EnsureSideChatState()
			sc.MergeBackPending = true
			sc.MergeBackSourceSessionID = side.ID
		}
	}
	a.chatCtrl().ApplyAgentIndex(index)

	tt := testpreview.NewTester(t, a.inWindow(), 1120, 740)
	tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
	tt.Frame()
	if !tt.HasText(a.tx().AgentSideChatPendingMerge()) {
		t.Fatal("missing pending merge-back notice")
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, a.tx().AgentSideChatBringBackUndo()); !ok {
		t.Fatal("missing merge-back undo action")
	}
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		writeRender(t, dir, "side-chat-mergeback-undo.png", tt)
	}
	if err := tt.Click(a.tx().AgentSideChatBringBackUndo()); err != nil {
		t.Fatalf("click undo: %v", err)
	}
	tt.Frame()
	if tt.HasText(a.tx().AgentSideChatPendingMerge()) {
		t.Fatal("pending merge-back notice should disappear after undo")
	}
	updated, ok := a.chatCtrl().AgentFindSession(parent.ID)
	if !ok || (updated.SideChat != nil && updated.SideChat.MergeBackPending) {
		t.Fatalf("undo did not clear the queued merge-back: ok=%v sess=%+v", ok, updated)
	}
}
