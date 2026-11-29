//go:build !ios && !android

package agentsvc

import (
	"context"
	"kong/internal/agentproto"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeClaudeStopDriver struct {
	mu           sync.Mutex
	stoppedTasks []string
	onTurnDone   chan struct{}
}

func (d *fakeClaudeStopDriver) Name() string { return agentproto.DriverClaude }

func (d *fakeClaudeStopDriver) OpenSession(_ context.Context, cfg ProviderSessionConfig) (ProviderSession, error) {
	return &fakeClaudeStopSession{
		driver:  d,
		cfg:     cfg,
		thread:  firstNonEmptyString(cfg.ResumeNativeThreadID, "claude-native-1"),
		onEvent: cfg.OnEvent,
	}, nil
}

func (d *fakeClaudeStopDriver) ListModels(context.Context, string) ([]agentproto.ModelOption, error) {
	return nil, ErrUnsupportedCapability
}

func (d *fakeClaudeStopDriver) ListSkills(context.Context, string) ([]agentproto.SkillMeta, error) {
	return nil, ErrUnsupportedCapability
}

func (d *fakeClaudeStopDriver) Close() error { return nil }

type fakeClaudeStopSession struct {
	driver  *fakeClaudeStopDriver
	cfg     ProviderSessionConfig
	thread  string
	onEvent func(agentproto.SessionEvent)
}

func (s *fakeClaudeStopSession) Driver() string             { return agentproto.DriverClaude }
func (s *fakeClaudeStopSession) ProviderInstanceID() string { return "claude:default" }
func (s *fakeClaudeStopSession) ServerID() string           { return s.cfg.ServerID }
func (s *fakeClaudeStopSession) NativeThreadID() string     { return s.thread }
func (s *fakeClaudeStopSession) Cwd() string                { return s.cfg.Cwd }
func (s *fakeClaudeStopSession) CurrentModel() string       { return s.cfg.Profile.Model }
func (s *fakeClaudeStopSession) CurrentEffort() string      { return s.cfg.Profile.Effort }
func (s *fakeClaudeStopSession) RuntimeMode() string        { return s.cfg.RuntimeMode }
func (s *fakeClaudeStopSession) Alive() bool                { return true }
func (s *fakeClaudeStopSession) AttachMCP(context.Context, string, string) error {
	return nil
}
func (s *fakeClaudeStopSession) SwitchModelInSession(context.Context, string, string, string) error {
	return nil
}
func (s *fakeClaudeStopSession) InterruptTurn(context.Context, string) error { return nil }
func (s *fakeClaudeStopSession) SteerTurn(_ context.Context, _ ProviderTurnRequest) (string, bool, error) {
	return "", false, nil
}
func (s *fakeClaudeStopSession) ForkSession(context.Context, ProviderForkOptions) (string, error) {
	return "", ErrUnsupportedCapability
}
func (s *fakeClaudeStopSession) Close() error { return nil }
func (s *fakeClaudeStopSession) StopTask(_ context.Context, taskID string) error {
	s.driver.mu.Lock()
	s.driver.stoppedTasks = append(s.driver.stoppedTasks, taskID)
	s.driver.mu.Unlock()
	return nil
}
func (s *fakeClaudeStopSession) StartTurn(_ context.Context, _ ProviderTurnRequest) (string, error) {
	turnID := "claude-wf-turn-1"
	if s.onEvent != nil {
		s.onEvent(agentproto.SessionEvent{
			Type:      "turn_started",
			SessionID: s.cfg.SessionID,
			ThreadID:  s.thread,
			TurnID:    turnID,
			Status:    "running",
		})
	}
	return turnID, nil
}

func TestSubagentWorkflowMetaProjectAndWireIsolation(t *testing.T) {
	phaseZero := 0
	longPrompt := strings.Repeat("p", 500)
	longResult := strings.Repeat("r", 900)
	orig := &agentproto.SubagentWorkflowMeta{
		Name: "Release Audit",
		RunHandles: &agentproto.SubagentWorkflowRunHandles{
			RunID:         "run-99",
			TranscriptDir: "/secret/cfg/projects/demo/subagents",
			ScriptPath:    "/secret/cfg/projects/demo/script.js",
		},
		Phases: []agentproto.SubagentWorkflowPhase{{Index: 0, Title: "Gather"}},
		Agents: []agentproto.SubagentWorkflowAgent{{
			Index:          0,
			Label:          "DiffReader",
			State:          "running",
			AgentID:        "diff1",
			ChildSessionID: "ses-member-1",
			PhaseIndex:     &phaseZero,
			PhaseTitle:     "Gather",
			Model:          "claude-haiku-4-5",
			Attempt:        1,
			TotalTokens:    350,
			ToolCalls:      4,
			Prompt:         longPrompt,
			Result:         longResult,
		}},
		TotalTokens: 350,
		ToolCalls:   4,
		DurationMs:  1200,
	}

	cloned := orig.Clone()
	*cloned.Agents[0].PhaseIndex = 99
	cloned.RunHandles.RunID = "mutated"
	if *orig.Agents[0].PhaseIndex != 0 || orig.RunHandles.RunID != "run-99" {
		t.Fatal("Clone must not alias mutable pointers inside SubagentWorkflowMeta")
	}
	if orig.Equal(cloned) {
		t.Fatal("Equal must report false after Clone mutation")
	}

	wireActive := orig.ProjectForWire(false)
	if wireActive.RunHandles != nil {
		t.Fatalf("ProjectForWire must strip filesystem RunHandles, got %+v", wireActive.RunHandles)
	}
	if wireActive.Agents[0].Prompt == "" || len([]rune(wireActive.Agents[0].Prompt)) >= len([]rune(longPrompt)) {
		t.Fatalf("active wire projection should keep bounded prompt preview, got len=%d", len(wireActive.Agents[0].Prompt))
	}
	if wireActive.Agents[0].ChildSessionID != "ses-member-1" || wireActive.Phases[0].Title != "Gather" {
		t.Fatalf("wire projection dropped phase/member metadata: %+v", wireActive)
	}

	wireSettled := orig.ProjectForWire(true)
	if wireSettled.Agents[0].Prompt != "" {
		t.Fatalf("settled wire projection should clear prompt, got %q", wireSettled.Agents[0].Prompt)
	}
	if len([]rune(wireSettled.Agents[0].Result)) >= len([]rune(longResult)) {
		t.Fatalf("settled wire projection should bound long result, got len=%d", len(wireSettled.Agents[0].Result))
	}

	sessWire := agentproto.ProjectSessionForWire(agentproto.Session{
		ID:     "ses-coord",
		Status: "idle",
		ProviderSubagent: &agentproto.ProviderSubagentMeta{
			TaskType: "local_workflow",
			Status:   agentproto.SubagentStatusCompleted,
			Workflow: orig,
		},
	})
	if sessWire.ProviderSubagent == nil || sessWire.ProviderSubagent.Workflow == nil || sessWire.ProviderSubagent.Workflow.RunHandles != nil {
		t.Fatalf("ProjectSessionForWire failed to strip RunHandles: %+v", sessWire.ProviderSubagent)
	}
}

func TestSubagentWorkflowPostTurnPersistAndReload(t *testing.T) {
	tmp := t.TempDir()
	stateDir := filepath.Join(tmp, "state")
	svc, err := New(Options{StateDir: stateDir})
	if err != nil {
		t.Fatal(err)
	}
	drv := &fakeUnifiedDriver{driverName: agentproto.DriverClaude}
	svc.RegisterDriver(drv)

	proj, _, err := svc.AddProject("PersistDemo", tmp)
	if err != nil {
		t.Fatal(err)
	}
	root, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "Root",
		Engine:    agentproto.EngineClaude,
		Model:     "claude-sonnet-4-6",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, turnID, err := svc.StartTurnWithOptions(context.Background(), root.ID, "Launch background workflow", agentproto.TurnOptions{
		Engine: agentproto.EngineClaude,
		Model:  "claude-sonnet-4-6",
	})
	if err != nil {
		t.Fatal(err)
	}
	waitForSessionIdle(t, svc, root.ID)

	// Emit initial subagent item on turnID via runtime tracker, then post-turn update after turn completed.
	phaseZero := 0
	runningWF := &agentproto.SubagentWorkflowMeta{
		Name:   "Nightly Audit",
		Phases: []agentproto.SubagentWorkflowPhase{{Index: 0, Title: "Audit"}},
		Agents: []agentproto.SubagentWorkflowAgent{{Index: 0, Label: "Auditor", State: "running", PhaseIndex: &phaseZero}},
	}
	initialItem := &agentproto.TurnItem{
		ID:     "subagent:wf-post-1",
		Kind:   "subagent",
		Status: agentproto.SubagentStatusRunning,
		Subagents: []agentproto.SubagentStateMeta{{
			SubagentID: "claude:wf-post-1",
			TaskType:   "local_workflow",
			Title:      "Workflow · Nightly Audit",
			Status:     agentproto.SubagentStatusRunning,
			Workflow:   runningWF,
		}},
	}
	svc.handleDriverSessionEvent(root.ID, agentproto.SessionEvent{
		Type:      "subagent_updated",
		SessionID: root.ID,
		TurnID:    turnID,
		ItemID:    initialItem.ID,
		Status:    initialItem.Status,
		Item:      initialItem,
	})

	settledWF := &agentproto.SubagentWorkflowMeta{
		Name:   "Nightly Audit",
		Phases: []agentproto.SubagentWorkflowPhase{{Index: 0, Title: "Audit"}},
		Agents: []agentproto.SubagentWorkflowAgent{{Index: 0, Label: "Auditor", State: "completed", ChildSessionID: "ses-child-auditor", PhaseIndex: &phaseZero}},
	}
	settledItem := &agentproto.TurnItem{
		ID:            "subagent:wf-post-1",
		Kind:          "subagent",
		Status:        agentproto.SubagentStatusCompleted,
		CompletedAtMs: time.Now().UnixMilli(),
		Text:          "Audit finished",
		Subagents: []agentproto.SubagentStateMeta{{
			SubagentID: "claude:wf-post-1",
			TaskType:   "local_workflow",
			Title:      "Workflow · Nightly Audit",
			Status:     agentproto.SubagentStatusCompleted,
			Result:     "Audit finished",
			Workflow:   settledWF,
		}},
	}
	svc.handleDriverSessionEvent(root.ID, agentproto.SessionEvent{
		Type:      "subagent_updated",
		SessionID: root.ID,
		TurnID:    turnID,
		ItemID:    settledItem.ID,
		Status:    settledItem.Status,
		Item:      settledItem,
	})

	if active := svc.activeTurn(root.ID); active != "" {
		t.Fatalf("post-turn subagent_updated must not resurrect activeTurnID, got %q", active)
	}
	_ = svc.Close()

	// Reload from SQLite and verify structured workflow survived post-turn update.
	svc2, err := New(Options{StateDir: stateDir})
	if err != nil {
		t.Fatal(err)
	}
	defer svc2.Close()
	doc := svc2.loadLocalHistory(LocalHistoryNamespaceClaude, root.ID)
	var found *agentproto.TurnItem
	for _, turn := range doc.Turns {
		for i := range turn.Items {
			if turn.Items[i].ID == "subagent:wf-post-1" {
				found = &turn.Items[i]
			}
		}
	}
	if found == nil || found.Status != agentproto.SubagentStatusCompleted || len(found.Subagents) != 1 || found.Subagents[0].Workflow == nil ||
		len(found.Subagents[0].Workflow.Agents) != 1 || found.Subagents[0].Workflow.Agents[0].State != "completed" {
		t.Fatalf("post-turn workflow item not persisted across reload: %+v", found)
	}
}

func TestSubagentWorkflowUpsertCollisionReopenTranscriptSyncAndStopRouting(t *testing.T) {
	tmp := t.TempDir()
	var (
		mu         sync.Mutex
		childEvIDs []string
	)
	svc, err := New(Options{
		StateDir: filepath.Join(tmp, "state"),
		OnSessionEvent: func(ev agentproto.SessionEvent) {
			if ev.SessionID != "" {
				mu.Lock()
				childEvIDs = append(childEvIDs, ev.SessionID+":"+ev.Type)
				mu.Unlock()
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	drv := &fakeClaudeStopDriver{}
	svc.RegisterDriver(drv)
	proj, _, err := svc.AddProject("MultiRoot", tmp)
	if err != nil {
		t.Fatal(err)
	}
	rootA, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: proj.ID, Title: "Root A", Engine: agentproto.EngineClaude, Model: "claude-sonnet-4-6"})
	if err != nil {
		t.Fatal(err)
	}
	rootB, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: proj.ID, Title: "Root B", Engine: agentproto.EngineClaude, Model: "claude-sonnet-4-6"})
	if err != nil {
		t.Fatal(err)
	}

	childA, _, _, err := svc.UpsertSubagentSession(agentproto.UpsertSubagentSessionOptions{
		ParentSessionID: rootA.ID,
		SubagentID:      "claude:shared-task-1",
		TaskType:        "local_workflow",
		Title:           "Workflow · A",
		Origin:          agentproto.SubagentOriginProviderNative,
		Status:          agentproto.SubagentStatusRunning,
		StartedAtMs:     1000,
	})
	if err != nil {
		t.Fatal(err)
	}
	childB, _, _, err := svc.UpsertSubagentSession(agentproto.UpsertSubagentSessionOptions{
		ParentSessionID: rootB.ID,
		SubagentID:      "claude:shared-task-1",
		TaskType:        "local_workflow",
		Title:           "Workflow · B",
		Origin:          agentproto.SubagentOriginProviderNative,
		Status:          agentproto.SubagentStatusRunning,
		StartedAtMs:     1000,
	})
	if err != nil {
		t.Fatal(err)
	}
	if childA.ID == "" || childB.ID == "" || childA.ID == childB.ID || childB.Lineage.ParentSessionID != rootB.ID {
		t.Fatalf("same SubagentID across distinct roots must not collide: childA=%+v childB=%+v", childA, childB)
	}

	// Settle childA, then verify AllowReopen re-activates it.
	if _, _, _, err := svc.UpsertSubagentSession(agentproto.UpsertSubagentSessionOptions{
		ParentSessionID: rootA.ID,
		SubagentID:      "claude:shared-task-1",
		Status:          agentproto.SubagentStatusCompleted,
		CompletedAtMs:   2000,
	}); err != nil {
		t.Fatal(err)
	}
	reopened, _, _, err := svc.UpsertSubagentSession(agentproto.UpsertSubagentSessionOptions{
		ParentSessionID: rootA.ID,
		SubagentID:      "claude:shared-task-1",
		Status:          agentproto.SubagentStatusRunning,
		StartedAtMs:     3000,
		AllowReopen:     true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if reopened.ProviderSubagent == nil || reopened.ProviderSubagent.Status != agentproto.SubagentStatusRunning {
		t.Fatalf("expected AllowReopen to flip status back to running, got %+v", reopened.ProviderSubagent)
	}

	// SyncSubagentChildTranscript writes turns + emits events.
	turns := []agentproto.HydrateTurn{{
		TurnID: "sub-turn-1",
		Status: "inProgress",
		Items: []agentproto.TurnItem{{
			ID:     "wf-script-1",
			Kind:   "user",
			Source: "workflow_script",
			Text:   "run()",
			Status: "completed",
		}},
	}}
	svc.SyncSubagentChildTranscript(childA.ID, turns, []agentproto.SessionEvent{{Type: "item_completed", TurnID: "sub-turn-1", ItemID: "wf-script-1", Item: &turns[0].Items[0]}})
	doc := svc.loadLocalHistory(LocalHistoryNamespaceClaude, childA.ID)
	if len(doc.Turns) != 1 || len(doc.Turns[0].Items) != 1 || doc.Turns[0].Items[0].Source != "workflow_script" {
		t.Fatalf("expected synced child transcript in local history, got %+v", doc.Turns)
	}
	mu.Lock()
	sawLive := false
	for _, ev := range childEvIDs {
		if ev == childA.ID+":item_completed" {
			sawLive = true
			break
		}
	}
	mu.Unlock()
	if !sawLive {
		t.Fatalf("expected live SessionEvent broadcast for child session, got %v", childEvIDs)
	}

	// Start turn on rootA so activeProviderSession(rootA.ID) exists, then interrupt both coordinator and member.
	if _, _, err := svc.StartTurnWithOptions(context.Background(), rootA.ID, "Go", agentproto.TurnOptions{Engine: agentproto.EngineClaude}); err != nil {
		t.Fatal(err)
	}
	member, _, _, err := svc.UpsertSubagentSession(agentproto.UpsertSubagentSessionOptions{
		ParentSessionID: childA.ID,
		SubagentID:      "claude-wf-member:" + childA.ID + ":0",
		TaskType:        "workflow_member",
		Title:           "Worker 1",
		Origin:          agentproto.SubagentOriginProviderNative,
		Status:          agentproto.SubagentStatusRunning,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.InterruptTurn(context.Background(), childA.ID); err != nil {
		t.Fatalf("InterruptTurn coordinator: %v", err)
	}
	if err := svc.InterruptTurn(context.Background(), member.ID); err != nil {
		t.Fatalf("InterruptTurn workflow member: %v", err)
	}
	drv.mu.Lock()
	stopped := append([]string(nil), drv.stoppedTasks...)
	drv.mu.Unlock()
	if len(stopped) != 2 || stopped[0] != "shared-task-1" || stopped[1] != "shared-task-1" {
		t.Fatalf("expected both coordinator and workflow_member interrupts to route StopClaudeTask(shared-task-1), got %v", stopped)
	}
}
