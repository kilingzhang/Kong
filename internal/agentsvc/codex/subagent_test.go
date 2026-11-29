//go:build !ios && !android

package codex

import (
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/agentsvc"
)

func setupCodexSubagentTestService(
	t *testing.T,
	onSend func(req protocol.Request) (protocol.Response, error),
) (*agentsvc.Service, *Driver, agentproto.Project, agentproto.Session, *mockTransport) {
	t.Helper()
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
	svc, drv := newCodexDriverService(t, agentsvc.Options{
		StateDir:      filepath.Join(tmp, "state"),
		ServerVersion: "0.156.0",
	}, tr, "/usr/local/bin/codex")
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
	parent, _, err = svc.UpdateSessionAny(parent.ID, false, func(st *agentproto.Session) bool {
		st.SetActiveNativeThreadID("th-root")
		st.Status = "running"
		return true
	})
	if err != nil {
		t.Fatal(err)
	}
	return svc, drv, proj, parent, tr
}

func TestSubagentHydrateFoldingSyncFilteringAndCascadeDelete(t *testing.T) {
	ctx := context.Background()
	svc, _, proj, parent, _ := setupCodexSubagentTestService(t, nil)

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
	svc.ApplyFoldedSubagentTurns(parent, "", turns, extractFoldedSubagentTurns(parent.ActiveNativeThreadID(), rawTurns, turns))
	if len(turns[0].Items) != 1 || turns[0].Items[0].Kind != "subagent" || turns[0].Items[0].ID != "subagent:th-gamma" {
		t.Fatalf("expected 1 canonical folded subagent item, got %+v", turns[0].Items)
	}
	if turns[0].Items[0].DurationMs != 4000 || !strings.Contains(turns[0].Items[0].Text, "Verified palette contrast.") {
		t.Fatalf("unexpected folded subagent fields: %+v", turns[0].Items[0])
	}

	// Archive / Unarchive / Delete must cascade to subagent children; ImportExternalThread rejects IsSubagent.
	child, _, ok := svc.FindSessionByThreadID("th-gamma")
	if !ok {
		t.Fatal("expected foldHydratedSubagentItems to upsert child session")
	}
	if _, changed, err := svc.ImportExternalCodexThread(proj.ID, agentproto.ThreadImportRecord{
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
	if archChild, _, found := svc.FindSessionAny(child.ID); !found || archChild.ArchivedAt == nil {
		t.Fatalf("expected child archived with parent: %+v", archChild)
	}
	if _, _, err := svc.UnarchiveSession(ctx, parent.ID); err != nil {
		t.Fatal(err)
	}
	if restoredChild, _, found := svc.FindSession(child.ID); !found || restoredChild.ArchivedAt != nil {
		t.Fatalf("expected child unarchived with parent: %+v", restoredChild)
	}
	if _, err := svc.DeleteSession(ctx, parent.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, found := svc.FindSessionAny(child.ID); found {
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

	svc, _, _, parent, _ := setupCodexSubagentTestService(t, func(req protocol.Request) (protocol.Response, error) {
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
	svc.ApplyFoldedSubagentTurns(parent, parentRollout, parentTurns, extractFoldedSubagentTurns(parent.ActiveNativeThreadID(), rawParentTurns, parentTurns))
	if len(parentTurns[0].Items) != 2 {
		t.Fatalf("expected 2 canonical subagent items, got %+v", parentTurns[0].Items)
	}
	v2Sess, _, ok := svc.FindSessionByThreadID("th-v2-child")
	if !ok || v2Sess.ProviderSubagent == nil || v2Sess.ProviderSubagent.Prompt != "Inspect V2 routes and exit." {
		t.Fatalf("expected persisted plaintext SubagentPrompt from parent spawn_agent, got ok=%v sess=%+v", ok, v2Sess)
	}
	encSess, _, ok := svc.FindSessionByThreadID("th-enc-child")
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
	v1Sess, _, _, err := svc.UpsertSubagentSession(agentproto.UpsertSubagentSessionOptions{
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
	fbSess, _, _, err := svc.UpsertSubagentSession(agentproto.UpsertSubagentSessionOptions{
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
