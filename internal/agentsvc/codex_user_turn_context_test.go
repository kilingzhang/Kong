package agentsvc_test

import (
	"context"
	"encoding/json"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/codex"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

type stubCodexExtBridge struct {
	mu     sync.Mutex
	blocks []agentsvc.ExtensionContextBlock
}

func (b *stubCodexExtBridge) setBlocks(blocks ...agentsvc.ExtensionContextBlock) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.blocks = append([]agentsvc.ExtensionContextBlock(nil), blocks...)
}

func (b *stubCodexExtBridge) HasActiveExtensions() bool { return true }
func (b *stubCodexExtBridge) EnabledSkillDirs(string, string) []agentsvc.ExtensionSkillDirSpec {
	return nil
}
func (b *stubCodexExtBridge) ClaudePluginViewDirs(string, string) []string { return nil }
func (b *stubCodexExtBridge) RunBeforeTurnStart(context.Context, agentsvc.ExtensionBeforeTurnInput) ([]agentsvc.ExtensionContextBlock, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]agentsvc.ExtensionContextBlock(nil), b.blocks...), nil
}
func (b *stubCodexExtBridge) NotifyStepObserved(agentsvc.ExtensionStepInput)        {}
func (b *stubCodexExtBridge) NotifyApprovalRequest(agentsvc.ExtensionApprovalInput) {}
func (b *stubCodexExtBridge) NotifyTurnSettled(agentsvc.ExtensionSettledInput)      {}
func (b *stubCodexExtBridge) EnsureSessionMonitors(string, string, string)          {}

func TestCodexExtensionBlocksAndExtraContextStayOutOfDeveloperInstructions(t *testing.T) {
	stateDir := t.TempDir()
	projDir := filepath.Join(stateDir, "proj")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}

	var (
		mu             sync.Mutex
		threadStarts   int
		threadResumes  int
		threadUnsubs   int
		devInstrSeen   []string
		turnInputTexts []string
		turnSeq        int
	)
	tr := &codexMockTransport{}
	tr.onSend = func(ctx context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		switch req.Method {
		case "account/read":
			b, _ := json.Marshal(map[string]any{"requiresOpenaiAuth": false})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "model/list":
			b, _ := json.Marshal(map[string]any{"data": []any{map[string]any{
				"id": "gpt-5.4", "model": "gpt-5.4", "displayName": "GPT-5.4", "isDefault": true,
				"defaultReasoningEffort": "medium",
			}}})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "thread/start":
			var p struct {
				DeveloperInstructions string `json:"developerInstructions"`
			}
			_ = json.Unmarshal(req.Params, &p)
			mu.Lock()
			threadStarts++
			devInstrSeen = append(devInstrSeen, p.DeveloperInstructions)
			mu.Unlock()
			b, _ := json.Marshal(map[string]any{
				"approvalPolicy":    "on-request",
				"approvalsReviewer": "user",
				"cwd":               projDir,
				"model":             "gpt-5.4",
				"modelProvider":     "openai",
				"sandbox":           map[string]any{"type": "workspaceWrite"},
				"thread": map[string]any{
					"id": "th-codex-stable", "projectId": nil, "sessionId": "sess-wire-1", "cliVersion": "1.0.0", "createdAt": 1700000000,
					"cwd": projDir, "modelProvider": "openai", "preview": "", "source": "exec",
					"status": map[string]any{"type": "idle"}, "turns": []any{}, "updatedAt": 1700000000, "ephemeral": false,
				},
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "thread/resume":
			mu.Lock()
			threadResumes++
			mu.Unlock()
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
		case "thread/unsubscribe":
			mu.Lock()
			threadUnsubs++
			mu.Unlock()
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
		case "turn/start":
			var p struct {
				Input []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"input"`
			}
			_ = json.Unmarshal(req.Params, &p)
			mu.Lock()
			turnSeq++
			turnID := fmt.Sprintf("turn-%d", turnSeq)
			if len(p.Input) > 0 {
				turnInputTexts = append(turnInputTexts, p.Input[0].Text)
			}
			mu.Unlock()
			b, _ := json.Marshal(map[string]any{
				"turn": map[string]any{"id": turnID, "status": "inProgress", "items": []any{}},
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		}
		return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
	}

	svc, err := agentsvc.New(agentsvc.Options{
		StateDir: stateDir,
		CodexTransportFactory: func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
			return tr, "/usr/local/bin/codex", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.RegisterDriver(codex.NewDriver(codex.Options{Service: svc}))
	defer svc.Close()

	bridge := &stubCodexExtBridge{}
	svc.SetExtensionBridge(bridge)

	proj, _, err := svc.AddProject("Proj", projDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "Codex Stability", "", "")
	if err != nil {
		t.Fatal(err)
	}

	completeTurn := func(turnID string) {
		tr.emitNotify(context.Background(), "turn/completed", map[string]any{
			"threadId": "th-codex-stable",
			"turn": map[string]any{
				"id":     turnID,
				"status": "completed",
				"items":  []any{},
			},
		})
	}

	// Turn 1: bootstrap + selection_context + ExtraContext.
	bridge.setBlocks(
		agentsvc.ExtensionContextBlock{PluginID: "artideck", Label: "session_bootstrap", Content: "using-ryugi bootstrap instructions"},
		agentsvc.ExtensionContextBlock{PluginID: "artideck", Label: "selection_context", Content: `<kong_extension_context plugin="artideck" label="selection_context">Unread 1</kong_extension_context>`},
	)
	turnOpts1 := agentsvc.ExportToTurnOptions(agentproto.StartTurnOptions{
		SessionID:    sess.ID,
		Prompt:       "First prompt",
		ExtraContext: "Reply in English.",
	})
	_, turn1, err := svc.StartTurnWithOptions(context.Background(), sess.ID, "First prompt", turnOpts1)
	if err != nil {
		t.Fatalf("turn 1: %v", err)
	}
	completeTurn(turn1)

	// Turn 2: session_bootstrap gone, selection_context mutated, ExtraContext cleared.
	bridge.setBlocks(
		agentsvc.ExtensionContextBlock{PluginID: "artideck", Label: "selection_context", Content: `<kong_extension_context plugin="artideck" label="selection_context">Unread 2</kong_extension_context>`},
	)
	_, turn2, err := svc.StartTurnWithOptions(context.Background(), sess.ID, "Second prompt", agentproto.TurnOptions{})
	if err != nil {
		t.Fatalf("turn 2: %v", err)
	}
	completeTurn(turn2)

	// Turn 3: no extension blocks, ExtraContext via EnqueueTurn path.
	bridge.setBlocks()
	enq, err := svc.EnqueueTurn(context.Background(), agentproto.StartTurnOptions{
		SessionID:    sess.ID,
		Prompt:       "Third prompt",
		ExtraContext: "Another per-turn hint.",
	})
	if err != nil {
		t.Fatalf("turn 3 enqueue: %v", err)
	}
	if !enq.Dispatched || enq.TurnID == "" {
		t.Fatalf("expected turn 3 to dispatch immediately, got %+v", enq)
	}
	completeTurn(enq.TurnID)

	mu.Lock()
	defer mu.Unlock()
	if threadStarts != 1 {
		t.Fatalf("thread/start count = %d, want 1", threadStarts)
	}
	if threadUnsubs != 0 || threadResumes != 0 {
		t.Fatalf("expected zero thread reloads for per-turn extension/extra context, got unsubscribe=%d resume=%d", threadUnsubs, threadResumes)
	}
	if len(devInstrSeen) != 1 || devInstrSeen[0] != "" {
		t.Fatalf("expected empty Codex developerInstructions, got %#v", devInstrSeen)
	}
	if len(turnInputTexts) != 3 {
		t.Fatalf("expected 3 turn inputs, got %d", len(turnInputTexts))
	}

	// Verify each turn received its own per-turn context in the user turn input and strips cleanly for display.
	if !strings.Contains(turnInputTexts[0], "using-ryugi bootstrap instructions") ||
		!strings.Contains(turnInputTexts[0], "Unread 1") ||
		!strings.Contains(turnInputTexts[0], "Reply in English.") {
		t.Fatalf("turn 1 missing expected UserTurnContext:\n%s", turnInputTexts[0])
	}
	if got := agentproto.StripConversationContext(turnInputTexts[0], sess); got != "First prompt" {
		t.Fatalf("turn 1 stripped prompt = %q, want %q", got, "First prompt")
	}

	if strings.Contains(turnInputTexts[1], "using-ryugi bootstrap instructions") ||
		!strings.Contains(turnInputTexts[1], "Unread 2") ||
		strings.Contains(turnInputTexts[1], "Reply in English.") {
		t.Fatalf("turn 2 unexpected UserTurnContext:\n%s", turnInputTexts[1])
	}
	if got := agentproto.StripConversationContext(turnInputTexts[1], sess); got != "Second prompt" {
		t.Fatalf("turn 2 stripped prompt = %q, want %q", got, "Second prompt")
	}

	if strings.Contains(turnInputTexts[2], "Unread 2") ||
		!strings.Contains(turnInputTexts[2], "Another per-turn hint.") {
		t.Fatalf("turn 3 unexpected UserTurnContext:\n%s", turnInputTexts[2])
	}
	if got := agentproto.StripConversationContext(turnInputTexts[2], sess); got != "Third prompt" {
		t.Fatalf("turn 3 stripped prompt = %q, want %q", got, "Third prompt")
	}
}

func TestStripConversationContextHandlesSideChatWrappingUserTurnContext(t *testing.T) {
	sess := agentproto.Session{
		SideChat: &agentproto.SideChatState{
			ForkedFromParent: true,
			ContextFraming:   agentsvc.TestSideChatFraming,
			MergeBackPrefix:  agentsvc.TestMakeMergeBackPrefix("side digest"),
		},
	}
	userTurnPrompt := agentsvc.TestSchedulerContextOpenTag + "\n" +
		`<kong_extension_context plugin="artideck" label="selection_context">Unread 1</kong_extension_context>` + "\n" +
		agentsvc.TestSchedulerContextCloseTag + agentsvc.TestConversationContextSeparator + "What changed?"

	// Side-chat framing wrapping UserTurnContext (Codex first side-chat turn).
	sideWrapped := agentsvc.TestSideChatFraming + agentsvc.TestConversationContextSeparator + userTurnPrompt
	if got := agentproto.StripConversationContext(sideWrapped, sess); got != "What changed?" {
		t.Fatalf("side-chat wrapped StripConversationContext = %q, want %q", got, "What changed?")
	}

	// Merge-back prefix wrapping UserTurnContext (Codex merge-back turn).
	mergeWrapped := agentsvc.TestMakeMergeBackPrefix("side digest") + agentsvc.TestConversationContextSeparator + userTurnPrompt
	if got := agentproto.StripConversationContext(mergeWrapped, sess); got != "What changed?" {
		t.Fatalf("merge-back wrapped StripConversationContext = %q, want %q", got, "What changed?")
	}
}
