package chat

import (
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/client/gateway"
	mobileclient "kong/internal/client/mobile"
	"kong/internal/client/prefs"
	companionui "kong/internal/ui/chat/companion"
	"kong/internal/ui/chat/gitpanel"
	translationui "kong/internal/ui/chat/translation"
	"kong/internal/ui/chat/wireinspector"
	"kong/internal/ui/kit"
	"kong/locales"
)

type fakeGatewayHost struct {
	gateway.Host
}

func (fakeGatewayHost) IsAgentIndexLoaded() bool { return false }
func (fakeGatewayHost) IsRuntimeReady() bool     { return false }
func (fakeGatewayHost) IsPersistSettings() bool  { return false }
func (fakeGatewayHost) FindSession(string) (agentproto.Session, bool) {
	return agentproto.Session{}, false
}
func (fakeGatewayHost) InvalidateAllWindows()            {}
func (fakeGatewayHost) ResetForGatewaySwitch()           {}
func (fakeGatewayHost) OnGatewayConnectedFlush()         {}
func (fakeGatewayHost) OnRemoteServerOnlineFlush(string) {}

func newTestChatController(host *fakeChatHost) (*Controller, *prefs.Preferences) {
	p := prefs.Default()
	rt := gateway.NewRuntime()
	mgr := gateway.NewManager(gateway.ManagerConfig{
		RT:    &rt,
		Prefs: &p,
		Host:  fakeGatewayHost{},
	})
	return New(host, mgr, &rt, &p), &p
}

type fakeChatHost struct {
	Host

	runtimeReady      bool
	nobodyHere        bool
	tasks             []TaskOffer
	workflows         []string
	flows             FlowStart
	invalidated       int
	prefsChanged      int
	syncedTurnDiffs   map[string]string
	diagEnabled       bool
	diags             []string
	layout            *kit.WorkspaceLayout
	clearedWorkingIDs []string
	openedInternal    [][3]string
}

func newFakeChatHost() *fakeChatHost {
	return &fakeChatHost{
		syncedTurnDiffs: make(map[string]string),
		layout:          kit.NewWorkspaceLayout(),
	}
}

func (h *fakeChatHost) RuntimeReady() bool                    { return h.runtimeReady }
func (h *fakeChatHost) InvalidateAllWindows()                 { h.invalidated++ }
func (h *fakeChatHost) PreferencesChanged()                   { h.prefsChanged++ }
func (h *fakeChatHost) ProjectUsed(string)                    {}
func (h *fakeChatHost) DiagEnabled() bool                     { return h.diagEnabled }
func (h *fakeChatHost) Msg() locales.Messages                 { return locales.In("en") }
func (h *fakeChatHost) Bots() *agentchat.BotsController       { return nil }
func (h *fakeChatHost) Tx(*ui.Context) locales.Messages       { return locales.In("en") }
func (h *fakeChatHost) EnsureLayout() *kit.WorkspaceLayout    { return h.layout }
func (h *fakeChatHost) WorkspaceLayout() *kit.WorkspaceLayout { return h.layout }

func (h *fakeChatHost) Rooms() *agentchat.RoomsController                 { return nil }
func (h *fakeChatHost) Issues() *agentchat.IssuesController               { return nil }
func (h *fakeChatHost) Flows() *agentchat.FlowsController                 { return nil }
func (h *fakeChatHost) ShownIssue() string                                { return "" }
func (h *fakeChatHost) ShowSchedulesPage()                                {}
func (h *fakeChatHost) ShownFlow() string                                 { return "" }
func (h *fakeChatHost) ShowWorkflowsPage(string)                          {}
func (h *fakeChatHost) ShowTasksPage(string)                              {}
func (h *fakeChatHost) TaskStepActs(string, TaskStep) (open, undo func()) { return nil, nil }
func (h *fakeChatHost) TasksCalled(string) []TaskOffer                    { return h.tasks }
func (h *fakeChatHost) TaskNamed(string) (string, bool)                   { return "", false }
func (h *fakeChatHost) TaskAt(string) (TaskOffer, bool)                   { return TaskOffer{}, false }
func (h *fakeChatHost) OpenTask(string, string)                           {}
func (h *fakeChatHost) RenderDraftTask(*ui.Context, *ui.Theme, kit.Palette, *kit.UIBlock, float32) {
}
func (h *fakeChatHost) RenderFlowLine(*ui.Context, *ui.Theme, kit.Palette, *kit.UIBlock, agentproto.Session, float32) {
}
func (h *fakeChatHost) StartBotWorkflow(blk *kit.UIBlock)                    { h.workflows = append(h.workflows, blk.ID) }
func (h *fakeChatHost) FlowStart() FlowStart                                 { return h.flows }
func (h *fakeChatHost) RenderRoomPane(*ui.Context, RoomPaneOpts)             {}
func (h *fakeChatHost) RenderRoomMemberLine(*ui.Context, RoomMemberLineOpts) {}
func (h *fakeChatHost) RenderRoomWakeRow(*ui.Context, RoomWakeRowOpts)       {}
func (h *fakeChatHost) RoomMemberName(string) string                         { return "" }
func (h *fakeChatHost) HiveStart() HiveStart                                 { return nil }
func (h *fakeChatHost) OpenRoom(string)                                      {}

func (h *fakeChatHost) Viewport() kit.ViewportProfile {
	return kit.ViewportProfile{WindowW: 900, WindowH: 700, UsableW: 900, UsableH: 700}
}
func (h *fakeChatHost) AgentMotionDisabled(*ui.Context) bool { return true }
func (h *fakeChatHost) AgentSurfaces(t *ui.Theme, p kit.Palette) kit.AgentSurfaceSpec {
	return kit.AgentSurfaces(0, t, p)
}
func (h *fakeChatHost) AgentChatTones(t *ui.Theme, p kit.Palette) kit.AgentTones {
	return kit.AgentChatTones(0, t, p)
}
func (h *fakeChatHost) SyncTurnDiffPreviewPanes(sid, d string) { h.syncedTurnDiffs[sid] = d }
func (h *fakeChatHost) ClearAgentWorkingActivity(sid string) {
	h.clearedWorkingIDs = append(h.clearedWorkingIDs, sid)
}
func (h *fakeChatHost) MaybeApplyUpdateWhenIdle() {}
func (h *fakeChatHost) MaybeAdvanceServerUpdate() {}
func (h *fakeChatHost) NotifyAgentTurnStarted(sessionID, workingTitle string) bool {
	return false
}
func (h *fakeChatHost) RecordDiag(category, event string, _ map[string]any) {
	h.diags = append(h.diags, category+"/"+event)
}
func (h *fakeChatHost) SyncFilePreviewAfterFileChange(sessionID string, changes []agentproto.FileChangeMeta, completed bool) {
}
func (h *fakeChatHost) InvalidatePreviewGitCacheForRepo(string, string) {}
func (h *fakeChatHost) MobileRuntime() *mobileclient.Controller         { return nil }
func (h *fakeChatHost) Companion() *companionui.Controller              { return nil }
func (h *fakeChatHost) Translation() *translationui.Controller          { return nil }
func (h *fakeChatHost) IsBackgrounded() bool                            { return false }
func (h *fakeChatHost) WindowMinimized() bool                           { return false }
func (h *fakeChatHost) WindowUnfocused() bool                           { return false }
func (h *fakeChatHost) NobodyHere() bool                                { return h.nobodyHere }
func (h *fakeChatHost) IsRemoteDesktopCoveringMainWindow() bool         { return false }
func (h *fakeChatHost) IsBlockingOverlayOpen() bool                     { return false }
func (h *fakeChatHost) UsesPhoneSessionRoot() bool                      { return false }
func (h *fakeChatHost) PhoneOnSessionList() bool                        { return false }
func (h *fakeChatHost) CompactWorkspace() bool                          { return false }
func (h *fakeChatHost) CompactSidebarOpen() bool                        { return false }
func (h *fakeChatHost) IsDesktopPlatform() bool                         { return true }
func (h *fakeChatHost) Material() int                                   { return 0 }
func (h *fakeChatHost) CreationModeEnabled() bool                       { return false }
func (h *fakeChatHost) IsCompanionBlock(blk *kit.UIBlock) bool          { return false }
func (h *fakeChatHost) GitPanel() *gitpanel.Controller                  { return nil }
func (h *fakeChatHost) WireInspector() *wireinspector.Controller        { return nil }
func (h *fakeChatHost) MainWindow() *mygo.Window                        { return nil }
func (h *fakeChatHost) OpenInternalBrowserURL(anchorBlockID, serverID, rawURL string) bool {
	h.openedInternal = append(h.openedInternal, [3]string{anchorBlockID, serverID, rawURL})
	return true
}
func (h *fakeChatHost) SupportsHooksForServer(string, string) bool { return false }
func (h *fakeChatHost) TouchHapticSelection(*ui.Context)           {}
func (h *fakeChatHost) TouchHapticLight(*ui.Context)               {}
func (h *fakeChatHost) TouchHapticSuccess(*ui.Context)             {}
func (h *fakeChatHost) UseTouchUI(*ui.Context) bool                { return false }
func (h *fakeChatHost) TouchControlSize(_ *ui.Context, std float32) float32 {
	return std
}
func (h *fakeChatHost) ContentFontSize() float32 { return 14 }

func TestNarrowFeaturePortsSatisfiedByHost(t *testing.T) {
	var h Host = newFakeChatHost()
	var (
		_ ThreadDetailsPort      = h
		_ OrchestratorPort       = h
		_ BrowserTranslationPort = h
		_ ExplorerPort           = h
		_ DevicesPort            = h
		_ ShellAlertsPort        = h
	)
}

func TestApplyAgentAttachResultUpdatesViewAndSyncsDiffAndPendingCounts(t *testing.T) {
	host := newFakeChatHost()
	ctrl, _ := newTestChatController(host)
	ctrl.State.Index = agentproto.IndexSnapshot{
		Sessions: []agentproto.Session{{
			ID:        "sess-1",
			ProjectID: "proj-1",
			Status:    "idle",
		}},
	}

	res := agentproto.HydrateResult{
		LastSeq:      12,
		Replayed:     true,
		ActiveTurnID: "turn-2",
		TurnDiff:     "diff --git a/a.go b/a.go\n+ok\n",
		Warnings:     []string{"rate limit near"},
		ModelReroute: "gpt-5.4-fast",
		Session: agentproto.Session{
			ID:        "sess-1",
			ProjectID: "proj-1",
			Status:    "running",
		},
		PendingRequests: []agentproto.PendingRequest{
			{ID: "req-1", Kind: agentproto.PendingRequestCommandExecution},
			{ID: "req-2", Kind: agentproto.PendingRequestUserInput},
		},
		QueuedTurns: []agentproto.QueuedTurn{
			{ID: "q-1", Prompt: "next step"},
		},
		AnsweredInputs: []agentproto.AnsweredInputRecord{
			{ID: "ans-1", TurnID: "turn-1", ItemID: "item-1", AtMs: 1700000000000},
		},
	}

	if !ctrl.ApplyAgentAttachResult("sess-1", res) {
		t.Fatal("expected ApplyAgentAttachResult to report state change")
	}
	sv := ctrl.State.EnsureSessionView("sess-1")
	if sv.LastSeq != 12 || sv.ActiveTurnID != "turn-2" || sv.Status != "running" {
		t.Fatalf("unexpected view header: seq=%d turn=%q status=%q", sv.LastSeq, sv.ActiveTurnID, sv.Status)
	}
	if host.syncedTurnDiffs["sess-1"] != res.TurnDiff {
		t.Fatalf("expected turn diff synced to ExplorerPort, got %q", host.syncedTurnDiffs["sess-1"])
	}
	if len(sv.PendingRequests) != 2 || len(sv.Sched.QueuedTurns) != 1 || sv.ModelReroute != "gpt-5.4-fast" {
		t.Fatalf("unexpected pending/queued/reroute state: reqs=%d queued=%d reroute=%q",
			len(sv.PendingRequests), len(sv.Sched.QueuedTurns), sv.ModelReroute)
	}
	if _, ok := sv.Disclosures.AnsweredUserInputs["ans-1"]; !ok {
		t.Fatal("expected answered user input recorded on SessionView")
	}

	// Older attach response must not overwrite newer LastSeq status.
	stale := agentproto.HydrateResult{
		LastSeq: 5,
		Session: agentproto.Session{ID: "sess-1", Status: "idle"},
	}
	ctrl.ApplyAgentAttachResult("sess-1", stale)
	if sv.LastSeq != 12 || sv.Status != "running" {
		t.Fatalf("stale attach overwrote newer state: seq=%d status=%q", sv.LastSeq, sv.Status)
	}
}

func TestControllerEventStreamTurnLifecycleAndBackgroundReconcile(t *testing.T) {
	host := newFakeChatHost()
	ctrl, _ := newTestChatController(host)
	ctrl.State.Index = agentproto.IndexSnapshot{
		Sessions: []agentproto.Session{{
			ID:        "sess-stream",
			ProjectID: "proj-1",
			Status:    "idle",
		}},
	}
	sv := ctrl.State.EnsureSessionView("sess-stream")
	sv.Items = []*AgentRenderItem{{
		ID:         "opt-u1",
		Kind:       "user",
		Text:       "run tests",
		Optimistic: true,
		SentAtMs:   1000,
	}}
	sv.IndexRenderItem(sv.Items[0])

	ctrl.ApplyAgentSessionEvent(agentproto.SessionEvent{
		Seq:       1,
		SessionID: "sess-stream",
		TurnID:    "t-1",
		Type:      "turn_started",
	})
	if sv.Status != "running" || sv.ActiveTurnID != "t-1" {
		t.Fatalf("turn_started did not activate view: status=%q turn=%q", sv.Status, sv.ActiveTurnID)
	}

	ctrl.ApplyAgentSessionEvent(agentproto.SessionEvent{
		Seq:       2,
		SessionID: "sess-stream",
		TurnID:    "t-1",
		ItemID:    "cmd-1",
		Type:      "item_started",
		Item: &agentproto.TurnItem{
			ID:      "cmd-1",
			Kind:    "command",
			Command: "go test ./...",
			Status:  "running",
		},
	})
	ctrl.ApplyAgentSessionEvent(agentproto.SessionEvent{
		Seq:       3,
		SessionID: "sess-stream",
		TurnID:    "t-1",
		ItemID:    "ans-1",
		Type:      "agent_delta",
		Delta:     "Tests are running",
	})

	cmd := sv.LookupRenderItem("t-1", "cmd-1")
	if cmd == nil || !agentchat.ItemBackgroundRunning(cmd) {
		t.Fatalf("expected running command to be flagged background after agent_delta, got %+v", cmd)
	}

	ctrl.ApplyAgentSessionEvent(agentproto.SessionEvent{
		Seq:       4,
		SessionID: "sess-stream",
		TurnID:    "t-1",
		Type:      "turn_completed",
		Status:    "completed",
		TurnItems: []agentproto.TurnItem{
			{ID: "u-1", Kind: "user", Text: "run tests", Status: "completed"},
			{ID: "cmd-1", Kind: "command", Command: "go test ./...", Status: "completed"},
			{ID: "ans-1", Kind: "assistant", Text: "Tests are running — all passed.", Status: "completed"},
		},
	})

	if sv.Status != "idle" || sv.ActiveTurnID != "" {
		t.Fatalf("turn_completed did not settle view: status=%q turn=%q", sv.Status, sv.ActiveTurnID)
	}
	if len(sv.Items) != 3 {
		t.Fatalf("expected 3 reconciled items, got %d", len(sv.Items))
	}
	if sv.Items[0].ID != "u-1" || sv.Items[0].Optimistic {
		t.Fatalf("optimistic user item not reconciled: %+v", sv.Items[0])
	}
	if sv.Items[2].Text != "Tests are running — all passed." || !sv.Items[2].Completed {
		t.Fatalf("assistant item not completed with final text: %+v", sv.Items[2])
	}
	// Duplicate/older seq event must be ignored cleanly.
	ctrl.ApplyAgentSessionEvent(agentproto.SessionEvent{
		Seq:       3,
		SessionID: "sess-stream",
		TurnID:    "t-1",
		ItemID:    "ans-1",
		Type:      "agent_delta",
		Delta:     "stale",
	})
	if sv.Items[2].Text != "Tests are running — all passed." {
		t.Fatalf("stale seq event mutated completed text: %q", sv.Items[2].Text)
	}
}

func TestControllerReplayDropsOrphanCommandOutputAndPromotesStartedCommands(t *testing.T) {
	ctrl, _ := newTestChatController(newFakeChatHost())
	const sessionID = "replayed"
	// Unstarted command_output_delta must not synthesize phantom commands.
	ctrl.ApplyAgentReplayedEvents([]agentproto.SessionEvent{
		{Seq: 1, SessionID: sessionID, Type: "command_output_delta", ItemID: "ghost", Delta: "orphan output"},
	})
	sv := ctrl.State.Sessions[sessionID]
	if len(sv.Items) != 0 {
		t.Fatalf("expected orphan command_output_delta to create 0 items, got %+v", sv.Items)
	}

	ctrl.ApplyAgentReplayedEvents([]agentproto.SessionEvent{
		{Seq: 2, SessionID: sessionID, Type: "item_started", ItemID: "scoped", Item: &agentproto.TurnItem{ID: "scoped", Kind: "command", Command: "pwd", Status: "running"}},
		{Seq: 3, SessionID: sessionID, Type: "command_output_delta", ItemID: "scoped", Delta: "part 1"},
		{Seq: 4, SessionID: sessionID, Type: "command_output_delta", ItemID: "scoped", TurnID: "other", Delta: " part 2"},
		{Seq: 5, SessionID: sessionID, Type: "item_started", ItemID: "unscoped", Item: &agentproto.TurnItem{ID: "unscoped", Kind: "command", Command: "sleep 5", Status: "running"}},
		{Seq: 6, SessionID: sessionID, Type: "command_output_delta", ItemID: "unscoped", Delta: "still running"},
		{Seq: 7, SessionID: sessionID, Type: "reasoning_text_delta", ItemID: "thought", TurnID: "current", Delta: "next step"},
	})
	scoped := sv.LookupRenderItem("other", "scoped")
	unscoped := sv.LookupRenderItem("", "unscoped")
	if scoped == nil || scoped.TurnID != "other" || scoped.Output != "part 1 part 2" || scoped.Background {
		t.Fatalf("command output lost its scope, output, or foreground status: %+v", scoped)
	}
	if unscoped == nil || !agentchat.ItemBackgroundRunning(unscoped) {
		t.Fatal("a model delta should promote a started running command without a turn ID")
	}

	ctrl.ApplyAgentReplayedEvents([]agentproto.SessionEvent{
		{Seq: 8, SessionID: sessionID, Type: "agent_delta", ItemID: "answer", Delta: "continuing"},
	})
	if !agentchat.ItemBackgroundRunning(scoped) {
		t.Fatal("a model delta without a turn ID should promote a running command from any turn")
	}
	if len(sv.Items) != 4 || sv.Items[0] != scoped || sv.Items[1] != unscoped ||
		sv.Items[2].ID != "thought" || sv.Items[3].ID != "answer" {
		t.Fatal("replay changed the order of command and model steps")
	}
}

func TestClaudeSessionSyncsExplicitBackgroundCommandsWithoutModelStepPromotion(t *testing.T) {
	ctrl, _, _ := newHistoryTestController(t)
	claudeSess := agentproto.Session{
		ID:        "sess-claude-bg",
		ProjectID: "proj-1",
		Status:    "running",
		UserSelection: agentproto.ExecutionProfile{
			Driver:             agentproto.DriverClaude,
			ProviderInstanceID: "claude:default",
		},
	}
	ctrl.State.Index = agentproto.IndexSnapshot{
		Projects: []agentproto.Project{{ID: "proj-1", Name: "Demo", RootPath: "/tmp/demo"}},
		Sessions: []agentproto.Session{claudeSess},
	}

	ctrl.ApplyAgentSessionEvent(agentproto.SessionEvent{
		Seq:       1,
		SessionID: claudeSess.ID,
		TurnID:    "t1",
		Type:      "turn_started",
		Status:    "running",
	})
	ctrl.ApplyAgentSessionEvent(agentproto.SessionEvent{
		Seq:       2,
		SessionID: claudeSess.ID,
		TurnID:    "t1",
		ItemID:    "cmd-fg",
		Type:      "item_started",
		Item:      &agentproto.TurnItem{ID: "cmd-fg", Kind: "command", Command: "go test ./...", Status: "running"},
	})
	// Moving to the next model step must NOT auto-promote Claude foreground commands.
	ctrl.ApplyAgentSessionEvent(agentproto.SessionEvent{
		Seq:       3,
		SessionID: claudeSess.ID,
		TurnID:    "t1",
		ItemID:    "ans-1",
		Type:      "agent_delta",
		Delta:     "checking",
	})
	sv := ctrl.State.EnsureSessionView(claudeSess.ID)
	cmd := sv.LookupRenderItem("t1", "cmd-fg")
	if cmd == nil || cmd.Background {
		t.Fatalf("Claude foreground command must not be auto-promoted on model step, got %+v", cmd)
	}

	// Explicit index sync with BackgroundTaskItemIDs marks only listed commands as background.
	claudeSess.BackgroundTaskCount = 1
	claudeSess.BackgroundTaskItemID = "cmd-fg"
	claudeSess.BackgroundTaskItemIDs = []string{"cmd-fg"}
	ctrl.ApplyAgentIndex(agentproto.IndexSnapshot{
		Projects: ctrl.State.Index.Projects,
		Sessions: []agentproto.Session{claudeSess},
	})
	if !cmd.Background {
		t.Fatalf("expected ApplyAgentIndex with BackgroundTaskItemIDs to mark cmd-fg as Background=true, got %+v", cmd)
	}

	// Re-hydrating without cmd-fg in BackgroundTaskItemIDs clears Background cleanly.
	claudeSess.BackgroundTaskCount = 0
	claudeSess.BackgroundTaskItemID = ""
	claudeSess.BackgroundTaskItemIDs = nil
	ctrl.ApplyAgentHydrateResultWithOptions(agentproto.HydrateResult{
		Session:      claudeSess,
		ActiveTurnID: "t1",
		LastSeq:      3,
		Turns: []agentproto.HydrateTurn{{
			TurnID: "t1",
			Status: "inProgress",
			Items: []agentproto.TurnItem{
				{ID: "cmd-fg", Kind: "command", Command: "go test ./...", Status: "running"},
			},
		}},
	}, false, false)
	cmdAfter := sv.LookupRenderItem("t1", "cmd-fg")
	if cmdAfter == nil || cmdAfter.Background {
		t.Fatalf("expected hydrate with empty BackgroundTaskItemIDs to keep Background=false, got %+v", cmdAfter)
	}
}

func TestAgentPaneFastModeAndExternalURLValidation(t *testing.T) {
	host := newFakeChatHost()
	ctrl, p := newTestChatController(host)
	pv := &PaneView{}

	if ctrl.AgentPaneFastMode(pv) {
		t.Fatal("default fast mode should be false")
	}
	ctrl.AgentSetPaneFastMode(pv, true)
	if !ctrl.AgentPaneFastMode(pv) || !p.Interface.FastMode || host.prefsChanged != 1 {
		t.Fatalf("expected fast mode persisted: pane=%v pref=%v prefsChanged=%d", pv.PickerUI.FastMode, p.Interface.FastMode, host.prefsChanged)
	}
	ctrl.AgentSetPaneFastMode(pv, true)
	if host.prefsChanged != 1 || host.invalidated != 1 {
		t.Fatalf("unchanged fast mode should invalidate instead of saving prefs: prefsChanged=%d invalidated=%d", host.prefsChanged, host.invalidated)
	}

	if !ctrl.AgentOpenInternalURL("blk-1", "srv-remote", "https://example.com/path") {
		t.Fatal("expected valid https URL accepted")
	}
	if len(host.openedInternal) != 1 || host.openedInternal[0] != [3]string{"blk-1", "srv-remote", "https://example.com/path"} {
		t.Fatalf("expected internal browser delegation with context, got %v", host.openedInternal)
	}
	for _, bad := range []string{"", "   ", "file:///etc/passwd", "javascript:alert(1)", "https://"} {
		if ctrl.AgentOpenInternalURL("blk-1", "srv-remote", bad) {
			t.Fatalf("expected invalid URL %q rejected", bad)
		}
	}
}

func TestAgentVisibleSessionsCacheAndStatusMutation(t *testing.T) {
	host := newFakeChatHost()
	ctrl, _ := newTestChatController(host)
	ctrl.State.Index = agentproto.IndexSnapshot{
		Revision: 1,
		Projects: []agentproto.Project{
			{ID: "p-visible", Name: "Visible", RootPath: "/tmp/visible"},
			{
				ID:       "p-creation",
				Name:     "Creation",
				RootPath: "/tmp/creation",
				Meta:     map[string]string{agentproto.ProjectMetaSystemKey: agentproto.SessionRoleCreation},
			},
		},
		Sessions: []agentproto.Session{
			{ID: "s1", ProjectID: "p-visible", Title: "User session", Status: "idle"},
			{ID: "s-hidden", ProjectID: "p-creation", Title: "Creation session", Status: "idle"},
		},
	}

	first := ctrl.AgentVisibleSessions()
	if len(first) != 1 || first[0].ID != "s1" || first[0].Status != "idle" {
		t.Fatalf("unexpected initial visible sessions: %+v", first)
	}
	second := ctrl.AgentVisibleSessions()
	if len(second) != 1 || &first[0] != &second[0] {
		t.Fatal("expected unchanged AgentVisibleSessions call to reuse cached filtered slice")
	}

	ctrl.SetAgentSessionStatus("s1", "running", "")
	updated := ctrl.AgentVisibleSessions()
	if len(updated) != 1 || updated[0].Status != "running" {
		t.Fatalf("expected SetAgentSessionStatus to refresh cached visible session status, got %+v", updated)
	}
}
