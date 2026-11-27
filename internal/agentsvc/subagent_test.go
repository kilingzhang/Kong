package agentsvc

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
)

func setupSubagentTestService(
	t *testing.T,
	onSend func(req protocol.Request) (protocol.Response, error),
) (*Service, Project, Session, *mockTransport, chan SessionEvent) {
	t.Helper()
	events := make(chan SessionEvent, 128)
	var tr *mockTransport
	tmp := t.TempDir()
	tr = &mockTransport{
		onSend: func(_ context.Context, req protocol.Request) (protocol.Response, error) {
			switch req.Method {
			case "account/read":
				b, _ := json.Marshal(map[string]any{
					"requiresOpenaiAuth": false,
					"account":            map[string]any{"type": "chatgpt", "email": "dev@example.com", "planType": "plus"},
				})
				return protocol.Response{ID: req.ID, Result: b}, nil
			case "model/list":
				b, _ := json.Marshal(map[string]any{"data": []any{map[string]any{
					"id": "gpt-5.4", "model": "gpt-5.4", "displayName": "GPT-5.4", "isDefault": true,
					"defaultReasoningEffort": "medium",
				}}})
				return protocol.Response{ID: req.ID, Result: b}, nil
			case "thread/resume":
				b, _ := json.Marshal(map[string]any{
					"approvalPolicy": "on-request", "approvalsReviewer": "user",
					"cwd": tmp, "model": "gpt-5.4", "modelProvider": "openai",
					"sandbox": map[string]any{"type": "workspaceWrite"},
					"thread": map[string]any{
						"id": "th-root", "projectId": nil, "sessionId": "sess-wire", "cliVersion": "0.156.0",
						"createdAt": 1700000000, "cwd": tmp, "modelProvider": "openai", "preview": "",
						"source": "exec", "status": map[string]any{"type": "idle"}, "turns": []any{},
						"updatedAt": 1700000000, "ephemeral": false,
					},
				})
				return protocol.Response{ID: req.ID, Result: b}, nil
			}
			if onSend != nil {
				return onSend(req)
			}
			return protocol.Response{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
		},
	}
	proc := appserver.NewProcessFromClient(protocol.NewClient(tr))
	svc, err := New(Options{
		StateDir:      filepath.Join(tmp, "state"),
		ServerVersion: "0.156.0",
		OnSessionEvent: func(ev SessionEvent) {
			select {
			case events <- ev:
			default:
			}
		},
		ProcessFactory: func(context.Context) (*appserver.Process, string, error) {
			return proc, "/usr/local/bin/codex", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	svc.subagents.disableSubagentParentWake = true

	if _, _, err := svc.ensureProcess(context.Background()); err != nil {
		t.Fatal(err)
	}
	proj, _, err := svc.AddProject("SubagentTest", tmp)
	if err != nil {
		t.Fatal(err)
	}
	parent, _, err := svc.CreateSession(proj.ID, "Main Task", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	parent, _, err = svc.store.UpdateSession(parent.ID, func(st *Session) {
		st.SetActiveNativeThreadID("th-root")
		st.Status = "running"
	})
	if err != nil {
		t.Fatal(err)
	}
	return svc, proj, parent, tr, events
}

func collectEventsUntil(events <-chan SessionEvent, wait time.Duration, stop func(SessionEvent) bool) []SessionEvent {
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	var out []SessionEvent
	for {
		select {
		case ev := <-events:
			out = append(out, ev)
			if stop != nil && stop(ev) {
				return out
			}
		case <-deadline.C:
			return out
		}
	}
}

func TestSubagentFormattingHelpers(t *testing.T) {
	if got := FormatSubagentDisplayTitle("/root/shared_markup_entry", "", "", "th-1"); got != "Shared Markup Entry" {
		t.Fatalf("unexpected title from agentPath: %q", got)
	}
	if got := FormatSubagentDisplayTitle("/root", "code_reviewer", "", "th-2"); got != "Code Reviewer" {
		t.Fatalf("unexpected title from role: %q", got)
	}
	if got := FormatSubagentDisplayTitle("/root", "", "/root", "thread_abcdef"); got != "Agent abcdef" {
		t.Fatalf("unexpected fallback title: %q", got)
	}
	preview := CleanSubagentResultPreview("## Summary\n- **Updated** `codex_ui.go` cleanly\n\nNext line here", 40)
	if !strings.HasPrefix(preview, "Summary Updated codex_ui.go") || !strings.HasSuffix(preview, "...") {
		t.Fatalf("unexpected cleaned preview: %q", preview)
	}
}

func TestSubagentCanonicalDedupNoiseAndProgress(t *testing.T) {
	ctx := context.Background()
	svc, _, parent, tr, events := setupSubagentTestService(t, func(req protocol.Request) (protocol.Response, error) {
		if req.Method == "thread/read" {
			b, _ := json.Marshal(map[string]any{
				"thread": map[string]any{
					"id":              "th-alpha",
					"model":           "gpt-5.4-mini",
					"reasoningEffort": "low",
					"modelProvider":   "openai",
					"preview":         "",
					"createdAt":       1700000000,
					"updatedAt":       1700000001,
					"cliVersion":      "0.156.0",
					"cwd":             "/tmp",
					"source":          "cli",
					"status":          map[string]any{"type": "active", "activeFlags": []string{}},
				},
			})
			return protocol.Response{ID: req.ID, Result: b}, nil
		}
		return protocol.Response{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
	})

	tr.emitNotify(ctx, "turn/started", map[string]any{
		"threadId": parent.ActiveNativeThreadID(),
		"turn":     map[string]any{"id": "turn-parent-1", "status": "inProgress", "items": []any{}},
	})
	// Early child turn arrives BEFORE parent spawnAgent creates mapping.
	tr.emitNotify(ctx, "turn/started", map[string]any{
		"threadId": "th-alpha",
		"turn":     map[string]any{"id": "turn-child-1", "status": "inProgress", "items": []any{}},
	})

	// /root interacted noise must be ignored completely.
	tr.emitNotify(ctx, "item/started", map[string]any{
		"threadId":    parent.ActiveNativeThreadID(),
		"turnId":      "turn-parent-1",
		"startedAtMs": 990,
		"item": map[string]any{
			"type":          "subAgentActivity",
			"id":            "act-noise",
			"agentPath":     "/root",
			"agentThreadId": parent.ActiveNativeThreadID(),
			"kind":          "interacted",
		},
	})

	// Canonical child starts via subAgentActivity(started) + item/completed for the start notification,
	// followed by spawnAgent collabAgentToolCall for the same child thread.
	tr.emitNotify(ctx, "item/started", map[string]any{
		"threadId":    parent.ActiveNativeThreadID(),
		"turnId":      "turn-parent-1",
		"startedAtMs": 1000,
		"item": map[string]any{
			"type":          "subAgentActivity",
			"id":            "act-alpha-start",
			"agentPath":     "/root/shared_markup_entry",
			"agentThreadId": "th-alpha",
			"kind":          "started",
			"startedAtMs":   1000,
		},
	})
	tr.emitNotify(ctx, "item/completed", map[string]any{
		"threadId":      parent.ActiveNativeThreadID(),
		"turnId":        "turn-parent-1",
		"completedAtMs": 1005,
		"item": map[string]any{
			"type":          "subAgentActivity",
			"id":            "act-alpha-start",
			"agentPath":     "/root/shared_markup_entry",
			"agentThreadId": "th-alpha",
			"kind":          "started",
			"startedAtMs":   1000,
			"completedAtMs": 1005,
		},
	})
	tr.emitNotify(ctx, "item/completed", map[string]any{
		"threadId":      parent.ActiveNativeThreadID(),
		"turnId":        "turn-parent-1",
		"completedAtMs": 1015,
		"item": map[string]any{
			"type":              "collabAgentToolCall",
			"id":                "call-spawn-alpha",
			"tool":              "spawnAgent",
			"status":            "completed",
			"senderThreadId":    parent.ActiveNativeThreadID(),
			"receiverThreadIds": []string{"th-alpha"},
			"prompt":            "Inspect shared markup entry points",
			"agentsStates": map[string]any{
				"th-alpha": map[string]any{"status": "running"},
			},
		},
	})
	// Subsequent wait must NOT create a second item.
	tr.emitNotify(ctx, "item/completed", map[string]any{
		"threadId":      parent.ActiveNativeThreadID(),
		"turnId":        "turn-parent-1",
		"completedAtMs": 1030,
		"item": map[string]any{
			"type":              "collabAgentToolCall",
			"id":                "call-wait-alpha",
			"tool":              "wait",
			"status":            "inProgress",
			"senderThreadId":    parent.ActiveNativeThreadID(),
			"receiverThreadIds": []string{"th-alpha"},
			"agentsStates": map[string]any{
				"th-alpha": map[string]any{"status": "running"},
			},
		},
	})

	// Child runs a command -> emits isolated item to child AND progress update to parent.
	tr.emitNotify(ctx, "item/started", map[string]any{
		"threadId":    "th-alpha",
		"turnId":      "turn-child-1",
		"startedAtMs": 1050,
		"item": map[string]any{
			"type":           "commandExecution",
			"id":             "cmd-child-1",
			"command":        "rg renderCodexChat",
			"commandActions": []any{},
			"cwd":            "/tmp",
			"status":         "inProgress",
		},
	})

	// Child completes turn.
	tr.emitNotify(ctx, "item/completed", map[string]any{
		"threadId":      "th-alpha",
		"turnId":        "turn-child-1",
		"completedAtMs": 1200,
		"item": map[string]any{
			"type": "agentMessage",
			"id":   "msg-child-1",
			"text": "Found shared entry in `markdown_entry.go`.",
		},
	})
	tr.emitNotify(ctx, "turn/completed", map[string]any{
		"threadId": "th-alpha",
		"turn": map[string]any{
			"id":     "turn-child-1",
			"status": "completed",
			"items": []any{
				map[string]any{"type": "agentMessage", "id": "msg-child-1", "text": "Found shared entry in `markdown_entry.go`."},
			},
		},
	})

	// Late spawn snapshot attempting to set spawning must NOT reopen settled child.
	tr.emitNotify(ctx, "item/completed", map[string]any{
		"threadId":      parent.ActiveNativeThreadID(),
		"turnId":        "turn-parent-1",
		"completedAtMs": 1250,
		"item": map[string]any{
			"type":              "collabAgentToolCall",
			"id":                "call-spawn-late",
			"tool":              "spawnAgent",
			"status":            "completed",
			"senderThreadId":    parent.ActiveNativeThreadID(),
			"receiverThreadIds": []string{"th-alpha"},
			"agentsStates": map[string]any{
				"th-alpha": map[string]any{"status": "pendingInit"},
			},
		},
	})

	// Wait briefly for backfill + child completion events.
	collected := collectEventsUntil(events, 350*time.Millisecond, nil)

	childSess, _, ok := svc.store.FindSessionByThreadID("th-alpha")
	if !ok || !childSess.IsSubagent() || childSess.Lineage.ParentSessionID != parent.ID {
		t.Fatalf("expected stored hidden child session, got ok=%v sess=%+v", ok, childSess)
	}
	if childSess.ProviderSubagent == nil || childSess.ProviderSubagent.Status != SubagentStatusCompleted {
		t.Fatalf("expected settled-state guard to preserve completed, got %+v", childSess.ProviderSubagent)
	}
	if childSess.HasUnread {
		t.Fatalf("child subagent turn must not set HasUnread")
	}
	if !strings.Contains(childSess.ProviderSubagent.Result, "markdown_entry.go") {
		t.Fatalf("expected child result summary recorded, got %q", childSess.ProviderSubagent.Result)
	}
	// Provider-native child cannot accept direct prompts.
	if _, _, err := svc.StartTurn(ctx, childSess.ID, "hello", "", ""); err == nil {
		t.Fatal("expected provider-native StartTurn rejection")
	}
	if _, err := svc.EnqueueTurn(ctx, StartTurnOptions{SessionID: childSess.ID, Prompt: "hello"}); err == nil {
		t.Fatal("expected provider-native EnqueueTurn rejection")
	}

	parentItemStarted := 0
	var lastParentSubagent SessionEvent
	var childCmdEvents int
	for _, ev := range collected {
		if ev.SessionID == parent.ID {
			if ev.Type == "item_started" {
				parentItemStarted++
				if ev.ItemID != "subagent:th-alpha" {
					t.Fatalf("unexpected non-subagent parent item_started: %+v", ev)
				}
			}
			if ev.Type == "item_completed" {
				t.Fatalf("did not expect raw item_completed on subagent start/wait: %+v", ev)
			}
			if ev.Type == "subagent_updated" && ev.ItemID == "subagent:th-alpha" {
				lastParentSubagent = ev
			}
		}
		if ev.SessionID == childSess.ID && ev.Item != nil && ev.Item.Kind == "command" {
			childCmdEvents++
		}
	}
	if parentItemStarted != 1 {
		t.Fatalf("expected exactly 1 canonical item_started for th-alpha, got %d", parentItemStarted)
	}
	if childCmdEvents == 0 {
		t.Fatal("expected child command item to route to child session")
	}
	if lastParentSubagent.Item == nil || lastParentSubagent.Status != SubagentStatusCompleted {
		t.Fatalf("expected completed subagent_updated on parent, got %+v", lastParentSubagent)
	}
}

func TestSubagentApprovalBubblingAndCascadeInterrupt(t *testing.T) {
	ctx := context.Background()
	var mu sync.Mutex
	var interrupted []string
	svc, _, parent, tr, events := setupSubagentTestService(t, func(req protocol.Request) (protocol.Response, error) {
		if req.Method == "turn/interrupt" {
			var p protocol.TurnInterruptParams
			_ = json.Unmarshal(req.Params, &p)
			mu.Lock()
			interrupted = append(interrupted, p.ThreadID+":"+p.TurnID)
			mu.Unlock()
		}
		return protocol.Response{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
	})

	tr.emitNotify(ctx, "turn/started", map[string]any{
		"threadId": parent.ActiveNativeThreadID(),
		"turn":     map[string]any{"id": "turn-parent-2", "status": "inProgress", "items": []any{}},
	})
	tr.emitNotify(ctx, "item/started", map[string]any{
		"threadId":    parent.ActiveNativeThreadID(),
		"turnId":      "turn-parent-2",
		"startedAtMs": 2000,
		"item": map[string]any{
			"type":          "subAgentActivity",
			"id":            "act-beta",
			"agentPath":     "/root/beta_worker",
			"agentThreadId": "th-beta",
			"kind":          "started",
			"startedAtMs":   2000,
		},
	})
	tr.emitNotify(ctx, "turn/started", map[string]any{
		"threadId": "th-beta",
		"turn":     map[string]any{"id": "turn-beta-1", "status": "inProgress", "items": []any{}},
	})

	childSess, _, ok := svc.store.FindSessionByThreadID("th-beta")
	if !ok {
		t.Fatal("missing th-beta session")
	}

	reqDone := make(chan protocol.Response, 1)
	go func() {
		resp, _ := tr.sendServerRequest(ctx, "req-1", "item/commandExecution/requestApproval", map[string]any{
			"kind":        "command",
			"threadId":    "th-beta",
			"turnId":      "turn-beta-1",
			"itemId":      "cmd-beta-1",
			"startedAtMs": 2001,
			"command":     "rm -rf /tmp/nonexistent",
		})
		reqDone <- resp
	}()

	var opened PendingRequest
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		reqs := svc.PendingRequests(parent.ID)
		if len(reqs) > 0 {
			opened = reqs[0]
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if opened.ID == "" {
		t.Fatal("expected bubbled approval request on root parent")
	}
	if opened.SubagentSessionID != childSess.ID || opened.SubagentTitle != "Beta Worker" {
		t.Fatalf("unexpected subagent attribution: %+v", opened)
	}
	// While pending, child subagent must reflect "waiting".
	waitingSess, _, _ := svc.store.FindSession(childSess.ID)
	if waitingSess.ProviderSubagent == nil || waitingSess.ProviderSubagent.Status != SubagentStatusWaiting {
		t.Fatalf("expected child SubagentStatus=waiting, got %+v", waitingSess.ProviderSubagent)
	}

	// Answer approval -> child returns to running.
	if err := svc.RespondRequest(ctx, parent.ID, opened.ID, RequestDecision{Action: "accept"}); err != nil {
		t.Fatal(err)
	}
	<-reqDone
	resumedSess, _, _ := svc.store.FindSession(childSess.ID)
	if resumedSess.ProviderSubagent == nil || resumedSess.ProviderSubagent.Status != SubagentStatusRunning {
		t.Fatalf("expected child SubagentStatus=running after approval, got %+v", resumedSess.ProviderSubagent)
	}

	// Parent InterruptTurn cascades to child AND records interrupted parent turn.
	if err := svc.InterruptTurn(ctx, parent.ID); err != nil {
		t.Fatal(err)
	}
	// Late child turn under same parent turn should be auto-interrupted immediately.
	tr.emitNotify(ctx, "turn/started", map[string]any{
		"threadId": "th-beta",
		"turn":     map[string]any{"id": "turn-beta-late", "status": "inProgress", "items": []any{}},
	})
	time.Sleep(80 * time.Millisecond)
	<-events

	mu.Lock()
	gotInterrupts := append([]string(nil), interrupted...)
	mu.Unlock()
	if !containsStr(gotInterrupts, "th-beta:turn-beta-1") || !containsStr(gotInterrupts, "th-beta:turn-beta-late") || !containsStr(gotInterrupts, "th-root:turn-parent-2") {
		t.Fatalf("expected parent + child + late-child interrupts, got %v", gotInterrupts)
	}
}

func TestSubagentIdleParentWake(t *testing.T) {
	ctx := context.Background()
	var mu sync.Mutex
	var wakePrompts []string
	svc, _, parent, tr, events := setupSubagentTestService(t, func(req protocol.Request) (protocol.Response, error) {
		if req.Method == "turn/start" {
			var p struct {
				Input []struct {
					Text string `json:"text"`
				} `json:"input"`
			}
			_ = json.Unmarshal(req.Params, &p)
			mu.Lock()
			for _, in := range p.Input {
				if in.Text != "" {
					wakePrompts = append(wakePrompts, in.Text)
				}
			}
			mu.Unlock()
			b, _ := json.Marshal(map[string]any{
				"turn": map[string]any{"id": "turn-wake", "status": "inProgress", "items": []any{}},
			})
			return protocol.Response{ID: req.ID, Result: b}, nil
		}
		return protocol.Response{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
	})
	svc.subagents.disableSubagentParentWake = false

	parent, _, _ = svc.store.UpdateSession(parent.ID, func(st *Session) {
		st.Status = "idle"
		st.TurnStartedAt = nil
	})
	svc.clearActiveTurn(parent.ID)

	child, _, _, err := svc.store.UpsertSubagentSession(UpsertSubagentSessionOptions{
		ParentSessionID: parent.ID,
		ParentThreadID:  parent.ActiveNativeThreadID(),
		ParentTurnID:    "turn-parent-done",
		ThreadID:        "th-wake-child",
		AgentPath:       "/root/wake_worker",
		Origin:          SubagentOriginProviderNative,
		Status:          SubagentStatusRunning,
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.registerChildThread(parent.ActiveNativeThreadID(), child.ActiveNativeThreadID())

	tr.emitNotify(ctx, "turn/completed", map[string]any{
		"threadId": "th-wake-child",
		"turn": map[string]any{
			"id":     "turn-wake-child",
			"status": "completed",
			"items": []any{
				map[string]any{"type": "agentMessage", "id": "msg-w", "text": "Finished auditing tokens."},
			},
		},
	})

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(wakePrompts)
		mu.Unlock()
		if n > 0 && svc.ActiveTurnID(parent.ID) != "" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	mu.Lock()
	gotPrompts := append([]string(nil), wakePrompts...)
	mu.Unlock()
	if len(gotPrompts) != 1 || !strings.Contains(gotPrompts[0], "Wake Worker") || !strings.Contains(gotPrompts[0], "Finished auditing tokens.") {
		t.Fatalf("expected 1 wake turn on idle parent, got %v", gotPrompts)
	}
	// WakeTurnID must be persisted on the child session.
	updatedChild, _, ok := svc.store.FindSessionAny(child.ID)
	if !ok || updatedChild.ProviderSubagent == nil || updatedChild.ProviderSubagent.WakeTurnID != "turn-wake" {
		t.Fatalf("expected WakeTurnID=turn-wake persisted on child, got %+v", updatedChild.ProviderSubagent)
	}

	// Emitting the echoed userMessage for turn-wake must normalize into a subagent notification item.
	tr.emitNotify(ctx, "item/started", map[string]any{
		"threadId":    parent.ActiveNativeThreadID(),
		"turnId":      "turn-wake",
		"startedAtMs": 1795027799000,
		"item": map[string]any{
			"type": "userMessage",
			"id":   "um-wake-1",
			"content": []any{
				map[string]any{"type": "text", "text": gotPrompts[0]},
			},
		},
	})
	evList := collectEventsUntil(events, 500*time.Millisecond, func(ev SessionEvent) bool {
		return ev.SessionID == parent.ID && ev.Type == "item_started" && ev.ItemID == "um-wake-1"
	})
	var startNotif *SessionEvent
	for i := range evList {
		if evList[i].SessionID == parent.ID && evList[i].Type == "item_started" && evList[i].ItemID == "um-wake-1" {
			startNotif = &evList[i]
			break
		}
	}
	if startNotif == nil || startNotif.Item == nil {
		t.Fatalf("expected item_started event for wake item, got %+v", evList)
	}
	if startNotif.Item.Kind != TurnItemKindNotification || startNotif.Item.Source != TurnItemSourceSubagentWake || startNotif.Item.Status != SubagentStatusCompleted {
		t.Fatalf("expected notification turn item, got %+v", startNotif.Item)
	}
	if len(startNotif.Item.Subagents) != 1 || startNotif.Item.Subagents[0].SessionID != child.ID {
		t.Fatalf("expected linked child session %q in notification, got %+v", child.ID, startNotif.Item.Subagents)
	}
	if strings.Contains(startNotif.Item.Text, "completed while idle:") {
		t.Fatalf("expected stripped summary text without raw prompt wrapper, got %q", startNotif.Item.Text)
	}
}

func TestSubagentHydrateFoldingSyncFilteringAndCascadeDelete(t *testing.T) {
	ctx := context.Background()
	svc, proj, parent, _, _ := setupSubagentTestService(t, nil)

	rawTurns := []protocol.Turn{{
		ID:     "t-hyd",
		Status: protocol.TurnStatusCompleted,
		Items: []protocol.ThreadItemWrapper{
			{Value: &protocol.SubAgentActivityThreadItem{
				ID:            "noise-root",
				AgentPath:     "/root",
				AgentThreadID: parent.ActiveNativeThreadID(),
				Kind:          protocol.SubAgentActivityKindInteracted,
			}},
			{Value: &protocol.SubAgentActivityThreadItem{
				ID:            "act-g-1",
				AgentPath:     "/root/palette_check",
				AgentThreadID: "th-gamma",
				Kind:          protocol.SubAgentActivityKindStarted,
				StartedAtMs:   protocol.Ptr(int64(1000)),
			}},
			{Value: &protocol.CollabAgentToolCallThreadItem{
				ID:                "spawn-g-1",
				Tool:              protocol.CollabAgentToolSpawnAgent,
				Status:            protocol.CollabAgentToolCallStatusCompleted,
				SenderThreadId:    parent.ActiveNativeThreadID(),
				ReceiverThreadIds: []string{"th-gamma"},
				Model:             protocol.Ptr("gpt-5.4"),
				AgentsStates: map[string]protocol.CollabAgentState{
					"th-gamma": {Status: protocol.CollabAgentStatusCompleted, Message: protocol.Ptr("Verified palette contrast.")},
				},
				CompletedAtMs: protocol.Ptr(int64(5000)),
			}},
			{Value: &protocol.CollabAgentToolCallThreadItem{
				ID:                "wait-g-1",
				Tool:              protocol.CollabAgentToolWait,
				Status:            protocol.CollabAgentToolCallStatusCompleted,
				SenderThreadId:    parent.ActiveNativeThreadID(),
				ReceiverThreadIds: []string{"th-gamma"},
			}},
		},
	}}
	turns := convertTurns(rawTurns)
	svc.foldHydratedSubagentItems(parent, rawTurns, turns)
	if len(turns[0].Items) != 1 || turns[0].Items[0].Kind != "subagent" || turns[0].Items[0].ID != "subagent:th-gamma" {
		t.Fatalf("expected 1 canonical folded subagent item, got %+v", turns[0].Items)
	}
	if turns[0].Items[0].DurationMs != 4000 || !strings.Contains(turns[0].Items[0].Text, "Verified palette contrast.") {
		t.Fatalf("unexpected folded subagent fields: %+v", turns[0].Items[0])
	}

	// Archive / Unarchive / Delete must cascade to subagent children; ImportExternalThread rejects IsSubagent.
	child, _, ok := svc.store.FindSessionByThreadID("th-gamma")
	if !ok {
		t.Fatal("expected foldHydratedSubagentItems to upsert child session")
	}
	if _, changed, err := svc.store.ImportExternalThread(proj.ID, ThreadImportRecord{
		ThreadID:       "th-orphan-sub",
		ParentThreadID: "th-missing-parent",
		IsSubagent:     true,
		Title:          "Orphan Subagent",
	}); err != nil || changed {
		t.Fatalf("expected subagent ImportExternalThread skip, got changed=%v err=%v", changed, err)
	}
	if _, err := svc.ArchiveSession(ctx, parent.ID); err != nil {
		t.Fatal(err)
	}
	if archChild, _, found := svc.store.FindSessionAny(child.ID); !found || archChild.ArchivedAt == nil {
		t.Fatalf("expected child archived with parent: %+v", archChild)
	}
	if _, _, err := svc.UnarchiveSession(ctx, parent.ID); err != nil {
		t.Fatal(err)
	}
	if restoredChild, _, found := svc.store.FindSession(child.ID); !found || restoredChild.ArchivedAt != nil {
		t.Fatalf("expected child unarchived with parent: %+v", restoredChild)
	}
	if _, err := svc.DeleteSession(ctx, parent.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, found := svc.store.FindSessionAny(child.ID); found {
		t.Fatal("expected child deleted with parent")
	}
}

func containsStr(list []string, target string) bool {
	for _, s := range list {
		if s == target {
			return true
		}
	}
	return false
}

func TestSubagentV2RolloutInputHydrationAndEnvelopeStripping(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	parentRollout := filepath.Join(tmp, "rollout-parent.jsonl")
	childRollout := filepath.Join(tmp, "rollout-child.jsonl")
	v1Rollout := filepath.Join(tmp, "rollout-v1.jsonl")

	parentLines := strings.Join([]string{
		`{"timestamp":"2026-11-18T18:49:40.000Z","type":"response_item","payload":{"type":"function_call","name":"spawn_agent","namespace":"collaboration","call_id":"act-v2-1","arguments":"{\"task_name\":\"probe_check\",\"message\":\"Inspect V2 routes and exit.\"}"}}`,
		`{"timestamp":"2026-11-18T18:49:42.000Z","type":"response_item","payload":{"type":"function_call","name":"spawn_agent","namespace":"collaboration","call_id":"act-enc-1","arguments":"{\"task_name\":\"enc_worker\",\"message\":\"gAAAAABq_RwdiMnXobXNYrHprUZxVAk--8fMIyN6IXie6LgQeGeQhNk1234567890\"}"}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(parentRollout, []byte(parentLines), 0o600); err != nil {
		t.Fatal(err)
	}

	childLines := strings.Join([]string{
		`{"timestamp":"2026-11-18T18:49:41.000Z","type":"turn_context","payload":{"turn_id":"turn-c-1"}}`,
		`{"timestamp":"2026-11-18T18:49:41.500Z","type":"response_item","payload":{"type":"agent_message","id":"amsg-final-ignore","author":"/root/probe_check","recipient":"/root","content":[{"type":"input_text","text":"Message Type: FINAL_ANSWER\nTask name: /root\nSender: /root/probe_check\nPayload:\nChild outbound answer should be ignored."}],"internal_chat_message_metadata_passthrough":{"turn_id":"turn-c-1","create_time":1795027781.5}}}`,
		`{"timestamp":"2026-11-18T18:49:41.600Z","type":"response_item","payload":{"type":"agent_message","id":"amsg-enc-ignore","author":"/root","recipient":"/root/probe_check","content":[{"type":"input_text","text":"Message Type: MESSAGE\nTask name: /root/probe_check\nSender: /root\nPayload:\n"},{"type":"encrypted_content","encrypted_content":"gAAAAABq_Rxeo0"}],"internal_chat_message_metadata_passthrough":{"turn_id":"turn-c-1","create_time":1795027781.6}}}`,
		`{"timestamp":"2026-11-18T18:49:41.725Z","type":"response_item","payload":{"type":"agent_message","id":"amsg-task-1","author":"/root","recipient":"/root/probe_check","content":[{"type":"input_text","text":"Message Type: NEW_TASK\nTask name: /root/probe_check\nSender: /root\nPayload:\nInspect V2 routes and exit."}],"internal_chat_message_metadata_passthrough":{"turn_id":"turn-c-1","create_time":1795027781.725}}}`,
		`{"timestamp":"2026-11-18T18:49:50.100Z","type":"response_item","payload":{"type":"agent_message","id":"amsg-task-2","author":"/root","recipient":"/root/probe_check","content":[{"type":"input_text","text":"Message Type: FOLLOWUP_TASK\nTask name: /root/probe_check\nSender: /root\nPayload:\nAlso run vet once."}],"internal_chat_message_metadata_passthrough":{"turn_id":"turn-c-2","create_time":1795027790.100}}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(childRollout, []byte(childLines), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(v1Rollout, []byte(strings.Join([]string{
		`{"timestamp":"2026-11-18T18:49:41.725Z","type":"response_item","payload":{"type":"agent_message","id":"amsg-v1-dup","author":"/root","recipient":"/root/v1_worker","content":[{"type":"input_text","text":"Message Type: NEW_TASK\nTask name: /root/v1_worker\nSender: /root\nPayload:\nExact V1 prompt."}],"internal_chat_message_metadata_passthrough":{"turn_id":"turn-v1-1","create_time":1795027781.725}}}`,
	}, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	svc, _, parent, _, _ := setupSubagentTestService(t, func(req protocol.Request) (protocol.Response, error) {
		var p struct {
			ThreadID string `json:"threadId"`
		}
		_ = json.Unmarshal(req.Params, &p)
		switch req.Method {
		case "thread/read":
			makeThread := func(id, path string, turns []any) map[string]any {
				return map[string]any{
					"id": id, "projectId": nil, "sessionId": "sess-" + id, "cliVersion": "0.156.0",
					"createdAt": 1795027780, "updatedAt": 1795027792, "cwd": tmp, "path": path,
					"modelProvider": "openai", "preview": "", "source": "exec", "ephemeral": false,
					"status": map[string]any{"type": "idle"}, "turns": turns,
				}
			}
			switch p.ThreadID {
			case "th-v2-child":
				b, _ := json.Marshal(map[string]any{
					"thread": makeThread("th-v2-child", childRollout, []any{
						map[string]any{
							"id": "turn-c-1", "status": "completed", "startedAt": 1795027781,
							"items": []any{map[string]any{"type": "agentMessage", "id": "m-1", "text": "V2 done.", "phase": "final_answer"}},
						},
						map[string]any{
							"id": "turn-c-2", "status": "completed", "startedAt": 1795027790,
							"items": []any{map[string]any{"type": "agentMessage", "id": "m-2", "text": "Vet ok.", "phase": "final_answer"}},
						},
					}),
				})
				return protocol.Response{ID: req.ID, Result: b}, nil
			case "th-v1-child":
				b, _ := json.Marshal(map[string]any{
					"thread": makeThread("th-v1-child", v1Rollout, []any{
						map[string]any{
							"id": "turn-v1-1", "status": "completed", "startedAt": 1795027781,
							"items": []any{
								map[string]any{"type": "userMessage", "id": "um-v1-1", "content": []any{map[string]any{"type": "text", "text": "Exact V1 prompt."}}},
								map[string]any{"type": "agentMessage", "id": "m-v1-1", "text": "V1 done.", "phase": "final_answer"},
							},
						},
					}),
				})
				return protocol.Response{ID: req.ID, Result: b}, nil
			case "th-fallback-child":
				b, _ := json.Marshal(map[string]any{
					"thread": makeThread("th-fallback-child", filepath.Join(tmp, "missing-rollout.jsonl"), []any{
						map[string]any{
							"id": "turn-fb-1", "status": "completed", "startedAt": 1795027781,
							"items": []any{map[string]any{"type": "agentMessage", "id": "m-fb-1", "text": "Fallback done.", "phase": "final_answer"}},
						},
					}),
				})
				return protocol.Response{ID: req.ID, Result: b}, nil
			}
		}
		return protocol.Response{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
	})
	defer svc.Close()

	// 1. Parent rollout spawn_agent extracts plaintext prompt and drops Fernet ciphertext.
	rawParentTurns := []protocol.Turn{{
		ID:     "t-parent-1",
		Status: protocol.TurnStatusCompleted,
		Items: []protocol.ThreadItemWrapper{
			{Value: &protocol.SubAgentActivityThreadItem{ID: "act-v2-1", AgentPath: "/root/probe_check", AgentThreadID: "th-v2-child", Kind: protocol.SubAgentActivityKindStarted}},
			{Value: &protocol.SubAgentActivityThreadItem{ID: "subagent-completed-turn-c-1", AgentPath: "/root/probe_check", AgentThreadID: "th-v2-child", Kind: protocol.SubAgentActivityKindCompleted}},
			{Value: &protocol.SubAgentActivityThreadItem{ID: "act-enc-1", AgentPath: "/root/enc_worker", AgentThreadID: "th-enc-child", Kind: protocol.SubAgentActivityKindStarted}},
		},
	}}
	parentTurns := convertTurns(rawParentTurns)
	svc.foldHydratedSubagentItemsWithRollout(parent, parentRollout, rawParentTurns, parentTurns)
	if len(parentTurns[0].Items) != 2 {
		t.Fatalf("expected 2 canonical subagent items, got %+v", parentTurns[0].Items)
	}
	v2Sess, _, ok := svc.store.FindSessionByThreadID("th-v2-child")
	if !ok || v2Sess.ProviderSubagent == nil || v2Sess.ProviderSubagent.Prompt != "Inspect V2 routes and exit." {
		t.Fatalf("expected persisted plaintext SubagentPrompt from parent spawn_agent, got ok=%v sess=%+v", ok, v2Sess)
	}
	encSess, _, ok := svc.store.FindSessionByThreadID("th-enc-child")
	if !ok || encSess.ProviderSubagent == nil || encSess.ProviderSubagent.Prompt != "" {
		t.Fatalf("expected encrypted ZDR spawn_agent message stripped to empty prompt, got %+v", encSess)
	}

	// 2. Child V2 hydration injects stripped NEW_TASK and FOLLOWUP_TASK in turn order.
	hydV2, err := svc.HydrateSession(ctx, v2Sess.ID)
	if err != nil {
		t.Fatalf("HydrateSession V2 child: %v", err)
	}
	if len(hydV2.Turns) != 2 || len(hydV2.Turns[0].Items) != 2 || len(hydV2.Turns[1].Items) != 2 {
		t.Fatalf("unexpected V2 hydrated turns structure: %+v", hydV2.Turns)
	}
	if hydV2.Turns[0].Items[0].Kind != "user" || hydV2.Turns[0].Items[0].Text != "Inspect V2 routes and exit." {
		t.Fatalf("unexpected turn 1 input item: %+v", hydV2.Turns[0].Items[0])
	}
	if hydV2.Turns[1].Items[0].Kind != "user" || hydV2.Turns[1].Items[0].Text != "Also run vet once." {
		t.Fatalf("unexpected turn 2 followup input item: %+v", hydV2.Turns[1].Items[0])
	}

	// 3. V1 child session with existing UserMessageThreadItem must not duplicate input.
	v1Sess, _, _, err := svc.store.UpsertSubagentSession(UpsertSubagentSessionOptions{
		ParentSessionID: parent.ID,
		ParentThreadID:  parent.ActiveNativeThreadID(),
		ThreadID:        "th-v1-child",
		AgentPath:       "/root/v1_worker",
	})
	if err != nil {
		t.Fatal(err)
	}
	hydV1, err := svc.HydrateSession(ctx, v1Sess.ID)
	if err != nil {
		t.Fatalf("HydrateSession V1 child: %v", err)
	}
	if len(hydV1.Turns) != 1 || len(hydV1.Turns[0].Items) != 2 || hydV1.Turns[0].Items[0].Kind != "user" {
		t.Fatalf("expected 1 user item without duplication on V1 child, got %+v", hydV1.Turns)
	}

	// 4. Absent rollout falls back to persisted SubagentPrompt without error.
	fbSess, _, _, err := svc.store.UpsertSubagentSession(UpsertSubagentSessionOptions{
		ParentSessionID: parent.ID,
		ParentThreadID:  parent.ActiveNativeThreadID(),
		ThreadID:        "th-fallback-child",
		AgentPath:       "/root/fallback_worker",
		Prompt:          "Persisted fallback prompt.",
	})
	if err != nil {
		t.Fatal(err)
	}
	hydFB, err := svc.HydrateSession(ctx, fbSess.ID)
	if err != nil {
		t.Fatalf("HydrateSession fallback child: %v", err)
	}
	if len(hydFB.Turns) != 1 || len(hydFB.Turns[0].Items) != 2 || hydFB.Turns[0].Items[0].Kind != "user" || hydFB.Turns[0].Items[0].Text != "Persisted fallback prompt." {
		t.Fatalf("expected SubagentPrompt fallback user item, got %+v", hydFB.Turns)
	}
}
