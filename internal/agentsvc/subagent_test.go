package agentsvc_test

import (
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/codex"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func setupSubagentTestService(
	t *testing.T,
	onSend func(req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error),
) (*agentsvc.Service, agentproto.Project, agentproto.Session, *codexMockTransport, chan agentproto.SessionEvent) {
	t.Helper()
	events := make(chan agentproto.SessionEvent, 128)
	var tr *codexMockTransport
	tmp := t.TempDir()
	tr = &codexMockTransport{
		onSend: func(_ context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
			switch req.Method {
			case "account/read":
				b, _ := json.Marshal(map[string]any{
					"requiresOpenaiAuth": false,
					"account":            map[string]any{"type": "chatgpt", "email": "dev@example.com", "planType": "plus"},
				})
				return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
			case "model/list":
				b, _ := json.Marshal(map[string]any{"data": []any{map[string]any{
					"id": "gpt-5.4", "model": "gpt-5.4", "displayName": "GPT-5.4", "isDefault": true,
					"defaultReasoningEffort": "medium",
				}}})
				return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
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
				return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
			}
			if onSend != nil {
				return onSend(req)
			}
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
		},
	}
	svc, err := agentsvc.New(agentsvc.Options{
		StateDir:      filepath.Join(tmp, "state"),
		ServerVersion: "0.156.0",
		OnSessionEvent: func(ev agentproto.SessionEvent) {
			select {
			case events <- ev:
			default:
			}
		},
		CodexTransportFactory: func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
			return tr, "/usr/local/bin/codex", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	drv := codex.NewDriver(codex.Options{Service: svc})
	svc.RegisterDriver(drv)
	t.Cleanup(func() { _ = svc.Close() })
	svc.TestSubagentsDisableParentWake(true)

	if err := drv.EnsureProcessReady(context.Background()); err != nil {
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
	parent, _, err = svc.TestStore().UpdateSession(parent.ID, func(st *agentproto.Session) {
		st.SetActiveNativeThreadID("th-root")
		st.Status = "running"
	})
	if err != nil {
		t.Fatal(err)
	}
	return svc, proj, parent, tr, events
}

func collectEventsUntil(events <-chan agentproto.SessionEvent, wait time.Duration, stop func(agentproto.SessionEvent) bool) []agentproto.SessionEvent {
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	var out []agentproto.SessionEvent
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
	if got := agentproto.FormatSubagentDisplayTitle("/root/shared_markup_entry", "", "", "th-1"); got != "Shared Markup Entry" {
		t.Fatalf("unexpected title from agentPath: %q", got)
	}
	if got := agentproto.FormatSubagentDisplayTitle("/root", "code_reviewer", "", "th-2"); got != "Code Reviewer" {
		t.Fatalf("unexpected title from role: %q", got)
	}
	if got := agentproto.FormatSubagentDisplayTitle("/root", "", "/root", "thread_abcdef"); got != "Agent abcdef" {
		t.Fatalf("unexpected fallback title: %q", got)
	}
	preview := agentproto.CleanSubagentResultPreview("## Summary\n- **Updated** `codex_ui.go` cleanly\n\nNext line here", 40)
	if !strings.HasPrefix(preview, "Summary Updated codex_ui.go") || !strings.HasSuffix(preview, "...") {
		t.Fatalf("unexpected cleaned preview: %q", preview)
	}
}

func TestSubagentCanonicalDedupNoiseAndProgress(t *testing.T) {
	ctx := context.Background()
	svc, _, parent, tr, events := setupSubagentTestService(t, func(req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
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
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		}
		return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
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

	childSess, _, ok := svc.TestStore().FindSessionByThreadID("th-alpha")
	if !ok || !childSess.IsSubagent() || childSess.Lineage.ParentSessionID != parent.ID {
		t.Fatalf("expected stored hidden child session, got ok=%v sess=%+v", ok, childSess)
	}
	if childSess.ProviderSubagent == nil || childSess.ProviderSubagent.Status != agentproto.SubagentStatusCompleted {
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
	if _, err := svc.EnqueueTurn(ctx, agentproto.StartTurnOptions{SessionID: childSess.ID, Prompt: "hello"}); err == nil {
		t.Fatal("expected provider-native EnqueueTurn rejection")
	}

	parentItemStarted := 0
	var lastParentSubagent agentproto.SessionEvent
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
	if lastParentSubagent.Item == nil || lastParentSubagent.Status != agentproto.SubagentStatusCompleted {
		t.Fatalf("expected completed subagent_updated on parent, got %+v", lastParentSubagent)
	}
}

func TestSubagentApprovalBubblingAndCascadeInterrupt(t *testing.T) {
	ctx := context.Background()
	var mu sync.Mutex
	var interrupted []string
	svc, _, parent, tr, events := setupSubagentTestService(t, func(req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		if req.Method == "turn/interrupt" {
			var p struct {
				ThreadID string `json:"threadId"`
				TurnID   string `json:"turnId"`
			}
			_ = json.Unmarshal(req.Params, &p)
			mu.Lock()
			interrupted = append(interrupted, p.ThreadID+":"+p.TurnID)
			mu.Unlock()
		}
		return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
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

	childSess, _, ok := svc.TestStore().FindSessionByThreadID("th-beta")
	if !ok {
		t.Fatal("missing th-beta session")
	}

	reqDone := make(chan agentsvc.MockJSONRPCResponse, 1)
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

	var opened agentproto.PendingRequest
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
	waitingSess, _, _ := svc.TestStore().FindSession(childSess.ID)
	if waitingSess.ProviderSubagent == nil || waitingSess.ProviderSubagent.Status != agentproto.SubagentStatusWaiting {
		t.Fatalf("expected child SubagentStatus=waiting, got %+v", waitingSess.ProviderSubagent)
	}

	// Answer approval -> child returns to running.
	if err := svc.RespondRequest(ctx, parent.ID, opened.ID, agentproto.RequestDecision{Action: "accept"}); err != nil {
		t.Fatal(err)
	}
	<-reqDone
	resumedSess, _, _ := svc.TestStore().FindSession(childSess.ID)
	if resumedSess.ProviderSubagent == nil || resumedSess.ProviderSubagent.Status != agentproto.SubagentStatusRunning {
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
	svc, _, parent, tr, events := setupSubagentTestService(t, func(req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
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
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		}
		return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
	})
	svc.TestSubagentsDisableParentWake(false)

	parent, _, _ = svc.TestStore().UpdateSession(parent.ID, func(st *agentproto.Session) {
		st.Status = "idle"
		st.TurnStartedAt = nil
	})
	svc.TestClearActiveTurn(parent.ID)

	child, _, _, err := svc.TestStore().UpsertSubagentSession(agentproto.UpsertSubagentSessionOptions{
		ParentSessionID: parent.ID,
		ParentThreadID:  parent.ActiveNativeThreadID(),
		ParentTurnID:    "turn-parent-done",
		ThreadID:        "th-wake-child",
		AgentPath:       "/root/wake_worker",
		Origin:          agentproto.SubagentOriginProviderNative,
		Status:          agentproto.SubagentStatusRunning,
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.TestRegisterChildThread(parent.ActiveNativeThreadID(), child.ActiveNativeThreadID())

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
	// WakeTurnID must be persisted on the child session. The service records
	// it when the wake turn start returns, which can trail the parent's
	// active-turn update by a few scheduler ticks, so wait for the value
	// instead of assuming it is already visible.
	var updatedChild agentproto.Session
	var foundChild bool
	wakeDeadline := time.Now().Add(2 * time.Second)
	for {
		updatedChild, _, foundChild = svc.TestStore().FindSessionAny(child.ID)
		if foundChild && updatedChild.ProviderSubagent != nil && updatedChild.ProviderSubagent.WakeTurnID == "turn-wake" {
			break
		}
		if time.Now().After(wakeDeadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !foundChild || updatedChild.ProviderSubagent == nil || updatedChild.ProviderSubagent.WakeTurnID != "turn-wake" {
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
	evList := collectEventsUntil(events, 500*time.Millisecond, func(ev agentproto.SessionEvent) bool {
		return ev.SessionID == parent.ID && ev.Type == "item_started" && ev.ItemID == "um-wake-1"
	})
	var startNotif *agentproto.SessionEvent
	for i := range evList {
		if evList[i].SessionID == parent.ID && evList[i].Type == "item_started" && evList[i].ItemID == "um-wake-1" {
			startNotif = &evList[i]
			break
		}
	}
	if startNotif == nil || startNotif.Item == nil {
		t.Fatalf("expected item_started event for wake item, got %+v", evList)
	}
	if startNotif.Item.Kind != agentproto.TurnItemKindNotification || startNotif.Item.Source != agentproto.TurnItemSourceSubagentWake || startNotif.Item.Status != agentproto.SubagentStatusCompleted {
		t.Fatalf("expected notification turn item, got %+v", startNotif.Item)
	}
	if len(startNotif.Item.Subagents) != 1 || startNotif.Item.Subagents[0].SessionID != child.ID {
		t.Fatalf("expected linked child session %q in notification, got %+v", child.ID, startNotif.Item.Subagents)
	}
	if strings.Contains(startNotif.Item.Text, "completed while idle:") {
		t.Fatalf("expected stripped summary text without raw prompt wrapper, got %q", startNotif.Item.Text)
	}
}
