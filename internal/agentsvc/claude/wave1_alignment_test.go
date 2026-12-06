package claude

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kilingzhang/claude-sdk-go/protocol"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
)

func TestWave1PendingSubagentBufferingStopHookAndHeldWake(t *testing.T) {
	tmpCfg := t.TempDir()
	projDir := t.TempDir()
	svc, err := agentsvc.New(agentsvc.Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatalf("agentsvc.New: %v", err)
	}
	defer func() { _ = svc.Close() }()

	drv := NewDriver(Options{
		Service:          svc,
		DefaultConfigDir: tmpCfg,
		ExecutablePath:   "/fake/claude",
	})
	svc.RegisterDriver(drv)
	proj, _, err := svc.AddProject("Wave1Proj", projDir)
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID:   proj.ID,
		Title:       "Wave1 Root",
		Engine:      agentproto.EngineClaude,
		RuntimeMode: agentproto.RuntimeModeFullAccess,
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	var (
		mu     sync.Mutex
		events []agentproto.SessionEvent
	)
	cs := &Session{
		driver:             drv,
		sessionID:          sess.ID,
		providerInstanceID: "claude:default",
		cwd:                projDir,
		nativeThreadID:     "native-wave1-root",
		onEvent: func(ev agentproto.SessionEvent) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
		},
	}
	cs.mu.Lock()
	cs.turn.activeTurnID = "turn-w1"
	cs.mu.Unlock()

	// 1. Register pending subagent launch from assistant tool_use.
	cs.handleAssistantFrame(protocol.AssistantEvent{
		MetaData: protocol.FrameMeta{SessionID: "native-wave1-root"},
		Message: protocol.AssistantMessage{
			ID:    "msg-root-1",
			Model: "claude-sonnet-4-6",
			Content: []protocol.ContentBlock{
				{
					Type:  "tool_use",
					ID:    "toolu_pending_sub",
					Name:  "Agent",
					Input: json.RawMessage(`{"subagent_type":"Explore","description":"Early frame test","prompt":"go"}`),
				},
			},
		},
	})

	// 2. Early subagent frame arrives BEFORE task_started: must buffer without leaking to root or delta.
	cs.handleSubagentAssistantFrame("toolu_pending_sub", "early-sub-msg-1", "claude-haiku-4-5", []protocol.ContentBlock{
		{Type: "text", Text: "Buffered early subagent insight"},
	})

	mu.Lock()
	for _, ev := range events {
		if strings.Contains(ev.Delta, "Buffered early subagent insight") {
			mu.Unlock()
			t.Fatalf("early subagent frame leaked before task_started: %+v", ev)
		}
	}
	mu.Unlock()

	// 3. Emit task_started for toolu_pending_sub -> buffered frame must replay into child session transcript.
	cs.handleTaskStartedFrame("turn-w1", "native-wave1-root", protocol.TaskStartedFrame{
		TaskID:      "task-sub-1",
		ToolUseID:   "toolu_pending_sub",
		TaskType:    "local_agent",
		Description: "Early frame test",
	})

	deadline := time.Now().Add(2 * time.Second)
	var childSess agentproto.Session
	var foundChild bool
	for time.Now().Before(deadline) {
		for _, candidate := range svc.Index().Sessions {
			if candidate.ProviderSubagent != nil && candidate.ProviderSubagent.SubagentID == "claude:task-sub-1" {
				childSess = candidate
				foundChild = true
				break
			}
		}
		if foundChild {
			hyd, hErr := svc.HydrateSession(context.Background(), childSess.ID)
			if hErr == nil && len(hyd.Turns) > 0 {
				matched := false
				for _, it := range hyd.Turns[0].Items {
					if strings.Contains(it.Text, "Buffered early subagent insight") {
						matched = true
						break
					}
				}
				if matched {
					break
				}
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !foundChild {
		t.Fatal("expected child subagent session created")
	}
	hyd, err := svc.HydrateSession(context.Background(), childSess.ID)
	sawReplayed := false
	if err == nil && len(hyd.Turns) > 0 {
		for _, it := range hyd.Turns[0].Items {
			if strings.Contains(it.Text, "Buffered early subagent insight") {
				sawReplayed = true
				break
			}
		}
	}
	if !sawReplayed {
		t.Fatalf("expected replayed early subagent frame in child transcript, got turns=%+v err=%v", hyd.Turns, err)
	}

	// 4. Stop hook synthetic user message emits notification item (#27747).
	cs.handleUserFrame(protocol.UserEvent{
		MetaData:    protocol.FrameMeta{SessionID: "native-wave1-root"},
		IsSynthetic: true,
		Message: protocol.UserMessagePayload{
			Role:    "user",
			Content: json.RawMessage(`"Stop hook feedback:\nRun the linter before wrapping up"`),
		},
	})
	mu.Lock()
	var sawStopHook bool
	for _, ev := range events {
		if ev.Type == "item_completed" && ev.Item != nil && ev.Item.Kind == agentproto.TurnItemKindNotification && strings.Contains(ev.Item.Text, "Run the linter") {
			sawStopHook = true
			break
		}
	}
	mu.Unlock()
	if !sawStopHook {
		t.Fatal("expected Stop hook feedback notification item")
	}

	// 5. Held wake notice during active turn rearms pendingWakeup when turn finishes (#43854).
	cs.mu.Lock()
	if cs.tasks.heldWakeNotifications == nil {
		cs.tasks.heldWakeNotifications = make(map[string]bool)
	}
	cs.tasks.heldWakeNotifications["task-bg-finished"] = true
	cs.mu.Unlock()
	cs.finalizeResultFrame(&protocol.ResultFrame{
		Subtype: "success",
		Result:  "done",
	}, false)
	if !cs.HasPendingBackgroundWakeup() {
		t.Fatal("expected HasPendingBackgroundWakeup true when heldWakeNotifications is non-empty on turn settlement")
	}
	mu.Lock()
	var sawWakeEvent bool
	for _, ev := range events {
		if ev.Type == "background_tasks_changed" && ev.BackgroundWakeupPending {
			sawWakeEvent = true
			break
		}
	}
	mu.Unlock()
	if !sawWakeEvent {
		t.Fatal("expected background_tasks_changed(BackgroundWakeupPending: true) after held wake settlement")
	}
}

func TestWave1PreInitDropAndQueuePendingSelectionAndSkillSteer(t *testing.T) {
	fp := newAlignmentFakeProc()
	drv := NewDriver(Options{
		ExecutablePath: "/fake/claude",
		ProcessFactory: fp.factory,
	})
	defer drv.Close()

	// 1. Pre-init unexpected exit sets PromptDropped=true when activeTurn never acknowledged prompt.
	var (
		mu     sync.Mutex
		events []agentproto.SessionEvent
	)
	sDrop := &Session{
		driver:         drv,
		sessionID:      "sess-drop",
		nativeThreadID: "native-drop",
		onEvent: func(ev agentproto.SessionEvent) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
		},
	}
	sDrop.mu.Lock()
	sDrop.turn.activeTurnID = "turn-drop-1"
	sDrop.turn.promptStartedSeen = false
	sDrop.mcp.receivedInit = false
	sDrop.mu.Unlock()
	sDrop.handleProcessExit(nil, errors.New("exit 1"))

	mu.Lock()
	var dropped bool
	for _, ev := range events {
		if ev.Type == "turn_completed" && ev.TurnID == "turn-drop-1" && ev.PromptDropped {
			dropped = true
			break
		}
	}
	mu.Unlock()
	if !dropped {
		t.Fatal("expected PromptDropped=true on pre-init process exit before promptStartedSeen")
	}

	// 2. SteerTurn rejects skills needing their own turn with agentsvc.ErrSteerNeedsOwnTurn (#48547).
	ctx := context.Background()
	ps, err := drv.OpenSession(ctx, agentsvc.ProviderSessionConfig{
		SessionID:   "sess-skill-steer",
		Cwd:         t.TempDir(),
		RuntimeMode: agentproto.RuntimeModeFullAccess,
	})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	cs := ps.(*Session)
	if _, err := ps.StartTurn(ctx, agentsvc.ProviderTurnRequest{Prompt: "hello"}); err != nil {
		t.Fatalf("StartTurn: %v", err)
	}
	_, steered, steerErr := ps.SteerTurn(ctx, agentsvc.ProviderTurnRequest{
		Prompt: "deploy now",
		Skills: []agentproto.SkillInput{{Name: "deploy", Path: "/tmp/deploy/SKILL.md"}},
	})
	if steered || !errors.Is(steerErr, agentsvc.ErrSteerNeedsOwnTurn) {
		t.Fatalf("expected ErrSteerNeedsOwnTurn, got steered=%v err=%v", steered, steerErr)
	}
	if !cs.SteerNeedsOwnTurn(ctx, agentsvc.ProviderTurnRequest{
		Prompt: "deploy now",
		Skills: []agentproto.SkillInput{{Name: "deploy", Path: "/tmp/deploy/SKILL.md"}},
	}) {
		t.Fatal("expected SteerNeedsOwnTurn true")
	}

	// 3. QueuePendingSelection stores profile update for next wake turn (#45824).
	cs.QueuePendingSelection(agentproto.ExecutionProfile{Model: "claude-opus-4-6", Effort: "max"})
	cs.mu.Lock()
	pending := cs.procState.pendingSelection
	cs.mu.Unlock()
	if pending == nil || pending.Model != "claude-opus-4-6" || pending.Effort != "max" {
		t.Fatalf("expected queued pendingSelection, got %+v", pending)
	}
}

func TestWave1CompactionCursorStepBackAndNativeSideChatFork(t *testing.T) {
	// 1. resolveClaudeResumeAtFromTurnsAndHeads steps past compaction turn without own cursor (#47208).
	turns := []agentproto.HydrateTurn{
		{TurnID: "t-1", Items: []agentproto.TurnItem{{Kind: "user", Text: "step 1"}, {Kind: "assistant", Text: "ok"}}},
		{TurnID: "t-2", Items: []agentproto.TurnItem{{Kind: "user", Text: "/compact"}, {Kind: "compaction"}}},
		{TurnID: "t-3", Items: []agentproto.TurnItem{{Kind: "user", Text: "step 3"}, {Kind: "assistant", Text: "done"}}},
	}
	heads := []string{"uuid-turn-1", "", "uuid-turn-3"}
	if got := resolveClaudeResumeAtFromTurnsAndHeads(turns, heads, 2); got != "uuid-turn-1" {
		t.Fatalf("resolveClaudeResumeAtFromTurnsAndHeads(keep=2) = %q, want uuid-turn-1", got)
	}

	// 2. tryForkClaudeSideChat uses native Claude transcript fork when parent is idle.
	cfgDir := t.TempDir()
	projDir := t.TempDir()
	svc, err := agentsvc.New(agentsvc.Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatalf("agentsvc.New: %v", err)
	}
	defer func() { _ = svc.Close() }()

	drv := NewDriver(Options{Service: svc, DefaultConfigDir: cfgDir, ExecutablePath: "/fake/claude"})
	svc.RegisterDriver(drv)
	proj, _, err := svc.AddProject("SideFork", projDir)
	if err != nil {
		t.Fatal(err)
	}
	parent, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "Parent",
		Engine:    agentproto.EngineClaude,
	})
	if err != nil {
		t.Fatal(err)
	}
	nativeParent := "11111111-1111-4111-8111-111111111111"
	parent, _, _, err = svc.Store().UpdateSessionAny(parent.ID, false, func(st *agentproto.Session) bool {
		st.BindProviderThread(agentproto.DriverClaude, "claude:default", "", nativeParent, 1000)
		return true
	})
	if err != nil {
		t.Fatal(err)
	}
	txFile := filepath.Join(cfgDir, "projects", "proj-a", nativeParent+".jsonl")
	if err := os.MkdirAll(filepath.Dir(txFile), 0o755); err != nil {
		t.Fatal(err)
	}
	txData := `{"type":"user","uuid":"u1","message":{"role":"user","content":"hi"}}` + "\n" +
		`{"type":"assistant","uuid":"a1","parentUuid":"u1","message":{"id":"m1","role":"assistant","model":"claude-sonnet-4-6","content":[{"type":"text","text":"hello"}]}}` + "\n"
	if err := os.WriteFile(txFile, []byte(txData), 0o600); err != nil {
		t.Fatal(err)
	}

	side, _, err := svc.CreateSideChat(agentproto.CreateSideChatOptions{ParentSessionID: parent.ID})
	if err != nil {
		t.Fatalf("CreateSideChat: %v", err)
	}
	var cfg agentsvc.ProviderSessionConfig
	drv.PrepareClaudeTurnOpen(side, &cfg)
	if cfg.ForkFromNativeThreadID != nativeParent || cfg.ResumeAtTurnID != "a1" {
		t.Fatalf("expected native sidechat fork cfg=(%q,%q), got (%q,%q)", nativeParent, "a1", cfg.ForkFromNativeThreadID, cfg.ResumeAtTurnID)
	}
	updatedSide, _, ok := svc.FindSession(side.ID)
	if !ok || updatedSide.SideChat == nil || !updatedSide.SideChat.ForkedFromParent || updatedSide.SideChat.ForkPending {
		t.Fatalf("expected ForkedFromParent=true ForkPending=false on sidechat, got %+v", updatedSide.SideChat)
	}
}
