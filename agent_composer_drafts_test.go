package main

import (
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	chat "kong/internal/ui/chat"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
	"kong/internal/ui/kit"
)

func newComposerDraftPersistTestApp(t *testing.T, svc *agentsvc.Service, prefsPath string) *app {
	t.Helper()
	if prefsPath != "" {
		t.Setenv("KONG_PREFERENCES_PATH", prefsPath)
	}
	a := newApp()
	a.motion = int(kit.MotionOff)
	a.prefs.Interface.Language = "en"
	a.setTestAgentService(svc)
	a.chatCtrl().State.ProviderStat.DaemonLoaded = true
	a.chatCtrl().State.ProviderStat.Daemon = agentproto.DaemonStatus{
		Running:   true,
		CodexPath: "/usr/local/bin/codex",
		Models: []agentproto.ModelOption{
			{Model: "gpt-5.4", DisplayName: "GPT-5.4", IsDefault: true, DefaultReasoningEffort: "low", SupportedEfforts: []string{"low", "medium", "high"}},
		},
	}
	return a
}

func TestComposerDraftsPersistAcrossSessionSwitchAndRestart(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	prefsPath := filepath.Join(t.TempDir(), "Kong", "preferences.json")
	a := newComposerDraftPersistTestApp(t, h.svc, prefsPath)

	proj, _, err := h.svc.AddProject("PersistRepo", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	s1, _, err := h.svc.CreateSession(proj.ID, "Session One", "", "")
	if err != nil {
		t.Fatal(err)
	}
	s2, snap, err := h.svc.CreateSession(proj.ID, "Session Two", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	noteFile := filepath.Join(h.repoDir, "note.txt")
	if err := os.WriteFile(noteFile, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	draftFile := filepath.Join(h.repoDir, "draft.txt")
	if err := os.WriteFile(draftFile, []byte("draft"), 0o600); err != nil {
		t.Fatal(err)
	}

	tt := newTester(t, a)
	tt.Resize(1100, 760)
	win := a.wsCtrl().EnsureLayout().ActiveWindow()
	blk := a.wsCtrl().EnsureLayout().Blocks[win.FocusedBlockID]

	// 1. Enter unsent draft via real UI typing + attachment, skill, mention, and request answers in s1.
	pendingReq := agentproto.PendingRequest{
		ID:   "req-1",
		Kind: agentproto.PendingRequestUserInput,
		Questions: []agentproto.PendingQuestion{{
			ID:       "q1",
			Header:   "Confirm",
			Question: "Allow action?",
			Options:  []agentproto.PendingQuestionOption{{Label: "Allow", Description: "Proceed"}},
		}},
	}
	sv1 := a.chatCtrl().State.EnsureSessionView(s1.ID)
	sv1.Hydration.Hydrated = true
	sv1.PendingRequests = []agentproto.PendingRequest{pendingReq}
	a.chatCtrl().SwitchBlockSession(blk, s1.ID)
	tt.Frame()
	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
	rIn, ok := tt.Find(a.tx().AgentComposerPlaceholder())
	if !ok {
		t.Fatalf("missing composer input in s1")
	}
	tt.ClickAt(ui.Point{X: rIn.X + 20, Y: rIn.Y + rIn.H/2})
	tt.Type("unsent draft in s1")
	pv.Attachments = []string{noteFile}
	pv.SelectedSkills = []agentproto.SkillInput{{Name: "review", Path: "/tmp/review"}}
	pv.Mentions = []agentproto.MentionInput{{Name: "note.txt", Path: noteFile}}
	pv.ReqDeck.ReqActiveID = "req-1"
	pv.ReqDeck.ReqDraftAnswers = map[string][]string{"q1": {"Allow"}}
	tt.Frame()
	if pv.Draft != "unsent draft in s1 $review " || len(pv.SelectedSkills) != 0 {
		t.Fatalf("expected s1 draft with inline skill token, got draft=%q skills=%+v", pv.Draft, pv.SelectedSkills)
	}

	// 2. Switch to s2 -> s1 draft is isolated and s2 gets its own draft.
	a.chatCtrl().SwitchBlockSession(blk, s2.ID)
	tt.Frame()
	if pv.Draft != "" || len(pv.Attachments) != 0 {
		t.Fatalf("expected clean composer in s2, got draft=%q atts=%v", pv.Draft, pv.Attachments)
	}
	pv.Draft = "unsent draft in s2"
	tt.Frame()

	// 3. Switch back to s1 -> s1's unsent draft and metadata return.
	a.chatCtrl().SwitchBlockSession(blk, s1.ID)
	tt.Frame()
	if pv.Draft != "unsent draft in s1 $review " {
		t.Fatalf("expected restored s1 draft with inline skill token, got %q", pv.Draft)
	}
	if len(pv.Attachments) != 1 || pv.Attachments[0] != noteFile {
		t.Fatalf("expected restored s1 attachment, got %v", pv.Attachments)
	}
	if len(pv.SelectedSkills) != 0 {
		t.Fatalf("expected restored s1 skill to stay inline, got %+v", pv.SelectedSkills)
	}
	if len(pv.Mentions) != 1 || pv.Mentions[0].Name != "note.txt" {
		t.Fatalf("expected restored s1 mention, got %+v", pv.Mentions)
	}
	if !slices.Equal(pv.ReqDeck.ReqDraftAnswers["q1"], []string{"Allow"}) {
		t.Fatalf("expected restored s1 reqDraftAnswers, got %+v", pv.ReqDeck.ReqDraftAnswers)
	}

	// 4. Switch to unbound New Session draft, type text, switch away, then return via New chat.
	a.chatCtrl().SwitchChatBlockToDraft(blk, proj.ID)
	tt.Frame()
	if pv.Draft != "" || len(pv.Attachments) != 0 {
		t.Fatalf("expected clean unbound draft initially, got draft=%q atts=%v", pv.Draft, pv.Attachments)
	}
	pv.Draft = "unsent new session draft"
	pv.Attachments = []string{draftFile}
	pv.PickerUI.SandboxOverride = agentproto.RuntimeModeReadOnly
	tt.Frame()

	// Switch to s2, then back to New Session via agentCreateSession.
	a.chatCtrl().SwitchBlockSession(blk, s2.ID)
	tt.Frame()
	if pv.Draft != "unsent draft in s2" {
		t.Fatalf("expected s2 draft preserved across draft visit, got %q", pv.Draft)
	}
	a.chatCtrl().AgentCreateSession(proj.ID, "")
	tt.Frame()
	if pv.Draft != "unsent new session draft" {
		t.Fatalf("expected unbound draft restored on return, got %q", pv.Draft)
	}
	if len(pv.Attachments) != 1 || pv.Attachments[0] != draftFile {
		t.Fatalf("expected unbound draft attachment restored, got %v", pv.Attachments)
	}
	if pv.PickerUI.SandboxOverride != agentproto.RuntimeModeReadOnly {
		t.Fatalf("expected unbound draft sandbox override restored, got %q", pv.PickerUI.SandboxOverride)
	}

	// 5. Simulate an unexpected crash/restart: construct a fresh app reading the same StateDir.
	b := newComposerDraftPersistTestApp(t, h.svc, prefsPath)
	ttB := newTester(t, b)
	ttB.Resize(1100, 760)
	ttB.Frame()

	winB := b.wsCtrl().EnsureLayout().ActiveWindow()
	blkB := b.wsCtrl().EnsureLayout().Blocks[winB.FocusedBlockID]
	pvB := b.chatCtrl().State.EnsurePaneView(blkB.ID)
	if pvB.Draft != "unsent new session draft" {
		t.Fatalf("expected unbound draft restored after restart, got %q", pvB.Draft)
	}
	if len(pvB.Attachments) != 1 || pvB.Attachments[0] != draftFile {
		t.Fatalf("expected unbound draft attachment restored after restart, got %v", pvB.Attachments)
	}
	if pvB.PickerUI.SandboxOverride != agentproto.RuntimeModeReadOnly {
		t.Fatalf("expected unbound draft sandbox override restored after restart, got %q", pvB.PickerUI.SandboxOverride)
	}

	// Switching to s1 and s2 in the restarted app restores their persisted drafts too.
	svB1 := b.chatCtrl().State.EnsureSessionView(s1.ID)
	svB1.Hydration.Hydrated = true
	svB1.PendingRequests = []agentproto.PendingRequest{pendingReq}
	b.chatCtrl().SwitchBlockSession(blkB, s1.ID)
	ttB.Frame()
	if pvB.Draft != "unsent draft in s1 $review " || len(pvB.Attachments) != 1 || pvB.Attachments[0] != noteFile {
		t.Fatalf("expected s1 draft+attachment after restart, got draft=%q atts=%v", pvB.Draft, pvB.Attachments)
	}
	if !slices.Equal(pvB.ReqDeck.ReqDraftAnswers["q1"], []string{"Allow"}) {
		t.Fatalf("expected s1 reqDraftAnswers after restart, got %+v", pvB.ReqDeck.ReqDraftAnswers)
	}
	if _, ok := ttB.AccessByRole(ui.RoleTextField, a.tx().AgentComposerPlaceholder()); !ok {
		t.Fatalf("expected composer text field in restarted app")
	}

	b.chatCtrl().SwitchBlockSession(blkB, s2.ID)
	ttB.Frame()
	if pvB.Draft != "unsent draft in s2" {
		t.Fatalf("expected s2 draft after restart, got %q", pvB.Draft)
	}
}

func TestComposerDraftsClearedOnSubmitSlashClearDeleteAndArchive(t *testing.T) {
	var h *agentTestHarness
	h = newAgentTestHarness(t, func(_ *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		switch req.Method {
		case "thread/start":
			b, _ := json.Marshal(map[string]any{
				"approvalPolicy":    "on-request",
				"approvalsReviewer": "user",
				"cwd":               h.repoDir,
				"model":             "gpt-5.4",
				"modelProvider":     "openai",
				"sandbox":           map[string]any{"type": "workspaceWrite"},
				"thread":            mockThreadPayload("thr-clear-1", h.repoDir),
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "turn/start":
			b, _ := json.Marshal(map[string]any{
				"turn": map[string]any{"id": "turn-clear-1", "status": "inProgress", "items": []any{}},
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		}
		return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
	})
	prefsPath := filepath.Join(t.TempDir(), "Kong", "preferences.json")
	a := newComposerDraftPersistTestApp(t, h.svc, prefsPath)

	proj, _, err := h.svc.AddProject("ClearRepo", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	s1, _, err := h.svc.CreateSession(proj.ID, "S1", "", "")
	if err != nil {
		t.Fatal(err)
	}
	s2, snap, err := h.svc.CreateSession(proj.ID, "S2", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.Resize(1100, 760)
	blk := a.wsCtrl().EnsureLayout().Blocks[a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID]
	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)

	// Persist drafts on s1, s2, and unbound draft.
	a.chatCtrl().SwitchBlockSession(blk, s1.ID)
	pv.Draft = "submit me"
	tt.Frame()

	a.chatCtrl().SwitchBlockSession(blk, s2.ID)
	pv.Draft = "delete me"
	tt.Frame()

	a.chatCtrl().SwitchChatBlockToDraft(blk, proj.ID)
	pv.Draft = "clear me"
	tt.Frame()

	// Clear unbound draft via /clear helper path.
	pv.ClearDraftAll()
	a.chatCtrl().ClearPersistedComposerDraftForPane(blk, pv)
	tt.Frame()

	// Submit s1 draft -> clears persisted s1 draft.
	a.chatCtrl().SwitchBlockSession(blk, s1.ID)
	tt.Frame()
	text := pv.Draft
	pv.Draft = ""
	a.chatCtrl().AgentSubmitOrSteer(blk.ID, text)
	tt.Frame()

	// Delete s2 -> removes s2 persisted draft.
	a.chatCtrl().AgentDeleteSession(s2.ID)
	tt.Frame()

	// Restart app: none of those three drafts should come back.
	b := newComposerDraftPersistTestApp(t, h.svc, prefsPath)
	ttB := newTester(t, b)
	ttB.Frame()
	blkB := b.wsCtrl().EnsureLayout().Blocks[b.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID]
	pvB := b.chatCtrl().State.EnsurePaneView(blkB.ID)
	if pvB.Draft != "" {
		t.Fatalf("expected cleared unbound draft to stay empty after restart, got %q", pvB.Draft)
	}
	b.chatCtrl().SwitchBlockSession(blkB, s1.ID)
	ttB.Frame()
	if pvB.Draft != "" {
		t.Fatalf("expected submitted s1 draft to stay empty after restart, got %q", pvB.Draft)
	}
	if _, ok := b.chatCtrl().State.ComposerDrafts.Entries[agentchat.SessionDraftKey(s2.ID)]; ok {
		t.Fatalf("expected deleted s2 draft removed from persisted store")
	}
}

func TestComposerDraftsRestoredToOriginatingSessionOnAsyncError(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	prefsPath := filepath.Join(t.TempDir(), "Kong", "preferences.json")
	a := newComposerDraftPersistTestApp(t, h.svc, prefsPath)

	proj, _, err := h.svc.AddProject("ErrRepo", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	s1, _, err := h.svc.CreateSession(proj.ID, "S1", "", "")
	if err != nil {
		t.Fatal(err)
	}
	s2, snap, err := h.svc.CreateSession(proj.ID, "S2", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.Resize(1100, 760)
	blk := a.wsCtrl().EnsureLayout().Blocks[a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID]
	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)

	// User starts on s2 with an active draft in s2.
	a.chatCtrl().SwitchBlockSession(blk, s2.ID)
	pv.Draft = "active s2 draft"
	tt.Frame()

	// A failed turn from s1 completes asynchronously while blk is now on s2.
	a.chatCtrl().RestoreAgentTurnDraftOnError(s1.ID, blk.ID, "failed s1 prompt", nil, nil, nil, nil)
	tt.Frame()

	if pv.Draft != "active s2 draft" {
		t.Fatalf("expected s2 pane draft untouched by s1 error, got %q", pv.Draft)
	}
	a.chatCtrl().SwitchBlockSession(blk, s1.ID)
	tt.Frame()
	if pv.Draft != "failed s1 prompt" {
		t.Fatalf("expected failed s1 prompt restored to s1, got %q", pv.Draft)
	}

	// Verify it persisted on disk for s1 across restart.
	b := newComposerDraftPersistTestApp(t, h.svc, prefsPath)
	ttB := newTester(t, b)
	blkB := b.wsCtrl().EnsureLayout().Blocks[b.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID]
	b.chatCtrl().SwitchBlockSession(blkB, s1.ID)
	ttB.Frame()
	if got := b.chatCtrl().State.EnsurePaneView(blkB.ID).Draft; got != "failed s1 prompt" {
		t.Fatalf("expected failed s1 prompt persisted across restart, got %q", got)
	}
}

func TestComposerDraftsProjectSwitchCarriesDraftCleanly(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	prefsPath := filepath.Join(t.TempDir(), "Kong", "preferences.json")
	a := newComposerDraftPersistTestApp(t, h.svc, prefsPath)

	projA, _, err := h.svc.AddProject("Alpha", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	projB, snap, err := h.svc.AddProject("Beta", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.Resize(1100, 760)
	blk := a.wsCtrl().EnsureLayout().Blocks[a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID]
	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)

	a.chatCtrl().SwitchChatBlockToDraft(blk, projA.ID)
	pv.Draft = "move this draft to beta"
	tt.Frame()

	a.chatCtrl().AgentSelectProjectForPane(blk.ID, projB.ID)
	tt.Frame()
	if pv.Draft != "move this draft to beta" {
		t.Fatalf("expected draft carried to projB, got %q", pv.Draft)
	}

	// Switching back to projA draft should now be empty (not duplicated).
	a.chatCtrl().SwitchChatBlockToDraft(blk, projA.ID)
	tt.Frame()
	if pv.Draft != "" {
		t.Fatalf("expected projA draft cleared after move to projB, got %q", pv.Draft)
	}

	// Switching to projB draft restores the moved draft.
	a.chatCtrl().SwitchChatBlockToDraft(blk, projB.ID)
	tt.Frame()
	if pv.Draft != "move this draft to beta" {
		t.Fatalf("expected moved draft under projB, got %q", pv.Draft)
	}
}

func TestComposerDraftsFlushBeforeQuitAndCreationSnapshot(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	prefsPath := filepath.Join(t.TempDir(), "Kong", "preferences.json")
	a := newComposerDraftPersistTestApp(t, h.svc, prefsPath)
	a.winLifecycle.runtimeReady = true                                   // Simulate active desktop runtime using debounced timer.
	a.subsystems.botNotices.idleTime = func() time.Duration { return 0 } // no window loop to ask
	a.chatCtrl().State.ComposerDrafts.NowFn = func() time.Time { return time.Unix(1700000000, 0) }

	proj, _, err := h.svc.AddProject("SnapRepo", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	s1, snap, err := h.svc.CreateSession(proj.ID, "S1", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	blk := a.wsCtrl().EnsureLayout().Blocks[a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID]
	a.chatCtrl().SwitchBlockSession(blk, s1.ID)
	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
	pv.Draft = "unsent before quit"
	pv.SelectedSkills = []agentproto.SkillInput{{Name: "plan", Path: "/tmp/plan"}}

	// Flush synchronously as quit / creation snapshot does, before debounce timer fires.
	snapPath := filepath.Join(t.TempDir(), "ui-snapshot.json")
	if err := a.saveCreationUISnapshot(snapPath); err != nil {
		t.Fatal(err)
	}

	// Restoring creation snapshot in a fresh app recovers both draft text and skills.
	b := newComposerDraftPersistTestApp(t, h.svc, prefsPath)
	b.restoreCreationUISnapshot(snapPath)
	blkB := b.wsCtrl().EnsureLayout().Blocks[blk.ID]
	pvB := b.chatCtrl().State.EnsurePaneView(blkB.ID)
	if pvB.Draft != "unsent before quit" {
		t.Fatalf("expected creation snapshot draft restored, got %q", pvB.Draft)
	}
	if len(pvB.SelectedSkills) != 1 || pvB.SelectedSkills[0].Name != "plan" {
		t.Fatalf("expected skills restored via composer_drafts alongside creation snapshot, got %+v", pvB.SelectedSkills)
	}
}

func TestComposerDraftsSyncToServerAndWriteZeroDiskFiles(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(dir, "preferences.json"))
	a := newApp()
	gw := newFakeGateway("host:draft-node")
	var savedKey string
	gw.Handle("draft.put", func(_ context.Context, _ string, params json.RawMessage) (any, error) {
		var req struct {
			Draft agentproto.ComposerDraft `json:"draft"`
		}
		_ = json.Unmarshal(params, &req)
		savedKey = req.Draft.Key
		return req.Draft, nil
	})
	a.setTestGateway(gw)
	a.chatCtrl().SetPersistedComposerDraft("sess:s1", agentchat.PersistedDraft{
		Key:       "sess:s1",
		SessionID: "s1",
		Draft:     "synced via server RPC",
	}, true)
	a.chatCtrl().FlushComposerDraftsNow()
	if savedKey != "sess:s1" {
		t.Fatalf("expected draft.put RPC for sess:s1, got %q", savedKey)
	}
	if _, err := os.Stat(filepath.Join(dir, "composer_drafts.json")); !os.IsNotExist(err) {
		t.Fatalf("stateless client must not write composer_drafts.json on disk")
	}
}

func TestCrossNodeComposerDraftsBidirectionalKeyQualificationAndLiveSync(t *testing.T) {
	a := newApp()
	gw := newFakeGateway("host:local-mac")
	var sentPutNode, sentPutKey, sentDelNode, sentDelKey string
	gw.Handle("draft.put", func(_ context.Context, nodeID string, params json.RawMessage) (any, error) {
		var req struct {
			Draft agentproto.ComposerDraft `json:"draft"`
		}
		_ = json.Unmarshal(params, &req)
		sentPutNode = nodeID
		sentPutKey = req.Draft.Key
		return req.Draft, nil
	})
	gw.Handle("draft.delete", func(_ context.Context, nodeID string, params json.RawMessage) (any, error) {
		var req struct {
			Key string `json:"key"`
		}
		_ = json.Unmarshal(params, &req)
		sentDelNode = nodeID
		sentDelKey = req.Key
		return map[string]any{"deleted": true}, nil
	})
	a.setTestGateway(gw)
	a.gwMgr().RecordServerAgentIndex("host:peer-b", agentproto.IndexSnapshot{
		Revision: 1,
		Sessions: []agentproto.Session{{ID: "sess-remote-1", ProjectID: "proj-remote", Status: "idle"}},
	})

	remoteSID := qualifyServerEntityID("host:peer-b", "sess-remote-1")
	qualifiedKey := agentchat.SessionDraftKey(remoteSID)

	// 1. Outbound: remote qualified draft key strips peer prefix before calling draft.put / draft.delete on host:peer-b.
	a.chatCtrl().SetPersistedComposerDraft(qualifiedKey, agentchat.PersistedDraft{
		Key:       qualifiedKey,
		SessionID: remoteSID,
		Draft:     "outbound remote draft",
	}, true)
	a.chatCtrl().FlushComposerDraftsNow()
	if sentPutNode != "host:peer-b" || sentPutKey != "sess:sess-remote-1" {
		t.Fatalf("expected outbound draft.put to host:peer-b with unqualified key sess:sess-remote-1, got node=%q key=%q", sentPutNode, sentPutKey)
	}
	a.chatCtrl().SetPersistedComposerDraft(qualifiedKey, agentchat.PersistedDraft{}, false)
	a.chatCtrl().FlushComposerDraftsNow()
	if sentDelNode != "host:peer-b" || sentDelKey != "sess:sess-remote-1" {
		t.Fatalf("expected outbound draft.delete to host:peer-b with unqualified key sess:sess-remote-1, got node=%q key=%q", sentDelNode, sentDelKey)
	}

	// 2. Inbound: draft_changed from host:peer-b qualifies key and live-updates an open unmodified pane.
	win := a.wsCtrl().EnsureLayout().ActiveWindow()
	blk := a.wsCtrl().EnsureLayout().Blocks[win.FocusedBlockID]
	blk.Kind = blockKindAgentChat
	blk.SessionID = remoteSID
	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
	pv.Citations.LastSyncedDraft = chat.CaptureComposerDraftSnapshot(qualifiedKey, pv)

	rawPut, _ := json.Marshal(agentproto.DraftEvent{
		Action: "put",
		Key:    "sess:sess-remote-1",
		Draft: &agentproto.ComposerDraft{
			Key:       "sess:sess-remote-1",
			SessionID: "sess-remote-1",
			Draft:     "typed on peer-b",
		},
	})
	a.chatCtrl().HandleServerDraftChangedEvent("host:peer-b", rawPut)
	if pv.Draft != "typed on peer-b" {
		t.Fatalf("expected live draft_changed from host:peer-b to update open pane, got %q", pv.Draft)
	}

	// 3. Delete event from host:peer-b clears the open unmodified pane.
	rawDel, _ := json.Marshal(agentproto.DraftEvent{
		Action: "delete",
		Key:    "sess:sess-remote-1",
	})
	a.chatCtrl().HandleServerDraftChangedEvent("host:peer-b", rawDel)
	if pv.Draft != "" {
		t.Fatalf("expected live draft delete from host:peer-b to clear open pane, got %q", pv.Draft)
	}
}

func TestServerDraftChangedSelfEchoPreservesCitationCommentEditor(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("kong-repo", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Citation Echo", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tt.Frame()

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Status: "completed", Text: "Explain this."},
		{ID: "a1", TurnID: "t1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed",
			Text: "Alpha beta gamma delta epsilon zeta eta theta."},
	}
	sv.ContentSeq++
	tt.Frame()

	var bounds ui.Rect
	found := false
	for _, info := range tt.AccessAll() {
		if info.Name != "" && len(info.Name) >= 16 && info.Name[:16] == "Alpha beta gamma" {
			bounds, found = info.Bounds, true
			break
		}
	}
	if !found {
		t.Fatal("assistant text not found in access tree")
	}
	tt.Press(ui.Point{X: bounds.X + 40, Y: bounds.Y + bounds.H/2}, 0)
	tt.MoveTo(ui.Point{X: bounds.X + bounds.W*0.55, Y: bounds.Y + bounds.H/2})
	tt.Release(ui.Point{X: bounds.X + bounds.W*0.55, Y: bounds.Y + bounds.H/2})
	tt.Frame()

	click(t, tt, a.tx().AgentCiteSelection())
	tt.Frame()
	tt.Frame()

	blockID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	pv := a.chatCtrl().State.Panes[blockID]
	if pv == nil || pv.Citations.CitationComment == nil {
		t.Fatal("expected citation comment editor to open after clicking Cite")
	}
	if !tt.Focused(a.tx().AgentCitationComment()) {
		t.Fatal("expected citation comment input to hold focus")
	}

	// Simulate the server broadcasting draft_changed back after the 250ms draft.put flush.
	key := agentchat.SessionDraftKey(sess.ID)
	echoDraft := pv.Draft
	rawEcho, _ := json.Marshal(agentproto.DraftEvent{
		Action: "put",
		Key:    key,
		Draft: &agentproto.ComposerDraft{
			Key:       key,
			SessionID: sess.ID,
			Draft:     echoDraft,
		},
	})
	a.chatCtrl().HandleServerDraftChangedEvent(localServerID, rawEcho)
	tt.Frame()

	if pv.Citations.CitationComment == nil {
		t.Fatal("self-echo draft_changed unexpectedly closed the citation comment popover")
	}
	if !tt.Focused(a.tx().AgentCitationComment()) {
		t.Fatal("self-echo draft_changed unexpectedly stole focus from the citation comment input")
	}

	// Also verify a stale server broadcast arriving while a newer local mutation is queued
	// does not overwrite the newer draft or close active popups.
	pv.Citations.CitationComment.Draft = "keep my note"
	pv.Draft = echoDraft + "more"
	a.chatCtrl().SetPersistedComposerDraft(key, agentchat.PersistedDraft{
		Key:       key,
		SessionID: sess.ID,
		Draft:     pv.Draft,
	}, true)
	pv.Citations.LastSyncedDraft = chat.CaptureComposerDraftSnapshot(key, pv)
	a.chatCtrl().HandleServerDraftChangedEvent(localServerID, rawEcho)
	tt.Frame()

	if pv.Draft != echoDraft+"more" {
		t.Fatalf("stale draft_changed clobbered pending local draft: got %q", pv.Draft)
	}
	if pv.Citations.CitationComment == nil || pv.Citations.CitationComment.Draft != "keep my note" {
		t.Fatalf("stale draft_changed clobbered citation comment state: %#v", pv.Citations.CitationComment)
	}
}

func TestRemoteComposerDraftInFlightAndStaleBroadcastNeverRevertsCaret(t *testing.T) {
	a := newApp()
	a.winLifecycle.runtimeReady = true
	a.subsystems.botNotices.idleTime = func() time.Duration { return 0 } // no window loop to ask
	nowMs := int64(1_700_000_000_000)
	a.chatCtrl().State.ComposerDrafts.NowFn = func() time.Time { return time.UnixMilli(nowMs) }

	gw := newFakeGateway("host:local-mac")
	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	secondDone := make(chan struct{})
	var mu sync.Mutex
	var calls []agentproto.ComposerDraft
	inFlight := 0
	maxConcurrent := 0

	gw.Handle("draft.put", func(_ context.Context, nodeID string, params json.RawMessage) (any, error) {
		var req struct {
			Draft agentproto.ComposerDraft `json:"draft"`
		}
		_ = json.Unmarshal(params, &req)
		mu.Lock()
		inFlight++
		if inFlight > maxConcurrent {
			maxConcurrent = inFlight
		}
		callNum := len(calls) + 1
		calls = append(calls, req.Draft)
		mu.Unlock()
		if callNum == 1 {
			close(firstStarted)
			<-releaseFirst
		}
		mu.Lock()
		inFlight--
		mu.Unlock()
		if callNum == 2 {
			close(secondDone)
		}
		return req.Draft, nil
	})
	a.setTestGateway(gw)
	a.gwMgr().RecordServerAgentIndex("host:peer-b", agentproto.IndexSnapshot{
		Revision: 1,
		Sessions: []agentproto.Session{{ID: "sess-remote-race", ProjectID: "proj-remote", Status: "idle"}},
	})

	remoteSID := qualifyServerEntityID("host:peer-b", "sess-remote-race")
	qKey := agentchat.SessionDraftKey(remoteSID)
	win := a.wsCtrl().EnsureLayout().ActiveWindow()
	blk := a.wsCtrl().EnsureLayout().Blocks[win.FocusedBlockID]
	blk.Kind = blockKindAgentChat
	blk.SessionID = remoteSID
	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)

	// 1. User types "hello", syncs, and the first async draft.put starts in-flight.
	pv.Draft = "hello"
	a.chatCtrl().SyncComposerDraftForPane(blk, pv)
	a.chatCtrl().FlushComposerDraftsAsync()
	select {
	case <-firstStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for first draft.put RPC to start")
	}

	// 2. While first draft.put is still in-flight, user keeps typing "hello world"
	// and another flush is requested.
	pv.Draft = "hello world"
	a.chatCtrl().SyncComposerDraftForPane(blk, pv)
	a.chatCtrl().FlushComposerDraftsAsync()

	// 3. Stale draft_changed for "hello" arrives while RPC #1 is in-flight.
	mu.Lock()
	firstDraft := calls[0]
	mu.Unlock()
	staleRaw, _ := json.Marshal(agentproto.DraftEvent{
		Action: "put",
		Key:    "sess:sess-remote-race",
		Draft:  &firstDraft,
	})
	a.chatCtrl().HandleServerDraftChangedEvent("host:peer-b", staleRaw)
	if pv.Draft != "hello world" {
		t.Fatalf("in-flight stale draft_changed reverted draft to %q", pv.Draft)
	}

	// 4. Release RPC #1 and wait for serialized RPC #2 to complete.
	close(releaseFirst)
	select {
	case <-secondDone:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for second serialized draft.put RPC")
	}

	mu.Lock()
	gotMaxConc := maxConcurrent
	gotCalls := append([]agentproto.ComposerDraft(nil), calls...)
	mu.Unlock()
	if gotMaxConc != 1 {
		t.Fatalf("expected strictly serialized draft.put RPCs, got max concurrency %d", gotMaxConc)
	}
	if len(gotCalls) != 2 || gotCalls[0].Draft != "hello" || gotCalls[1].Draft != "hello world" {
		t.Fatalf("unexpected draft.put call order: %+v", gotCalls)
	}
	if gotCalls[1].UpdatedAtMs <= gotCalls[0].UpdatedAtMs {
		t.Fatalf("expected strictly increasing UpdatedAtMs: first=%d second=%d", gotCalls[0].UpdatedAtMs, gotCalls[1].UpdatedAtMs)
	}

	// 5. Even after both RPCs finish, a delayed stale draft_changed or snapshot
	// carrying the older UpdatedAtMs must not revert pv.draft or st.Entries.
	a.chatCtrl().HandleServerDraftChangedEvent("host:peer-b", staleRaw)
	if pv.Draft != "hello world" {
		t.Fatalf("delayed stale draft_changed reverted draft to %q", pv.Draft)
	}
	a.gwMgr().ApplyServerDraftsSnapshot("host:peer-b", map[string]agentproto.ComposerDraft{
		"sess:sess-remote-race": firstDraft,
	})
	stored, ok := a.chatCtrl().GetPersistedComposerDraft(qKey)
	if !ok || stored.Draft != "hello world" {
		t.Fatalf("stale snapshot overwrote persisted draft: ok=%v draft=%q", ok, stored.Draft)
	}
}
