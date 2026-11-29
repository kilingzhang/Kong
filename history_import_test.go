package main

import (
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"kong/internal/client/gateway"
	settingsui "kong/internal/ui/settings"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
	"kong/internal/clientcache"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/testpreview"
	"kong/locales"
)

func TestHistoryImportSettingsImportsSelectedProject(t *testing.T) {
	nowSec := time.Now().Unix()
	var repoDir string
	h := newAgentTestHarness(t, func(tr *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		if req.Method == "thread/list" {
			var p struct {
				Archived *bool `json:"archived"`
			}
			_ = json.Unmarshal(req.Params, &p)
			if p.Archived != nil && *p.Archived {
				return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{"data":[]}`)}, nil
			}
			b, _ := json.Marshal(map[string]any{
				"data": []any{
					map[string]any{
						"id":            "thr-pick-1",
						"projectId":     nil,
						"sessionId":     "sess-pick-1",
						"name":          "Refactor parser",
						"preview":       "Refactor parser",
						"cwd":           repoDir,
						"ephemeral":     false,
						"model":         "gpt-5.4",
						"modelProvider": "openai",
						"cliVersion":    "0.100.0",
						"source":        "cli",
						"createdAt":     nowSec - 3600,
						"updatedAt":     nowSec - 600,
						"status":        map[string]any{"type": "idle"},
						"turns":         []any{},
					},
					map[string]any{
						"id":            "thr-skip-2",
						"projectId":     nil,
						"sessionId":     "sess-skip-2",
						"name":          "Fix login bug",
						"preview":       "Fix login bug",
						"cwd":           repoDir,
						"ephemeral":     false,
						"model":         "gpt-5.4",
						"modelProvider": "openai",
						"cliVersion":    "0.100.0",
						"source":        "cli",
						"createdAt":     nowSec - 7200,
						"updatedAt":     nowSec - 1800,
						"status":        map[string]any{"type": "idle"},
						"turns":         []any{},
					},
				},
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		}
		return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
	})
	repoDir = h.repoDir
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.setTestAgentService(h.svc)
	proj, snap, err := h.svc.AddProject("Import Target", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	m := locales.In("en")
	tt := testpreview.NewTester(t, a.settingsView, 893, 572)
	click(t, tt, "Sessions")
	click(t, tt, m.HistoryImportHeading())

	// Wait for external sessions to load automatically.
	loadDeadline := time.Now().Add(3 * time.Second)
	for {
		tt.Frame()
		if a.settings.HistoryImport.Loaded && !a.settings.HistoryImport.Loading {
			break
		}
		if time.Now().After(loadDeadline) {
			t.Fatal("timed out waiting for external sessions to load")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if a.settings.HistoryImport.LoadErr != "" {
		t.Fatalf("failed to load external sessions: %s", a.settings.HistoryImport.LoadErr)
	}
	if a.settings.HistoryImport.ProjectID != proj.ID {
		t.Fatalf("expected the only project preselected, got %q", a.settings.HistoryImport.ProjectID)
	}
	if a.settings.HistoryImport.Agent != "codex" {
		t.Fatalf("expected Codex preselected, got %q", a.settings.HistoryImport.Agent)
	}
	if len(a.settings.HistoryImport.Candidates) != 2 {
		t.Fatalf("expected 2 candidates, got %+v", a.settings.HistoryImport.Candidates)
	}
	if len(a.settings.HistoryImport.Selected) != 0 {
		t.Fatalf("expected 0 sessions selected by default, got %+v", a.settings.HistoryImport.Selected)
	}
	if !tt.HasText("Refactor parser") || !tt.HasText("Fix login bug") {
		t.Fatal("expected both external sessions to render in the selector list")
	}

	// Clicking Import while nothing is selected must not start an import.
	a.settings.HistoryImportRunFor(localServerID)
	if a.settings.HistoryImport.Pending {
		t.Fatal("expected historyImportRun to stay idle when no sessions are selected")
	}

	// Select only "Refactor parser" and import it.
	click(t, tt, "Refactor parser")
	tt.Frame()
	if !a.settings.HistoryImport.Selected["thr-pick-1"] || a.settings.HistoryImport.Selected["thr-skip-2"] {
		t.Fatalf("expected only thr-pick-1 selected, got %+v", a.settings.HistoryImport.Selected)
	}
	if !tt.HasText(m.HistoryImportSelectionSummary(1, 2)) {
		t.Fatal("missing selection summary after selecting one session")
	}

	click(t, tt, m.HistoryImportActionSelected(1))
	deadline := time.Now().Add(3 * time.Second)
	for {
		tt.Frame()
		if !a.settings.HistoryImport.Pending && (a.settings.HistoryImport.Completed || a.settings.HistoryImport.ErrText != "") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for the history import to finish")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if a.settings.HistoryImport.ErrText != "" {
		t.Fatalf("history import failed: %s", a.settings.HistoryImport.ErrText)
	}
	if !a.settings.HistoryImport.Completed || a.settings.HistoryImport.Imported != 1 {
		t.Fatalf("unexpected import result: completed=%v imported=%d",
			a.settings.HistoryImport.Completed, a.settings.HistoryImport.Imported)
	}
	if !slices.ContainsFunc(a.chatCtrl().State.Index.Sessions, func(s agentproto.Session) bool { return s.ActiveNativeThreadID() == "thr-pick-1" }) {
		t.Fatalf("expected thr-pick-1 to be imported into sessions: %+v", a.chatCtrl().State.Index.Sessions)
	}
	if slices.ContainsFunc(a.chatCtrl().State.Index.Sessions, func(s agentproto.Session) bool { return s.ActiveNativeThreadID() == "thr-skip-2" }) {
		t.Fatalf("expected unselected thr-skip-2 not to be imported: %+v", a.chatCtrl().State.Index.Sessions)
	}
	if len(a.settings.HistoryImport.Selected) != 0 {
		t.Fatalf("expected imported session to be deselected, got %+v", a.settings.HistoryImport.Selected)
	}
	if !a.settings.HistoryImport.Candidates[0].AlreadyImported || a.settings.HistoryImport.Candidates[1].AlreadyImported {
		t.Fatalf("expected only imported candidate to be marked AlreadyImported, got %+v", a.settings.HistoryImport.Candidates)
	}
	tt.Frame()
	if !tt.HasText(m.HistoryImportDone(1)) {
		t.Fatal("missing import result note")
	}
	if !tt.HasText(m.HistoryImportAlreadyInKong()) {
		t.Fatal("expected Already in Kong badge on imported row")
	}
}

func TestHistoryImportSelectAllAndFilter(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.setTestAgentService(h.svc)
	proj, snap, err := h.svc.AddProject("Alpha", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	a.settings.HistoryImport = settingsui.HistoryImportState{
		Agent:           "codex",
		ProjectID:       proj.ID,
		Loaded:          true,
		LoadedAgent:     "codex",
		LoadedProjectID: proj.ID,
		LoadedGen:       a.gwMgr().ServerGenFor(localServerID),
		Selected:        map[string]bool{},
		Candidates: []agentproto.ExternalThreadCandidate{
			{ThreadID: "thr-1", Title: "Refactor parser", Model: "gpt-5.4"},
			{ThreadID: "thr-2", Title: "Fix login bug", Model: "gpt-5.4", AlreadyImported: true},
			{ThreadID: "thr-3", Title: "Add parser tests", Model: "gpt-5.4", Archived: true},
		},
	}

	m := locales.In("en")
	tt := testpreview.NewTester(t, a.settingsView, 893, 572)
	click(t, tt, "Sessions")
	click(t, tt, m.HistoryImportHeading())
	tt.Frame()

	// Select all selects all 3 visible candidates.
	clickAccessLabel(t, tt, ui.RoleCheckBox, m.HistoryImportSelectAll())
	tt.Frame()
	if len(a.settings.HistoryImport.Selected) != 3 {
		t.Fatalf("expected 3 selected after Select All, got %+v", a.settings.HistoryImport.Selected)
	}

	// Filtering prunes non-matching selections so hidden items are never imported accidentally.
	a.settings.HistoryImport.Query = "parser"
	tt.Frame()
	if len(a.settings.HistoryImport.Selected) != 2 || a.settings.HistoryImport.Selected["thr-2"] {
		t.Fatalf("expected filter to prune thr-2 from selection, got %+v", a.settings.HistoryImport.Selected)
	}
	if !tt.HasText(m.HistoryImportSelectionSummary(2, 2)) {
		t.Fatal("expected 2 of 2 selected after filtering to parser")
	}

	// Clear button deselects everything.
	click(t, tt, m.HistoryImportClearSelection())
	tt.Frame()
	if len(a.settings.HistoryImport.Selected) != 0 {
		t.Fatalf("expected 0 selected after Clear, got %+v", a.settings.HistoryImport.Selected)
	}
}

func TestHistoryImportProjectOptionsSkipSystemProjects(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	creation := agentproto.Project{
		ID:   "proj-self",
		Name: agentproto.CreationProjectName,
		Meta: map[string]string{agentproto.ProjectMetaSystemKey: agentproto.SessionRoleCreation},
	}
	archivedAt := int64(1)
	a.chatCtrl().State.Index.Projects = []agentproto.Project{
		{ID: "proj-a", Name: "Alpha"},
		creation,
		{ID: "proj-old", Name: "Old", ArchivedAt: &archivedAt},
	}
	opts := a.settings.HistoryImportProjectOptions(locales.In("en"))
	if len(opts) != 1 || opts[0].Value != "proj-a" {
		t.Fatalf("expected only the normal project in the import list, got %+v", opts)
	}
}

func TestRenderHistoryImportSettings(t *testing.T) {
	dir := os.Getenv("KONG_RENDER_DIR")
	if dir == "" {
		t.Skip("KONG_RENDER_DIR not set")
	}
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.setTestAgentService(h.svc)
	proj, snap, err := h.svc.AddProject("Import Target", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	nowMs := time.Now().UnixMilli()
	a.settings.HistoryImport = settingsui.HistoryImportState{
		Agent:           "codex",
		ProjectID:       proj.ID,
		Loaded:          true,
		LoadedAgent:     "codex",
		LoadedProjectID: proj.ID,
		LoadedGen:       a.gwMgr().ServerGenFor(localServerID),
		Selected:        map[string]bool{"thr-1": true},
		Candidates: []agentproto.ExternalThreadCandidate{
			{ThreadID: "thr-1", Title: "Refactor parser for streaming tokens", Model: "gpt-5.4", UpdatedAtMs: nowMs - int64(18*time.Minute/time.Millisecond)},
			{ThreadID: "thr-2", Title: "Fix sidebar keyboard navigation", Model: "gpt-5.4", UpdatedAtMs: nowMs - int64(3*time.Hour/time.Millisecond), AlreadyImported: true},
			{ThreadID: "thr-3", Title: "Investigate worktree cleanup race", Model: "gpt-5.3-codex", UpdatedAtMs: nowMs - int64(26*time.Hour/time.Millisecond), Archived: true},
		},
	}

	tt := testpreview.NewTester(t, a.settingsView, 893, 572)
	click(t, tt, "Sessions")
	click(t, tt, locales.In("en").HistoryImportHeading())
	tt.Frame()
	writeRender(t, dir, "history-import-settings-light.png", tt)

	a.settings.HistoryImport.Pending = true
	tt.Frame()
	writeRender(t, dir, "history-import-settings-importing.png", tt)

	a.settings.HistoryImport.Pending = false
	a.settings.HistoryImport.Selected = map[string]bool{}
	a.settings.HistoryImport.Candidates[0].AlreadyImported = true
	a.settings.HistoryImport.Imported = 1
	a.settings.HistoryImport.Completed = true
	a.settings.HistoryImport.DoneUntil = time.Now().Add(time.Minute)
	tt.Frame()
	writeRender(t, dir, "history-import-settings-done.png", tt)

	a.settings.HistoryImport.Completed = false
	a.settings.HistoryImport.ErrText = "connection refused"
	tt.Frame()
	writeRender(t, dir, "history-import-settings-error.png", tt)

	a.settings.HistoryImport.ErrText = ""
	a.settings.HistoryImport.Selected = map[string]bool{"thr-1": true, "thr-3": true}
	a.settings.HistoryImport.Candidates[0].AlreadyImported = false
	tt.SetDark(true)
	tt.Frame()
	writeRender(t, dir, "history-import-settings-dark.png", tt)
}

func TestProjectFilterPopoverHasNoHistorySyncRow(t *testing.T) {
	env := setupSidebarTestWorkspace(t, "en")
	m := locales.In("en")
	click(t, env.tt, m.SidebarProjectFilter())
	env.tt.Frame()
	if !env.a.chatCtrl().State.SidebarSearch.ProjectFilterOpen {
		t.Fatal("expected the project filter popover to open")
	}
	if _, ok := findInPopup(env.tt, ui.RoleButton, "Sync Codex history"); ok {
		t.Fatal("history sync must live in Settings now, not in the project filter popover")
	}
	if _, ok := findInPopup(env.tt, ui.RoleButton, m.AgentAddProject()); !ok {
		t.Fatal("project filter popover lost its Add Project row")
	}
}

// historyImportRun starts one import for the selected agent, project, and checked sessions.
// The shared pending-op record keeps the sidebar header's spinner in sync, and the
// result stays on the page instead of raising a window-level toast.
func (a *app) historyImportRun() {
	a.settings.HistoryImportRunFor(a.settingsCtrl().EffectiveSettingsTarget())
}

func TestAgentAddProjectOmittedIndexBindsPaneImmediately(t *testing.T) {
	a := newApp()
	a.server.Cfg = daemonctl.Config{StateDir: t.TempDir()}
	defer a.gwMgr().ShutdownRemoteHub()

	fg := newFakeGateway("host:local")
	newProj := agentproto.Project{ID: "proj-new", Name: "DeepFace", RootPath: `F:\DeepFace`, CreatedAt: 200, UpdatedAt: 200}
	fg.Handle("agent.project.add", func(_ context.Context, _ string, _ json.RawMessage) (any, error) {
		// Simulate server stripping "index" under FeatureOmitMutationIndex.
		return map[string]any{"project": newProj}, nil
	})
	a.setTestGateway(fg)

	existingProj := agentproto.Project{ID: "proj-old", Name: "Old", RootPath: `C:\Users\dev`, CreatedAt: 100, UpdatedAt: 100}
	a.gwMgr().RecordLocalAgentIndex(agentproto.IndexSnapshot{
		Revision: 5,
		Projects: []agentproto.Project{existingProj},
	})
	blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID

	a.chatCtrl().AgentAddProject("DeepFace", `F:\DeepFace`, blkID)

	if _, ok := a.chatCtrl().AgentFindProject(newProj.ID); !ok {
		t.Fatalf("expected %q to be immediately findable before agent_index_delta arrives", newProj.ID)
	}
	if a.chatCtrl().State.SidebarSearch.SelectedProjectID != newProj.ID {
		t.Fatalf("expected selectedProjectID=%q, got %q", newProj.ID, a.chatCtrl().State.SidebarSearch.SelectedProjectID)
	}
	if pv := a.chatCtrl().State.EnsurePaneView(blkID); pv.TargetProjectID != newProj.ID {
		t.Fatalf("expected pane targetProjectID=%q, got %q", newProj.ID, pv.TargetProjectID)
	}
	if a.gw.LocalAgentIndex.Revision != 5 {
		t.Fatalf("expected localAgentIndex.Revision to remain 5 until delta arrives, got %d", a.gw.LocalAgentIndex.Revision)
	}

	// Arriving agent_index_delta must still apply cleanly without a revision mismatch.
	deltaRaw, _ := json.Marshal(agentproto.IndexDelta{
		BaseRevision:     5,
		Revision:         6,
		ProjectsReplaced: true,
		Projects:         []agentproto.Project{existingProj, newProj},
	})
	if !a.chatCtrl().HandleAgentServerEvent("agent_index_delta", deltaRaw) {
		t.Fatal("expected delayed agent_index_delta to apply cleanly after omitted-index add")
	}
	if a.chatCtrl().State.Index.Revision != 6 || len(a.chatCtrl().State.Index.Projects) != 2 {
		t.Fatalf("unexpected post-delta index: rev=%d projs=%d", a.chatCtrl().State.Index.Revision, len(a.chatCtrl().State.Index.Projects))
	}
}

func TestMeshNodeEventAgentIndexDeltaPersistsClientCache(t *testing.T) {
	a := newApp()
	a.server.Cfg = daemonctl.Config{StateDir: t.TempDir()}
	defer a.gwMgr().ShutdownRemoteHub()

	dbPath := filepath.Join(t.TempDir(), clientcache.FileName)
	a.gwMgr().InitClientCacheAt(dbPath)
	defer a.gwMgr().CloseClientCache()

	const sid = "host:magic"
	a.gw.Nodes[sid] = &meshNodeState{
		Summary: kongrpc.MeshNodeSummary{ID: sid, InstanceID: "magic-inst-1", Online: true},
		InMesh:  true,
		ServerConnState: serverConnState{
			Record:     kongproto.HostRecord{ID: sid, Label: "kong-build-pc"},
			Connected:  true,
			Gen:        1,
			AgentIndex: gateway.QualifyAgentIndex(sid, agentproto.IndexSnapshot{Revision: 10, Projects: []agentproto.Project{{ID: "proj-1", Name: "07", RootPath: `C:\Users\dev`}}}),
		},
	}

	deltaRaw, _ := json.Marshal(agentproto.IndexDelta{
		BaseRevision:     10,
		Revision:         11,
		ProjectsReplaced: true,
		Projects: []agentproto.Project{
			{ID: "proj-1", Name: "07", RootPath: `C:\Users\dev`},
			{ID: "proj-2", Name: "DeepFace", RootPath: `F:\DeepFace`},
		},
	})
	a.gwMgr().HandleMeshNodeEvent(sid, kongrpc.SequencedEvent{Seq: 1, Type: "agent_index_delta", Data: deltaRaw})

	deadline := time.Now().Add(4 * time.Second)
	for {
		st, err := clientcache.Open(dbPath)
		if err == nil {
			entries, lErr := st.LoadNodeIndexes()
			_ = st.Close()
			if lErr == nil {
				for _, e := range entries {
					if e.NodeID == sid && e.Revision == 11 && len(e.AgentIndex.Projects) == 2 {
						return
					}
				}
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for agent_index_delta to persist to client-cache.db")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestSettingsTargetAcceptsMeshNodeID(t *testing.T) {
	a := newApp()
	a.gwMgr().ApplyMeshNodesSnapshot([]kongrpc.MeshNodeSummary{
		{ID: "self", HostID: "hostid-local", IsIngress: true, IsLocalMachine: true, Online: true},
		{ID: "host:magic", HostID: "hostid-magic", Label: "kong-build-pc", Online: true},
	})
	a.settings.Scope.TargetServerID = "host:magic"
	if got := a.settingsCtrl().EffectiveSettingsTarget(); got != "host:magic" {
		t.Fatalf("expected effectiveSettingsTarget to preserve mesh node ID host:magic, got %q", got)
	}
}
