package agentsvc_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/codex"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// listedTurns answers thread/turns/list in the order asked for, as Codex does.
func listedTurns[T any](params json.RawMessage, oldestFirst []T) []T {
	var in struct {
		SortDirection string `json:"sortDirection"`
	}
	_ = json.Unmarshal(params, &in)
	ordered := slices.Clone(oldestFirst)
	if in.SortDirection == "desc" {
		slices.Reverse(ordered)
	}
	return ordered
}

func newSideChatTestService(t *testing.T) (*agentsvc.Service, agentproto.Project, agentproto.Session) {
	t.Helper()
	svc, err := agentsvc.New(agentsvc.Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	svc.RegisterDriver(codex.NewDriver(codex.Options{Service: svc}))
	t.Cleanup(func() { _ = svc.Close() })
	proj, _, err := svc.AddProject("Sidechat", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	parent, _, err := svc.CreateSession(proj.ID, "Parent", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	return svc, proj, parent
}

func TestCreateSideChatLinksParentAndStartsPending(t *testing.T) {
	svc, _, parent := newSideChatTestService(t)
	side, snap, err := svc.CreateSideChat(agentproto.CreateSideChatOptions{
		ParentSessionID: parent.ID,
		Model:           "gpt-5.4",
		ReasoningEffort: "high",
		RuntimeMode:     agentproto.RuntimeModeReadOnly,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !side.IsSideChat() || side.Lineage.ParentSessionID != parent.ID || side.SideChat == nil || !side.SideChat.ForkPending {
		t.Fatalf("unexpected side chat: %+v", side)
	}
	if side.ActiveNativeThreadID() != "" {
		t.Fatalf("side chat should not create a thread before its first message")
	}
	if side.UserSelection.Model != "gpt-5.4" || side.UserSelection.Effort != "high" || side.RuntimeMode != agentproto.RuntimeModeReadOnly {
		t.Fatalf("side chat did not snapshot settings: %+v", side)
	}
	found := false
	for _, sess := range snap.Sessions {
		if sess.ID == side.ID {
			found = true
		}
	}
	if !found {
		t.Fatalf("side chat missing from index snapshot")
	}
}

func TestCreateSideChatRejectsNesting(t *testing.T) {
	svc, _, parent := newSideChatTestService(t)
	side, _, err := svc.CreateSideChat(agentproto.CreateSideChatOptions{ParentSessionID: parent.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.CreateSideChat(agentproto.CreateSideChatOptions{ParentSessionID: side.ID}); err == nil {
		t.Fatalf("expected nested side chat to be rejected")
	}
}

func TestCreateSideChatRejectsUnavailableProject(t *testing.T) {
	svc, proj, parent := newSideChatTestService(t)
	var diagnostic map[string]any
	svc.TestSetDiag(func(category, event string, fields map[string]any) {
		if category == "agent" && event == "sidechat.create_failed" {
			diagnostic = fields
		}
	})
	if err := os.Remove(proj.RootPath); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.CreateSideChat(agentproto.CreateSideChatOptions{ParentSessionID: parent.ID}); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("create with unavailable project returned %v", err)
	}
	if diagnostic["stage"] != "project_stat" || diagnostic["reason"] != "not_found" || diagnostic["parent_session_id"] != parent.ID {
		t.Fatalf("missing side chat failure diagnosis: %v", diagnostic)
	}
	raw, err := json.Marshal(diagnostic)
	if err != nil || strings.Contains(string(raw), proj.RootPath) {
		t.Fatal("diagnostic should not include a raw path")
	}
}

func TestCloseSideChatDeletesOnlyUnused(t *testing.T) {
	svc, _, parent := newSideChatTestService(t)
	unused, _, err := svc.CreateSideChat(agentproto.CreateSideChatOptions{ParentSessionID: parent.ID})
	if err != nil {
		t.Fatal(err)
	}
	used, _, err := svc.CreateSideChat(agentproto.CreateSideChatOptions{ParentSessionID: parent.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.TestStore().UpdateSession(used.ID, func(st *agentproto.Session) {
		st.MessageCount = 1
	}); err != nil {
		t.Fatal(err)
	}

	if _, deleted, err := svc.CloseSideChat(context.Background(), unused.ID); err != nil || !deleted {
		t.Fatalf("unused side chat should be deleted: deleted=%v err=%v", deleted, err)
	}
	if _, deleted, err := svc.CloseSideChat(context.Background(), used.ID); err != nil || deleted {
		t.Fatalf("used side chat should stay: deleted=%v err=%v", deleted, err)
	}
	if _, _, ok := svc.TestStore().FindSessionAny(unused.ID); ok {
		t.Fatalf("unused side chat still exists")
	}
	if _, _, ok := svc.TestStore().FindSessionAny(used.ID); !ok {
		t.Fatalf("used side chat was deleted")
	}
}

func TestPromoteSideChatDetachesToStandaloneSession(t *testing.T) {
	svc, _, parent := newSideChatTestService(t)
	side, _, err := svc.CreateSideChat(agentproto.CreateSideChatOptions{ParentSessionID: parent.ID})
	if err != nil {
		t.Fatal(err)
	}
	promoted, _, err := svc.PromoteSideChat(context.Background(), side.ID)
	if err != nil {
		t.Fatal(err)
	}
	if promoted.ID != side.ID || promoted.IsSideChat() || promoted.IsHiddenChild() ||
		promoted.Lineage.Kind != agentproto.LineageKindRoot ||
		promoted.Lineage.ParentSessionID != "" ||
		promoted.Lineage.ForkedFromID != parent.ID {
		t.Fatalf("promoted side chat did not detach cleanly in place: %+v", promoted)
	}
	if promoted.SideChat == nil || promoted.SideChat.ForkPending || promoted.SideChat.ContextDigest == "" {
		t.Fatalf("empty promoted side chat should clear ForkPending and seed parent context digest: %+v", promoted.SideChat)
	}
	if _, deleted, err := svc.CloseSideChat(context.Background(), side.ID); err != nil || deleted {
		t.Fatalf("promoted session should not be deleted by CloseSideChat: deleted=%v err=%v", deleted, err)
	}
	if _, err := svc.DeleteSession(context.Background(), parent.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := svc.TestStore().FindSessionAny(side.ID); !ok {
		t.Fatalf("promoted standalone session should survive parent deletion")
	}
}

func TestDeleteSessionCascadesSideChats(t *testing.T) {
	svc, _, parent := newSideChatTestService(t)
	side, _, err := svc.CreateSideChat(agentproto.CreateSideChatOptions{ParentSessionID: parent.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.DeleteSession(context.Background(), parent.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := svc.TestStore().FindSessionAny(side.ID); ok {
		t.Fatalf("side chat survived its parent")
	}
}

func TestSideChatContextKeepsNewestAndReservesFraming(t *testing.T) {
	var lines []string
	for i := 0; i < 200; i++ {
		lines = append(lines, "- User: message "+strings.Repeat("x", 80))
	}
	digest := strings.Join(lines, "\n")
	ctx := agentsvc.TestMakeSideChatContext(agentsvc.TestSideChatFraming, digest, "sess-parent")
	if !strings.HasPrefix(ctx, agentsvc.TestSideChatFraming) {
		t.Fatalf("context lost framing: %q", ctx[:80])
	}
	if !strings.Contains(ctx, "- Earlier items truncated.") {
		t.Fatalf("context did not report truncation")
	}
	if len(ctx) > agentsvc.TestSideChatContextMaxChars+len(agentsvc.TestSideChatFraming) {
		t.Fatalf("context exceeded cap: %d", len(ctx))
	}
	if !strings.Contains(ctx, "message "+strings.Repeat("x", 80)) {
		t.Fatalf("context lost digest lines")
	}
}

func TestMergeBackRejectsRunningSideChat(t *testing.T) {
	svc, _, parent := newSideChatTestService(t)
	side, _, err := svc.CreateSideChat(agentproto.CreateSideChatOptions{ParentSessionID: parent.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.TestStore().UpdateSession(side.ID, func(st *agentproto.Session) {
		st.SetActiveNativeThreadID("side-thread")
		st.Status = "running"
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.MergeBackSideChat(context.Background(), side.ID); !errors.Is(err, agentsvc.TestErrSideChatNeedsCompletedTurn) {
		t.Fatalf("expected merge-back to reject a running side chat, got %v", err)
	}
}

func TestCancelMergeBackClearsQueuedContext(t *testing.T) {
	svc, _, parent := newSideChatTestService(t)
	side, _, err := svc.CreateSideChat(agentproto.CreateSideChatOptions{ParentSessionID: parent.ID})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UnixMilli()
	if _, _, err := svc.TestStore().UpdateSession(parent.ID, func(st *agentproto.Session) {
		sc := st.EnsureSideChatState()
		sc.MergeBackPending = true
		sc.MergeBackDigest = "- User: hello\n- Assistant: hi"
		sc.MergeBackSourceSessionID = side.ID
		sc.MergedBackAt = &now
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.TestStore().UpdateSession(side.ID, func(st *agentproto.Session) {
		st.EnsureSideChatState().MergedBackAt = &now
	}); err != nil {
		t.Fatal(err)
	}

	updated, _, err := svc.CancelMergeBackSideChat(context.Background(), side.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.ID != parent.ID || updated.SideChat == nil || updated.SideChat.MergeBackPending ||
		updated.SideChat.MergeBackDigest != "" || updated.SideChat.MergeBackSourceSessionID != "" ||
		updated.SideChat.MergedBackAt != nil {
		t.Fatalf("cancel did not clear the queued merge-back: %+v", updated.SideChat)
	}
	storedParent, _, ok := svc.TestStore().FindSessionAny(parent.ID)
	if !ok || storedParent.SideChat == nil || storedParent.SideChat.MergeBackPending {
		t.Fatalf("parent still has a queued merge-back: %+v", storedParent.SideChat)
	}
	storedSide, _, ok := svc.TestStore().FindSessionAny(side.ID)
	if !ok || storedSide.SideChat == nil || storedSide.SideChat.MergedBackAt != nil {
		t.Fatalf("side chat still has a merge-back marker: %+v", storedSide.SideChat)
	}
	if again, _, err := svc.CancelMergeBackSideChat(context.Background(), side.ID); err != nil ||
		again.SideChat == nil || again.SideChat.MergeBackPending {
		t.Fatalf("cancel should be idempotent: sess=%+v err=%v", again.SideChat, err)
	}
	if _, _, err := svc.CancelMergeBackSideChat(context.Background(), "missing"); !errors.Is(err, agentsvc.ErrSessionNotFound) {
		t.Fatalf("cancel with a missing side chat returned %v", err)
	}
	if _, _, err := svc.CancelMergeBackSideChat(context.Background(), parent.ID); err == nil {
		t.Fatal("cancel on a non-side-chat session should fail")
	}
}

func TestCancelMergeBackIgnoresAnotherSource(t *testing.T) {
	svc, _, parent := newSideChatTestService(t)
	side, _, err := svc.CreateSideChat(agentproto.CreateSideChatOptions{ParentSessionID: parent.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.TestStore().UpdateSession(parent.ID, func(st *agentproto.Session) {
		sc := st.EnsureSideChatState()
		sc.MergeBackPending = true
		sc.MergeBackDigest = "- User: keep me"
		sc.MergeBackSourceSessionID = "another-side"
	}); err != nil {
		t.Fatal(err)
	}
	updated, _, err := svc.CancelMergeBackSideChat(context.Background(), side.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.SideChat == nil || !updated.SideChat.MergeBackPending || updated.SideChat.MergeBackSourceSessionID != "another-side" {
		t.Fatalf("cancel cleared a merge-back owned by another side chat: %+v", updated.SideChat)
	}
}

func TestStripMergeBackPrefix(t *testing.T) {
	prefix := agentsvc.TestMakeMergeBackPrefix("- User: hello")
	text := prefix + "\n\nUser message:\nWhat changed?"
	if got := agentproto.StripMergeBackPrefix(text, prefix); got != "What changed?" {
		t.Fatalf("unexpected stripped text: %q", got)
	}
	if got := agentproto.StripMergeBackPrefix("plain", prefix); got != "plain" {
		t.Fatalf("plain text changed: %q", got)
	}
}

func newSideChatTurnService(t *testing.T, onSend func(req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error)) (*agentsvc.Service, agentproto.Project, agentproto.Session, *codexMockTransport) {
	t.Helper()
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	tr := &codexMockTransport{}
	tr.onSend = func(_ context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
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
		}
		return onSend(req)
	}
	svc, err := agentsvc.New(agentsvc.Options{
		StateDir:      filepath.Join(tmp, "state"),
		ServerVersion: "0.156.0",
		CodexTransportFactory: func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
			return tr, "/usr/local/bin/codex", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.RegisterDriver(codex.NewDriver(codex.Options{Service: svc}))
	t.Cleanup(func() { _ = svc.Close() })
	proj, _, err := svc.AddProject("Sidechat", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	parent, _, err := svc.CreateSession(proj.ID, "Parent", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	return svc, proj, parent, tr
}

func TestSideChatFirstTurnStartsThreadWithFraming(t *testing.T) {
	var mu sync.Mutex
	threadStarts := 0
	var devInstr, turnPrompt string
	svc, _, parent, _ := newSideChatTurnService(t, func(req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		switch req.Method {
		case "thread/start":
			var p struct {
				DeveloperInstructions string `json:"developerInstructions"`
			}
			_ = json.Unmarshal(req.Params, &p)
			mu.Lock()
			threadStarts++
			devInstr = p.DeveloperInstructions
			mu.Unlock()
			b, _ := json.Marshal(map[string]any{
				"approvalPolicy": "on-request", "approvalsReviewer": "user",
				"cwd": "/tmp/repo", "model": "gpt-5.4", "modelProvider": "openai",
				"sandbox": map[string]any{"type": "workspaceWrite"},
				"thread": map[string]any{
					"id": "thr-side", "projectId": nil, "sessionId": "sess-wire", "cliVersion": "1.0.0",
					"createdAt": 1700000000, "cwd": "/tmp/repo", "modelProvider": "openai", "preview": "",
					"source": "exec", "status": map[string]any{"type": "idle"}, "turns": []any{},
					"updatedAt": 1700000000, "ephemeral": false,
				},
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "turn/start":
			var p struct {
				Input []struct {
					Text string `json:"text"`
				} `json:"input"`
			}
			_ = json.Unmarshal(req.Params, &p)
			mu.Lock()
			if len(p.Input) > 0 {
				turnPrompt = p.Input[0].Text
			}
			mu.Unlock()
			b, _ := json.Marshal(map[string]any{"turn": map[string]any{"id": "turn-side", "status": "inProgress", "items": []any{}}})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		}
		return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
	})
	side, _, err := svc.CreateSideChat(agentproto.CreateSideChatOptions{ParentSessionID: parent.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.StartTurnWithOptions(context.Background(), side.ID, "What changed?", agentproto.TurnOptions{}); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	starts := threadStarts
	instr, prompt := devInstr, turnPrompt
	mu.Unlock()
	if starts != 1 {
		t.Fatalf("expected one thread/start, got %d", starts)
	}
	if instr != "" || !strings.HasPrefix(prompt, agentsvc.TestSideChatFraming) {
		t.Fatalf("expected inline side chat framing, got developerInstructions=%q and prompt=%q", instr, prompt)
	}
	updated, _, ok := svc.TestStore().FindSessionAny(side.ID)
	if !ok {
		t.Fatal("side chat disappeared")
	}
	if got := agentproto.StripConversationContext(prompt, updated); got != "What changed?" {
		t.Fatalf("visible side chat prompt = %q", got)
	}
	if updated.ActiveNativeThreadID() != "thr-side" || updated.SideChat == nil || !updated.SideChat.ContextDelivered || updated.MessageCount != 1 || updated.SideChat.ForkPending ||
		!slices.Equal(updated.SideChat.OwnTurnIDs, []string{"turn-side"}) {
		t.Fatalf("side chat did not settle after its first turn: %+v", updated)
	}
}

func TestSideChatFirstTurnForksIdleParent(t *testing.T) {
	var mu sync.Mutex
	forks, starts := 0, 0
	var devInstr, turnPrompt string
	var excludeTurns *bool
	svc, _, parent, _ := newSideChatTurnService(t, func(req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		switch req.Method {
		case "thread/fork":
			var p struct {
				DeveloperInstructions string `json:"developerInstructions"`
				ExcludeTurns          *bool  `json:"excludeTurns"`
			}
			if err := json.Unmarshal(req.Params, &p); err != nil {
				return agentsvc.MockJSONRPCResponse{}, err
			}
			mu.Lock()
			forks++
			devInstr = p.DeveloperInstructions
			excludeTurns = p.ExcludeTurns
			mu.Unlock()
			b, _ := json.Marshal(map[string]any{
				"approvalPolicy": "on-request", "approvalsReviewer": "user",
				"cwd": "/tmp/repo", "model": "gpt-5.4", "modelProvider": "openai",
				"sandbox": map[string]any{"type": "workspaceWrite"},
				"thread": map[string]any{
					"id": "thr-forked-side", "projectId": nil, "sessionId": "sess-wire", "cliVersion": "1.0.0",
					"createdAt": 1700000000, "cwd": "/tmp/repo", "modelProvider": "openai", "preview": "",
					"source": "exec", "status": map[string]any{"type": "idle"}, "turns": []any{},
					"updatedAt": 1700000000, "ephemeral": false,
				},
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "thread/start":
			mu.Lock()
			starts++
			mu.Unlock()
		case "turn/start":
			var p struct {
				Input []struct {
					Text string `json:"text"`
				} `json:"input"`
			}
			_ = json.Unmarshal(req.Params, &p)
			mu.Lock()
			if len(p.Input) > 0 {
				turnPrompt = p.Input[0].Text
			}
			mu.Unlock()
			b, _ := json.Marshal(map[string]any{"turn": map[string]any{"id": "turn-forked", "status": "inProgress", "items": []any{}}})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		}
		return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
	})
	if _, _, err := svc.TestStore().UpdateSession(parent.ID, func(st *agentproto.Session) {
		st.SetActiveNativeThreadID("thr-parent")
		st.Status = "idle"
	}); err != nil {
		t.Fatal(err)
	}
	side, _, err := svc.CreateSideChat(agentproto.CreateSideChatOptions{ParentSessionID: parent.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.StartTurnWithOptions(context.Background(), side.ID, "Why?", agentproto.TurnOptions{}); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	forkCount, startCount, instr, prompt, exclude := forks, starts, devInstr, turnPrompt, excludeTurns
	mu.Unlock()
	if forkCount != 1 || startCount != 0 {
		t.Fatalf("expected native fork only, forks=%d starts=%d", forkCount, startCount)
	}
	if exclude == nil || !*exclude {
		t.Fatal("expected native fork to send excludeTurns: true")
	}
	if want := agentsvc.TestSideChatFraming + agentsvc.TestConversationContextSeparator + "Why?"; instr != "" || prompt != want {
		t.Fatalf("native fork should send only its framing with the prompt: instructions=%q prompt=%q", instr, prompt)
	}
}

func TestMergeBackQueuesDeltaForParentNextTurn(t *testing.T) {
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	tr := &codexMockTransport{}
	var mu sync.Mutex
	var parentInputs []string
	sideTurnStarted := false
	threadStarts := 0
	m2BaseTransportHandlers(repoDir, tr, func(ctx context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, bool, error) {
		switch req.Method {
		case "thread/start":
			mu.Lock()
			threadStarts++
			threadID := "thr-parent"
			if threadStarts == 1 {
				threadID = "thr-side"
			}
			mu.Unlock()
			b, _ := json.Marshal(map[string]any{
				"approvalPolicy": "on-request", "approvalsReviewer": "user",
				"cwd": repoDir, "model": "gpt-5.4", "modelProvider": "openai",
				"sandbox": map[string]any{"type": "workspaceWrite"},
				"thread":  m2ThreadWire(threadID, repoDir, []any{}),
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, true, nil
		case "turn/start":
			var p struct {
				ThreadID string `json:"threadId"`
				Input    []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"input"`
			}
			_ = json.Unmarshal(req.Params, &p)
			text := ""
			for _, in := range p.Input {
				if in.Type == "text" && in.Text != "" {
					text = in.Text
					break
				}
			}
			mu.Lock()
			turnID := "turn-" + p.ThreadID
			if p.ThreadID == "thr-side" {
				sideTurnStarted = true
			} else {
				parentInputs = append(parentInputs, text)
				turnID = fmt.Sprintf("parent-turn-%d", len(parentInputs))
			}
			mu.Unlock()
			b, _ := json.Marshal(map[string]any{"turn": map[string]any{"id": turnID, "status": "inProgress", "items": []any{}}})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, true, nil
		case "thread/read":
			turns := []any{
				map[string]any{
					"id": "turn-side-1", "status": "completed", "durationMs": 120,
					"items": []any{
						map[string]any{"type": "userMessage", "id": "side-user", "content": []any{map[string]any{"type": "text", "text": "Why is it slow?"}}},
						map[string]any{"type": "agentMessage", "id": "side-assistant", "text": "Because of the lock."},
					},
				},
			}
			b, _ := json.Marshal(map[string]any{"thread": m2ThreadWire("thr-side", repoDir, turns)})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, true, nil
		}
		return agentsvc.MockJSONRPCResponse{}, false, nil
	})
	svc, err := agentsvc.New(agentsvc.Options{
		StateDir: filepath.Join(tmp, "state"),
		CodexTransportFactory: func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
			return tr, "/usr/local/bin/codex", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.RegisterDriver(codex.NewDriver(codex.Options{Service: svc}))
	t.Cleanup(func() { _ = svc.Close() })
	proj, _, err := svc.AddProject("Sidechat", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	parent, _, err := svc.CreateSession(proj.ID, "Parent", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	legacyPrefix := agentsvc.TestMakeMergeBackPrefix("- User: Previous side question")
	if _, _, err := svc.TestStore().UpdateSession(parent.ID, func(session *agentproto.Session) {
		session.EnsureSideChatState().MergeBackPrefix = legacyPrefix
	}); err != nil {
		t.Fatal(err)
	}
	side, _, err := svc.CreateSideChat(agentproto.CreateSideChatOptions{ParentSessionID: parent.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.StartTurnWithOptions(context.Background(), side.ID, "Why is it slow?", agentproto.TurnOptions{}); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	started := sideTurnStarted
	mu.Unlock()
	if !started {
		t.Fatalf("side chat turn did not start")
	}
	tr.emitNotify(context.Background(), "turn/completed", map[string]any{
		"threadId": "thr-side",
		"turn":     map[string]any{"id": "turn-thr-side", "status": "completed", "items": []any{}},
	})
	completedSide, _, ok := svc.TestStore().FindSession(side.ID)
	if !ok || completedSide.SideChat == nil || completedSide.SideChat.CompletedTurnID != "turn-thr-side" {
		t.Fatalf("live completed side turn was not recorded: %+v", completedSide)
	}
	activeParent, activeTurn, err := svc.StartTurnWithOptions(context.Background(), parent.ID, "Keep working", agentproto.TurnOptions{})
	if err != nil {
		t.Fatal(err)
	}
	queued, err := svc.EnqueueTurn(context.Background(), agentproto.StartTurnOptions{SessionID: parent.ID, Prompt: "Apply it"})
	if err != nil || queued.Dispatched || len(queued.QueuedTurns) != 1 {
		t.Fatalf("expected the second message to queue: %+v, %v", queued, err)
	}
	if _, _, err := svc.MergeBackSideChat(context.Background(), side.ID); err != nil {
		t.Fatal(err)
	}
	pendingParent, _, ok := svc.TestStore().FindSessionAny(parent.ID)
	if !ok || pendingParent.Status != "running" || pendingParent.SideChat == nil || !pendingParent.SideChat.MergeBackPending || pendingParent.SideChat.MergeBackSourceSessionID != side.ID {
		t.Fatalf("merge-back was not queued: %+v", pendingParent)
	}
	tr.emitNotify(context.Background(), "turn/completed", map[string]any{
		"threadId": activeParent.ActiveNativeThreadID(),
		"turn":     map[string]any{"id": activeTurn, "status": "completed", "items": []any{}},
	})
	var updatedParent agentproto.Session
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		updatedParent, _, _ = svc.TestStore().FindSessionAny(parent.ID)
		if (updatedParent.SideChat == nil || !updatedParent.SideChat.MergeBackPending) && updatedParent.MessageCount == 2 {
			break
		}
	}
	mu.Lock()
	inputs := slices.Clone(parentInputs)
	mu.Unlock()
	if len(inputs) != 2 || inputs[0] != "Keep working" {
		t.Fatalf("expected the current turn followed by the queued turn, got %q", inputs)
	}
	input := inputs[1]
	if !strings.HasPrefix(input, "Merge-back context from a side chat.") {
		t.Fatalf("parent prompt did not carry merge-back context: %q", input)
	}
	if !strings.Contains(input, "Because of the lock.") {
		t.Fatalf("parent prompt lost the side chat delta: %q", input)
	}
	if updatedParent.SideChat == nil || updatedParent.SideChat.MergeBackPending || updatedParent.SideChat.MergeBackSourceSessionID != "" || updatedParent.SideChat.MergeBackPrefix == "" {
		t.Fatalf("merge-back was not consumed: %+v", updatedParent)
	}
	if !slices.Equal(updatedParent.SideChat.MergeBackPrefixes, []string{legacyPrefix, updatedParent.SideChat.MergeBackPrefix}) {
		t.Fatalf("merge-back prefixes were not preserved in history: %+v", updatedParent)
	}
	if got := agentproto.StripMergeBackPrefix(input, updatedParent.SideChat.MergeBackPrefix); got != "Apply it" {
		t.Fatalf("stripped parent prompt = %q", got)
	}
}

func TestMergeBackStopsAtCompletedTurnAndRefreshesSameSource(t *testing.T) {
	first := sideChatTestTurn("first", "First question", "First answer")
	second := sideChatTestTurn("second", "Second question", "Second answer")
	failed := sideChatTestTurn("failed", "Failed question", "Partial failed answer")
	failed["status"] = "failed"
	running := sideChatTestTurn("running", "Running question", "Partial running answer")
	running["status"] = "inProgress"
	var turnsMu sync.Mutex
	turns := []any{failed}
	setTurns := func(next ...any) {
		turnsMu.Lock()
		defer turnsMu.Unlock()
		turns = next
	}
	svc, _, parent, _ := newSideChatTurnService(t, func(req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		if req.Method != "thread/read" {
			return agentsvc.MockJSONRPCResponse{}, fmt.Errorf("unexpected method %s", req.Method)
		}
		turnsMu.Lock()
		defer turnsMu.Unlock()
		body, err := json.Marshal(map[string]any{"thread": m2ThreadWire("side-thread", "/tmp", turns)})
		return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: body}, err
	})
	side, _, err := svc.CreateSideChat(agentproto.CreateSideChatOptions{ParentSessionID: parent.ID})
	if err != nil {
		t.Fatal(err)
	}
	other, _, err := svc.CreateSideChat(agentproto.CreateSideChatOptions{ParentSessionID: parent.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.TestStore().UpdateSession(side.ID, func(st *agentproto.Session) {
		st.SetActiveNativeThreadID("side-thread")
		st.Status = "error"
		st.MessageCount = 1
	}); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, _, err := svc.MergeBackSideChat(ctx, side.ID); !errors.Is(err, agentsvc.TestErrSideChatNeedsCompletedTurn) {
		t.Fatalf("failed-only side chat returned %v", err)
	}
	setTurns(first, failed)
	updated, _, err := svc.MergeBackSideChat(ctx, side.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.SideChat == nil || updated.SideChat.MergeBackSourceSessionID != side.ID || updated.SideChat.MergeBackDigest != "- User: First question\n- Assistant: First answer" {
		t.Fatalf("merge-back included a failed tail or lost its source: %+v", updated)
	}
	if _, _, err := svc.MergeBackSideChat(ctx, other.ID); err == nil || !strings.Contains(err.Error(), "already has side chat context") {
		t.Fatalf("another side chat could replace pending context: %v", err)
	}
	setTurns(first, second, running)
	if _, _, err := svc.MergeBackSideChat(ctx, side.ID); !errors.Is(err, agentsvc.TestErrSideChatNeedsCompletedTurn) {
		t.Fatalf("side chat with a newer running turn returned %v", err)
	}
	setTurns(first, second, failed)
	hydrated, err := svc.HydrateSession(ctx, side.ID)
	if err != nil || hydrated.Session.SideChat == nil || hydrated.Session.SideChat.CompletedTurnID != "second" {
		t.Fatalf("hydrate did not recover the completed side turn: %+v, err=%v", hydrated.Session, err)
	}
	updated, _, err = svc.MergeBackSideChat(ctx, side.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := "- User: First question\n- Assistant: First answer\n- User: Second question\n- Assistant: Second answer"
	if updated.SideChat == nil || updated.SideChat.MergeBackDigest != want {
		t.Fatalf("same source did not refresh its pending merge-back: %+v", updated.SideChat)
	}
}

func TestForkedSideChatHydrateAndMergeBackUseOnlyOwnTurns(t *testing.T) {
	inherited := sideChatTestTurn("inherited", "Main question", "Main answer")
	own := sideChatTestTurn("own", "Side question", "Side answer")
	svc, _, parent, transport := newSideChatTurnService(t, func(req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		var result any
		switch req.Method {
		case "thread/read":
			thread := m2ThreadWire("fork-thread", "/tmp", []any{})
			thread["preview"] = "Main question"
			thread["historyMode"] = "paginated"
			result = map[string]any{"thread": thread}
		case "thread/turns/list":
			var params struct {
				ThreadID string  `json:"threadId"`
				Cursor   *string `json:"cursor"`
				Limit    *uint32 `json:"limit"`
			}
			if err := json.Unmarshal(req.Params, &params); err != nil {
				return agentsvc.MockJSONRPCResponse{}, err
			}
			if params.Cursor != nil {
				return agentsvc.MockJSONRPCResponse{}, fmt.Errorf("history page unavailable")
			}
			result = map[string]any{"data": []any{inherited, own}, "nextCursor": "more"}
		default:
			return agentsvc.MockJSONRPCResponse{}, fmt.Errorf("unexpected method %s", req.Method)
		}
		body, err := json.Marshal(result)
		return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: body}, err
	})
	side, _, err := svc.CreateSideChat(agentproto.CreateSideChatOptions{ParentSessionID: parent.ID, Title: "Main question"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.TestStore().UpdateSession(side.ID, func(session *agentproto.Session) {
		session.SetActiveNativeThreadID("fork-thread")
		session.EnsureSideChatState().ForkedFromParent = true
	}); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	hydrated, err := svc.HydrateSession(ctx, side.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(hydrated.Turns) != 0 || hydrated.Truncated || hydrated.Session.TitleAuto {
		t.Fatalf("fresh fork exposed inherited history, truncation, or title migration: %+v", hydrated)
	}

	for range 2 {
		transport.emitNotify(ctx, "turn/started", map[string]any{"threadId": "fork-thread", "turn": own})
	}
	hydrated, err = svc.HydrateSession(ctx, side.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(turnIDs(hydrated.Turns), []string{"own"}) || hydrated.Truncated ||
		hydrated.Session.SideChat == nil || !slices.Equal(hydrated.Session.SideChat.OwnTurnIDs, []string{"own"}) {
		t.Fatalf("unexpected hydrated fork: %+v", hydrated)
	}
	if _, _, err := svc.MergeBackSideChat(ctx, side.ID); err == nil || err.Error() != "Available after a finished reply." {
		t.Fatalf("merge-back while running returned %v", err)
	}
	transport.emitNotify(ctx, "turn/completed", map[string]any{"threadId": "fork-thread", "turn": own})
	updated, _, err := svc.MergeBackSideChat(ctx, side.ID)
	if err != nil {
		t.Fatal(err)
	}
	if want := "- User: Side question\n- Assistant: Side answer"; updated.SideChat == nil || updated.SideChat.MergeBackDigest != want || !updated.SideChat.MergeBackPending {
		t.Fatalf("merge-back state = %+v, want %q", updated.SideChat, want)
	}
}

func TestLegacyNativeSideChatRecoversOwnTurns(t *testing.T) {
	const (
		forkID   = "018bcfe5-6810-7000-8000-000000000001"
		parentID = "018bcfe5-6800-7000-8000-000000000001"
		firstID  = "018bcfe5-6820-7000-8000-000000000001"
		secondID = "018bcfe5-6830-7000-8000-000000000001"
		nextID   = "018bcfe5-6840-7000-8000-000000000001"
	)
	history := []any{
		sideChatTestTurn(parentID, "Parent question", "Parent answer"),
		sideChatTestTurn("018bcfe5-6810-7000-8000-000000000002", "Ambiguous question", "Ambiguous answer"),
		sideChatTestTurn(firstID, "Side question", "Side answer"),
		sideChatTestTurn(secondID, "Second question", "Second answer"),
	}
	next := sideChatTestTurn(nextID, "Next question", "Next answer")
	var historyMu sync.Mutex
	svc, _, parent, transport := newSideChatTurnService(t, func(req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		historyMu.Lock()
		defer historyMu.Unlock()
		var result any
		switch req.Method {
		case "thread/read":
			result = map[string]any{"thread": m2ThreadWire(forkID, "/tmp", history)}
		case "thread/resume":
			result = map[string]any{
				"thread": m2ThreadWire(forkID, "/tmp", history), "cwd": "/tmp", "model": "gpt-5.4", "modelProvider": "openai",
				"approvalPolicy": "on-request", "approvalsReviewer": "user", "sandbox": map[string]any{"type": "workspaceWrite"},
			}
		case "thread/turns/list":
			result = map[string]any{"data": listedTurns(req.Params, history)}
		case "turn/start":
			history = append(history, next)
			result = map[string]any{"turn": map[string]any{"id": nextID, "status": "inProgress", "items": []any{}}}
		default:
			return agentsvc.MockJSONRPCResponse{}, fmt.Errorf("unexpected method %s", req.Method)
		}
		body, err := json.Marshal(result)
		return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: body}, err
	})
	side, _, err := svc.CreateSideChat(agentproto.CreateSideChatOptions{ParentSessionID: parent.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.TestStore().UpdateSession(side.ID, func(st *agentproto.Session) {
		st.SetActiveNativeThreadID(forkID)
		sc := st.EnsureSideChatState()
		sc.ForkedFromParent = true
		sc.ForkPending = false
		sc.ContextDelivered = true
		st.MessageCount = 2
	}); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	hydrated, err := svc.HydrateSession(ctx, side.ID)
	if err != nil || !slices.Equal(turnIDs(hydrated.Turns), []string{firstID, secondID}) {
		t.Fatalf("hydrate of legacy side chat: turns=%v err=%v", turnIDs(hydrated.Turns), err)
	}
	older, err := svc.LoadOlderTurns(ctx, side.ID, secondID)
	if err != nil || older.HasMore || !slices.Equal(turnIDs(older.Turns), []string{firstID}) {
		t.Fatalf("older turns of legacy side chat: turns=%v more=%v err=%v", turnIDs(older.Turns), older.HasMore, err)
	}
	merged, _, err := svc.MergeBackSideChat(ctx, side.ID)
	want := "- User: Side question\n- Assistant: Side answer\n- User: Second question\n- Assistant: Second answer"
	if err != nil || merged.SideChat == nil || merged.SideChat.MergeBackDigest != want {
		t.Fatalf("merge-back of legacy side chat: state=%+v err=%v", merged.SideChat, err)
	}

	// An older rewind removed the second side turn without decrementing MessageCount.
	historyMu.Lock()
	history = history[:len(history)-1]
	historyMu.Unlock()
	if _, _, err := svc.StartTurnWithOptions(ctx, side.ID, "Next question", agentproto.TurnOptions{}); err != nil {
		t.Fatal(err)
	}
	transport.emitNotify(ctx, "turn/completed", map[string]any{"threadId": forkID, "turn": next})
	hydrated, err = svc.HydrateSession(ctx, side.ID)
	if err != nil || !slices.Equal(turnIDs(hydrated.Turns), []string{firstID, nextID}) ||
		hydrated.Session.SideChat == nil || !slices.Equal(hydrated.Session.SideChat.OwnTurnIDs, []string{nextID}) {
		t.Fatalf("new turn after a legacy rewind: turns=%v sideChat=%+v err=%v", turnIDs(hydrated.Turns), hydrated.Session.SideChat, err)
	}
}

func TestCreateSideChatOnAnotherAgent(t *testing.T) {
	svc, _, parent := newSideChatTestService(t)
	side, _, err := svc.CreateSideChat(agentproto.CreateSideChatOptions{ParentSessionID: parent.ID, Engine: agentproto.EngineClaude})
	if err != nil {
		t.Fatal(err)
	}
	if side.EffectiveEngine() != agentproto.EngineClaude || side.UserSelection.Model != "" || side.UserSelection.Effort != "" {
		t.Fatalf("another agent must not inherit the parent's model: %+v", side.UserSelection)
	}
	picked, _, err := svc.CreateSideChat(agentproto.CreateSideChatOptions{
		ParentSessionID: parent.ID, Engine: agentproto.EngineAntigravity, Model: "gemini-4-neon", ReasoningEffort: "high",
	})
	if err != nil {
		t.Fatal(err)
	}
	if picked.EffectiveEngine() != agentproto.EngineAntigravity || picked.UserSelection.Model != "gemini-4-neon" || picked.UserSelection.Effort != "high" {
		t.Fatalf("side chat lost its picks: %+v", picked.UserSelection)
	}
}

func TestSideChatDoesNotCopyParentOnAnotherAgent(t *testing.T) {
	var mu sync.Mutex
	forks, starts := 0, 0
	svc, _, parent, _ := newSideChatTurnService(t, func(req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		mu.Lock()
		defer mu.Unlock()
		var result any = map[string]any{}
		switch req.Method {
		case "thread/fork":
			forks++
		case "thread/start":
			starts++
			result = map[string]any{
				"approvalPolicy": "on-request", "approvalsReviewer": "user",
				"cwd": "/tmp/repo", "model": "gpt-5.4", "modelProvider": "openai",
				"sandbox": map[string]any{"type": "workspaceWrite"},
				"thread":  m2ThreadWire("thr-side", "/tmp/repo", []any{}),
			}
		case "turn/start":
			result = map[string]any{"turn": map[string]any{"id": "turn-side", "status": "inProgress", "items": []any{}}}
		}
		body, err := json.Marshal(result)
		return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: body}, err
	})
	// The parent still holds a Codex thread but now runs another agent.
	if _, _, err := svc.TestStore().UpdateSession(parent.ID, func(st *agentproto.Session) {
		st.SetActiveNativeThreadID("parent-thread")
		st.UserSelection.Driver, st.UserSelection.ProviderInstanceID = agentproto.DriverAndInstanceForEngine(agentproto.EngineAntigravity)
	}); err != nil {
		t.Fatal(err)
	}
	side, _, err := svc.CreateSideChat(agentproto.CreateSideChatOptions{ParentSessionID: parent.ID, Engine: agentproto.EngineCodex})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.StartTurnWithOptions(context.Background(), side.ID, "What changed?", agentproto.TurnOptions{}); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if forks != 0 || starts != 1 {
		t.Fatalf("want a fresh Codex thread, got forks=%d starts=%d", forks, starts)
	}
}

func TestForkSideChatAtTurnCreatesStandaloneSession(t *testing.T) {
	for _, tc := range []struct {
		name             string
		forkedFromParent bool
		prefix           string
	}{
		{name: "fleeting with digest", prefix: "Side chat context with the parent's latest activity"},
		{name: "sidechat with native history", forkedFromParent: true, prefix: agentsvc.TestSideChatFraming},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const sourceThread, forkThread, turnID = "side-thread", "standalone-fork", "side-first-turn"
			turn := sideChatTestTurn(turnID, tc.prefix+agentsvc.TestConversationContextSeparator+"Side question", "Side answer")
			svc, _, parent, _ := newSideChatTurnService(t, func(req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
				thread := m2ThreadWire(forkThread, "/tmp", []any{turn})
				var result any
				switch req.Method {
				case "thread/fork":
					var params struct {
						ThreadID   string `json:"threadId"`
						LastTurnID string `json:"lastTurnId"`
					}
					if err := json.Unmarshal(req.Params, &params); err != nil {
						return agentsvc.MockJSONRPCResponse{}, err
					}
					if params.ThreadID != sourceThread || params.LastTurnID != turnID {
						return agentsvc.MockJSONRPCResponse{}, fmt.Errorf("unexpected fork params: %s", req.Params)
					}
					result = map[string]any{
						"thread": thread, "cwd": "/tmp", "model": "gpt-5.4", "modelProvider": "openai",
						"approvalPolicy": "on-request", "approvalsReviewer": "user",
						"sandbox": map[string]any{"type": "workspaceWrite"},
					}
				case "thread/read":
					result = map[string]any{"thread": thread}
				case "thread/resume":
					result = map[string]any{
						"thread": thread, "cwd": "/tmp", "model": "gpt-5.4", "modelProvider": "openai",
						"approvalPolicy": "on-request", "approvalsReviewer": "user", "sandbox": map[string]any{"type": "workspaceWrite"},
					}
				case "thread/turns/list":
					result = map[string]any{"data": []any{turn}}
				case "thread/delete":
					result = struct{}{}
				default:
					return agentsvc.MockJSONRPCResponse{}, fmt.Errorf("unexpected method %s", req.Method)
				}
				body, err := json.Marshal(result)
				return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: body}, err
			})
			side, _, err := svc.CreateSideChat(agentproto.CreateSideChatOptions{ParentSessionID: parent.ID})
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err := svc.TestStore().UpdateSession(side.ID, func(st *agentproto.Session) {
				st.SetActiveNativeThreadID(sourceThread)
				sc := st.EnsureSideChatState()
				sc.ForkPending = false
				sc.ForkedFromParent = tc.forkedFromParent
				sc.ContextDelivered = true
				if !tc.forkedFromParent {
					sc.ContextDigest = tc.prefix
				}
			}); err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			forked, _, err := svc.ForkSession(ctx, agentproto.ForkSessionOptions{SessionID: side.ID, LastTurnID: turnID})
			if err != nil {
				t.Fatal(err)
			}
			if forked.IsSideChat() || forked.Lineage.ParentSessionID != "" || forked.Lineage.ForkedFromID != side.ID || forked.ActiveNativeThreadID() != forkThread {
				t.Fatalf("fork should be a standalone session linked to its source: %+v", forked)
			}
			if _, err := svc.DeleteSession(ctx, side.ID); err != nil {
				t.Fatal(err)
			}
			hydrated, err := svc.HydrateSession(ctx, forked.ID)
			if err != nil {
				t.Fatal(err)
			}
			if len(hydrated.Turns) != 1 || len(hydrated.Turns[0].Items) != 2 || hydrated.Turns[0].Items[0].Text != "Side question" {
				t.Fatalf("fork should restore the original question with its reply: %+v", hydrated.Turns)
			}
		})
	}
}

func TestMergeBackPrefixesAreStrippedFromHistoryAndLiveItems(t *testing.T) {
	const separator = "\n\nUser message:\n"
	legacyPrefix := agentsvc.TestMakeMergeBackPrefix("- User: Question")
	firstPrefix := agentsvc.TestMakeMergeBackPrefix("- User: Question one")
	secondPrefix := agentsvc.TestMakeMergeBackPrefix("- User: Question two")
	turns := []any{
		sideChatTestTurn("legacy", legacyPrefix+separator+"Original prompt", "Original reply"),
		sideChatTestTurn("first", firstPrefix+separator+"First prompt", "First reply"),
		sideChatTestTurn("second", secondPrefix+separator+"Second prompt", "Second reply"),
		sideChatTestTurn("boundary", "Current prompt", "Current reply"),
	}
	svc, _, parent, transport := newSideChatTurnService(t, func(req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		var result any
		switch req.Method {
		case "thread/read":
			result = map[string]any{"thread": m2ThreadWire("parent-thread", "/tmp", turns)}
		case "thread/turns/list":
			result = map[string]any{"data": listedTurns(req.Params, turns)}
		default:
			return agentsvc.MockJSONRPCResponse{}, fmt.Errorf("unexpected method %s", req.Method)
		}
		body, err := json.Marshal(result)
		return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: body}, err
	})
	if _, _, err := svc.TestStore().UpdateSession(parent.ID, func(session *agentproto.Session) {
		session.SetActiveNativeThreadID("parent-thread")
		sc := session.EnsureSideChatState()
		sc.MergeBackPrefix = legacyPrefix
		sc.MergeBackPrefixes = []string{firstPrefix, secondPrefix}
	}); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	hydrated, err := svc.HydrateSession(ctx, parent.ID)
	if err != nil {
		t.Fatal(err)
	}
	wantText := []string{"Original prompt", "First prompt", "Second prompt", "Current prompt"}
	if len(hydrated.Turns) != len(wantText) {
		t.Fatalf("hydrated %d turns, want %d", len(hydrated.Turns), len(wantText))
	}
	for index, turn := range hydrated.Turns {
		if len(turn.Items) != 2 || turn.Items[0].Text != wantText[index] {
			t.Fatalf("hydrated turn %s has items %+v", turn.TurnID, turn.Items)
		}
	}

	if _, _, err := svc.TestStore().UpdateSession(parent.ID, func(session *agentproto.Session) {
		sc := session.EnsureSideChatState()
		sc.MergeBackPending = true
		sc.MergeBackDigest = "- User: New question"
	}); err != nil {
		t.Fatal(err)
	}
	pending := sideChatTestTurn("pending", agentsvc.TestMakeMergeBackPrefix("- User: New question")+separator+"New prompt", "")
	for _, turn := range append(slices.Clone(turns[:3]), pending) {
		wire := turn.(map[string]any)
		startedParams := map[string]any{
			"threadId": "parent-thread", "turnId": wire["id"], "item": wire["items"].([]any)[0],
			"startedAtMs": 100,
		}
		completedParams := map[string]any{
			"threadId": "parent-thread", "turnId": wire["id"], "item": wire["items"].([]any)[0],
			"completedAtMs": 110,
		}
		transport.emitNotify(ctx, "item/started", startedParams)
		transport.emitNotify(ctx, "item/completed", completedParams)
	}
	svc.FlushSession(parent.ID)
	events, _, _ := svc.ReplayEventsSince(parent.ID, 0)
	var streamed []string
	for _, event := range events {
		if event.Type == "item_started" || event.Type == "item_completed" {
			if event.Item == nil || event.Text != event.Item.Text {
				t.Fatalf("event text and item differ: %+v", event)
			}
			streamed = append(streamed, event.Text)
		}
	}
	wantStream := []string{"Original prompt", "Original prompt", "First prompt", "First prompt", "Second prompt", "Second prompt", "New prompt", "New prompt"}
	if !slices.Equal(streamed, wantStream) {
		t.Fatalf("live user text = %q, want %q", streamed, wantStream)
	}

	older, err := svc.LoadOlderTurns(ctx, parent.ID, "boundary")
	if err != nil {
		t.Fatal(err)
	}
	if older.HasMore || !slices.Equal(turnIDs(older.Turns), []string{"legacy", "first", "second"}) {
		t.Fatalf("unexpected older turns: %+v", older)
	}
	for index, turn := range older.Turns {
		if len(turn.Items) != 2 || turn.Items[0].Text != wantText[index] {
			t.Fatalf("older turn %s has items %+v", turn.TurnID, turn.Items)
		}
	}
}

func sideChatTestTurn(turnID, prompt, reply string) map[string]any {
	return map[string]any{
		"id": turnID, "status": "completed", "items": []any{
			map[string]any{"type": "userMessage", "id": "user-" + turnID, "content": []any{map[string]any{"type": "text", "text": prompt}}},
			map[string]any{"type": "agentMessage", "id": "assistant-" + turnID, "text": reply},
		},
	}
}
