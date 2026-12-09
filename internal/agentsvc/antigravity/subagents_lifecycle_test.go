//go:build !ios && !android

package antigravity

import (
	"context"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/resourcediag"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestAntigravityLiveThoughtStampsStartedAndCompletedTimestamps(t *testing.T) {
	ctx := context.Background()
	peer := newMockACPPeer(t)
	var evMu sync.Mutex
	var thoughtStartEv *agentproto.SessionEvent
	var thoughtDoneEv *agentproto.SessionEvent
	svc, _ := setupIsolatedAntigravityService(t, peer, func(ev agentproto.SessionEvent) {
		if ev.Item == nil || ev.Item.Kind != "thought" {
			return
		}
		evMu.Lock()
		defer evMu.Unlock()
		switch ev.Type {
		case "item_started":
			cp := ev
			thoughtStartEv = &cp
		case "item_completed":
			cp := ev
			thoughtDoneEv = &cp
		}
	})
	if _, err := mustAgyDriver(t, svc).configureAuth(ctx, agentproto.AntigravityAuthConfig{
		Method: agentproto.AntigravityAuthGeminiAPIKey,
		APIKey: "AIzaSyLiveThoughtTimestamps",
	}); err != nil {
		t.Fatalf("ConfigureAntigravityAuth: %v", err)
	}

	thoughtStarted := make(chan struct{})
	releaseAnswer := make(chan struct{})
	peer.mu.Lock()
	peer.promptHandler = func(c *mockACPPeerConn, sessionID string, _ []map[string]any) (string, error) {
		c.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "agent_thought_chunk",
			"content":       map[string]any{"type": "text", "text": "Inspecting timing model..."},
		})
		close(thoughtStarted)
		<-releaseAnswer
		time.Sleep(15 * time.Millisecond)
		c.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": "Timing model verified."},
		})
		return "end_turn", nil
	}
	peer.mu.Unlock()

	proj, _, err := svc.AddProject("ThoughtTsRepo", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "Thought Timestamps",
		Engine:    agentproto.EngineAntigravity,
		Model:     "gemini-4-carbon",
	})
	if err != nil {
		t.Fatalf("CreateSessionWithOptions: %v", err)
	}

	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "check timestamps", agentproto.TurnOptions{}); err != nil {
		t.Fatalf("StartTurnWithOptions: %v", err)
	}

	select {
	case <-thoughtStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for thought chunk")
	}

	// Wait until item_started reaches subscribers and live hydrate sees the running thought.
	deadline := time.Now().Add(3 * time.Second)
	var liveThoughtStartMs int64
	for time.Now().Before(deadline) {
		hyd, hErr := svc.HydrateSession(ctx, sess.ID)
		if hErr == nil && len(hyd.Turns) == 1 {
			for _, it := range hyd.Turns[0].Items {
				if it.Kind == "thought" && it.StartedAtMs > 0 {
					liveThoughtStartMs = it.StartedAtMs
					break
				}
			}
		}
		if liveThoughtStartMs > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if liveThoughtStartMs <= 0 {
		t.Fatal("expected live hydrated thought item to carry StartedAtMs > 0")
	}

	close(releaseAnswer)

	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		cur, _, _ := svc.Store().FindSession(sess.ID)
		if cur.Status == "idle" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	evMu.Lock()
	startEv := thoughtStartEv
	doneEv := thoughtDoneEv
	evMu.Unlock()
	if startEv == nil || startEv.Item == nil || startEv.Item.StartedAtMs <= 0 {
		t.Fatalf("expected thought item_started with StartedAtMs > 0, got %+v", startEv)
	}
	if doneEv == nil || doneEv.Item == nil || doneEv.Item.CompletedAtMs <= 0 || doneEv.Item.DurationMs <= 0 {
		t.Fatalf("expected thought item_completed with CompletedAtMs > 0 and DurationMs > 0, got %+v", doneEv)
	}
	if doneEv.Item.CompletedAtMs < doneEv.Item.StartedAtMs {
		t.Fatalf("thought CompletedAtMs (%d) < StartedAtMs (%d)", doneEv.Item.CompletedAtMs, doneEv.Item.StartedAtMs)
	}
}

func TestAntigravityArchiveCancelsDetachedBackgroundTools(t *testing.T) {
	ctx := context.Background()
	peer := newMockACPPeer(t)
	svc, _ := setupIsolatedAntigravityService(t, peer, nil)
	proj, _, err := svc.AddProject("ArchiveCleanupRepo", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "Archive BG Cleanup",
		Engine:    agentproto.EngineAntigravity,
		Model:     "gemini-4-carbon",
	})
	if err != nil {
		t.Fatalf("CreateSessionWithOptions: %v", err)
	}
	threadID := "thr-archive-bg-1"
	nowMs := time.Now().UnixMilli()
	_, _, err = svc.Store().UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.BindProviderThread(agentproto.DriverACP, "acp:antigravity", st.UserSelection.ServerID, threadID, nowMs)
	})
	if err != nil {
		t.Fatalf("UpdateSession: %v", err)
	}

	var tailCancelled atomic.Bool
	var promptCancelled atomic.Bool
	mustAgyDriver(t, svc).agy.rt.mu.Lock()
	if mustAgyDriver(t, svc).agy.rt.detachedTools == nil {
		mustAgyDriver(t, svc).agy.rt.detachedTools = make(map[string]map[string]*agyDetachedToolRef)
	}
	mustAgyDriver(t, svc).agy.rt.detachedTools[threadID] = map[string]*agyDetachedToolRef{
		"cmd-bg-1": {
			sessionID:  sess.ID,
			threadID:   threadID,
			turnID:     "turn-1",
			tailCancel: func() { tailCancelled.Store(true) },
		},
	}
	if mustAgyDriver(t, svc).agy.rt.activeTurns == nil {
		mustAgyDriver(t, svc).agy.rt.activeTurns = make(map[string]*agyActiveTurnState)
	}
	mustAgyDriver(t, svc).agy.rt.activeTurns[threadID] = &agyActiveTurnState{
		sessionID:    sess.ID,
		threadID:     threadID,
		turnID:       "turn-2",
		cancelPrompt: func() { promptCancelled.Store(true) },
	}
	mustAgyDriver(t, svc).agy.rt.mu.Unlock()
	svc.ResolveTurnStartedAt(sess.ID, false, nowMs)

	// ArchiveSession must cancel active turns & detached tool tailers and clear runtime state & cycle start.
	if _, err := svc.ArchiveSession(ctx, sess.ID); err != nil {
		t.Fatalf("ArchiveSession: %v", err)
	}
	if !tailCancelled.Load() {
		t.Fatal("expected ArchiveSession to cancel detached Antigravity tool tailer")
	}
	if !promptCancelled.Load() {
		t.Fatal("expected ArchiveSession to cancel active Antigravity turn prompt")
	}
	mustAgyDriver(t, svc).agy.rt.mu.Lock()
	remTools := len(mustAgyDriver(t, svc).agy.rt.detachedTools[threadID])
	remTurn := mustAgyDriver(t, svc).agy.rt.activeTurns[threadID]
	mustAgyDriver(t, svc).agy.rt.mu.Unlock()
	if remTools != 0 || remTurn != nil {
		t.Fatalf("expected ArchiveSession to clear Antigravity runtime maps, got tools=%d turn=%v", remTools, remTurn)
	}
	if cycle := svc.ResolveTurnStartedAt(sess.ID, false, nowMs+5000); cycle != nowMs+5000 {
		t.Fatalf("expected ArchiveSession to clear turnCycleStartedAt, ResolveTurnStartedAt=%d want %d", cycle, nowMs+5000)
	}
}

func TestAntigravity15ModesAndIsolatedSkipPermissionsClients(t *testing.T) {
	// 1. Verify mode mapping for Antigravity 1.5.x modes (with and without "auto").
	avail15Auto := []string{"default", "accept-edits", "auto", "plan"}
	if got := resolveAntigravityTargetMode(agentproto.RuntimeModeFullAccess, avail15Auto); got != "auto" {
		t.Fatalf("1.5.x full-access with auto = %q, want auto", got)
	}
	if got := resolveAntigravityTargetMode(agentproto.RuntimeModeWorkspaceWrite, avail15Auto); got != "accept-edits" {
		t.Fatalf("1.5.x workspace-write = %q, want accept-edits", got)
	}
	if got := resolveAntigravityTargetMode(agentproto.RuntimeModeReadOnly, avail15Auto); got != "default" {
		t.Fatalf("1.5.x read-only = %q, want default", got)
	}
	avail15NoAuto := []string{"default", "accept-edits", "plan"}
	if got := resolveAntigravityTargetMode(agentproto.RuntimeModeFullAccess, avail15NoAuto); got != "accept-edits" {
		t.Fatalf("1.5.x full-access without auto = %q, want accept-edits", got)
	}

	// 2. Verify strict client isolation: full-access (no scheduler) gets --dangerously-skip-permissions,
	//    while workspace-write / read-only / scheduler-gated sessions strictly use the restricted client.
	ctx := context.Background()
	peer := newMockACPPeer(t)
	var specsMu sync.Mutex
	var spawnedSpecs []agentproto.AntigravitySpawnSpec

	baseFactory := peer.factory()
	svc, _ := setupIsolatedAntigravityService(t, peer, nil)
	mustAgyDriver(t, svc).agy.rt.mu.Lock()
	mustAgyDriver(t, svc).agy.rt.connFactory = func(ctx context.Context, spec agentproto.AntigravitySpawnSpec) (agentproto.AntigravityStdioPipes, error) {
		specsMu.Lock()
		spawnedSpecs = append(spawnedSpecs, spec)
		specsMu.Unlock()
		return baseFactory(ctx, spec)
	}
	mustAgyDriver(t, svc).agy.rt.mu.Unlock()
	if _, err := mustAgyDriver(t, svc).configureAuth(ctx, agentproto.AntigravityAuthConfig{
		Method: agentproto.AntigravityAuthGeminiAPIKey,
		APIKey: "AIzaSySkipPermsIsolationTest",
	}); err != nil {
		t.Fatalf("ConfigureAntigravityAuth: %v", err)
	}

	peer.mu.Lock()
	peer.promptHandler = func(c *mockACPPeerConn, sessionID string, _ []map[string]any) (string, error) {
		c.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": "ok"},
		})
		return "end_turn", nil
	}
	peer.mu.Unlock()

	proj, _, err := svc.AddProject("SkipPermsRepo", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sessFull, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID:   proj.ID,
		Engine:      agentproto.EngineAntigravity,
		RuntimeMode: agentproto.RuntimeModeFullAccess,
	})
	if err != nil {
		t.Fatal(err)
	}
	sessWS, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID:   proj.ID,
		Engine:      agentproto.EngineAntigravity,
		RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
	})
	if err != nil {
		t.Fatal(err)
	}
	sessSched, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID:   proj.ID,
		Engine:      agentproto.EngineAntigravity,
		RuntimeMode: agentproto.RuntimeModeFullAccess,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.Store().UpdateSession(sessSched.ID, func(st *agentproto.Session) {
		st.Schedulers.Goal = &agentproto.GoalState{Status: "active"}
	}); err != nil {
		t.Fatal(err)
	}

	waitIdle := func(sessID string) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			cur, _, ok := svc.Store().FindSession(sessID)
			if ok && cur.Status == "idle" {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		cur, _, _ := svc.Store().FindSession(sessID)
		t.Fatalf("timed out waiting for %s idle, got %q (err=%q)", sessID, cur.Status, cur.LastError)
	}

	// Start full-access session -> must spawn skip-permissions client.
	if _, _, err := svc.StartTurnWithOptions(ctx, sessFull.ID, "full turn", agentproto.TurnOptions{}); err != nil {
		t.Fatal(err)
	}
	waitIdle(sessFull.ID)

	// Start workspace-write session -> must spawn a separate restricted client WITHOUT --dangerously-skip-permissions.
	if _, _, err := svc.StartTurnWithOptions(ctx, sessWS.ID, "ws turn", agentproto.TurnOptions{}); err != nil {
		t.Fatal(err)
	}
	waitIdle(sessWS.ID)

	// Start scheduler-gated full-access session -> must reuse restricted client (not skip-permissions client).
	if _, _, err := svc.StartTurnWithOptions(ctx, sessSched.ID, "sched turn", agentproto.TurnOptions{}); err != nil {
		t.Fatal(err)
	}
	waitIdle(sessSched.ID)

	specsMu.Lock()
	gotSpecs := append([]agentproto.AntigravitySpawnSpec(nil), spawnedSpecs...)
	specsMu.Unlock()
	if len(gotSpecs) != 2 {
		t.Fatalf("expected exactly 2 isolated ACP processes (1 skip-perms + 1 restricted), got %d: %+v", len(gotSpecs), gotSpecs)
	}
	if !gotSpecs[0].SkipPermissions || !slices.Contains(gotSpecs[0].Args, "--dangerously-skip-permissions") {
		t.Fatalf("expected first client (full-access) to pass --dangerously-skip-permissions, got args=%v", gotSpecs[0].Args)
	}
	if gotSpecs[1].SkipPermissions || slices.Contains(gotSpecs[1].Args, "--dangerously-skip-permissions") {
		t.Fatalf("expected restricted client (workspace-write / scheduler-gated) NOT to pass --dangerously-skip-permissions, got args=%v", gotSpecs[1].Args)
	}

	mustAgyDriver(t, svc).agy.rt.mu.Lock()
	fullClient := mustAgyDriver(t, svc).agy.rt.client
	restrictedClient := mustAgyDriver(t, svc).agy.rt.restrictedClient
	curFullSess, _, _ := svc.Store().FindSession(sessFull.ID)
	curSchedSess, _, _ := svc.Store().FindSession(sessSched.ID)
	fullMeta := mustAgyDriver(t, svc).agy.rt.loadedSessions[curFullSess.ActiveNativeThreadID()]
	schedMeta := mustAgyDriver(t, svc).agy.rt.loadedSessions[curSchedSess.ActiveNativeThreadID()]
	mustAgyDriver(t, svc).agy.rt.mu.Unlock()
	if fullClient == nil || restrictedClient == nil || fullClient == restrictedClient {
		t.Fatalf("expected distinct fullClient (%v) and restrictedClient (%v)", fullClient, restrictedClient)
	}
	if fullMeta.client != fullClient {
		t.Fatalf("expected full-access thread bound to fullClient")
	}
	if schedMeta.client != restrictedClient {
		t.Fatalf("expected scheduler-gated full-access thread bound to restrictedClient")
	}

	// Switching sessFull down to workspace-write must migrate it cleanly onto restrictedClient!
	if _, _, err := svc.StartTurnWithOptions(ctx, sessFull.ID, "downgrade mode", agentproto.TurnOptions{RuntimeMode: agentproto.RuntimeModeWorkspaceWrite}); err != nil {
		t.Fatal(err)
	}
	waitIdle(sessFull.ID)
	mustAgyDriver(t, svc).agy.rt.mu.Lock()
	migratedMeta := mustAgyDriver(t, svc).agy.rt.loadedSessions[curFullSess.ActiveNativeThreadID()]
	mustAgyDriver(t, svc).agy.rt.mu.Unlock()
	if migratedMeta.client != restrictedClient {
		t.Fatalf("expected downgraded session to move to restrictedClient")
	}
}

func TestAntigravityAsyncInvokeSubagentLifecycleWaitingAndWakeup(t *testing.T) {
	prevPoll := agyDetachedSubagentPollInterval
	prevSubBackoff := agyDetachedSubagentBackoffInterval
	prevWaitGrace := agyDetachedSubagentWaitingGrace
	prevWakeupGrace := agyOutOfTurnWakeupGrace
	prevWakeupProbe := agyOutOfTurnWakeupPromoteProbeInterval
	prevPost := agyOutOfTurnPostAnswerSettleDelay
	prevNoAns := agyOutOfTurnNoAnswerSettleDelay
	prevRecheck := agyOutOfTurnBusyRecheckInterval
	prevBusyFn := inspectAntigravityConversationBusyFn
	prevStateFn := inspectAntigravityConversationStateFn

	agyDetachedSubagentPollInterval = 20 * time.Millisecond
	agyDetachedSubagentBackoffInterval = 40 * time.Millisecond
	agyDetachedSubagentWaitingGrace = 45 * time.Millisecond
	agyOutOfTurnWakeupGrace = 400 * time.Millisecond
	agyOutOfTurnWakeupPromoteProbeInterval = 25 * time.Millisecond
	agyOutOfTurnPostAnswerSettleDelay = 40 * time.Millisecond
	agyOutOfTurnNoAnswerSettleDelay = 120 * time.Millisecond
	agyOutOfTurnBusyRecheckInterval = 25 * time.Millisecond

	var parentBusy atomic.Bool
	inspectAntigravityConversationBusyFn = func(string, int64) (bool, bool) {
		return parentBusy.Load(), true
	}

	var childStateMu sync.Mutex
	childState := AntigravityConversationState{
		Known:      true,
		Busy:       true,
		MaxStepIdx: 1,
	}
	inspectAntigravityConversationStateFn = func(dbPath string, _ int64) AntigravityConversationState {
		if strings.Contains(dbPath, "child-conv-async-1") {
			childStateMu.Lock()
			defer childStateMu.Unlock()
			return childState
		}
		return AntigravityConversationState{MaxStepIdx: -1}
	}

	t.Cleanup(func() {
		agyDetachedSubagentPollInterval = prevPoll
		agyDetachedSubagentBackoffInterval = prevSubBackoff
		agyDetachedSubagentWaitingGrace = prevWaitGrace
		agyOutOfTurnWakeupGrace = prevWakeupGrace
		agyOutOfTurnWakeupPromoteProbeInterval = prevWakeupProbe
		agyOutOfTurnPostAnswerSettleDelay = prevPost
		agyOutOfTurnNoAnswerSettleDelay = prevNoAns
		agyOutOfTurnBusyRecheckInterval = prevRecheck
		inspectAntigravityConversationBusyFn = prevBusyFn
		inspectAntigravityConversationStateFn = prevStateFn
	})

	ctx := context.Background()
	peer := newMockACPPeer(t)
	var eventsMu sync.Mutex
	var subagentEvents []agentproto.SessionEvent
	var turnCompletedEvents []agentproto.SessionEvent
	svc, _ := setupIsolatedAntigravityService(t, peer, func(ev agentproto.SessionEvent) {
		eventsMu.Lock()
		switch ev.Type {
		case "subagent_updated":
			subagentEvents = append(subagentEvents, ev)
		case "turn_completed":
			turnCompletedEvents = append(turnCompletedEvents, ev)
		}
		eventsMu.Unlock()
	})
	if _, err := mustAgyDriver(t, svc).configureAuth(ctx, agentproto.AntigravityAuthConfig{
		Method: agentproto.AntigravityAuthGeminiAPIKey,
		APIKey: "AIzaSyAsyncSubagentTest",
	}); err != nil {
		t.Fatal(err)
	}

	// Write a transcript for child-conv-async-1 so summarizeAntigravitySubagentTranscript can read it upon completion.
	childTranscriptDir := filepath.Join(mustAgyDriver(t, svc).antigravityACPDataDir(), "brain", "child-conv-async-1", ".system_generated", "logs")
	if err := os.MkdirAll(childTranscriptDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(childTranscriptDir, "transcript.jsonl"), []byte(
		`{"step_index":0,"type":"USER_INPUT","status":"DONE","content":"Analyze mobile UI"}`+"\n"+
			`{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","content":"Found 3 layout differences in mobile header."}`+"\n",
	), 0600); err != nil {
		t.Fatal(err)
	}

	var peerConn *mockACPPeerConn
	var threadID string
	peer.mu.Lock()
	peer.promptHandler = func(c *mockACPPeerConn, sessionID string, _ []map[string]any) (string, error) {
		peerConn = c
		threadID = sessionID
		// agy 1.5.14 emits "Run invoke_subagent" (no '?') and returns status="completed" with async receipt JSON.
		c.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "tool_call",
			"toolCallId":    "call_async_sub_1",
			"title":         "Run invoke_subagent",
			"kind":          "execute",
			"status":        "in_progress",
			"rawInput": map[string]any{
				"Role":     "Mobile Analyst",
				"Prompt":   "Analyze mobile UI",
				"TypeName": "self",
			},
		})
		c.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "tool_call_update",
			"toolCallId":    "call_async_sub_1",
			"title":         "Run invoke_subagent",
			"kind":          "execute",
			"status":        "completed",
			"rawOutput":     "Created At: 2026-11-22T18:59:50+08:00\nCompleted At: 2026-11-22T18:59:52+08:00\nCreated the following subagent:\n{\n  \"conversationId\": \"child-conv-async-1\",\n  \"logAbsoluteUri\": \"file:///tmp/child-conv-async-1/transcript.jsonl\"\n}\nThe subagent will send you a message when it completes.",
		})
		c.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": "正在并行深度分析，待调研汇总后给出完整对比。"},
		})
		return "end_turn", nil
	}
	peer.mu.Unlock()

	proj, _, err := svc.AddProject("AsyncSubagentRepo", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Engine:    agentproto.EngineAntigravity,
		Model:     "gemini-4-neon",
	})
	if err != nil {
		t.Fatal(err)
	}

	waitStatus := func(want string) agentproto.Session {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			cur, _, ok := svc.Store().FindSession(sess.ID)
			if ok && cur.Status == want {
				return cur
			}
			time.Sleep(10 * time.Millisecond)
		}
		cur, _, _ := svc.Store().FindSession(sess.ID)
		t.Fatalf("timed out waiting for status %q, got %q", want, cur.Status)
		return agentproto.Session{}
	}

	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "compare mobile", agentproto.TurnOptions{}); err != nil {
		t.Fatal(err)
	}
	afterTurn1 := waitStatus("idle")

	// 1. Even though parent end_turn fired with parentBusy=false, the async child DB is still busy:
	//    the subagent MUST stay detached & running, BackgroundTaskCount == 1, HasUnread == false, ActiveTurnCount == 1!
	if afterTurn1.HasUnread {
		t.Fatal("expected HasUnread == false while async child subagent is still running")
	}
	if got := svc.ActiveTurnCount(); got != 1 {
		t.Fatalf("expected ActiveTurnCount() == 1 while async subagent runs, got %d", got)
	}
	idx := svc.Index()
	var parentIdx, childIdx *agentproto.Session
	for i := range idx.Sessions {
		if idx.Sessions[i].ID == sess.ID {
			parentIdx = &idx.Sessions[i]
		}
		if idx.Sessions[i].ActiveNativeThreadID() == "child-conv-async-1" {
			childIdx = &idx.Sessions[i]
		}
	}
	if parentIdx == nil || parentIdx.BackgroundTaskCount != 1 {
		t.Fatalf("expected parent BackgroundTaskCount == 1, got %+v", parentIdx)
	}
	if childIdx == nil || childIdx.ProviderSubagent == nil || childIdx.ProviderSubagent.Status != agentproto.SubagentStatusRunning {
		t.Fatalf("expected live running child subagent session in index, got %+v", childIdx)
	}

	// Verify turn_completed carried CompletedAtMs > 0 and kept the subagent item as kind="subagent", status="running".
	tcDeadline := time.Now().Add(3 * time.Second)
	var tcEvs []agentproto.SessionEvent
	for time.Now().Before(tcDeadline) {
		eventsMu.Lock()
		tcEvs = append([]agentproto.SessionEvent(nil), turnCompletedEvents...)
		eventsMu.Unlock()
		if len(tcEvs) > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(tcEvs) == 0 || tcEvs[0].CompletedAtMs <= 0 || tcEvs[0].BackgroundTaskCount != 1 {
		t.Fatalf("expected turn_completed with CompletedAtMs>0 and BackgroundTaskCount=1, got %+v", tcEvs)
	}
	hyd1, err := svc.HydrateSession(ctx, sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	var subItem *agentproto.TurnItem
	for i := range hyd1.Turns[0].Items {
		if hyd1.Turns[0].Items[i].ID == "call_async_sub_1" {
			subItem = &hyd1.Turns[0].Items[i]
		}
	}
	if subItem == nil || subItem.Kind != "subagent" || subItem.Status != "running" || len(subItem.Subagents) != 1 || subItem.Subagents[0].ThreadID != "child-conv-async-1" {
		t.Fatalf("unexpected hydrated async subagent item: %+v", subItem)
	}

	// 2. Simulate child hitting WAITING(9) approval stall -> watcher must surface SubagentStatusWaiting!
	childStateMu.Lock()
	childState.WaitingApproval = true
	childState.MaxStepIdx = 2
	childStateMu.Unlock()

	deadline := time.Now().Add(3 * time.Second)
	sawWaiting := false
	for time.Now().Before(deadline) {
		eventsMu.Lock()
		for _, ev := range subagentEvents {
			if ev.ItemID == "call_async_sub_1" && ev.Status == agentproto.SubagentStatusWaiting {
				sawWaiting = true
				break
			}
		}
		eventsMu.Unlock()
		if sawWaiting {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !sawWaiting {
		t.Fatal("expected watcher to emit subagent_updated with status=waiting when child stalls at status=9")
	}

	// 3. Child completes -> watcher settles subagent with transcript summary, arms wakeup, and promotes
	//    directly to out-of-turn running turn when parent DB becomes busy!
	parentBusy.Store(true)
	childStateMu.Lock()
	childState.Busy = false
	childState.WaitingApproval = false
	childState.MaxStepIdx = 3
	childStateMu.Unlock()

	waitStatus("running")
	hyd2, err := svc.HydrateSession(ctx, sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	var settledSub *agentproto.TurnItem
	for i := range hyd2.Turns[0].Items {
		if hyd2.Turns[0].Items[i].ID == "call_async_sub_1" {
			settledSub = &hyd2.Turns[0].Items[i]
		}
	}
	if settledSub == nil || settledSub.Status != "completed" || len(settledSub.Subagents) != 1 ||
		settledSub.Subagents[0].Status != agentproto.SubagentStatusCompleted ||
		!strings.Contains(settledSub.Subagents[0].Result, "Found 3 layout differences") {
		t.Fatalf("expected settled subagent with transcript summary, got %+v", settledSub)
	}

	// 4. Out-of-turn synthesis completes cleanly -> HasUnread=true, ActiveTurnCount=0.
	parentBusy.Store(false)
	peerConn.sendUpdate(threadID, map[string]any{
		"sessionUpdate": "agent_message_chunk",
		"content":       map[string]any{"type": "text", "text": "完整对比结论如下。"},
	})
	finalSess := waitStatus("idle")
	if !finalSess.HasUnread {
		t.Fatal("expected final synthesis wakeup to mark session unread")
	}
	if got := svc.ActiveTurnCount(); got != 0 {
		t.Fatalf("expected ActiveTurnCount() == 0 after synthesis completed, got %d", got)
	}
}

func TestAntigravityAsyncInvokeSubagentWithoutRawOutputDetachesFromDB(t *testing.T) {
	prevPoll := agyDetachedSubagentPollInterval
	prevSubBackoff := agyDetachedSubagentBackoffInterval
	prevWaitGrace := agyDetachedSubagentWaitingGrace
	prevWakeupGrace := agyOutOfTurnWakeupGrace
	prevWakeupProbe := agyOutOfTurnWakeupPromoteProbeInterval
	prevPost := agyOutOfTurnPostAnswerSettleDelay
	prevNoAns := agyOutOfTurnNoAnswerSettleDelay
	prevRecheck := agyOutOfTurnBusyRecheckInterval
	prevBusyFn := inspectAntigravityConversationBusyFn
	prevStateFn := inspectAntigravityConversationStateFn
	prevRecordsFn := inspectAntigravitySubagentRecordsFn

	agyDetachedSubagentPollInterval = 20 * time.Millisecond
	agyDetachedSubagentBackoffInterval = 40 * time.Millisecond
	agyDetachedSubagentWaitingGrace = 45 * time.Millisecond
	agyOutOfTurnWakeupGrace = 400 * time.Millisecond
	agyOutOfTurnWakeupPromoteProbeInterval = 25 * time.Millisecond
	agyOutOfTurnPostAnswerSettleDelay = 40 * time.Millisecond
	agyOutOfTurnNoAnswerSettleDelay = 120 * time.Millisecond
	agyOutOfTurnBusyRecheckInterval = 25 * time.Millisecond

	var parentBusy atomic.Bool
	inspectAntigravityConversationBusyFn = func(string, int64) (bool, bool) {
		return parentBusy.Load(), true
	}

	var recordsMu sync.Mutex
	var dbLaunches []AntigravitySubagentLaunch
	inspectAntigravitySubagentRecordsFn = func(string, int64) ([]AntigravitySubagentLaunch, error) {
		recordsMu.Lock()
		defer recordsMu.Unlock()
		return append([]AntigravitySubagentLaunch(nil), dbLaunches...), nil
	}

	var childStateMu sync.Mutex
	childStates := map[string]AntigravityConversationState{
		"child-no-out-1": {Known: true, Busy: true, MaxStepIdx: 1},
		"child-no-out-2": {Known: true, Busy: true, MaxStepIdx: 1},
	}
	inspectAntigravityConversationStateFn = func(dbPath string, _ int64) AntigravityConversationState {
		childStateMu.Lock()
		defer childStateMu.Unlock()
		for id, st := range childStates {
			if strings.Contains(dbPath, id) {
				return st
			}
		}
		return AntigravityConversationState{MaxStepIdx: -1}
	}

	t.Cleanup(func() {
		agyDetachedSubagentPollInterval = prevPoll
		agyDetachedSubagentBackoffInterval = prevSubBackoff
		agyDetachedSubagentWaitingGrace = prevWaitGrace
		agyOutOfTurnWakeupGrace = prevWakeupGrace
		agyOutOfTurnWakeupPromoteProbeInterval = prevWakeupProbe
		agyOutOfTurnPostAnswerSettleDelay = prevPost
		agyOutOfTurnNoAnswerSettleDelay = prevNoAns
		agyOutOfTurnBusyRecheckInterval = prevRecheck
		inspectAntigravityConversationBusyFn = prevBusyFn
		inspectAntigravityConversationStateFn = prevStateFn
		inspectAntigravitySubagentRecordsFn = prevRecordsFn
	})

	ctx := context.Background()
	peer := newMockACPPeer(t)
	var eventsMu sync.Mutex
	var turnCompletedEvents []agentproto.SessionEvent
	svc, _ := setupIsolatedAntigravityService(t, peer, func(ev agentproto.SessionEvent) {
		if ev.Type == "turn_completed" {
			eventsMu.Lock()
			turnCompletedEvents = append(turnCompletedEvents, ev)
			eventsMu.Unlock()
		}
	})
	if _, err := mustAgyDriver(t, svc).configureAuth(ctx, agentproto.AntigravityAuthConfig{
		Method: agentproto.AntigravityAuthGeminiAPIKey,
		APIKey: "AIzaSyAsyncSubagentNoOutTest",
	}); err != nil {
		t.Fatal(err)
	}

	for id, summary := range map[string]string{
		"child-no-out-1": "RPC audit finished with 4 findings.",
		"child-no-out-2": "RemoteView audit finished with 2 findings.",
	} {
		dir := filepath.Join(mustAgyDriver(t, svc).antigravityACPDataDir(), "brain", id, ".system_generated", "logs")
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "transcript.jsonl"), []byte(
			`{"step_index":0,"type":"USER_INPUT","status":"DONE","content":"Audit"}`+"\n"+
				`{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","content":"`+summary+`"}`+"\n",
		), 0600); err != nil {
			t.Fatal(err)
		}
	}

	var peerConn *mockACPPeerConn
	var threadID string
	peer.mu.Lock()
	peer.promptHandler = func(c *mockACPPeerConn, sessionID string, _ []map[string]any) (string, error) {
		peerConn = c
		threadID = sessionID

		// Child 1 is already flushed in trajectory DB when live tool_call_update arrives (no rawInput/rawOutput).
		recordsMu.Lock()
		dbLaunches = []AntigravitySubagentLaunch{{
			ToolCallID:     "call_no_out_1",
			ConversationID: "child-no-out-1",
			Role:           "RPC Auditor",
			Prompt:         "Audit RPC protocols",
		}}
		recordsMu.Unlock()

		c.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "tool_call",
			"toolCallId":    "call_no_out_1",
			"title":         "Run invoke_subagent",
			"kind":          "execute",
			"status":        "in_progress",
		})
		c.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "tool_call_update",
			"toolCallId":    "call_no_out_1",
			"title":         "Run invoke_subagent",
			"kind":          "execute",
			"status":        "completed",
		})

		// Child 2 is NOT in trajectory DB yet during live tool_call_update (simulating WAL flush lag),
		// so its item is prematurely status="completed" until finalizeAntigravityTurnItems inspects DB.
		c.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "tool_call",
			"toolCallId":    "call_no_out_2",
			"title":         "Run invoke_subagent",
			"kind":          "execute",
			"status":        "in_progress",
		})
		c.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "tool_call_update",
			"toolCallId":    "call_no_out_2",
			"title":         "Run invoke_subagent",
			"kind":          "execute",
			"status":        "completed",
		})

		c.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": "正在并行深度扫描，全部回收后输出报告。"},
		})

		// Make child 2 visible in trajectory DB before end_turn completes.
		recordsMu.Lock()
		dbLaunches = append(dbLaunches, AntigravitySubagentLaunch{
			ToolCallID:     "call_no_out_2",
			ConversationID: "child-no-out-2",
			Role:           "RemoteView Auditor",
			Prompt:         "Audit RemoteView media",
		})
		recordsMu.Unlock()

		return "end_turn", nil
	}
	peer.mu.Unlock()

	proj, _, err := svc.AddProject("AsyncSubagentNoOutRepo", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Engine:    agentproto.EngineAntigravity,
		Model:     "gemini-4-neon",
	})
	if err != nil {
		t.Fatal(err)
	}

	waitStatus := func(want string) agentproto.Session {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			cur, _, ok := svc.Store().FindSession(sess.ID)
			if ok && cur.Status == want {
				return cur
			}
			time.Sleep(10 * time.Millisecond)
		}
		cur, _, _ := svc.Store().FindSession(sess.ID)
		t.Fatalf("timed out waiting for status %q, got %q", want, cur.Status)
		return agentproto.Session{}
	}

	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "deep audit", agentproto.TurnOptions{}); err != nil {
		t.Fatal(err)
	}
	afterTurn1 := waitStatus("idle")

	if afterTurn1.HasUnread {
		t.Fatal("expected HasUnread == false while both DB-discovered async subagents are running")
	}
	if got := svc.ActiveTurnCount(); got != 1 {
		t.Fatalf("expected ActiveTurnCount() == 1 while async subagents run, got %d", got)
	}

	idx := svc.Index()
	var parentIdx *agentproto.Session
	childrenByThread := make(map[string]*agentproto.Session)
	for i := range idx.Sessions {
		sItem := &idx.Sessions[i]
		if sItem.ID == sess.ID {
			parentIdx = sItem
		}
		if tid := sItem.ActiveNativeThreadID(); tid == "child-no-out-1" || tid == "child-no-out-2" {
			childrenByThread[tid] = sItem
		}
	}
	if parentIdx == nil || parentIdx.BackgroundTaskCount != 2 {
		t.Fatalf("expected parent BackgroundTaskCount == 2, got %+v", parentIdx)
	}
	for tid, wantTitle := range map[string]string{
		"child-no-out-1": "RPC Auditor",
		"child-no-out-2": "RemoteView Auditor",
	} {
		child := childrenByThread[tid]
		if child == nil || child.ProviderSubagent == nil || child.ProviderSubagent.Status != agentproto.SubagentStatusRunning {
			t.Fatalf("expected running child session for %s, got %+v", tid, child)
		}
		if child.Title != wantTitle || child.ProviderSubagent.Role != wantTitle {
			t.Fatalf("expected child %s title/role %q (replacing placeholder), got title=%q role=%q", tid, wantTitle, child.Title, child.ProviderSubagent.Role)
		}
	}

	hyd1, err := svc.HydrateSession(ctx, sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	itemsByID := make(map[string]agentproto.TurnItem)
	for _, it := range hyd1.Turns[0].Items {
		itemsByID[it.ID] = it
	}
	for callID, wantThread := range map[string]string{
		"call_no_out_1": "child-no-out-1",
		"call_no_out_2": "child-no-out-2",
	} {
		it, ok := itemsByID[callID]
		if !ok || it.Kind != "subagent" || it.Status != "running" || len(it.Subagents) != 1 ||
			it.Subagents[0].ThreadID != wantThread || it.Subagents[0].Status != agentproto.SubagentStatusRunning {
			t.Fatalf("expected running hydrated subagent item for %s -> %s, got %+v", callID, wantThread, it)
		}
	}

	// Child 1 settles while child 2 still runs: BackgroundTaskCount drops to 1, session stays non-unread.
	childStateMu.Lock()
	childStates["child-no-out-1"] = AntigravityConversationState{Known: true, Busy: false, MaxStepIdx: 2}
	childStateMu.Unlock()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if svc.BackgroundTaskStateForSession(sess.ID).Count == 1 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if got := svc.BackgroundTaskStateForSession(sess.ID).Count; got != 1 {
		t.Fatalf("expected BackgroundTaskCount == 1 after first child completed, got %d", got)
	}
	if cur, _, _ := svc.Store().FindSession(sess.ID); cur.HasUnread {
		t.Fatal("expected HasUnread == false while second async subagent is still running")
	}

	// Child 2 settles and parent DB wakes up -> promotes to out-of-turn synthesis.
	parentBusy.Store(true)
	childStateMu.Lock()
	childStates["child-no-out-2"] = AntigravityConversationState{Known: true, Busy: false, MaxStepIdx: 2}
	childStateMu.Unlock()

	waitStatus("running")
	parentBusy.Store(false)
	peerConn.sendUpdate(threadID, map[string]any{
		"sessionUpdate": "agent_message_chunk",
		"content":       map[string]any{"type": "text", "text": "全部子任务已回收，完整调研报告如下。"},
	})
	finalSess := waitStatus("idle")
	if !finalSess.HasUnread {
		t.Fatal("expected HasUnread == true after final synthesis completed")
	}
	if got := svc.ActiveTurnCount(); got != 0 {
		t.Fatalf("expected ActiveTurnCount() == 0 after synthesis completed, got %d", got)
	}
	if len(turnCompletedEvents) == 0 || turnCompletedEvents[0].BackgroundTaskCount != 2 || !turnCompletedEvents[0].WillContinue {
		t.Fatalf("expected initial turn_completed with BackgroundTaskCount=2 and WillContinue=true, got %+v", turnCompletedEvents)
	}
}

func TestAntigravityOutOfTurnCompletedWhileBusyArmsPendingWakeupAndProjectsRunning(t *testing.T) {
	prevWakeupGrace := agyOutOfTurnWakeupGrace
	prevWakeupProbe := agyOutOfTurnWakeupPromoteProbeInterval
	prevPostAnswer := agyOutOfTurnPostAnswerSettleDelay
	prevNoAnswer := agyOutOfTurnNoAnswerSettleDelay
	prevInspectBusy := inspectAntigravityConversationBusyFn
	prevInspectOutcome := inspectAntigravityTurnOutcomeFn
	agyOutOfTurnWakeupGrace = 400 * time.Millisecond
	agyOutOfTurnWakeupPromoteProbeInterval = 25 * time.Millisecond
	// Long enough that the test flips forceBusyOnFinalize before the monitor asks.
	agyOutOfTurnPostAnswerSettleDelay = 500 * time.Millisecond
	agyOutOfTurnNoAnswerSettleDelay = 500 * time.Millisecond
	defer func() {
		agyOutOfTurnWakeupGrace = prevWakeupGrace
		agyOutOfTurnWakeupPromoteProbeInterval = prevWakeupProbe
		agyOutOfTurnPostAnswerSettleDelay = prevPostAnswer
		agyOutOfTurnNoAnswerSettleDelay = prevNoAnswer
		inspectAntigravityConversationBusyFn = prevInspectBusy
		inspectAntigravityTurnOutcomeFn = prevInspectOutcome
	}()

	var busySeq atomic.Int32
	var forceBusyOnFinalize atomic.Bool
	inspectAntigravityConversationBusyFn = func(_ string, _ int64) (bool, bool) {
		if forceBusyOnFinalize.Load() {
			// First call from runAntigravityOutOfTurnMonitor returns false so the out-of-turn
			// turn begins finalizing; the second call from finalizeAntigravityTurnItems returns
			// true (simulating a back-to-back wakeup queued right as the out-of-turn settled).
			if busySeq.Add(1) == 1 {
				return false, true
			}
			return true, true
		}
		return false, true
	}
	inspectAntigravityTurnOutcomeFn = func(_ string, _ int64, _ string, _ time.Time) *AntigravityTurnErrorOutcome {
		return nil
	}

	ctx := context.Background()
	peer := newMockACPPeer(t)
	var eventsMu sync.Mutex
	var turnCompleted []agentproto.SessionEvent
	svc, _ := setupIsolatedAntigravityService(t, peer, func(ev agentproto.SessionEvent) {
		if ev.Type == "turn_completed" {
			eventsMu.Lock()
			turnCompleted = append(turnCompleted, ev)
			eventsMu.Unlock()
		}
	})
	if _, err := mustAgyDriver(t, svc).configureAuth(ctx, agentproto.AntigravityAuthConfig{
		Method: agentproto.AntigravityAuthGeminiAPIKey,
		APIKey: "AIzaSyOutOfTurnBusyTest",
	}); err != nil {
		t.Fatal(err)
	}
	var peerConn *mockACPPeerConn
	var threadID string
	peer.mu.Lock()
	peer.promptHandler = func(c *mockACPPeerConn, sessionID string, _ []map[string]any) (string, error) {
		peerConn = c
		threadID = sessionID
		c.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "tool_call",
			"toolCallId":    "call_oot_bg_1",
			"title":         "go test .",
			"kind":          "execute",
			"status":        "in_progress",
			"rawInput":      map[string]any{"CommandLine": "go test ."},
		})
		c.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": "Waiting for background test."},
		})
		return "end_turn", nil
	}
	peer.mu.Unlock()

	proj, _, err := svc.AddProject("OutOfTurnBusyRepo", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Engine:    agentproto.EngineAntigravity,
		Model:     "gemini-4-carbon",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "run tests", agentproto.TurnOptions{}); err != nil {
		t.Fatal(err)
	}

	// Wait for Turn 1 to finish foreground prompt with detached background command.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		cur, _, _ := svc.Store().FindSession(sess.ID)
		if cur.Status == "idle" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	idx1 := svc.Index()
	if len(idx1.Sessions) != 1 || idx1.Sessions[0].Status != "running" || idx1.Sessions[0].BackgroundTaskCount != 1 {
		t.Fatalf("expected projected Status=running and BackgroundTaskCount=1 after turn 1, got %+v", idx1.Sessions)
	}
	hyd1, err := svc.HydrateSession(ctx, sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if hyd1.Session.Status != "running" || hyd1.Session.BackgroundTaskCount != 1 {
		t.Fatalf("expected HydrateSession Status=running and BackgroundTaskCount=1, got %+v", hyd1.Session)
	}

	// Settle detached command and open an out-of-turn wakeup turn, then flip DB busy on finalize.
	peerConn.sendUpdate(threadID, map[string]any{
		"sessionUpdate": "tool_call_update",
		"toolCallId":    "call_oot_bg_1",
		"status":        "completed",
		"kind":          "execute",
		"rawOutput":     map[string]any{"combinedOutput": "PASS\n", "exitCode": 0},
	})
	peerConn.sendUpdate(threadID, map[string]any{
		"sessionUpdate": "agent_message_chunk",
		"content":       map[string]any{"type": "text", "text": "Checking next step."},
	})
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		cur, _, _ := svc.Store().FindSession(sess.ID)
		if cur.Status == "running" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	forceBusyOnFinalize.Store(true)

	// Wait until the out-of-turn turn emits turn_completed; it must carry WillContinue=true
	// and BackgroundWakeupPending=true (and projected Index status must remain "running").
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		eventsMu.Lock()
		n := len(turnCompleted)
		eventsMu.Unlock()
		if n >= 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	eventsMu.Lock()
	tc := append([]agentproto.SessionEvent(nil), turnCompleted...)
	eventsMu.Unlock()
	if len(tc) < 2 {
		t.Fatalf("expected at least 2 turn_completed events, got %+v", tc)
	}
	if !tc[0].WillContinue || tc[0].BackgroundTaskCount != 1 {
		t.Fatalf("expected turn 1 turn_completed WillContinue=true BackgroundTaskCount=1, got %+v", tc[0])
	}
	if !tc[1].WillContinue || !tc[1].BackgroundWakeupPending {
		t.Fatalf("expected out-of-turn turn_completed while convBusy to arm BackgroundWakeupPending & WillContinue, got %+v", tc[1])
	}
	idx2 := svc.Index()
	if len(idx2.Sessions) != 1 || idx2.Sessions[0].Status != "running" {
		t.Fatalf("expected projected Status=running after out-of-turn armed pendingWakeup, got %+v", idx2.Sessions)
	}
}

func TestInspectAntigravityConversationState_SummaryKilledAndIdleOverridesToolBusy(t *testing.T) {
	if _, err := exec.LookPath("sqlite3"); err != nil {
		t.Skip("sqlite3 CLI not available")
	}
	if agyDetachedCommandMaxDuration != 45*time.Minute {
		t.Fatalf("agyDetachedCommandMaxDuration = %v, want 45m", agyDetachedCommandMaxDuration)
	}

	root := t.TempDir()
	convDir := filepath.Join(root, "conversations")
	if err := os.MkdirAll(convDir, 0o755); err != nil {
		t.Fatal(err)
	}
	convID := "eabf37eb-72d1-4a16-97d1-ee25e056fa9e"
	childDB := filepath.Join(convDir, convID+".db")
	sumDB := filepath.Join(root, "conversation_summaries.db")

	plannerWithTool := encodeTestProtoFieldBytes(
		agyProtoPlannerResponse,
		encodeTestProtoFieldBytes(agyProtoPlannerToolCalls, []byte("tc-1")),
	)
	sqlSteps := fmt.Sprintf(
		"CREATE TABLE steps (idx INTEGER PRIMARY KEY, step_type INTEGER NOT NULL DEFAULT 0, status INTEGER NOT NULL DEFAULT 0, step_payload BLOB);\n"+
			"INSERT INTO steps (idx, step_type, status, step_payload) VALUES (0, %d, 3, X'%x');\n"+
			"INSERT INTO steps (idx, step_type, status, step_payload) VALUES (1, 132, 3, X'');\n",
		agyPlannerResponseStepType, plannerWithTool,
	)
	if out, err := exec.Command("sqlite3", childDB, sqlSteps).CombinedOutput(); err != nil {
		t.Fatalf("sqlite3 childDB: %v (%s)", err, string(out))
	}

	// Without conversation_summaries.db, a trailing tool-calling planner step remains Busy.
	st := InspectAntigravityConversationState(childDB, -1)
	if !st.Known || !st.Busy || st.Killed || st.MaxStepIdx != 1 {
		t.Fatalf("without summary DB: got %+v, want Known=true Busy=true Killed=false MaxStepIdx=1", st)
	}

	writeSummary := func(stepCount int, status string, notFullyIdle, killed int) {
		t.Helper()
		q := fmt.Sprintf(
			"PRAGMA journal_mode=WAL;\n"+
				"CREATE TABLE IF NOT EXISTS conversation_summaries (conversation_id TEXT PRIMARY KEY, step_count INTEGER NOT NULL DEFAULT 0, status TEXT NOT NULL DEFAULT '', not_fully_idle NUMERIC NOT NULL DEFAULT 0, killed NUMERIC NOT NULL DEFAULT 0);\n"+
				"INSERT OR REPLACE INTO conversation_summaries (conversation_id, step_count, status, not_fully_idle, killed) VALUES ('%s', %d, '%s', %d, %d);\n",
			convID, stepCount, status, notFullyIdle, killed,
		)
		if out, err := exec.Command("sqlite3", sumDB, q).CombinedOutput(); err != nil {
			t.Fatalf("sqlite3 sumDB: %v (%s)", err, string(out))
		}
	}

	// Still running in summary DB -> stays Busy.
	writeSummary(2, "CASCADE_RUN_STATUS_RUNNING", 1, 0)
	if got := InspectAntigravityConversationState(childDB, -1); !got.Known || !got.Busy || got.Killed {
		t.Fatalf("running summary: got %+v, want Busy=true Killed=false", got)
	}

	// Stale summary DB (step_count < MaxStepIdx+1) must NOT override a newer step as idle.
	writeSummary(1, "CASCADE_RUN_STATUS_IDLE", 0, 0)
	if got := InspectAntigravityConversationState(childDB, -1); !got.Known || !got.Busy || got.Killed {
		t.Fatalf("stale idle summary: got %+v, want Busy=true", got)
	}

	// Killed in summary DB covering latest step -> settles as Killed (interrupted) and not Busy.
	writeSummary(2, "CASCADE_RUN_STATUS_IDLE", 0, 1)
	if got := InspectAntigravityConversationState(childDB, -1); !got.Known || got.Busy || !got.Killed || got.Failed {
		t.Fatalf("killed summary: got %+v, want Known=true Busy=false Killed=true Failed=false", got)
	}

	// Cleanly IDLE (not_fully_idle=0, not killed) covering latest step -> settles as not Busy.
	writeSummary(2, "CASCADE_RUN_STATUS_IDLE", 0, 0)
	if got := InspectAntigravityConversationState(childDB, -1); !got.Known || got.Busy || got.Killed || got.Failed {
		t.Fatalf("idle summary: got %+v, want Known=true Busy=false Killed=false Failed=false", got)
	}

	// Killed before writing any steps to childDB -> still recognized as Known & Killed.
	missingDB := filepath.Join(convDir, "11111111-2222-3333-4444-555555555555.db")
	qMissing := "INSERT OR REPLACE INTO conversation_summaries (conversation_id, step_count, status, not_fully_idle, killed) VALUES ('11111111-2222-3333-4444-555555555555', 0, 'CASCADE_RUN_STATUS_IDLE', 0, 1);\n"
	if out, err := exec.Command("sqlite3", sumDB, qMissing).CombinedOutput(); err != nil {
		t.Fatalf("sqlite3 sumDB missing: %v (%s)", err, string(out))
	}
	if got := InspectAntigravityConversationState(missingDB, -1); !got.Known || got.Busy || !got.Killed {
		t.Fatalf("killed before child DB exists: got %+v, want Known=true Busy=false Killed=true", got)
	}
}

func TestAntigravityDetachedSubagentWatcherSettlesKilledSubagentImmediately(t *testing.T) {
	prevPoll := agyDetachedSubagentPollInterval
	prevStateFn := inspectAntigravityConversationStateFn
	prevWakeupGrace := agyOutOfTurnWakeupGrace
	agyDetachedSubagentPollInterval = 20 * time.Millisecond
	agyOutOfTurnWakeupGrace = 5 * time.Second
	t.Cleanup(func() {
		agyDetachedSubagentPollInterval = prevPoll
		inspectAntigravityConversationStateFn = prevStateFn
		agyOutOfTurnWakeupGrace = prevWakeupGrace
	})

	var killed atomic.Bool
	inspectAntigravityConversationStateFn = func(dbPath string, _ int64) AntigravityConversationState {
		if strings.Contains(dbPath, "child-killed-1") {
			if killed.Load() {
				return AntigravityConversationState{Known: true, Busy: false, Killed: true, MaxStepIdx: 117}
			}
			return AntigravityConversationState{Known: true, Busy: true, MaxStepIdx: 117}
		}
		return AntigravityConversationState{MaxStepIdx: -1}
	}

	peer := newMockACPPeer(t)
	var evMu sync.Mutex
	var lastSubEv *agentproto.SessionEvent
	svc, _ := setupIsolatedAntigravityService(t, peer, func(ev agentproto.SessionEvent) {
		if ev.Type == "subagent_updated" && ev.ItemID == "call_killed_sub_1" {
			cp := ev
			evMu.Lock()
			lastSubEv = &cp
			evMu.Unlock()
		}
	})
	drv := mustAgyDriver(t, svc)

	proj, _, err := svc.AddProject("KilledSubagentRepo", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	parentSess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Engine:    agentproto.EngineAntigravity,
		Model:     "gemini-4-carbon",
	})
	if err != nil {
		t.Fatal(err)
	}

	nowMs := time.Now().UnixMilli()
	subItem := agentproto.TurnItem{
		ID:          "call_killed_sub_1",
		Kind:        "subagent",
		ToolName:    "invoke_subagent",
		Text:        "Kong Remote Desktop Auditor",
		Status:      "running",
		StartedAtMs: nowMs,
		Subagents: []agentproto.SubagentStateMeta{{
			SubagentID:  "antigravity:child-killed-1",
			ThreadID:    "child-killed-1",
			Role:        "Kong Remote Desktop Auditor",
			Title:       "Kong Remote Desktop Auditor",
			Origin:      agentproto.SubagentOriginProviderNative,
			Status:      agentproto.SubagentStatusRunning,
			StartedAtMs: nowMs,
		}},
	}
	drv.syncAntigravitySubagentSessions(parentSess.ID, "parent-killed-thread", "turn-killed-1", nowMs, &subItem)
	childSessID := subItem.Subagents[0].SessionID
	if childSessID == "" {
		t.Fatal("expected child subagent session ID to be created")
	}

	ref := &agyDetachedToolRef{
		sessionID:     parentSess.ID,
		threadID:      "parent-killed-thread",
		turnID:        "turn-killed-1",
		toolCallID:    subItem.ID,
		dbPath:        filepath.Join(t.TempDir(), "conversations", "parent-killed-thread.db"),
		preStepIdx:    10,
		asyncSubagent: true,
		startedAt:     time.Now(),
		lastOutputAt:  time.Now(),
		item:          subItem,
	}
	drv.agy.rt.mu.Lock()
	if drv.agy.rt.client == nil {
		drv.agy.rt.client = &agyACPClient{}
		t.Cleanup(func() {
			drv.agy.rt.mu.Lock()
			drv.agy.rt.client = nil
			drv.agy.rt.mu.Unlock()
		})
	}
	if drv.agy.rt.detachedTools == nil {
		drv.agy.rt.detachedTools = make(map[string]map[string]*agyDetachedToolRef)
	}
	drv.agy.rt.detachedTools[ref.threadID] = map[string]*agyDetachedToolRef{ref.toolCallID: ref}
	drv.agy.rt.mu.Unlock()
	drv.startAntigravityDetachedSubagentWatcher(ref)

	if bg := drv.BackgroundStateForSession(parentSess.ID, time.Now()); bg.Count != 1 {
		t.Fatalf("expected active background Count=1 before kill, got %+v", bg)
	}

	killed.Store(true)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		bg := drv.BackgroundStateForSession(parentSess.ID, time.Now())
		if bg.Count == 0 && !bg.WakeupPending {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	bg := drv.BackgroundStateForSession(parentSess.ID, time.Now())
	if bg.Count != 0 || bg.WakeupPending {
		t.Fatalf("expected killed subagent to clear background state immediately without pending wakeup, got %+v", bg)
	}
	childSess, _, found := svc.Store().FindSession(childSessID)
	if !found || childSess.ProviderSubagent == nil || childSess.ProviderSubagent.Status != agentproto.SubagentStatusInterrupted {
		t.Fatalf("expected child subagent session status=interrupted, got found=%v sess=%+v", found, childSess)
	}
	evMu.Lock()
	gotEv := lastSubEv
	evMu.Unlock()
	if gotEv == nil || gotEv.Status != agentproto.SubagentStatusInterrupted {
		t.Fatalf("expected subagent_updated event status=interrupted, got %+v", gotEv)
	}
}

func TestInspectAntigravityToolStepStatusAndDetachedCommandFallback(t *testing.T) {
	if _, err := exec.LookPath("sqlite3"); err != nil {
		t.Skip("sqlite3 CLI not available")
	}

	root := t.TempDir()
	convDir := filepath.Join(root, "conversations")
	if err := os.MkdirAll(convDir, 0o755); err != nil {
		t.Fatal(err)
	}
	convID := "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
	dbPath := filepath.Join(convDir, convID+".db")
	sumDB := filepath.Join(root, "conversation_summaries.db")

	toolMeta := encodeTestProtoFieldBytes(
		agyProtoMetaToolCall,
		encodeTestProtoFieldBytes(1, []byte("call_bg_cmd_1")),
	)
	taskDetails := []byte("task-log-placeholder")
	sqlInit := fmt.Sprintf(
		"CREATE TABLE steps (idx INTEGER PRIMARY KEY, step_type INTEGER NOT NULL DEFAULT 0, status INTEGER NOT NULL DEFAULT 0, metadata BLOB, task_details BLOB);\n"+
			"INSERT INTO steps (idx, step_type, status, metadata, task_details) VALUES (1, 132, 2, X'%x', X'%x');\n",
		toolMeta, taskDetails,
	)
	if out, err := exec.Command("sqlite3", dbPath, sqlInit).CombinedOutput(); err != nil {
		t.Fatalf("sqlite3 init: %v (%s)", err, string(out))
	}

	// Active step without summary DB -> running and not settled.
	if running := InspectAntigravityRunningBackgroundTools(dbPath, 0); !running["call_bg_cmd_1"] {
		t.Fatalf("expected call_bg_cmd_1 running, got %+v", running)
	}
	if _, settled := InspectAntigravityToolStepStatus(dbPath, 0, "call_bg_cmd_1", true); settled {
		t.Fatal("expected active step without summary DB not settled")
	}

	// Summary DB reports killed=1 -> RunningBackgroundTools returns nil and ToolStepStatus returns interrupted.
	qKilled := fmt.Sprintf(
		"PRAGMA journal_mode=WAL;\n"+
			"CREATE TABLE IF NOT EXISTS conversation_summaries (conversation_id TEXT PRIMARY KEY, step_count INTEGER NOT NULL DEFAULT 0, status TEXT NOT NULL DEFAULT '', not_fully_idle NUMERIC NOT NULL DEFAULT 0, killed NUMERIC NOT NULL DEFAULT 0);\n"+
			"INSERT OR REPLACE INTO conversation_summaries (conversation_id, step_count, status, not_fully_idle, killed) VALUES ('%s', 2, 'CASCADE_RUN_STATUS_IDLE', 0, 1);\n",
		convID,
	)
	if out, err := exec.Command("sqlite3", sumDB, qKilled).CombinedOutput(); err != nil {
		t.Fatalf("sqlite3 sumDB: %v (%s)", err, string(out))
	}
	if running := InspectAntigravityRunningBackgroundTools(dbPath, 0); len(running) != 0 {
		t.Fatalf("expected killed conversation to report no running bg tools, got %+v", running)
	}
	if st, settled := InspectAntigravityToolStepStatus(dbPath, 0, "call_bg_cmd_1", true); !settled || st != "interrupted" {
		t.Fatalf("expected interrupted from killed summary, got (%q, %v)", st, settled)
	}
	// Daemon commands (allowSummaryIdle=false) must not be settled solely by summary IDLE.
	if _, settled := InspectAntigravityToolStepStatus(dbPath, 0, "call_bg_cmd_1", false); settled {
		t.Fatal("expected allowSummaryIdle=false to ignore summary kill/idle for active step")
	}

	// Explicit step transition to DONE (3) settles even when allowSummaryIdle=false.
	if out, err := exec.Command("sqlite3", dbPath, "UPDATE steps SET status = 3 WHERE idx = 1;").CombinedOutput(); err != nil {
		t.Fatalf("sqlite3 update: %v (%s)", err, string(out))
	}
	if st, settled := InspectAntigravityToolStepStatus(dbPath, 0, "call_bg_cmd_1", false); !settled || st != "completed" {
		t.Fatalf("expected completed from step status=3, got (%q, %v)", st, settled)
	}

	// Verify detached log tailer settles via DB fallback and skips pendingWakeup on interrupted.
	prevStepFn := inspectAntigravityToolStepStatusFn
	prevWakeup := agyOutOfTurnWakeupGrace
	agyOutOfTurnWakeupGrace = 5 * time.Second
	inspectAntigravityToolStepStatusFn = func(string, int64, string, bool) (string, bool) {
		return "interrupted", true
	}
	t.Cleanup(func() {
		inspectAntigravityToolStepStatusFn = prevStepFn
		agyOutOfTurnWakeupGrace = prevWakeup
	})

	peer := newMockACPPeer(t)
	svc, _ := setupIsolatedAntigravityService(t, peer, nil)
	drv := mustAgyDriver(t, svc)
	proj, _, err := svc.AddProject("DetachedCmdFallbackRepo", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Engine:    agentproto.EngineAntigravity,
		Model:     "gemini-4-carbon",
	})
	if err != nil {
		t.Fatal(err)
	}
	ref := &agyDetachedToolRef{
		sessionID:    sess.ID,
		threadID:     "cmd-fallback-thread",
		turnID:       "turn-cmd-1",
		toolCallID:   "call_bg_cmd_1",
		dbPath:       dbPath,
		preStepIdx:   0,
		startedAt:    time.Now(),
		lastOutputAt: time.Now(),
		item:         agentproto.TurnItem{ID: "call_bg_cmd_1", Kind: "command", Status: "running", Command: "sleep 999"},
	}
	drv.agy.rt.mu.Lock()
	if drv.agy.rt.client == nil {
		drv.agy.rt.client = &agyACPClient{}
		t.Cleanup(func() {
			drv.agy.rt.mu.Lock()
			drv.agy.rt.client = nil
			drv.agy.rt.mu.Unlock()
		})
	}
	drv.agy.rt.detachedTools = map[string]map[string]*agyDetachedToolRef{
		ref.threadID: {ref.toolCallID: ref},
	}
	drv.agy.rt.mu.Unlock()

	keepGoing, _ := drv.pollAntigravityDetachedLogOnce(&agyDetachedLogTailState{
		ref: ref, sessionID: ref.sessionID, threadID: ref.threadID, turnID: ref.turnID,
		toolCallID: ref.toolCallID, dbPath: ref.dbPath, preStepIdx: ref.preStepIdx, interval: time.Second,
	})
	if keepGoing {
		t.Fatal("expected pollAntigravityDetachedLogOnce to stop after DB settlement")
	}
	if bg := drv.BackgroundStateForSession(sess.ID, time.Now()); bg.Count != 0 || bg.WakeupPending {
		t.Fatalf("expected interrupted detached command to clear bg count without pending wakeup, got %+v", bg)
	}
}

func TestAntigravityDetachedSubagentWatcherStallWarningAndUnboundSettle(t *testing.T) {
	prevPoll := agyDetachedSubagentPollInterval
	prevStateFn := inspectAntigravityConversationStateFn
	prevStallFn := agyDetachedStallPolicyFn
	prevGrace := agyDetachedSubagentSpawnGrace
	agyDetachedSubagentPollInterval = 20 * time.Millisecond
	agyDetachedSubagentSpawnGrace = 30 * time.Millisecond
	agyDetachedStallPolicyFn = func(resourcediag.SessionActivity, bool) (time.Duration, time.Duration, string) {
		return 40 * time.Millisecond, 250 * time.Millisecond, agentproto.StallKindSilentOutput
	}
	inspectAntigravityConversationStateFn = func(dbPath string, _ int64) AntigravityConversationState {
		if strings.Contains(dbPath, "child-stalled-1") {
			return AntigravityConversationState{Known: true, Busy: true, MaxStepIdx: 12}
		}
		return AntigravityConversationState{MaxStepIdx: -1}
	}
	t.Cleanup(func() {
		agyDetachedSubagentPollInterval = prevPoll
		inspectAntigravityConversationStateFn = prevStateFn
		agyDetachedStallPolicyFn = prevStallFn
		agyDetachedSubagentSpawnGrace = prevGrace
	})

	peer := newMockACPPeer(t)
	svc, _ := setupIsolatedAntigravityService(t, peer, nil)
	drv := mustAgyDriver(t, svc)
	proj, _, err := svc.AddProject("SubagentStallRepo", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	parentSess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Engine:    agentproto.EngineAntigravity,
		Model:     "gemini-4-carbon",
	})
	if err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	nowMs := now.UnixMilli()
	subItem := agentproto.TurnItem{
		ID:          "call_stalled_sub_1",
		Kind:        "subagent",
		ToolName:    "invoke_subagent",
		Text:        "Stalled Researcher",
		Status:      "running",
		StartedAtMs: nowMs,
		Subagents: []agentproto.SubagentStateMeta{{
			SubagentID:  "antigravity:child-stalled-1",
			ThreadID:    "child-stalled-1",
			Role:        "Stalled Researcher",
			Title:       "Stalled Researcher",
			Origin:      agentproto.SubagentOriginProviderNative,
			Status:      agentproto.SubagentStatusRunning,
			StartedAtMs: nowMs,
		}},
	}
	ref := &agyDetachedToolRef{
		sessionID: parentSess.ID, threadID: "parent-stall-thread", turnID: "turn-stall-1",
		toolCallID: subItem.ID, dbPath: filepath.Join(t.TempDir(), "conversations", "parent-stall-thread.db"),
		asyncSubagent: true, startedAt: now, lastOutputAt: now, item: subItem,
	}
	drv.agy.rt.mu.Lock()
	if drv.agy.rt.client == nil {
		drv.agy.rt.client = &agyACPClient{}
		t.Cleanup(func() {
			drv.agy.rt.mu.Lock()
			drv.agy.rt.client = nil
			drv.agy.rt.mu.Unlock()
		})
	}
	drv.agy.rt.detachedTools = map[string]map[string]*agyDetachedToolRef{
		ref.threadID: {ref.toolCallID: ref},
	}
	drv.agy.rt.mu.Unlock()
	drv.startAntigravityDetachedSubagentWatcher(ref)

	// Wait for stall warning to surface before timeout.
	deadline := time.Now().Add(2 * time.Second)
	var warned bool
	for time.Now().Before(deadline) {
		bg := drv.BackgroundStateForSession(parentSess.ID, time.Now())
		if bg.StalledSinceMs > 0 && bg.Stall != nil {
			warned = true
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !warned {
		t.Fatal("expected stalled detached subagent to surface stall warning")
	}

	// Wait for stall timeout to auto-settle the stalled subagent.
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		bg := drv.BackgroundStateForSession(parentSess.ID, time.Now())
		if bg.Count == 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if bg := drv.BackgroundStateForSession(parentSess.ID, time.Now()); bg.Count != 0 {
		t.Fatalf("expected stalled detached subagent to auto-stop, got %+v", bg)
	}

	// Unbound subagent (empty ThreadID) must settle after spawn grace instead of waiting 45m.
	unboundItem := agentproto.TurnItem{
		ID: "call_unbound_1", Kind: "subagent", Status: "running",
		StartedAtMs: time.Now().Add(-time.Second).UnixMilli(),
		Subagents:   []agentproto.SubagentStateMeta{{Role: "Orphan", Status: agentproto.SubagentStatusRunning, StartedAtMs: time.Now().Add(-time.Second).UnixMilli()}},
	}
	ts := agyWatcherTickState{
		sessionID: parentSess.ID, threadID: "parent-stall-thread", turnID: "turn-stall-1",
		toolCallID: unboundItem.ID, waitingSince: map[string]time.Time{}, waitingStep: map[string]int64{},
		progressStep: map[string]int64{}, progressAt: map[string]time.Time{},
	}
	drv.evaluateAntigravityWatcherChildren(ts, &unboundItem, time.Now().Add(-time.Second), time.Time{}, time.Now())
	if unboundItem.Status != agentproto.SubagentStatusCompleted {
		t.Fatalf("expected unbound subagent past spawn grace to settle completed, got %q", unboundItem.Status)
	}
}
