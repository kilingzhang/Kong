package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
)

func newComposerDraftPersistTestApp(t *testing.T, svc *agentsvc.Service, prefsPath string) *app {
	t.Helper()
	if prefsPath != "" {
		t.Setenv("KONG_PREFERENCES_PATH", prefsPath)
	}
	a := newApp()
	a.motion = int(motionOff)
	a.prefs.Interface.Language = "en"
	a.setTestAgentService(svc)
	a.agent.daemonLoaded = true
	a.agent.daemon = agentsvc.DaemonStatus{
		Running:   true,
		CodexPath: "/usr/local/bin/codex",
		Models: []agentsvc.ModelOption{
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
	a.applyAgentIndex(snap)

	noteFile := filepath.Join(h.repoDir, "note.txt")
	if err := os.WriteFile(noteFile, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	draftFile := filepath.Join(h.repoDir, "draft.txt")
	if err := os.WriteFile(draftFile, []byte("draft"), 0o600); err != nil {
		t.Fatal(err)
	}

	tt := newTester(t, a)
	tt.SetSize(1100, 760)
	win := a.ensureLayout().activeWindow()
	blk := a.ensureLayout().Blocks[win.FocusedBlockID]

	// 1. Enter unsent draft via real UI typing + attachment, skill, mention, and request answers in s1.
	pendingReq := agentsvc.PendingRequest{
		ID:   "req-1",
		Kind: agentsvc.PendingRequestUserInput,
		Questions: []agentsvc.PendingQuestion{{
			ID:       "q1",
			Header:   "Confirm",
			Question: "Allow action?",
			Options:  []agentsvc.PendingQuestionOption{{Label: "Allow", Description: "Proceed"}},
		}},
	}
	sv1 := a.agent.ensureSessionView(s1.ID)
	sv1.hydrated = true
	sv1.pendingRequests = []agentsvc.PendingRequest{pendingReq}
	a.switchBlockSession(blk, s1.ID)
	tt.Frame()
	pv := a.agent.ensurePaneView(blk.ID)
	rIn, ok := tt.Find(a.msg().AgentComposerPlaceholder())
	if !ok {
		t.Fatalf("missing composer input in s1")
	}
	tt.ClickAt(rIn.X+20, rIn.Y+rIn.H/2)
	tt.Type("unsent draft in s1")
	pv.attachments = []string{noteFile}
	pv.selectedSkills = []agentsvc.SkillInput{{Name: "review", Path: "/tmp/review"}}
	pv.mentions = []agentsvc.MentionInput{{Name: "note.txt", Path: noteFile}}
	pv.reqActiveID = "req-1"
	pv.reqDraftAnswers = map[string][]string{"q1": {"Allow"}}
	tt.Frame()
	if pv.draft != "unsent draft in s1" {
		t.Fatalf("expected typed s1 draft, got %q", pv.draft)
	}

	// 2. Switch to s2 -> s1 draft is isolated and s2 gets its own draft.
	a.switchBlockSession(blk, s2.ID)
	tt.Frame()
	if pv.draft != "" || len(pv.attachments) != 0 {
		t.Fatalf("expected clean composer in s2, got draft=%q atts=%v", pv.draft, pv.attachments)
	}
	pv.draft = "unsent draft in s2"
	tt.Frame()

	// 3. Switch back to s1 -> s1's unsent draft and metadata return.
	a.switchBlockSession(blk, s1.ID)
	tt.Frame()
	if pv.draft != "unsent draft in s1" {
		t.Fatalf("expected restored s1 draft, got %q", pv.draft)
	}
	if len(pv.attachments) != 1 || pv.attachments[0] != noteFile {
		t.Fatalf("expected restored s1 attachment, got %v", pv.attachments)
	}
	if len(pv.selectedSkills) != 1 || pv.selectedSkills[0].Name != "review" {
		t.Fatalf("expected restored s1 skill, got %+v", pv.selectedSkills)
	}
	if len(pv.mentions) != 1 || pv.mentions[0].Name != "note.txt" {
		t.Fatalf("expected restored s1 mention, got %+v", pv.mentions)
	}
	if !slices.Equal(pv.reqDraftAnswers["q1"], []string{"Allow"}) {
		t.Fatalf("expected restored s1 reqDraftAnswers, got %+v", pv.reqDraftAnswers)
	}

	// 4. Switch to unbound New Session draft, type text, switch away, then return via New chat.
	a.switchChatBlockToDraft(blk, proj.ID)
	tt.Frame()
	if pv.draft != "" || len(pv.attachments) != 0 {
		t.Fatalf("expected clean unbound draft initially, got draft=%q atts=%v", pv.draft, pv.attachments)
	}
	pv.draft = "unsent new session draft"
	pv.attachments = []string{draftFile}
	pv.sandboxOverride = agentsvc.RuntimeModeReadOnly
	tt.Frame()

	// Switch to s2, then back to New Session via agentCreateSession.
	a.switchBlockSession(blk, s2.ID)
	tt.Frame()
	if pv.draft != "unsent draft in s2" {
		t.Fatalf("expected s2 draft preserved across draft visit, got %q", pv.draft)
	}
	a.agentCreateSession(proj.ID, "")
	tt.Frame()
	if pv.draft != "unsent new session draft" {
		t.Fatalf("expected unbound draft restored on return, got %q", pv.draft)
	}
	if len(pv.attachments) != 1 || pv.attachments[0] != draftFile {
		t.Fatalf("expected unbound draft attachment restored, got %v", pv.attachments)
	}
	if pv.sandboxOverride != agentsvc.RuntimeModeReadOnly {
		t.Fatalf("expected unbound draft sandbox override restored, got %q", pv.sandboxOverride)
	}

	// 5. Simulate an unexpected crash/restart: construct a fresh app reading the same StateDir.
	b := newComposerDraftPersistTestApp(t, h.svc, prefsPath)
	ttB := newTester(t, b)
	ttB.SetSize(1100, 760)
	ttB.Frame()

	winB := b.ensureLayout().activeWindow()
	blkB := b.ensureLayout().Blocks[winB.FocusedBlockID]
	pvB := b.agent.ensurePaneView(blkB.ID)
	if pvB.draft != "unsent new session draft" {
		t.Fatalf("expected unbound draft restored after restart, got %q", pvB.draft)
	}
	if len(pvB.attachments) != 1 || pvB.attachments[0] != draftFile {
		t.Fatalf("expected unbound draft attachment restored after restart, got %v", pvB.attachments)
	}
	if pvB.sandboxOverride != agentsvc.RuntimeModeReadOnly {
		t.Fatalf("expected unbound draft sandbox override restored after restart, got %q", pvB.sandboxOverride)
	}

	// Switching to s1 and s2 in the restarted app restores their persisted drafts too.
	svB1 := b.agent.ensureSessionView(s1.ID)
	svB1.hydrated = true
	svB1.pendingRequests = []agentsvc.PendingRequest{pendingReq}
	b.switchBlockSession(blkB, s1.ID)
	ttB.Frame()
	if pvB.draft != "unsent draft in s1" || len(pvB.attachments) != 1 || pvB.attachments[0] != noteFile {
		t.Fatalf("expected s1 draft+attachment after restart, got draft=%q atts=%v", pvB.draft, pvB.attachments)
	}
	if !slices.Equal(pvB.reqDraftAnswers["q1"], []string{"Allow"}) {
		t.Fatalf("expected s1 reqDraftAnswers after restart, got %+v", pvB.reqDraftAnswers)
	}
	if _, ok := ttB.AccessByRole(ui.RoleTextField, a.msg().AgentComposerPlaceholder()); !ok {
		t.Fatalf("expected composer text field in restarted app")
	}

	b.switchBlockSession(blkB, s2.ID)
	ttB.Frame()
	if pvB.draft != "unsent draft in s2" {
		t.Fatalf("expected s2 draft after restart, got %q", pvB.draft)
	}
}

func TestComposerDraftsClearedOnSubmitSlashClearDeleteAndArchive(t *testing.T) {
	var h *agentTestHarness
	h = newAgentTestHarness(t, func(_ *testMockTransport, req protocol.Request) (protocol.Response, error) {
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
			return protocol.Response{ID: req.ID, Result: b}, nil
		case "turn/start":
			b, _ := json.Marshal(map[string]any{
				"turn": map[string]any{"id": "turn-clear-1", "status": "inProgress", "items": []any{}},
			})
			return protocol.Response{ID: req.ID, Result: b}, nil
		}
		return protocol.Response{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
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
	a.applyAgentIndex(snap)

	tt := newTester(t, a)
	tt.SetSize(1100, 760)
	blk := a.ensureLayout().Blocks[a.ensureLayout().activeWindow().FocusedBlockID]
	pv := a.agent.ensurePaneView(blk.ID)

	// Persist drafts on s1, s2, and unbound draft.
	a.switchBlockSession(blk, s1.ID)
	pv.draft = "submit me"
	tt.Frame()

	a.switchBlockSession(blk, s2.ID)
	pv.draft = "delete me"
	tt.Frame()

	a.switchChatBlockToDraft(blk, proj.ID)
	pv.draft = "clear me"
	tt.Frame()

	// Clear unbound draft via /clear helper path.
	pv.clearDraftAll()
	a.clearPersistedComposerDraftForPane(blk, pv)
	tt.Frame()

	// Submit s1 draft -> clears persisted s1 draft.
	a.switchBlockSession(blk, s1.ID)
	tt.Frame()
	text := pv.draft
	pv.draft = ""
	a.agentSubmitOrSteer(blk.ID, text)
	tt.Frame()

	// Delete s2 -> removes s2 persisted draft.
	a.agentDeleteSession(s2.ID)
	tt.Frame()

	// Restart app: none of those three drafts should come back.
	b := newComposerDraftPersistTestApp(t, h.svc, prefsPath)
	ttB := newTester(t, b)
	ttB.Frame()
	blkB := b.ensureLayout().Blocks[b.ensureLayout().activeWindow().FocusedBlockID]
	pvB := b.agent.ensurePaneView(blkB.ID)
	if pvB.draft != "" {
		t.Fatalf("expected cleared unbound draft to stay empty after restart, got %q", pvB.draft)
	}
	b.switchBlockSession(blkB, s1.ID)
	ttB.Frame()
	if pvB.draft != "" {
		t.Fatalf("expected submitted s1 draft to stay empty after restart, got %q", pvB.draft)
	}
	if _, ok := b.agent.composerDrafts.entries[agentSessionDraftKey(s2.ID)]; ok {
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
	a.applyAgentIndex(snap)

	tt := newTester(t, a)
	tt.SetSize(1100, 760)
	blk := a.ensureLayout().Blocks[a.ensureLayout().activeWindow().FocusedBlockID]
	pv := a.agent.ensurePaneView(blk.ID)

	// User starts on s2 with an active draft in s2.
	a.switchBlockSession(blk, s2.ID)
	pv.draft = "active s2 draft"
	tt.Frame()

	// A failed turn from s1 completes asynchronously while blk is now on s2.
	a.restoreAgentTurnDraftOnError(s1.ID, blk.ID, "failed s1 prompt", nil, nil, nil, nil)
	tt.Frame()

	if pv.draft != "active s2 draft" {
		t.Fatalf("expected s2 pane draft untouched by s1 error, got %q", pv.draft)
	}
	a.switchBlockSession(blk, s1.ID)
	tt.Frame()
	if pv.draft != "failed s1 prompt" {
		t.Fatalf("expected failed s1 prompt restored to s1, got %q", pv.draft)
	}

	// Verify it persisted on disk for s1 across restart.
	b := newComposerDraftPersistTestApp(t, h.svc, prefsPath)
	ttB := newTester(t, b)
	blkB := b.ensureLayout().Blocks[b.ensureLayout().activeWindow().FocusedBlockID]
	b.switchBlockSession(blkB, s1.ID)
	ttB.Frame()
	if got := b.agent.ensurePaneView(blkB.ID).draft; got != "failed s1 prompt" {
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
	a.applyAgentIndex(snap)

	tt := newTester(t, a)
	tt.SetSize(1100, 760)
	blk := a.ensureLayout().Blocks[a.ensureLayout().activeWindow().FocusedBlockID]
	pv := a.agent.ensurePaneView(blk.ID)

	a.switchChatBlockToDraft(blk, projA.ID)
	pv.draft = "move this draft to beta"
	tt.Frame()

	a.agentSelectProjectForPane(blk.ID, projB.ID)
	tt.Frame()
	if pv.draft != "move this draft to beta" {
		t.Fatalf("expected draft carried to projB, got %q", pv.draft)
	}

	// Switching back to projA draft should now be empty (not duplicated).
	a.switchChatBlockToDraft(blk, projA.ID)
	tt.Frame()
	if pv.draft != "" {
		t.Fatalf("expected projA draft cleared after move to projB, got %q", pv.draft)
	}

	// Switching to projB draft restores the moved draft.
	a.switchChatBlockToDraft(blk, projB.ID)
	tt.Frame()
	if pv.draft != "move this draft to beta" {
		t.Fatalf("expected moved draft under projB, got %q", pv.draft)
	}
}

func TestComposerDraftsFlushBeforeQuitAndCreationSnapshot(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	prefsPath := filepath.Join(t.TempDir(), "Kong", "preferences.json")
	a := newComposerDraftPersistTestApp(t, h.svc, prefsPath)
	a.runtimeReady = true // Simulate active desktop runtime using debounced timer.
	a.agent.composerDrafts.nowFn = func() time.Time { return time.Unix(1700000000, 0) }

	proj, _, err := h.svc.AddProject("SnapRepo", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	s1, snap, err := h.svc.CreateSession(proj.ID, "S1", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.applyAgentIndex(snap)

	blk := a.ensureLayout().Blocks[a.ensureLayout().activeWindow().FocusedBlockID]
	a.switchBlockSession(blk, s1.ID)
	pv := a.agent.ensurePaneView(blk.ID)
	pv.draft = "unsent before quit"
	pv.selectedSkills = []agentsvc.SkillInput{{Name: "plan", Path: "/tmp/plan"}}

	// Flush synchronously as quit / creation snapshot does, before debounce timer fires.
	snapPath := filepath.Join(t.TempDir(), "ui-snapshot.json")
	if err := a.saveCreationUISnapshot(snapPath); err != nil {
		t.Fatal(err)
	}

	// Restoring creation snapshot in a fresh app recovers both draft text and skills.
	b := newComposerDraftPersistTestApp(t, h.svc, prefsPath)
	b.restoreCreationUISnapshot(snapPath)
	blkB := b.ensureLayout().Blocks[blk.ID]
	pvB := b.agent.ensurePaneView(blkB.ID)
	if pvB.draft != "unsent before quit" {
		t.Fatalf("expected creation snapshot draft restored, got %q", pvB.draft)
	}
	if len(pvB.selectedSkills) != 1 || pvB.selectedSkills[0].Name != "plan" {
		t.Fatalf("expected skills restored via composer_drafts alongside creation snapshot, got %+v", pvB.selectedSkills)
	}
}

func TestComposerDraftsRespectTestIsolationGuard(t *testing.T) {
	a := newApp()
	if got := a.agentComposerDraftsPath(); got != "" {
		t.Fatalf("expected empty drafts path in unisolated .test process, got %q", got)
	}
}
