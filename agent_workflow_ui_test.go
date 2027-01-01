package main

import (
	"image/png"
	"kong/internal/agentproto"
	chat "kong/internal/ui/chat"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/testpreview"
	"kong/internal/ui/kit"
)

func saveWorkflowSnapshotPNG(t *testing.T, tt *testpreview.Tester, name string) {
	t.Helper()
	dir := os.Getenv("KONG_RENDER_DIR")
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, tt.Image()); err != nil {
		f.Close()
		t.Fatal(err)
	}
	f.Close()
}

func TestAgentWorkflowTimelineRowOpenableVsStaticAndStop(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Scheme = 1
	a.motion = int(kit.MotionOff)
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("WfTimeline", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	parent, snap, err := h.svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "Root Session",
		Engine:    agentproto.EngineClaude,
		Model:     "claude-sonnet-4-6",
	})
	if err != nil {
		t.Fatal(err)
	}

	phaseZero := 0
	wf := &agentproto.SubagentWorkflowMeta{
		Name:   "Release Check",
		Phases: []agentproto.SubagentWorkflowPhase{{Index: 0, Title: "Audit"}},
		Agents: []agentproto.SubagentWorkflowAgent{
			{Index: 0, Label: "A1", State: "completed", PhaseIndex: &phaseZero},
			{Index: 1, Label: "A2", State: "completed", PhaseIndex: &phaseZero},
			{Index: 2, Label: "A3", State: "running", PhaseIndex: &phaseZero},
		},
	}
	coordSess, snap, _, err := h.svc.UpsertSubagentSession(agentproto.UpsertSubagentSessionOptions{
		ParentSessionID: parent.ID,
		SubagentID:      "claude:wf-row-1",
		TaskType:        "local_workflow",
		Title:           "Workflow · Release Check",
		Origin:          agentproto.SubagentOriginProviderNative,
		Status:          agentproto.SubagentStatusRunning,
		Workflow:        wf,
	})
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	sv := a.chatCtrl().State.EnsureSessionView(parent.ID)
	sv.Hydration.Hydrated = true
	sv.Status = "running"
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Status: "completed", Text: "Run workflow check"},
		{
			ID: "subagent:wf-row-1", TurnID: "t1", Kind: "subagent", Status: agentproto.SubagentStatusRunning,
			Subagents: []agentproto.SubagentStateMeta{{
				SessionID:  coordSess.ID,
				SubagentID: "claude:wf-row-1",
				TaskType:   "local_workflow",
				Title:      "Workflow · Release Check",
				Status:     agentproto.SubagentStatusRunning,
				Workflow:   wf,
			}},
		},
		{ID: "a1", TurnID: "t1", Kind: "assistant", Completed: true, Status: "completed", Text: "Launched workflow."},
		{ID: "u2", TurnID: "t2", Kind: "user", Completed: true, Status: "completed", Text: "Inspect legacy detached agent"},
		{
			ID: "subagent:orphan-1", TurnID: "t2", Kind: "subagent", Status: agentproto.SubagentStatusRunning,
			Subagents: []agentproto.SubagentStateMeta{{
				SubagentID: "claude:orphan-1",
				Title:      "Legacy Detached Agent",
				Status:     agentproto.SubagentStatusRunning,
			}},
		},
	}
	for _, it := range sv.Items {
		sv.IndexRenderItem(it)
	}

	tt := testpreview.NewTester(t, a.inWindow(), 1280, 760)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true, TextScale: 1})
	a.chatCtrl().BindActivePaneToSession(parent.ID)
	tt.Frame()
	tt.Frame()

	tx := a.tx()
	if !tt.HasText("Workflow · Release Check") {
		t.Fatalf("expected workflow title on parent timeline, texts=%v", tt.Texts())
	}
	if !tt.HasText(tx.AgentWorkflowProgressCount(2, 3)) {
		t.Fatalf("expected compact 2/3 workflow progress summary, texts=%v", tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, "Workflow · Release Check · Running"); !ok {
		t.Fatalf("expected clickable button for openable workflow row, access=%v", tt.AccessAll())
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, "Legacy Detached Agent · Running"); ok {
		t.Fatal("non-openable legacy subagent without child session must NOT render as clickable button")
	}
	stopCount := 0
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && info.Name == tx.AgentStopTaskAction() {
			stopCount++
		}
	}
	if stopCount != 2 {
		t.Fatalf("expected Stop buttons for both active workflow and legacy Claude row, got %d", stopCount)
	}
}

func TestAgentWorkflowCoordinatorOpeningBlockAndNestedNavigation(t *testing.T) {
	for _, scheme := range []struct {
		name   string
		scheme int
	}{
		{"light", 1},
		{"dark", 2},
	} {
		t.Run(scheme.name, func(t *testing.T) {
			h := newAgentTestHarness(t, nil)
			a := newApp()
			a.prefs.Interface.Language = "en"
			a.prefs.Interface.Scheme = scheme.scheme
			a.motion = int(kit.MotionOff)
			a.prefs.Interface.Motion = int(kit.MotionOff)
			a.setTestAgentService(h.svc)

			proj, _, err := h.svc.AddProject("WfCoordinator", h.repoDir)
			if err != nil {
				t.Fatal(err)
			}
			root, _, err := h.svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
				ProjectID: proj.ID, Title: "Main Session", Engine: agentproto.EngineClaude, Model: "claude-sonnet-4-6",
			})
			if err != nil {
				t.Fatal(err)
			}

			now := time.Now().UnixMilli()
			phaseZero, phaseOne := 0, 1
			wfInit := &agentproto.SubagentWorkflowMeta{
				Name:   "PR Verification",
				Phases: []agentproto.SubagentWorkflowPhase{{Index: 0, Title: "Inspect"}, {Index: 1, Title: "Report"}},
				Agents: []agentproto.SubagentWorkflowAgent{
					{Index: 0, Label: "CodeScanner", State: "completed", PhaseIndex: &phaseZero, ToolCalls: 6, TotalTokens: 2400, DurationMs: 4200, Model: "claude-haiku-4-5"},
					{Index: 1, Label: "TestRunner", State: "running", PhaseIndex: &phaseOne, Model: "claude-sonnet-4-6"},
					{Index: 2, Label: "SummaryDraft", State: "queued"},
				},
				TotalTokens: 3200,
				ToolCalls:   6,
				DurationMs:  5100,
			}
			coord, _, _, err := h.svc.UpsertSubagentSession(agentproto.UpsertSubagentSessionOptions{
				ParentSessionID: root.ID,
				SubagentID:      "claude:wf-coord-1",
				TaskType:        "local_workflow",
				Title:           "Workflow · PR Verification",
				Origin:          agentproto.SubagentOriginProviderNative,
				Status:          agentproto.SubagentStatusRunning,
				Model:           "claude-sonnet-4-6",
				Workflow:        wfInit,
				StartedAtMs:     now - 5100,
			})
			if err != nil {
				t.Fatal(err)
			}
			member1, _, _, err := h.svc.UpsertSubagentSession(agentproto.UpsertSubagentSessionOptions{
				ParentSessionID: coord.ID,
				SubagentID:      "claude-wf-member:" + coord.ID + ":0",
				TaskType:        "workflow_member",
				Title:           "CodeScanner",
				Origin:          agentproto.SubagentOriginProviderNative,
				Status:          agentproto.SubagentStatusCompleted,
				Model:           "claude-haiku-4-5",
				StartedAtMs:     now - 5000,
				CompletedAtMs:   now - 800,
			})
			if err != nil {
				t.Fatal(err)
			}
			wfInit.Agents[0].ChildSessionID = member1.ID
			_, snap, _, err := h.svc.UpsertSubagentSession(agentproto.UpsertSubagentSessionOptions{
				ParentSessionID: root.ID,
				SubagentID:      "claude:wf-coord-1",
				TaskType:        "local_workflow",
				Title:           "Workflow · PR Verification",
				Origin:          agentproto.SubagentOriginProviderNative,
				Status:          agentproto.SubagentStatusRunning,
				Workflow:        wfInit,
			})
			if err != nil {
				t.Fatal(err)
			}
			a.chatCtrl().ApplyAgentIndex(snap)

			coordView := a.chatCtrl().State.EnsureSessionView(coord.ID)
			coordView.Hydration.Hydrated = true
			coordView.Status = "running"
			coordView.Items = []*chat.AgentRenderItem{{
				ID: "wf-script-1", TurnID: "sub-turn-1", Kind: "user", Source: "workflow_script",
				Status: "completed", Text: "const r = await spawn('CodeScanner');\nreturn r;",
			}}
			coordView.IndexRenderItem(coordView.Items[0])

			memberView := a.chatCtrl().State.EnsureSessionView(member1.ID)
			memberView.Hydration.Hydrated = true
			memberView.Status = "idle"
			memberView.Items = []*chat.AgentRenderItem{
				{ID: "m-u", TurnID: "t-m", Kind: "user", Text: "Scan diff hunks", Status: "completed"},
				{ID: "m-a", TurnID: "t-m", Kind: "assistant", Text: "Found zero blockers.", Status: "completed"},
			}

			tt := testpreview.NewTester(t, a.inWindow(), 1440, 820)
			tt.SetPreferences(ui.Preferences{ReduceMotion: true, TextScale: 1})
			a.chatCtrl().BindActivePaneToSession(root.ID)
			parentBlockID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
			compID := a.companion().OpenSubagentPane(coord.ID, parentBlockID)
			if compID == "" {
				t.Fatal("failed to open workflow coordinator pane")
			}
			tt.Frame()
			tt.Frame()

			tx := a.tx()
			if !tt.HasText(tx.AgentWorkflowLabel()) || !tt.HasText("Inspect") || !tt.HasText("CodeScanner") || !tt.HasText("TestRunner") {
				t.Fatalf("expected workflow badge, phases, and members in opening block, texts=%v", tt.Texts())
			}
			// Script must start collapsed.
			if tt.HasText("await spawn") {
				t.Fatal("workflow script should start collapsed")
			}
			saveWorkflowSnapshotPNG(t, tt, "workflow-coordinator-"+scheme.name+".png")

			if scheme.name == "light" {
				// Expand and collapse script toggle.
				click(t, tt, tx.AgentWorkflowScriptShow())
				tt.Frame()
				if !tt.HasText("const r = await spawn('CodeScanner');") {
					t.Fatalf("expected expanded workflow script text, texts=%v", tt.Texts())
				}
				click(t, tt, tx.AgentWorkflowScriptHide())
				tt.Frame()

				// Click CodeScanner -> opens level-2 member pane.
				click(t, tt, "CodeScanner · "+tx.AgentWorkflowStatusCompleted())
				tt.Frame()
				compBlk := a.wsCtrl().EnsureLayout().Blocks[compID]
				if compBlk == nil || compBlk.SessionID != member1.ID {
					t.Fatalf("expected companion split to navigate to member %q, got %+v", member1.ID, compBlk)
				}
				if !tt.HasText("Found zero blockers.") {
					t.Fatalf("expected member transcript in level-2 pane, texts=%v", tt.Texts())
				}

				// Parent button on level-2 member navigates back to coordinator pane (not root!).
				if err := tt.Click(tx.AgentSubagentOpenParent()); err != nil {
					t.Fatalf("click Open parent from member pane: %v", err)
				}
				tt.Frame()
				if compBlk.SessionID != coord.ID {
					t.Fatalf("expected Open parent from member to navigate to coordinator %q, got %q", coord.ID, compBlk.SessionID)
				}
			}
		})
	}
}

func TestAgentWorkflowThreadDetailsLineageAndSnapshots(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("ZDOTDIR", t.TempDir())
	repoDir, _ := setupWorkspaceTestGitRepo(t)

	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Scheme = 1
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.motion = int(kit.MotionOff)
	a.prefs.Interface.ThreadDetailsOpen = true
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("LineageDemo", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	root, _, err := h.svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID, Title: "Parent Claude", Engine: agentproto.EngineClaude, Model: "claude-sonnet-4-6",
	})
	if err != nil {
		t.Fatal(err)
	}
	phaseZero := 0
	wf := &agentproto.SubagentWorkflowMeta{
		Name:   "Schema Check",
		Phases: []agentproto.SubagentWorkflowPhase{{Index: 0, Title: "Validate"}},
		Agents: []agentproto.SubagentWorkflowAgent{
			{Index: 0, Label: "MigrationLint", State: "running", PhaseIndex: &phaseZero, ToolCalls: 2},
		},
	}
	coord, _, _, err := h.svc.UpsertSubagentSession(agentproto.UpsertSubagentSessionOptions{
		ParentSessionID: root.ID,
		SubagentID:      "claude:wf-td-1",
		TaskType:        "local_workflow",
		Title:           "Workflow · Schema Check",
		Origin:          agentproto.SubagentOriginProviderNative,
		Status:          agentproto.SubagentStatusRunning,
		Workflow:        wf,
	})
	if err != nil {
		t.Fatal(err)
	}
	member, _, _, err := h.svc.UpsertSubagentSession(agentproto.UpsertSubagentSessionOptions{
		ParentSessionID: coord.ID,
		SubagentID:      "claude-wf-member:" + coord.ID + ":0",
		TaskType:        "workflow_member",
		Title:           "MigrationLint",
		Origin:          agentproto.SubagentOriginProviderNative,
		Status:          agentproto.SubagentStatusRunning,
	})
	if err != nil {
		t.Fatal(err)
	}
	wf.Agents[0].ChildSessionID = member.ID
	_, snap, _, err := h.svc.UpsertSubagentSession(agentproto.UpsertSubagentSessionOptions{
		ParentSessionID: root.ID,
		SubagentID:      "claude:wf-td-1",
		TaskType:        "local_workflow",
		Title:           "Workflow · Schema Check",
		Origin:          agentproto.SubagentOriginProviderNative,
		Status:          agentproto.SubagentStatusRunning,
		Workflow:        wf,
	})
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	sv := a.chatCtrl().State.EnsureSessionView(root.ID)
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "t1", Kind: "user", Text: "Check DB schema"},
		{ID: "a1", TurnID: "t1", Kind: "assistant", Text: "Running workflow checks."},
	}

	tt := testpreview.NewTester(t, a.inWindow(), 1360, 840)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true, TextScale: 1})
	a.chatCtrl().BindActivePaneToSession(root.ID)
	tt.Frame()
	tt.Frame()

	tx := a.tx()
	if !tt.HasText("Workflow · Schema Check") || !tt.HasText("Validate") || !tt.HasText("MigrationLint") {
		t.Fatalf("expected active workflow lineage tree expanded with phase and member, texts=%v", tt.Texts())
	}
	saveWorkflowSnapshotPNG(t, tt, "workflow-lineage-light.png")

	a.prefs.Interface.Scheme = 2
	a.invalidateAllWindows()
	tt.Frame()
	saveWorkflowSnapshotPNG(t, tt, "workflow-lineage-dark.png")
	a.prefs.Interface.Scheme = 1
	a.invalidateAllWindows()
	tt.Frame()

	// Toggle collapse workflow tree -> MigrationLint hides; toggle expand -> shows again.
	click(t, tt, tx.AgentWorkflowExpandHint())
	tt.Frame()
	if tt.HasText("MigrationLint") {
		t.Fatal("expected collapsing workflow row in Thread Details to hide members")
	}
	click(t, tt, tx.AgentWorkflowExpandHint())
	tt.Frame()
	if !tt.HasText("MigrationLint") {
		t.Fatal("expected re-expanding workflow row in Thread Details to show members")
	}

	// Click MigrationLint in Thread Details -> opens member pane.
	click(t, tt, "MigrationLint")
	tt.Frame()
	var openMember bool
	for _, blk := range a.wsCtrl().EnsureLayout().Blocks {
		if blk != nil && (blk.SessionID == member.ID || strings.Contains(strings.Join(blk.SideChatTabs, ","), member.ID)) {
			openMember = true
		}
	}
	if !openMember {
		t.Fatal("expected clicking member row in Thread Details Lineage to open level-2 member pane")
	}

	// Close companion split so Thread Details inline card stays visible, then stop active workflow row.
	for _, blk := range a.wsCtrl().EnsureLayout().Blocks {
		if blk != nil && blk.Companion {
			a.companion().CloseSideChatPaneBlock(blk.ID)
			break
		}
	}
	tt.Frame()
	click(t, tt, tx.AgentSubagentStopAction())
	deadline := time.Now().Add(2 * time.Second)
	stopped := false
	for time.Now().Before(deadline) {
		if cur, _, ok := h.svc.FindSession(coord.ID); ok && cur.ProviderSubagent != nil && cur.ProviderSubagent.Status == agentproto.SubagentStatusInterrupted {
			stopped = true
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !stopped {
		t.Fatal("expected Stop button on Thread Details workflow row to interrupt workflow session")
	}
}
