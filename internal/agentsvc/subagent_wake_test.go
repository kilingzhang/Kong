package agentsvc_test

import (
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestSubagentIdleWakeFailedAndGrandchildRules(t *testing.T) {
	ctx := context.Background()
	var mu sync.Mutex
	var wakePrompts []string
	var tr *codexMockTransport
	var svc *agentsvc.Service
	var parent agentproto.Session

	svc, _, parent, tr, events := setupSubagentTestService(t, func(req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		if req.Method == "turn/start" {
			var p struct {
				Input []struct {
					Text string `json:"text"`
				} `json:"input"`
			}
			_ = json.Unmarshal(req.Params, &p)
			prompt := ""
			for _, in := range p.Input {
				if in.Text != "" {
					prompt = in.Text
					mu.Lock()
					wakePrompts = append(wakePrompts, in.Text)
					mu.Unlock()
				}
			}
			// Simulate Codex emitting item/started concurrently before turn/start returns.
			tr.emitNotify(ctx, "item/started", map[string]any{
				"threadId":    parent.ActiveNativeThreadID(),
				"turnId":      "turn-wake-fail",
				"startedAtMs": 1795027799000,
				"item": map[string]any{
					"type": "userMessage",
					"id":   "um-wake-race",
					"content": []any{
						map[string]any{"type": "text", "text": prompt},
					},
				},
			})
			b, _ := json.Marshal(map[string]any{
				"turn": map[string]any{"id": "turn-wake-fail", "status": "inProgress", "items": []any{}},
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

	directChild, _, _, err := svc.TestStore().UpsertSubagentSession(agentproto.UpsertSubagentSessionOptions{
		ParentSessionID: parent.ID,
		ParentThreadID:  parent.ActiveNativeThreadID(),
		ParentTurnID:    "turn-parent-1",
		ThreadID:        "th-direct-fail",
		AgentPath:       "/root/fail_worker",
		Origin:          agentproto.SubagentOriginProviderNative,
		Status:          agentproto.SubagentStatusRunning,
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.TestRegisterChildThread(parent.ActiveNativeThreadID(), directChild.ActiveNativeThreadID())

	// Grandchild beneath directChild must NOT wake the root parent when idle.
	grandChild, _, _, err := svc.TestStore().UpsertSubagentSession(agentproto.UpsertSubagentSessionOptions{
		ParentSessionID: directChild.ID,
		ParentThreadID:  directChild.ActiveNativeThreadID(),
		ParentTurnID:    "turn-direct-1",
		ThreadID:        "th-grandchild",
		AgentPath:       "/root/fail_worker/leaf",
		Origin:          agentproto.SubagentOriginProviderNative,
		Status:          agentproto.SubagentStatusRunning,
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.TestRegisterChildThread(directChild.ActiveNativeThreadID(), grandChild.ActiveNativeThreadID())

	tr.emitNotify(ctx, "turn/completed", map[string]any{
		"threadId": "th-grandchild",
		"turn": map[string]any{
			"id":     "turn-gc-1",
			"status": "completed",
			"items": []any{
				map[string]any{"type": "agentMessage", "id": "msg-gc", "text": "Grandchild output."},
			},
		},
	})
	time.Sleep(240 * time.Millisecond)
	mu.Lock()
	gcCount := len(wakePrompts)
	mu.Unlock()
	if gcCount != 0 {
		t.Fatalf("grandchild completion must not directly wake root parent, got %v", wakePrompts)
	}

	// Failed direct child wakes idle root parent and pendingWakes normalizes the concurrent item_started.
	tr.emitNotify(ctx, "turn/completed", map[string]any{
		"threadId": "th-direct-fail",
		"turn": map[string]any{
			"id":     "turn-direct-fail",
			"status": "failed",
			"error":  map[string]any{"message": "HTTP 502 upstream timeout"},
			"items":  []any{},
		},
	})

	evList := collectEventsUntil(events, 2*time.Second, func(ev agentproto.SessionEvent) bool {
		return ev.SessionID == parent.ID && ev.Type == "item_started" && ev.ItemID == "um-wake-race"
	})
	var raceEv *agentproto.SessionEvent
	for i := range evList {
		if evList[i].SessionID == parent.ID && evList[i].Type == "item_started" && evList[i].ItemID == "um-wake-race" {
			raceEv = &evList[i]
			break
		}
	}
	if raceEv == nil || raceEv.Item == nil {
		t.Fatalf("expected item_started event for concurrent wake item, got %+v", evList)
	}
	if raceEv.Item.Kind != agentproto.TurnItemKindNotification || raceEv.Item.Source != agentproto.TurnItemSourceSubagentWake || raceEv.Item.Status != agentproto.SubagentStatusFailed {
		t.Fatalf("expected failed subagent notification item, got %+v", raceEv.Item)
	}
	if !strings.Contains(raceEv.Item.Text, "HTTP 502 upstream timeout") {
		t.Fatalf("expected failure preview preserved, got %q", raceEv.Item.Text)
	}
	if len(raceEv.Item.Subagents) != 1 || raceEv.Item.Subagents[0].SessionID != directChild.ID {
		t.Fatalf("expected linked direct child %q, got %+v", directChild.ID, raceEv.Item.Subagents)
	}
}

func TestSubagentIdleWakeHydrationAfterRestartAndLegacyFallback(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()

	var wakeTurnText string
	svc, _, parent, _, _ := setupSubagentTestService(t, func(req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		if req.Method == "thread/read" {
			b, _ := json.Marshal(map[string]any{
				"thread": map[string]any{
					"id": "th-root", "projectId": nil, "sessionId": "sess-wire", "cliVersion": "0.156.0",
					"createdAt": 1700000000, "cwd": tmp, "modelProvider": "openai", "preview": "",
					"source": "exec", "status": map[string]any{"type": "idle"},
					"turns": []any{
						map[string]any{
							"id": "turn-1", "status": "completed", "startedAt": 1700000010,
							"items": []any{
								map[string]any{"type": "userMessage", "id": "u1", "content": []any{map[string]any{"type": "text", "text": "Subagent Sync Reliability2 completed while idle? Tell me how it works."}}},
								map[string]any{"type": "agentMessage", "id": "a1", "text": "Initial answer.", "phase": "final_answer"},
							},
						},
						map[string]any{
							"id": "turn-wake-persisted", "status": "completed", "startedAt": 1700000020,
							"items": []any{
								map[string]any{"type": "userMessage", "id": "u-wake-p", "content": []any{map[string]any{"type": "text", "text": wakeTurnText}}},
								map[string]any{"type": "agentMessage", "id": "a-wake-p", "text": "Continued from persisted wake.", "phase": "final_answer"},
							},
						},
						map[string]any{
							"id": "turn-wake-legacy", "status": "completed", "startedAt": 1700000030,
							"items": []any{
								map[string]any{
									"type": "userMessage",
									"id":   "u-wake-legacy",
									"content": []any{map[string]any{
										"type": "text",
										"text": "Subagent Sync Reliability2 completed while idle:\n\n结论 不能。迁移全部完成后，无法补齐通知记录。\n\nReview this output and continue if further work is needed.",
									}},
								},
								map[string]any{"type": "agentMessage", "id": "a-wake-legacy", "text": "Updated design doc.", "phase": "final_answer"},
							},
						},
					},
					"updatedAt": 1700000040, "ephemeral": false,
				},
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		}
		return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
	})

	persistedChild, _, _, err := svc.TestStore().UpsertSubagentSession(agentproto.UpsertSubagentSessionOptions{
		ParentSessionID: parent.ID,
		ParentThreadID:  parent.ActiveNativeThreadID(),
		ParentTurnID:    "turn-1",
		ThreadID:        "th-persisted",
		AgentPath:       "/root/token_audit",
		Origin:          agentproto.SubagentOriginProviderNative,
		Status:          agentproto.SubagentStatusCompleted,
		Result:          "Audited token lifecycle.",
		CompletedAtMs:   1700000018000,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := svc.TestStore().SetSubagentWakeTurnID(persistedChild.ID, "turn-wake-persisted"); err != nil {
		t.Fatal(err)
	}

	legacyChild, _, _, err := svc.TestStore().UpsertSubagentSession(agentproto.UpsertSubagentSessionOptions{
		ParentSessionID: parent.ID,
		ParentThreadID:  parent.ActiveNativeThreadID(),
		ParentTurnID:    "turn-1",
		ThreadID:        "th-sync",
		Title:           "Sync Reliability2",
		Origin:          agentproto.SubagentOriginProviderNative,
		Status:          agentproto.SubagentStatusCompleted,
		Result:          "结论 不能。迁移全部完成后，无法补齐通知记录。",
		CompletedAtMs:   1700000028000,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Simulate daemon restart by clearing in-memory wake tracking maps.
	svc.TestResetSubagentWakeState()
	wakeTurnText = "Any non-standard text for persisted WakeTurnID"

	hyd, err := svc.HydrateSession(ctx, parent.ID)
	if err != nil {
		t.Fatalf("HydrateSession: %v", err)
	}
	if len(hyd.Turns) != 3 {
		t.Fatalf("expected 3 hydrated turns, got %d", len(hyd.Turns))
	}

	// Turn 1 normal user prompt mentioning "Subagent ..." must remain Kind "user".
	if hyd.Turns[0].Items[0].Kind != "user" {
		t.Fatalf("normal user question mentioning subagent must stay user, got %+v", hyd.Turns[0].Items[0])
	}

	// Turn 2 with persisted WakeTurnID must hydrate as Kind "notification".
	pItem := hyd.Turns[1].Items[0]
	if pItem.Kind != agentproto.TurnItemKindNotification || pItem.Source != agentproto.TurnItemSourceSubagentWake {
		t.Fatalf("expected persisted wake turn as notification, got %+v", pItem)
	}
	if len(pItem.Subagents) != 1 || pItem.Subagents[0].SessionID != persistedChild.ID {
		t.Fatalf("expected persisted child %q, got %+v", persistedChild.ID, pItem.Subagents)
	}

	// Turn 3 legacy rollout turn without WakeTurnID must normalize and link to Sync Reliability2.
	lItem := hyd.Turns[2].Items[0]
	if lItem.Kind != agentproto.TurnItemKindNotification || lItem.Source != agentproto.TurnItemSourceSubagentWake {
		t.Fatalf("expected legacy wake turn as notification, got %+v", lItem)
	}
	if len(lItem.Subagents) != 1 || lItem.Subagents[0].SessionID != legacyChild.ID {
		t.Fatalf("expected legacy child %q, got %+v", legacyChild.ID, lItem.Subagents)
	}
	if strings.Contains(lItem.Text, "completed while idle:") || !strings.Contains(lItem.Text, "结论 不能。") {
		t.Fatalf("expected clean legacy summary text, got %q", lItem.Text)
	}
}
