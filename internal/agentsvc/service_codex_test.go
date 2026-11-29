package agentsvc_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/agentsvc"
	"kong/internal/agentsvc/codex"
)

func settleAgentServiceState(t *testing.T) {
	t.Helper()
	t.Cleanup(func() { time.Sleep(150 * time.Millisecond) })
}

func TestServiceMultiTurnStreamInterruptAndHydrate(t *testing.T) {
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "workspace")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}

	tr := &codexMockTransport{}

	mockThreadWire := func(id string, turns []any) map[string]any {
		return map[string]any{
			"id":            id,
			"projectId":     nil,
			"sessionId":     "sess-wire-1",
			"cliVersion":    "1.0.0",
			"createdAt":     1700000000,
			"cwd":           repoDir,
			"modelProvider": "openai",
			"preview":       "",
			"source":        "exec",
			"status":        map[string]any{"type": "idle"},
			"turns":         turns,
			"updatedAt":     1700000000,
			"ephemeral":     false,
		}
	}

	var (
		mu             sync.Mutex
		turnStarts     int
		interruptCalls int
		events         []agentproto.SessionEvent
	)
	tr.onSend = func(ctx context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		switch req.Method {
		case "account/read":
			b, err := json.Marshal(map[string]any{
				"requiresOpenaiAuth": false,
				"account": map[string]any{
					"type":     "chatgpt",
					"email":    "dev@example.com",
					"planType": "plus",
				},
			})
			if err != nil {
				return agentsvc.MockJSONRPCResponse{}, err
			}
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "model/list":
			b, err := json.Marshal(map[string]any{
				"data": []any{
					map[string]any{
						"id":                     "gpt-5.4",
						"model":                  "gpt-5.4",
						"displayName":            "GPT-5.4",
						"description":            "Flagship coding model",
						"hidden":                 false,
						"isDefault":              true,
						"defaultReasoningEffort": "medium",
						"supportedReasoningEfforts": []any{
							map[string]any{"reasoningEffort": "low", "description": "Low"},
							map[string]any{"reasoningEffort": "medium", "description": "Medium"},
							map[string]any{"reasoningEffort": "high", "description": "High"},
						},
					},
				},
			})
			if err != nil {
				return agentsvc.MockJSONRPCResponse{}, err
			}
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "thread/start":
			b, err := json.Marshal(map[string]any{
				"approvalPolicy":    "on-request",
				"approvalsReviewer": "user",
				"cwd":               repoDir,
				"model":             "gpt-5.4",
				"modelProvider":     "openai",
				"sandbox":           map[string]any{"type": "workspaceWrite"},
				"thread":            mockThreadWire("thr-1", []any{}),
			})
			if err != nil {
				return agentsvc.MockJSONRPCResponse{}, err
			}
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "turn/start":
			mu.Lock()
			turnStarts++
			turnNum := turnStarts
			mu.Unlock()
			turnID := "turn-1"
			if turnNum == 2 {
				turnID = "turn-2"
			}
			b, err := json.Marshal(map[string]any{
				"turn": map[string]any{"id": turnID, "status": "inProgress", "items": []any{}},
			})
			if err != nil {
				return agentsvc.MockJSONRPCResponse{}, err
			}

			go func() {
				tr.emitNotify(context.Background(), "turn/started", map[string]any{
					"threadId": "thr-1",
					"turn":     map[string]any{"id": turnID, "status": "inProgress", "items": []any{}},
				})
				tr.emitNotify(context.Background(), "item/started", map[string]any{
					"threadId":    "thr-1",
					"turnId":      turnID,
					"startedAtMs": 1000,
					"item":        map[string]any{"type": "reasoning", "id": "rs-" + turnID},
				})
				tr.emitNotify(context.Background(), "item/reasoning/summaryTextDelta", map[string]any{
					"threadId":     "thr-1",
					"turnId":       turnID,
					"itemId":       "rs-" + turnID,
					"summaryIndex": 0,
					"delta":        "Thinking step",
				})
				tr.emitNotify(context.Background(), "item/completed", map[string]any{
					"threadId":      "thr-1",
					"turnId":        turnID,
					"completedAtMs": 1150,
					"item": map[string]any{
						"type":    "reasoning",
						"id":      "rs-" + turnID,
						"summary": []string{"Thinking step"},
					},
				})
				if turnNum == 1 {
					tr.emitNotify(context.Background(), "item/started", map[string]any{
						"threadId":    "thr-1",
						"turnId":      turnID,
						"startedAtMs": 1160,
						"item":        map[string]any{"type": "agentMessage", "id": "msg-1", "text": ""},
					})
					tr.emitNotify(context.Background(), "item/agentMessage/delta", map[string]any{
						"threadId": "thr-1",
						"turnId":   turnID,
						"itemId":   "msg-1",
						"delta":    "Hello ",
					})
					tr.emitNotify(context.Background(), "item/agentMessage/delta", map[string]any{
						"threadId": "thr-1",
						"turnId":   turnID,
						"itemId":   "msg-1",
						"delta":    "Kong!",
					})
					tr.emitNotify(context.Background(), "item/completed", map[string]any{
						"threadId":      "thr-1",
						"turnId":        turnID,
						"completedAtMs": 1420,
						"item":          map[string]any{"type": "agentMessage", "id": "msg-1", "text": "Hello Kong!"},
					})
					tr.emitNotify(context.Background(), "turn/completed", map[string]any{
						"threadId": "thr-1",
						"turn":     map[string]any{"id": turnID, "status": "completed", "durationMs": 420, "items": []any{}},
					})
				}
			}()

			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "turn/interrupt":
			mu.Lock()
			interruptCalls++
			mu.Unlock()
			go tr.emitNotify(context.Background(), "turn/completed", map[string]any{
				"threadId": "thr-1",
				"turn":     map[string]any{"id": "turn-2", "status": "interrupted", "durationMs": 150, "items": []any{}},
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
		case "thread/read":
			b, err := json.Marshal(map[string]any{
				"thread": mockThreadWire("thr-1", []any{
					map[string]any{
						"id":     "turn-1",
						"status": "completed",
						"items": []any{
							map[string]any{
								"type":    "userMessage",
								"id":      "u-1",
								"content": []any{map[string]any{"type": "text", "text": "hi"}},
							},
							map[string]any{
								"type": "agentMessage",
								"id":   "msg-1",
								"text": "Hello Kong!",
							},
						},
					},
				}),
			})
			if err != nil {
				return agentsvc.MockJSONRPCResponse{}, err
			}
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		default:
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
		}
	}

	svc, err := agentsvc.New(agentsvc.Options{
		StateDir: filepath.Join(tmp, "state"),
		OnSessionEvent: func(ev agentproto.SessionEvent) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
		},
		CodexTransportFactory: func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
			return tr, "/opt/homebrew/bin/codex", nil
		},
	})
	if err != nil {
		t.Fatalf("New service: %v", err)
	}
	svc.RegisterDriver(codex.NewDriver(codex.Options{Service: svc}))
	defer svc.Close()

	status := svc.Status(context.Background())
	if !status.Running || !status.Account.SignedIn || status.Account.AccountLabel != "dev@example.com" || len(status.Models) != 1 {
		t.Fatalf("unexpected daemon status: %+v", status)
	}

	proj, _, err := svc.AddProject("Kong", repoDir)
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "", "gpt-5.4", "medium")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	updated, turnID, err := svc.StartTurn(context.Background(), sess.ID, "hi codex", "gpt-5.4", "medium")
	if err != nil {
		t.Fatalf("StartTurn 1: %v", err)
	}
	if updated.ActiveNativeThreadID() != "thr-1" || turnID != "turn-1" || updated.Title != "hi codex" {
		t.Fatalf("unexpected StartTurn 1 result: %+v turn=%q", updated, turnID)
	}

	// Wait for turn-1 completion event and verify delta precedes item_completed!
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		done := false
		for _, ev := range events {
			if ev.Type == "turn_completed" && ev.TurnID == "turn-1" {
				done = true
				break
			}
		}
		mu.Unlock()
		if done {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	mu.Lock()
	deltaIdx, completedIdx := -1, -1
	for i, ev := range events {
		if ev.TurnID == "turn-1" && ev.Type == "agent_delta" {
			deltaIdx = i
		}
		if ev.TurnID == "turn-1" && ev.Type == "item_completed" && ev.ItemID == "msg-1" {
			completedIdx = i
		}
	}
	mu.Unlock()
	if deltaIdx < 0 || completedIdx < 0 || deltaIdx >= completedIdx {
		t.Fatalf("expected agent_delta (%d) before item_completed (%d); events=%+v", deltaIdx, completedIdx, events)
	}

	// Turn 2 -> interactive approval decline -> Interrupt
	_, turn2, err := svc.StartTurn(context.Background(), sess.ID, "second turn", "", "")
	if err != nil || turn2 != "turn-2" {
		t.Fatalf("StartTurn 2 failed: turn=%q err=%v", turn2, err)
	}

	type approvalOutcome struct {
		resp agentsvc.MockJSONRPCResponse
		err  error
	}
	appCh := make(chan approvalOutcome, 1)
	go func() {
		r, rErr := tr.sendServerRequest(context.Background(), 99, "item/commandExecution/requestApproval", map[string]any{
			"kind":        "command",
			"threadId":    "thr-1",
			"turnId":      "turn-2",
			"itemId":      "cmd-1",
			"startedAtMs": 1000,
		})
		appCh <- approvalOutcome{resp: r, err: rErr}
	}()

	var pendingID string
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		reqs := svc.PendingRequests(sess.ID)
		if len(reqs) > 0 {
			pendingID = reqs[0].ID
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if pendingID == "" {
		t.Fatalf("timed out waiting for pending approval request")
	}
	if err := svc.RespondRequest(context.Background(), sess.ID, pendingID, agentproto.RequestDecision{
		Action:             "decline",
		HandlerAttribution: "user",
	}); err != nil {
		t.Fatalf("RespondRequest: %v", err)
	}
	appRes := <-appCh
	if appRes.err != nil {
		t.Fatalf("approval handler error: %v", appRes.err)
	}
	var dec struct {
		Decision string `json:"decision"`
	}
	if err := json.Unmarshal(appRes.resp.Result, &dec); err != nil {
		t.Fatalf("decode approval response: %v", err)
	}
	if dec.Decision != "decline" {
		t.Fatalf("unexpected approval decision: %v", dec.Decision)
	}

	if err := svc.InterruptTurn(context.Background(), sess.ID); err != nil {
		t.Fatalf("InterruptTurn: %v", err)
	}
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		interrupted := false
		for _, ev := range events {
			if ev.Type == "turn_completed" && ev.TurnID == "turn-2" && ev.Status == "interrupted" {
				interrupted = true
				break
			}
		}
		mu.Unlock()
		if interrupted {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	ic := interruptCalls
	mu.Unlock()
	if ic != 1 {
		t.Fatalf("interruptCalls=%d, want 1", ic)
	}

	hyd, err := svc.HydrateSession(context.Background(), sess.ID)
	if err != nil {
		t.Fatalf("HydrateSession: %v", err)
	}
	if len(hyd.Turns) != 1 || len(hyd.Turns[0].Items) != 2 || hyd.Turns[0].Items[1].Text != "Hello Kong!" {
		t.Fatalf("unexpected hydrated turns: %+v", hyd)
	}
}

func TestServiceToolItemsCommentarySummaryAndHydrate(t *testing.T) {
	tmp := t.TempDir()
	settleAgentServiceState(t)
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}

	tr := &codexMockTransport{}
	mockThreadWire := func(id string, turns []any) map[string]any {
		return map[string]any{
			"id":            id,
			"projectId":     nil,
			"sessionId":     "sess-wire-tools",
			"cliVersion":    "1.0.0",
			"createdAt":     1700000000,
			"cwd":           repoDir,
			"modelProvider": "openai",
			"preview":       "",
			"source":        "exec",
			"status":        map[string]any{"type": "idle"},
			"turns":         turns,
			"updatedAt":     1700000000,
			"ephemeral":     false,
		}
	}
	var (
		mu            sync.Mutex
		events        []agentproto.SessionEvent
		turnStartBody map[string]any
	)

	tr.onSend = func(ctx context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		switch req.Method {
		case "thread/start":
			b, _ := json.Marshal(map[string]any{
				"approvalPolicy":    "on-request",
				"approvalsReviewer": "user",
				"cwd":               repoDir,
				"model":             "gpt-5.4",
				"modelProvider":     "openai",
				"sandbox":           map[string]any{"type": "workspaceWrite"},
				"thread":            mockThreadWire("thr-tools", []any{}),
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "turn/start":
			raw, _ := json.Marshal(req.Params)
			var decoded map[string]any
			_ = json.Unmarshal(raw, &decoded)
			mu.Lock()
			turnStartBody = decoded
			mu.Unlock()

			b, _ := json.Marshal(map[string]any{
				"turn": map[string]any{"id": "turn-tools-1", "status": "inProgress", "items": []any{}},
			})
			go func() {
				tr.emitNotify(context.Background(), "turn/started", map[string]any{
					"threadId": "thr-tools",
					"turn":     map[string]any{"id": "turn-tools-1", "status": "inProgress", "items": []any{}},
				})
				// 1. Interim commentary phase item
				tr.emitNotify(context.Background(), "item/started", map[string]any{
					"threadId":    "thr-tools",
					"turnId":      "turn-tools-1",
					"startedAtMs": 100,
					"item":        map[string]any{"type": "agentMessage", "id": "msg-commentary", "text": "", "phase": "commentary"},
				})
				tr.emitNotify(context.Background(), "item/agentMessage/delta", map[string]any{
					"threadId": "thr-tools",
					"turnId":   "turn-tools-1",
					"itemId":   "msg-commentary",
					"delta":    "Checking go.mod first.",
				})
				tr.emitNotify(context.Background(), "item/completed", map[string]any{
					"threadId":      "thr-tools",
					"turnId":        "turn-tools-1",
					"completedAtMs": 300,
					"item":          map[string]any{"type": "agentMessage", "id": "msg-commentary", "text": "Checking go.mod first.", "phase": "commentary", "startedAtMs": 100, "completedAtMs": 300},
				})
				// 2. CommandExecution (Read + streaming output)
				tr.emitNotify(context.Background(), "item/started", map[string]any{
					"threadId":    "thr-tools",
					"turnId":      "turn-tools-1",
					"startedAtMs": 310,
					"item": map[string]any{
						"type":    "commandExecution",
						"id":      "cmd-1",
						"command": "/bin/zsh -lc 'cat go.mod'",
						"cwd":     repoDir,
						"status":  "inProgress",
						"commandActions": []any{
							map[string]any{"type": "read", "command": "cat go.mod", "name": "go.mod", "path": filepath.Join(repoDir, "go.mod")},
						},
					},
				})
				tr.emitNotify(context.Background(), "item/commandExecution/outputDelta", map[string]any{
					"threadId": "thr-tools",
					"turnId":   "turn-tools-1",
					"itemId":   "cmd-1",
					"delta":    "module kong\n",
				})
				tr.emitNotify(context.Background(), "item/completed", map[string]any{
					"threadId":      "thr-tools",
					"turnId":        "turn-tools-1",
					"completedAtMs": 1160,
					"item": map[string]any{
						"type":             "commandExecution",
						"id":               "cmd-1",
						"command":          "/bin/zsh -lc 'cat go.mod'",
						"cwd":              repoDir,
						"status":           "completed",
						"aggregatedOutput": "module kong\ngo 1.27.3\n",
						"exitCode":         0,
						"durationMs":       850,
						"commandActions": []any{
							map[string]any{"type": "read", "command": "cat go.mod", "name": "go.mod", "path": filepath.Join(repoDir, "go.mod")},
						},
					},
				})
				// 3. FileChange (+2 -1 diff + streaming delta)
				tr.emitNotify(context.Background(), "item/started", map[string]any{
					"threadId":    "thr-tools",
					"turnId":      "turn-tools-1",
					"startedAtMs": 1200,
					"item": map[string]any{
						"type":    "fileChange",
						"id":      "fc-1",
						"status":  "inProgress",
						"changes": []any{map[string]any{"path": filepath.Join(repoDir, "main.go"), "diff": "", "kind": map[string]any{"type": "update"}}},
					},
				})
				tr.emitNotify(context.Background(), "item/fileChange/patchUpdated", map[string]any{
					"threadId": "thr-tools",
					"turnId":   "turn-tools-1",
					"itemId":   "fc-1",
					"changes": []any{
						map[string]any{
							"path": filepath.Join(repoDir, "main.go"),
							"diff": "--- a/main.go\n+++ b/main.go\n@@ -1,2 +1,3 @@\n-old()\n+newA()\n+newB()\n",
							"kind": map[string]any{"type": "update"},
						},
					},
				})
				tr.emitNotify(context.Background(), "item/completed", map[string]any{
					"threadId":      "thr-tools",
					"turnId":        "turn-tools-1",
					"completedAtMs": 1700,
					"item": map[string]any{
						"type":          "fileChange",
						"id":            "fc-1",
						"status":        "completed",
						"startedAtMs":   1200,
						"completedAtMs": 1700,
						"changes": []any{map[string]any{
							"path": filepath.Join(repoDir, "main.go"),
							"diff": "--- a/main.go\n+++ b/main.go\n@@ -1,2 +1,3 @@\n-old()\n+newA()\n+newB()\n",
							"kind": map[string]any{"type": "update"},
						}},
					},
				})
				// 4. MCP tool call + progress
				tr.emitNotify(context.Background(), "item/started", map[string]any{
					"threadId":    "thr-tools",
					"turnId":      "turn-tools-1",
					"startedAtMs": 1710,
					"item": map[string]any{
						"type":      "mcpToolCall",
						"id":        "mcp-1",
						"server":    "docs",
						"tool":      "lookup",
						"status":    "inProgress",
						"arguments": map[string]any{"q": "mygo"},
					},
				})
				tr.emitNotify(context.Background(), "item/mcpToolCall/progress", map[string]any{
					"threadId": "thr-tools",
					"turnId":   "turn-tools-1",
					"itemId":   "mcp-1",
					"message":  "Fetching API index",
				})
				tr.emitNotify(context.Background(), "item/completed", map[string]any{
					"threadId":      "thr-tools",
					"turnId":        "turn-tools-1",
					"completedAtMs": 2130,
					"item": map[string]any{
						"type":       "mcpToolCall",
						"id":         "mcp-1",
						"server":     "docs",
						"tool":       "lookup",
						"status":     "completed",
						"arguments":  map[string]any{"q": "mygo"},
						"durationMs": 420,
						"result":     map[string]any{"content": []any{map[string]any{"type": "text", "text": "Matched UI docs"}}},
					},
				})
				// 5. WebSearch, Plan, Compaction, and final_answer
				tr.emitNotify(context.Background(), "item/completed", map[string]any{
					"threadId":      "thr-tools",
					"turnId":        "turn-tools-1",
					"completedAtMs": 2200,
					"item":          map[string]any{"type": "webSearch", "id": "ws-1", "query": "golang 1.27"},
				})
				tr.emitNotify(context.Background(), "item/completed", map[string]any{
					"threadId":      "thr-tools",
					"turnId":        "turn-tools-1",
					"completedAtMs": 2250,
					"item":          map[string]any{"type": "plan", "id": "pl-1", "text": "1. Read files\n2. Summarize"},
				})
				tr.emitNotify(context.Background(), "item/completed", map[string]any{
					"threadId":      "thr-tools",
					"turnId":        "turn-tools-1",
					"completedAtMs": 2300,
					"item":          map[string]any{"type": "contextCompaction", "id": "cmp-1"},
				})
				tr.emitNotify(context.Background(), "item/completed", map[string]any{
					"threadId":      "thr-tools",
					"turnId":        "turn-tools-1",
					"completedAtMs": 2600,
					"item":          map[string]any{"type": "agentMessage", "id": "msg-final", "text": "Done.", "phase": "final_answer", "startedAtMs": 2000, "completedAtMs": 2600},
				})
				tr.emitNotify(context.Background(), "turn/completed", map[string]any{
					"threadId": "thr-tools",
					"turn":     map[string]any{"id": "turn-tools-1", "status": "completed", "durationMs": 2500, "items": []any{}},
				})
			}()
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "thread/read":
			b, _ := json.Marshal(map[string]any{
				"thread": mockThreadWire("thr-tools", []any{
					map[string]any{
						"id":         "turn-tools-1",
						"status":     "completed",
						"durationMs": 2500,
						"items": []any{
							map[string]any{"type": "userMessage", "id": "u-1", "content": []any{map[string]any{"type": "text", "text": "check repo"}}},
							map[string]any{"type": "agentMessage", "id": "msg-commentary", "text": "Checking go.mod first.", "phase": "commentary"},
							map[string]any{
								"type":             "commandExecution",
								"id":               "cmd-1",
								"command":          "/bin/zsh -lc 'rg -n svc .'",
								"cwd":              repoDir,
								"status":           "completed",
								"aggregatedOutput": "service.go:1",
								"exitCode":         0,
								"durationMs":       310,
								"commandActions":   []any{map[string]any{"type": "search", "command": "rg -n svc .", "query": "svc", "path": repoDir}},
							},
							map[string]any{
								"type":   "fileChange",
								"id":     "fc-1",
								"status": "completed",
								"changes": []any{map[string]any{
									"path": filepath.Join(repoDir, "main.go"),
									"diff": "--- a/main.go\n+++ b/main.go\n-old()\n+newA()\n+newB()\n",
									"kind": map[string]any{"type": "update"},
								}},
							},
							map[string]any{"type": "webSearch", "id": "ws-1", "query": "golang 1.27"},
							map[string]any{"type": "plan", "id": "pl-1", "text": "Plan step"},
							map[string]any{"type": "contextCompaction", "id": "cmp-1"},
							map[string]any{"type": "agentMessage", "id": "msg-final", "text": "Done.", "phase": "final_answer"},
						},
					},
				}),
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		default:
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
		}
	}

	svc, err := agentsvc.New(agentsvc.Options{
		StateDir: filepath.Join(tmp, "state"),
		OnSessionEvent: func(ev agentproto.SessionEvent) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
		},
		CodexTransportFactory: func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
			return tr, "/opt/homebrew/bin/codex", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.RegisterDriver(codex.NewDriver(codex.Options{Service: svc}))
	defer svc.Close()

	proj, _, err := svc.AddProject("Tools", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.StartTurn(context.Background(), sess.ID, "check repo", "gpt-5.4", "medium"); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		done := false
		for _, ev := range events {
			if ev.Type == "turn_completed" && ev.TurnID == "turn-tools-1" {
				done = true
				break
			}
		}
		mu.Unlock()
		if done {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	mu.Lock()
	summaryVal := turnStartBody["summary"]
	evCopy := append([]agentproto.SessionEvent(nil), events...)
	mu.Unlock()

	if summaryVal != "auto" {
		t.Fatalf("expected turn/start summary=auto, got %v (body=%+v)", summaryVal, turnStartBody)
	}
	var sawCommentary, sawCmdDelta, sawFcUpdated, sawMcpProgress, sawMcpArgs, sawFinal bool
	for _, ev := range evCopy {
		switch {
		case ev.Type == "item_completed" && ev.ItemID == "msg-commentary" && ev.Status == "commentary" && ev.Phase == "commentary":
			sawCommentary = true
		case ev.Type == "command_output_delta" && ev.ItemID == "cmd-1" && strings.Contains(ev.Delta, "module kong"):
			sawCmdDelta = true
		case ev.Type == "file_change_updated" && ev.ItemID == "fc-1" && ev.Item != nil && len(ev.Item.Changes) == 1 && ev.Item.Changes[0].Additions == 2 && ev.Item.Changes[0].Deletions == 1:
			sawFcUpdated = true
		case ev.Type == "mcp_progress" && ev.ItemID == "mcp-1" && ev.Text == "Fetching API index":
			sawMcpProgress = true
		case ev.Type == "item_completed" && ev.ItemID == "mcp-1" && ev.Item != nil && strings.Contains(ev.Item.Query, `"q":"mygo"`) && strings.Contains(ev.Item.Text, "Matched UI docs"):
			sawMcpArgs = true
		case ev.Type == "item_completed" && ev.ItemID == "msg-final" && ev.Status == "assistant" && ev.Phase == "final_answer":
			sawFinal = true
		}
	}
	if !sawCommentary || !sawCmdDelta || !sawFcUpdated || !sawMcpProgress || !sawMcpArgs || !sawFinal {
		t.Fatalf("missing expected streamed events commentary=%v cmdDelta=%v fcUpdated=%v mcp=%v mcpArgs=%v final=%v",
			sawCommentary, sawCmdDelta, sawFcUpdated, sawMcpProgress, sawMcpArgs, sawFinal)
	}

	hyd, err := svc.HydrateSession(context.Background(), sess.ID)
	if err != nil {
		t.Fatalf("HydrateSession: %v", err)
	}
	if len(hyd.Turns) != 1 || len(hyd.Turns[0].Items) != 8 {
		t.Fatalf("expected 8 hydrated items, got %+v", hyd.Turns)
	}
	items := hyd.Turns[0].Items
	if items[1].Kind != "commentary" || items[1].Phase != "commentary" {
		t.Fatalf("expected item[1] commentary, got %+v", items[1])
	}
	if items[2].Kind != "command" || items[2].Command != "rg -n svc ." || len(items[2].Actions) != 1 || items[2].Actions[0].Kind != "search" {
		t.Fatalf("unexpected hydrated command item: %+v", items[2])
	}
	if items[3].Kind != "file_change" || len(items[3].Changes) != 1 || items[3].Changes[0].Additions != 2 || items[3].Changes[0].Deletions != 1 {
		t.Fatalf("unexpected hydrated fileChange item: %+v", items[3])
	}
	if items[4].Kind != "web_search" || items[4].Query != "golang 1.27" || items[5].Kind != "plan" || items[6].Kind != "compaction" || items[7].Kind != "assistant" {
		t.Fatalf("unexpected remaining hydrated items: %+v", items[4:])
	}
}

func TestSandboxModePersistenceAndProtocolMapping(t *testing.T) {
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}

	var (
		mu              sync.Mutex
		notifyWG        sync.WaitGroup
		threadStartBody map[string]any
		turnStartBodies []map[string]any
	)
	mockThreadWire := func(id string, turns []any) map[string]any {
		return map[string]any{
			"id":            id,
			"projectId":     nil,
			"sessionId":     "sess-sb-1",
			"cliVersion":    "1.0.0",
			"createdAt":     1700000000,
			"cwd":           repoDir,
			"modelProvider": "openai",
			"preview":       "",
			"source":        "exec",
			"status":        map[string]any{"type": "idle"},
			"turns":         turns,
			"updatedAt":     1700000000,
			"ephemeral":     false,
		}
	}
	tr := &codexMockTransport{}
	tr.onSend = func(ctx context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		switch req.Method {
		case "thread/start":
			var raw map[string]any
			_ = json.Unmarshal(req.Params, &raw)
			mu.Lock()
			threadStartBody = raw
			mu.Unlock()
			b, _ := json.Marshal(map[string]any{
				"approvalPolicy":    "never",
				"approvalsReviewer": "user",
				"cwd":               repoDir,
				"model":             "gpt-5.4",
				"modelProvider":     "openai",
				"sandbox":           map[string]any{"type": "dangerFullAccess"},
				"thread":            mockThreadWire("thr-sb", []any{}),
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "turn/start":
			var raw map[string]any
			_ = json.Unmarshal(req.Params, &raw)
			mu.Lock()
			turnStartBodies = append(turnStartBodies, raw)
			turnIdx := len(turnStartBodies)
			mu.Unlock()
			turnID := fmt.Sprintf("turn-sb-%d", turnIdx)
			b, _ := json.Marshal(map[string]any{
				"turn": map[string]any{"id": turnID, "status": "inProgress", "items": []any{}},
			})
			notifyWG.Add(1)
			go func(tid string) {
				defer notifyWG.Done()
				tr.emitNotify(context.Background(), "turn/completed", map[string]any{
					"threadId": "thr-sb",
					"turn":     map[string]any{"id": tid, "status": "completed", "durationMs": 50, "items": []any{}},
				})
			}(turnID)
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		default:
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
		}
	}

	svc, err := agentsvc.New(agentsvc.Options{
		StateDir: filepath.Join(tmp, "state"),
		CodexTransportFactory: func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
			return tr, "/opt/homebrew/bin/codex", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.RegisterDriver(codex.NewDriver(codex.Options{Service: svc}))
	defer svc.Close()

	proj, _, err := svc.AddProject("SandboxRepo", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "SB Talk", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	if sess.RuntimeMode != agentproto.RuntimeModeFullAccess {
		t.Fatalf("expected initial runtime_mode=%q, got %q", agentproto.RuntimeModeFullAccess, sess.RuntimeMode)
	}

	if _, _, err := svc.StartTurn(context.Background(), sess.ID, "full access turn", "", ""); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.StartTurnWithSandbox(context.Background(), sess.ID, "read only turn", "", "", agentproto.RuntimeModeReadOnly); err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	tsBody := threadStartBody
	turnBodies := append([]map[string]any(nil), turnStartBodies...)
	mu.Unlock()

	if got := tsBody["sandbox"]; got != "danger-full-access" {
		t.Fatalf("expected thread/start sandbox=danger-full-access, got %v (body=%+v)", got, tsBody)
	}
	if got := tsBody["approvalPolicy"]; got != "never" {
		t.Fatalf("expected thread/start approvalPolicy=never, got %v (body=%+v)", got, tsBody)
	}
	if len(turnBodies) != 2 {
		t.Fatalf("expected 2 turn/start calls, got %d", len(turnBodies))
	}
	sp0, _ := turnBodies[0]["sandboxPolicy"].(map[string]any)
	sp1, _ := turnBodies[1]["sandboxPolicy"].(map[string]any)
	if sp0["type"] != "dangerFullAccess" || turnBodies[0]["approvalPolicy"] != "never" {
		t.Fatalf("unexpected turn 1 sandboxPolicy/approvalPolicy: %+v", turnBodies[0])
	}
	if sp1["type"] != "readOnly" || turnBodies[1]["approvalPolicy"] != "on-request" {
		t.Fatalf("unexpected turn 2 sandboxPolicy/approvalPolicy: %+v", turnBodies[1])
	}

	notifyWG.Wait()
	_ = svc.Close()

	// Re-open Store from disk to verify runtime_mode persisted across restarts.
	svc2, err := agentsvc.New(agentsvc.Options{StateDir: filepath.Join(tmp, "state")})
	if err != nil {
		t.Fatal(err)
	}
	svc2.RegisterDriver(codex.NewDriver(codex.Options{Service: svc2}))
	defer svc2.Close()
	persisted, _, ok := svc2.TestStore().FindSession(sess.ID)
	if !ok || persisted.RuntimeMode != agentproto.RuntimeModeReadOnly {
		t.Fatalf("expected persisted runtime_mode=%q, got ok=%v sess=%+v", agentproto.RuntimeModeReadOnly, ok, persisted)
	}
}

func TestServiceSetSessionSettledAndAutoReopen(t *testing.T) {
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}

	mockThreadWire := func(id string, turns []any) map[string]any {
		return map[string]any{
			"id":            id,
			"projectId":     nil,
			"sessionId":     "sess-settle-1",
			"cliVersion":    "1.0.0",
			"createdAt":     1700000000,
			"cwd":           repoDir,
			"modelProvider": "openai",
			"preview":       "",
			"source":        "exec",
			"status":        map[string]any{"type": "idle"},
			"turns":         turns,
			"updatedAt":     1700000000,
			"ephemeral":     false,
		}
	}
	tr := &codexMockTransport{}
	tr.onSend = func(ctx context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		switch req.Method {
		case "thread/start":
			b, _ := json.Marshal(map[string]any{
				"approvalPolicy":    "on-request",
				"approvalsReviewer": "user",
				"cwd":               repoDir,
				"model":             "gpt-5.4",
				"modelProvider":     "openai",
				"sandbox":           map[string]any{"type": "workspaceWrite"},
				"thread":            mockThreadWire("thr-settle", []any{}),
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "turn/start":
			b, _ := json.Marshal(map[string]any{
				"turn": map[string]any{"id": "turn-settle-1", "status": "inProgress", "items": []any{}},
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		default:
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
		}
	}

	stateDir := filepath.Join(tmp, "state")
	svc, err := agentsvc.New(agentsvc.Options{
		StateDir: stateDir,
		CodexTransportFactory: func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
			return tr, "/opt/homebrew/bin/codex", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.RegisterDriver(codex.NewDriver(codex.Options{Service: svc}))
	defer svc.Close()

	proj, _, err := svc.AddProject("SettleRepo", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "Settle Target", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	// Pinning then settling clears pin state cleanly.
	if sess, _, err = svc.SetSessionPinned(sess.ID, true); err != nil {
		t.Fatal(err)
	}
	if sess.PinnedAt == nil {
		t.Fatalf("expected PinnedAt set, got %+v", sess)
	}
	if sess, _, err = svc.SetSessionSettled(sess.ID, true); err != nil {
		t.Fatal(err)
	}
	if sess.SettledAt == nil || sess.PinnedAt != nil || sess.PinOrderKey != "" {
		t.Fatalf("expected SettledAt set and Pin cleared, got %+v", sess)
	}

	// Reload from disk preserves settled state.
	svc2, err := agentsvc.New(agentsvc.Options{
		StateDir: stateDir,
		CodexTransportFactory: func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
			return tr, "/opt/homebrew/bin/codex", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	svc2.RegisterDriver(codex.NewDriver(codex.Options{Service: svc2}))
	defer svc2.Close()
	snap2 := svc2.Index()
	if len(snap2.Sessions) != 1 || snap2.Sessions[0].SettledAt == nil {
		t.Fatalf("reloaded SettledAt lost: %+v", snap2.Sessions)
	}

	// Sending a new turn on a settled session clears SettledAt and sets TurnStartedAt.
	updated, _, err := svc2.StartTurn(context.Background(), sess.ID, "reopen work", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if updated.SettledAt != nil || updated.TurnStartedAt == nil || updated.Status != "running" {
		t.Fatalf("expected reopened running session with TurnStartedAt, got %+v", updated)
	}

	// Pinning a settled session also clears SettledAt.
	if sess, _, err = svc2.SetSessionSettled(sess.ID, true); err != nil {
		t.Fatal(err)
	}
	if sess, _, err = svc2.SetSessionPinned(sess.ID, true); err != nil {
		t.Fatal(err)
	}
	if sess.SettledAt != nil || sess.PinnedAt == nil {
		t.Fatalf("expected Pin to clear SettledAt, got %+v", sess)
	}

	// Settling an unread failed session clears HasUnread and syncs AckedUnreadKey,
	// even if SettledAt was already populated.
	if _, _, err := svc2.TestStore().UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.Status = "error"
		st.HasUnread = true
		st.LastUnreadKey = "turn:fail-1"
		st.AckedUnreadKey = ""
	}); err != nil {
		t.Fatal(err)
	}
	if sess, _, err = svc2.SetSessionSettled(sess.ID, true); err != nil {
		t.Fatal(err)
	}
	if sess.SettledAt == nil || sess.HasUnread || sess.AckedUnreadKey != "turn:fail-1" {
		t.Fatalf("expected SetSessionSettled to clear HasUnread and ack unread key, got %+v", sess)
	}
	// Re-settling an already-settled session that still has HasUnread=true still clears HasUnread.
	if _, _, err := svc2.TestStore().UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.HasUnread = true
		st.LastUnreadKey = "turn:fail-2"
	}); err != nil {
		t.Fatal(err)
	}
	if sess, _, err = svc2.SetSessionSettled(sess.ID, true); err != nil {
		t.Fatal(err)
	}
	if sess.HasUnread || sess.AckedUnreadKey != "turn:fail-2" {
		t.Fatalf("expected re-settling settled session with unread to clear HasUnread, got %+v", sess)
	}
}

func TestStartTurnCompletionAndInterruptRaces(t *testing.T) {
	tmp := t.TempDir()
	settleAgentServiceState(t)
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}

	tr := &codexMockTransport{}

	mockThreadWire := func(id string) map[string]any {
		return map[string]any{
			"id": id, "projectId": nil, "sessionId": "sess-race", "cliVersion": "1.0.0", "createdAt": 1700000000, "cwd": repoDir,
			"modelProvider": "openai", "preview": "", "source": "exec",
			"status": map[string]any{"type": "idle"}, "turns": []any{}, "updatedAt": 1700000000,
			"ephemeral": false,
		}
	}

	var (
		turnNum           int
		inFlightEntered   = make(chan struct{}, 1)
		allowTurn2Return  = make(chan struct{})
		interruptRecorded = make(chan string, 2)
		turnDoneEvents    = make(chan agentproto.SessionEvent, 8)
		svcRef            *agentsvc.Service
	)
	tr.onSend = func(ctx context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		switch req.Method {
		case "thread/start":
			b, _ := json.Marshal(map[string]any{
				"approvalPolicy": "on-request", "approvalsReviewer": "user", "cwd": repoDir,
				"model": "gpt-5.4", "modelProvider": "openai",
				"sandbox": map[string]any{"type": "workspaceWrite"},
				"thread":  mockThreadWire("thr-race"),
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "turn/start":
			turnNum++
			if turnNum == 1 {
				// Emit turn/started + item/started + turn/completed (with DurationMs > 0) BEFORE turn/start returns!
				tr.emitNotify(context.Background(), "turn/started", map[string]any{
					"threadId": "thr-race",
					"turn":     map[string]any{"id": "turn-race-done", "status": "inProgress", "items": []any{}},
				})
				tr.emitNotify(context.Background(), "item/started", map[string]any{
					"threadId": "thr-race", "turnId": "turn-race-done", "startedAtMs": 100,
					"item": map[string]any{"type": "reasoning", "id": "rs-leak", "summary": []any{}, "content": []any{}},
				})
				tr.emitNotify(context.Background(), "turn/completed", map[string]any{
					"threadId": "thr-race",
					"turn":     map[string]any{"id": "turn-race-done", "status": "completed", "durationMs": 320, "items": []any{}},
				})
				// Wait until turn_completed listener finishes before RPC response returns.
				deadline := time.After(2 * time.Second)
			waitLoop:
				for {
					select {
					case ev := <-turnDoneEvents:
						if ev.TurnID == "turn-race-done" {
							break waitLoop
						}
					case <-deadline:
						return agentsvc.MockJSONRPCResponse{}, fmt.Errorf("timed out waiting for turn_completed listener")
					}
				}
				b, _ := json.Marshal(map[string]any{
					"turn": map[string]any{"id": "turn-race-done", "status": "completed", "items": []any{}},
				})
				return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
			}
			// Turn 2: hold turn/start in flight so InterruptTurn runs before turnID arrives.
			select {
			case inFlightEntered <- struct{}{}:
			default:
			}
			<-allowTurn2Return
			b, _ := json.Marshal(map[string]any{
				"turn": map[string]any{"id": "turn-race-int", "status": "inProgress", "items": []any{}},
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "turn/interrupt":
			var in struct {
				ThreadID string `json:"threadId"`
				TurnID   string `json:"turnId"`
			}
			_ = json.Unmarshal(req.Params, &in)
			interruptRecorded <- in.TurnID
			go tr.emitNotify(context.Background(), "turn/completed", map[string]any{
				"threadId": in.ThreadID,
				"turn":     map[string]any{"id": in.TurnID, "status": "interrupted", "durationMs": 45, "items": []any{}},
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
		case "thread/read":
			b, _ := json.Marshal(map[string]any{"thread": mockThreadWire("thr-race")})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		default:
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
		}
	}

	svc, err := agentsvc.New(agentsvc.Options{
		StateDir: filepath.Join(tmp, "state"),
		CodexTransportFactory: func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
			return tr, "/opt/homebrew/bin/codex", nil
		},
		OnSessionEvent: func(ev agentproto.SessionEvent) {
			if ev.Type == "turn_completed" {
				turnDoneEvents <- ev
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.RegisterDriver(codex.NewDriver(codex.Options{Service: svc}))
	svcRef = svc
	defer svc.Close()

	proj, _, err := svc.AddProject("RaceRepo", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "Race Session", "", "")
	if err != nil {
		t.Fatal(err)
	}

	// Subcase A: fast turn completes before turn/start returns -> activeTurn & runtime maps stay clean.
	if _, _, err := svc.StartTurn(context.Background(), sess.ID, "fast turn", "", ""); err != nil {
		t.Fatalf("StartTurn 1: %v", err)
	}
	if active := svcRef.TestActiveTurn(sess.ID); active != "" {
		t.Fatalf("expected activeTurn cleared after pre-return completion, got %q", active)
	}
	leftTurn, leftThought := svcRef.TestTurnRuntimeCounts()
	if leftTurn != 0 || leftThought != 0 {
		t.Fatalf("expected runtime timing maps cleaned on completion, got turn=%d thought=%d", leftTurn, leftThought)
	}

	// Subcase B: InterruptTurn called while turn/start RPC is in flight.
	turn2Err := make(chan error, 1)
	go func() {
		_, _, err := svc.StartTurn(context.Background(), sess.ID, "slow turn", "", "")
		turn2Err <- err
	}()
	select {
	case <-inFlightEntered:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for in-flight turn/start")
	}
	if err := svc.InterruptTurn(context.Background(), sess.ID); err != nil {
		t.Fatalf("InterruptTurn while in-flight: %v", err)
	}
	close(allowTurn2Return)
	if err := <-turn2Err; err != nil {
		t.Fatalf("StartTurn 2 failed: %v", err)
	}
	select {
	case tid := <-interruptRecorded:
		if tid != "turn-race-int" {
			t.Fatalf("expected interrupt for turn-race-int, got %q", tid)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("expected deferred turn/interrupt RPC after in-flight turn/start returned")
	}
}

func TestHydrateSessionSingleTurnBudgetAndProcessError(t *testing.T) {
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	stateDir := filepath.Join(tmp, "state")

	// Subcase A: missing codex binary returns error when session has ThreadID.
	st, err := agentsvc.NewStore(filepath.Join(stateDir, "agent_store.json"))
	if err != nil {
		t.Fatal(err)
	}
	proj, _, _, err := st.AddProject("HydrateRepo", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sessErr, _, err := st.CreateSessionWithSandbox(proj.ID, "Broken Hydrate", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.UpdateSession(sessErr.ID, func(s *agentproto.Session) {
		s.SetActiveNativeThreadID("thr-broken")
	}); err != nil {
		t.Fatal(err)
	}

	svcBroken, err := agentsvc.New(agentsvc.Options{
		StateDir: stateDir,
		CodexTransportFactory: func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
			return nil, "", fmt.Errorf("codex binary missing")
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	svcBroken.RegisterDriver(codex.NewDriver(codex.Options{Service: svcBroken}))
	defer svcBroken.Close()

	if _, err := svcBroken.HydrateSession(context.Background(), sessErr.ID); err == nil {
		t.Fatal("expected HydrateSession error when ThreadID is non-empty and process fails to start")
	}

	// Subcase B: single oversized turn (> 1.1 MiB) is trimmed strictly below hydrateBudgetBytes.
	hugeText := strings.Repeat("Z", 600*1024)
	hugeOutput := strings.Repeat("out-line\n", 12*1024) // ~108 KiB each before item truncation
	cmdItems := make([]any, 0, 82)
	cmdItems = append(cmdItems, map[string]any{
		"type": "userMessage", "id": "u-big",
		"content": []any{map[string]any{"type": "text", "text": hugeText}},
	})
	for i := range 80 {
		cmdItems = append(cmdItems, map[string]any{
			"type": "commandExecution", "id": fmt.Sprintf("cmd-%02d", i),
			"command":          fmt.Sprintf("echo step-%02d", i),
			"cwd":              repoDir,
			"commandActions":   []any{},
			"aggregatedOutput": hugeOutput,
			"status":           "completed",
		})
	}
	cmdItems = append(cmdItems, map[string]any{
		"type": "agentMessage", "id": "a-big", "text": hugeText,
	})

	tr := &codexMockTransport{}
	tr.onSend = func(ctx context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		if req.Method == "thread/read" {
			b, _ := json.Marshal(map[string]any{
				"thread": map[string]any{
					"id": "thr-big", "projectId": nil, "sessionId": "sess-big", "cliVersion": "1.0.0", "createdAt": 1700000000,
					"cwd": repoDir, "modelProvider": "openai", "preview": "", "source": "exec",
					"status": map[string]any{"type": "idle"}, "updatedAt": 1700000000, "ephemeral": false,
					"turns": []any{
						map[string]any{"id": "turn-big", "status": "completed", "items": cmdItems},
					},
				},
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		}
		return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
	}
	svcBig, err := agentsvc.New(agentsvc.Options{
		StateDir: filepath.Join(tmp, "state-big"),
		CodexTransportFactory: func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
			return tr, "/opt/homebrew/bin/codex", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	svcBig.RegisterDriver(codex.NewDriver(codex.Options{Service: svcBig}))
	defer svcBig.Close()

	projBig, _, err := svcBig.AddProject("BigRepo", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sessBig, _, err := svcBig.CreateSession(projBig.ID, "Huge Turn", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svcBig.TestStore().UpdateSession(sessBig.ID, func(s *agentproto.Session) {
		s.SetActiveNativeThreadID("thr-big")
	}); err != nil {
		t.Fatal(err)
	}

	hyd, err := svcBig.HydrateSession(context.Background(), sessBig.ID)
	if err != nil {
		t.Fatalf("HydrateSession huge single turn: %v", err)
	}
	encoded, err := json.Marshal(hyd)
	if err != nil {
		t.Fatal(err)
	}
	if !hyd.Truncated || len(hyd.Turns) != 1 || len(encoded) > agentsvc.TestHydrateBudgetBytes {
		t.Fatalf("expected truncated single turn <= %d bytes, got truncated=%v turns=%d bytes=%d", agentsvc.TestHydrateBudgetBytes, hyd.Truncated, len(hyd.Turns), len(encoded))
	}
}

func TestServiceSetSessionUnreadLifecycle(t *testing.T) {
	tmp := t.TempDir()
	settleAgentServiceState(t)
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}

	mockThreadWire := func(id string) map[string]any {
		return map[string]any{
			"id": id, "projectId": nil, "sessionId": "sess-unread", "cliVersion": "1.0.0",
			"createdAt": 1700000000, "cwd": repoDir, "modelProvider": "openai", "preview": "",
			"source": "exec", "status": map[string]any{"type": "idle"}, "turns": []any{},
			"updatedAt": 1700000000, "ephemeral": false,
		}
	}
	tr := &codexMockTransport{}
	tr.onSend = func(ctx context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		switch req.Method {
		case "thread/start":
			b, _ := json.Marshal(map[string]any{
				"approvalPolicy":    "on-request",
				"approvalsReviewer": "user",
				"cwd":               repoDir,
				"model":             "gpt-5.4",
				"modelProvider":     "openai",
				"sandbox":           map[string]any{"type": "workspaceWrite"},
				"thread":            mockThreadWire("thr-unread"),
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "turn/start":
			b, _ := json.Marshal(map[string]any{
				"turn": map[string]any{"id": "turn-unread-run", "status": "inProgress", "items": []any{}},
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		default:
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
		}
	}

	stateDir := filepath.Join(tmp, "state")
	svc, err := agentsvc.New(agentsvc.Options{
		StateDir: stateDir,
		CodexTransportFactory: func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
			return tr, "/opt/homebrew/bin/codex", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.RegisterDriver(codex.NewDriver(codex.Options{Service: svc}))
	proj, _, err := svc.AddProject("UnreadRepo", repoDir)
	if err != nil {
		svc.Close()
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "Unread Target", "gpt-5.4", "medium")
	if err != nil {
		svc.Close()
		t.Fatal(err)
	}
	oldUpdatedAt := sess.UpdatedAt - 48*3600*1000
	if _, _, _, err := svc.TestStore().UpdateSessionAny(sess.ID, false, func(st *agentproto.Session) bool {
		st.UpdatedAt = oldUpdatedAt
		st.CreatedAt = oldUpdatedAt
		st.LastUnreadKey = "turn:old"
		st.AckedUnreadKey = "turn:old"
		return true
	}); err != nil {
		svc.Close()
		t.Fatal(err)
	}

	// 1. Mark read session unread preserves UpdatedAt, clears matching AckedUnreadKey, and persists across Store reload.
	marked, _, err := svc.SetSessionUnread(sess.ID, true)
	if err != nil {
		svc.Close()
		t.Fatal(err)
	}
	if !marked.HasUnread || marked.AckedUnreadKey != "" || marked.UpdatedAt != oldUpdatedAt {
		svc.Close()
		t.Fatalf("unexpected unread session: %+v (want UpdatedAt=%d)", marked, oldUpdatedAt)
	}
	if err := svc.Close(); err != nil {
		t.Fatal(err)
	}

	svc2, err := agentsvc.New(agentsvc.Options{
		StateDir: stateDir,
		CodexTransportFactory: func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
			return tr, "/opt/homebrew/bin/codex", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	svc2.RegisterDriver(codex.NewDriver(codex.Options{Service: svc2}))
	defer svc2.Close()

	reloaded, _, ok := svc2.FindSession(sess.ID)
	if !ok || !reloaded.HasUnread {
		t.Fatalf("expected unread state to survive store reload, got ok=%v sess=%+v", ok, reloaded)
	}

	// 2. Mark unread session read clears HasUnread and restores AckedUnreadKey from LastUnreadKey.
	cleared, _, err := svc2.SetSessionUnread(sess.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if cleared.HasUnread || cleared.AckedUnreadKey != "turn:old" {
		t.Fatalf("expected SetSessionUnread(false) to clear unread and ack LastUnreadKey, got %+v", cleared)
	}
	if _, _, err := svc2.SetSessionUnread(sess.ID, true); err != nil {
		t.Fatal(err)
	}
	cleared2, _, err := svc2.MarkSessionRead(sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if cleared2.HasUnread || cleared2.AckedUnreadKey != "turn:old" {
		t.Fatalf("expected MarkSessionRead to clear unread, got %+v", cleared2)
	}

	// 3. Settling clears unread; marking a settled session unread reopens it while keeping UpdatedAt.
	if _, _, err := svc2.SetSessionUnread(sess.ID, true); err != nil {
		t.Fatal(err)
	}
	settled, _, err := svc2.SetSessionSettled(sess.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	if settled.SettledAt == nil || settled.HasUnread {
		t.Fatalf("expected SetSessionSettled to clear unread, got %+v", settled)
	}
	settledUpdatedAt := settled.UpdatedAt
	reopened, _, err := svc2.SetSessionUnread(sess.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.SettledAt != nil || !reopened.HasUnread || reopened.UpdatedAt != settledUpdatedAt {
		t.Fatalf("expected SetSessionUnread(true) on settled session to reopen without touching UpdatedAt, got %+v", reopened)
	}

	// 4. Starting a turn marks session running and clears unread; marking a running session unread is a no-op.
	running, _, err := svc2.StartTurn(context.Background(), sess.ID, "work", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if running.Status != "running" || running.HasUnread {
		t.Fatalf("expected StartTurn to clear unread, got %+v", running)
	}
	stillRunning, _, err := svc2.SetSessionUnread(sess.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	if stillRunning.HasUnread {
		t.Fatalf("expected SetSessionUnread(true) on running session to be a no-op, got %+v", stillRunning)
	}

	// Complete the turn, mark read, mark unread again -> re-broadcasting the same firstUnread keeps HasUnread=true;
	// marking read again re-acks it so another re-broadcast keeps HasUnread=false.
	tr.emitNotify(context.Background(), "turn/completed", map[string]any{
		"threadId": "thr-unread",
		"turn":     map[string]any{"id": "turn-unread-run", "status": "completed", "items": []any{}},
	})
	deadline := time.Now().Add(2 * time.Second)
	for {
		cur, _, ok := svc2.FindSession(sess.ID)
		if ok && cur.Status == "idle" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for turn/completed")
		}
		time.Sleep(10 * time.Millisecond)
	}
	readAfterTurn, _, err := svc2.MarkSessionRead(sess.ID)
	if err != nil || readAfterTurn.HasUnread || readAfterTurn.AckedUnreadKey != "turn:turn-unread-run" {
		t.Fatalf("expected MarkSessionRead after turn to ack turn-unread-run, got %+v err=%v", readAfterTurn, err)
	}
	reUnread, _, err := svc2.SetSessionUnread(sess.ID, true)
	if err != nil || !reUnread.HasUnread || reUnread.AckedUnreadKey != "" {
		t.Fatalf("expected SetSessionUnread(true) to un-ack turn-unread-run, got %+v err=%v", reUnread, err)
	}
	tr.emitNotify(context.Background(), "thread/readState/changed", map[string]any{
		"threadId": "thr-unread",
		"readState": map[string]any{
			"revision":    "r-rebroadcast-unread",
			"firstUnread": map[string]any{"type": "turn", "turnId": "turn-unread-run"},
		},
	})
	time.Sleep(30 * time.Millisecond)
	if cur, _, ok := svc2.FindSession(sess.ID); !ok || !cur.HasUnread {
		t.Fatalf("expected thread/readState/changed for un-acked turn to keep HasUnread=true, got %+v", cur)
	}
	reAcked, _, err := svc2.MarkSessionRead(sess.ID)
	if err != nil || reAcked.HasUnread || reAcked.AckedUnreadKey != "turn:turn-unread-run" {
		t.Fatalf("expected second MarkSessionRead to re-ack turn-unread-run, got %+v err=%v", reAcked, err)
	}
	tr.emitNotify(context.Background(), "thread/readState/changed", map[string]any{
		"threadId": "thr-unread",
		"readState": map[string]any{
			"revision":    "r-rebroadcast-read",
			"firstUnread": map[string]any{"type": "turn", "turnId": "turn-unread-run"},
		},
	})
	time.Sleep(30 * time.Millisecond)
	if cur, _, ok := svc2.FindSession(sess.ID); !ok || cur.HasUnread {
		t.Fatalf("expected re-broadcast after MarkSessionRead to keep HasUnread=false, got %+v", cur)
	}

	// 5. Archived session returns ErrSessionNotFound on SetSessionUnread(true).
	if _, err := svc2.ArchiveSession(context.Background(), sess.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc2.SetSessionUnread(sess.ID, true); !errors.Is(err, agentsvc.ErrSessionNotFound) {
		t.Fatalf("expected ErrSessionNotFound for archived session, got %v", err)
	}
}
