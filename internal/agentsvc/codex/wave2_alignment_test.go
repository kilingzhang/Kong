//go:build !ios && !android

package codex

import (
	"context"
	"encoding/json"
	"errors"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
)

func TestFormatManagedRequirementError(t *testing.T) {
	raw := "invalid value for `approval_policy`: `Never` is not in the allowed set (`[OnRequest]`) from /etc/codex/requirements.toml"
	got, ok := FormatManagedRequirementError(raw)
	if !ok || !strings.Contains(got, "`approval_policy` `Never`") || strings.Contains(got, "/etc/codex") {
		t.Fatalf("FormatManagedRequirementError(approval_policy) = (%q, %v)", got, ok)
	}

	rawSandbox := "invalid value for `sandbox_mode`: `WorkspaceWrite { writable_roots: [\"/secret\"] }` is not in the allowed set ([ReadOnly])"
	got2, ok2 := FormatManagedRequirementError(rawSandbox)
	if !ok2 || !strings.Contains(got2, "`sandbox_mode` `WorkspaceWrite`") || strings.Contains(got2, "/secret") {
		t.Fatalf("FormatManagedRequirementError(sandbox_mode) = (%q, %v)", got2, ok2)
	}

	if _, ok3 := FormatManagedRequirementError("unrelated error"); ok3 {
		t.Fatal("expected unrelated error not to match managed requirement error")
	}
}

func TestWithAppServerDeadlineRetiresWedgedProcessOnlyOnInternalTimeout(t *testing.T) {
	tr := &mockTransport{}
	svc, drv := newCodexDriverService(t, agentsvc.Options{StateDir: t.TempDir()}, tr, "")
	_ = svc
	drv.rpcTimeout = 30 * time.Millisecond

	proc, _, _, err := drv.ensureProcess(context.Background())
	if err != nil {
		t.Fatalf("ensureProcess: %v", err)
	}

	// Caller cancellation with short deadline must NOT retire the shared process.
	callerCtx, cancel := context.WithTimeout(context.Background(), 5*time.Millisecond)
	defer cancel()
	_, callErr := withAppServerDeadline(drv, callerCtx, proc, "test/caller-cancel", func(rpcCtx context.Context) (int, error) {
		<-rpcCtx.Done()
		return 0, rpcCtx.Err()
	})
	if !errors.Is(callErr, context.DeadlineExceeded) {
		t.Fatalf("caller cancel err = %v, want DeadlineExceeded", callErr)
	}
	if _, _, live := drv.currentProc(); !live {
		t.Fatal("caller deadline cancellation must not retire healthy app-server")
	}

	// Internal RPC timeout while parent ctx is alive MUST retire the wedged process.
	_, wedgeErr := withAppServerDeadline(drv, context.Background(), proc, "turn/start", func(rpcCtx context.Context) (int, error) {
		<-rpcCtx.Done()
		return 0, rpcCtx.Err()
	})
	if wedgeErr == nil || !strings.Contains(wedgeErr.Error(), "retired unresponsive codex app-server") {
		t.Fatalf("expected wedged retirement error, got %v", wedgeErr)
	}
	if _, _, live := drv.currentProc(); live {
		t.Fatal("expected wedged app-server to be retired")
	}
}

func TestUnsubscribeAndAwaitClosedSignalsOnThreadClosed(t *testing.T) {
	tr := &mockTransport{}
	tr.onSend = func(ctx context.Context, req protocol.Request) (protocol.Response, error) {
		if req.Method == "thread/unsubscribe" {
			go func() {
				time.Sleep(5 * time.Millisecond)
				tr.emitNotify(context.Background(), protocol.NotifyThreadClosed, map[string]any{"threadId": "thr-close-1"})
			}()
			return protocol.Response{ID: req.ID, Result: json.RawMessage(`{"status":"unsubscribed"}`)}, nil
		}
		return protocol.Response{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
	}
	_, drv := newCodexDriverService(t, agentsvc.Options{StateDir: t.TempDir()}, tr, "")
	proc, _, _, err := drv.ensureProcess(context.Background())
	if err != nil {
		t.Fatalf("ensureProcess: %v", err)
	}
	drv.markThreadLoaded("thr-close-1")

	start := time.Now()
	resp, err := drv.unsubscribeAndAwaitClosed(context.Background(), proc, "thr-close-1")
	if err != nil || resp.Status != protocol.ThreadUnsubscribeStatusUnsubscribed {
		t.Fatalf("unsubscribeAndAwaitClosed = %+v, err=%v", resp, err)
	}
	if drv.IsThreadLoaded("thr-close-1") {
		t.Fatal("expected thread to be unmarked loaded after thread/closed")
	}
	if time.Since(start) > time.Second {
		t.Fatalf("took too long awaiting thread/closed: %v", time.Since(start))
	}
}

func TestWave2CodexRuntimeWiring(t *testing.T) {
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}

	var (
		mu              sync.Mutex
		events          []agentproto.SessionEvent
		configCalls     atomic.Int32
		unsubCalls      atomic.Int32
		startReq        json.RawMessage
		activeTerms     = []map[string]any{}
		mcpServersCfg   = map[string]any{"pinned-stdio": map[string]any{"command": "node"}}
		resumeCallCount atomic.Int32
	)
	tr := &mockTransport{}
	m2BaseTransportHandlers(repoDir, tr, func(ctx context.Context, req protocol.Request) (protocol.Response, bool, error) {
		switch req.Method {
		case "config/read":
			configCalls.Add(1)
			mu.Lock()
			servers := mcpServersCfg
			mu.Unlock()
			b, _ := json.Marshal(map[string]any{
				"config":  map[string]any{"mcp_servers": servers},
				"origins": map[string]any{},
			})
			return protocol.Response{ID: req.ID, Result: b}, true, nil
		case "thread/start":
			mu.Lock()
			startReq = slices.Clone(req.Params)
			mu.Unlock()
			return protocol.Response{}, false, nil
		case "thread/unsubscribe":
			unsubCalls.Add(1)
			tr.emitNotify(context.Background(), protocol.NotifyThreadClosed, map[string]any{"threadId": "thr-m2"})
			return protocol.Response{ID: req.ID, Result: json.RawMessage(`{"status":"unsubscribed"}`)}, true, nil
		case "thread/resume":
			resumeCallCount.Add(1)
			b, _ := json.Marshal(map[string]any{
				"approvalPolicy":    "on-request",
				"approvalsReviewer": "user",
				"cwd":               repoDir,
				"model":             "gpt-5.4",
				"modelProvider":     "openai",
				"sandbox":           map[string]any{"type": "workspaceWrite"},
				"thread":            m2ThreadWire("thr-m2", repoDir, []any{}),
			})
			return protocol.Response{ID: req.ID, Result: b}, true, nil
		case "thread/backgroundTerminals/list":
			mu.Lock()
			terms := activeTerms
			mu.Unlock()
			b, _ := json.Marshal(map[string]any{"terminals": terms})
			return protocol.Response{ID: req.ID, Result: b}, true, nil
		}
		return protocol.Response{}, false, nil
	})

	svc, drv := newCodexDriverService(t, agentsvc.Options{
		StateDir: filepath.Join(tmp, "state"),
		OnSessionEvent: func(ev agentproto.SessionEvent) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
		},
	}, tr, "")

	proj, _, err := svc.AddProject("wave2", repoDir)
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "", "gpt-5.4", "medium")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	proc, _, _, err := drv.ensureProcess(context.Background())
	if err != nil {
		t.Fatalf("ensureProcess: %v", err)
	}

	// 1. ThreadSource + pinned stdio MCP server on startFreshThread (#45780, #44418).
	tid, _, _, err := drv.ensureThreadForSessionWithMCP(context.Background(), codexThreadEnsureParams{
		proc: proc, sess: sess, proj: proj, model: "gpt-5.4", effort: "medium", runtimeMode: agentproto.RuntimeModeWorkspaceWrite,
	})
	if err != nil || tid != "thr-m2" {
		t.Fatalf("ensureThreadForSessionWithMCP = %q, err=%v", tid, err)
	}
	_, _, _ = svc.UpdateSessionAny(sess.ID, false, func(st *agentproto.Session) bool {
		st.BindProviderThread(agentproto.DriverCodex, "codex:default", "", "thr-m2", time.Now().UnixMilli())
		return true
	})
	latestSess, _, _ := svc.FindSessionByID(sess.ID)
	var startParsed struct {
		ThreadSource string `json:"threadSource"`
	}
	_ = json.Unmarshal(startReq, &startParsed)
	if startParsed.ThreadSource != "user" {
		t.Fatalf("expected threadSource=user on start, got %q (%s)", startParsed.ThreadSource, startReq)
	}

	// Removing pinned stdio MCP triggers unsubscribe + reload (#44418, #42626 startup_phase).
	mu.Lock()
	mcpServersCfg = map[string]any{}
	mu.Unlock()
	_, _, _, err = drv.ensureThreadForSessionWithMCP(context.Background(), codexThreadEnsureParams{
		proc: proc, sess: latestSess, proj: proj, model: "gpt-5.4", effort: "medium", runtimeMode: agentproto.RuntimeModeWorkspaceWrite,
	})
	if err != nil {
		t.Fatalf("resumeOrReloadThread: %v", err)
	}
	if unsubCalls.Load() < 1 || resumeCallCount.Load() < 1 {
		t.Fatalf("expected reload on stdio MCP removal, unsub=%d resume=%d", unsubCalls.Load(), resumeCallCount.Load())
	}

	// 2. MCP startupStatus notifications emit startup_phase & deduplicate failure warnings (#45152, #41928).
	const mcpStatusMethod = "mcpServer/startupStatus/updated"
	tr.emitNotify(context.Background(), mcpStatusMethod, map[string]any{
		"threadId": "thr-m2", "name": "slow-mcp", "status": "starting",
	})
	tr.emitNotify(context.Background(), mcpStatusMethod, map[string]any{
		"threadId": "thr-m2", "name": "slow-mcp", "status": "failed", "error": "port closed",
	})
	tr.emitNotify(context.Background(), mcpStatusMethod, map[string]any{
		"threadId": "thr-m2", "name": "slow-mcp", "status": "failed", "error": "port closed",
	})
	tr.emitNotify(context.Background(), mcpStatusMethod, map[string]any{
		"threadId": "thr-m2", "name": "slow-mcp", "status": "ready",
	})
	tr.emitNotify(context.Background(), mcpStatusMethod, map[string]any{
		"threadId": "thr-m2", "name": "slow-mcp", "status": "failed", "error": "port closed",
	})

	mu.Lock()
	var mcpPhases []string
	var warnings []string
	for _, ev := range events {
		if ev.Type == "startup_phase" {
			mcpPhases = append(mcpPhases, ev.Phase+":"+ev.Text)
		}
		if ev.Type == "warning" {
			warnings = append(warnings, ev.Text)
		}
	}
	mu.Unlock()
	if !slices.Contains(mcpPhases, "mcp:slow-mcp") || !slices.Contains(mcpPhases, "resume:") {
		t.Fatalf("expected startup_phase mcp & resume events, got %v", mcpPhases)
	}
	if len(warnings) != 1 || warnings[0] != "port closed" {
		// AppendSessionWarning deduplicates identical session warnings after reset, wait — verify warning emitted.
		t.Fatalf("expected MCP failure warning, got %v", warnings)
	}

	// 3. Auto-review denied command rationale populates declined command Output (#44636).
	tr.emitNotify(context.Background(), protocol.NotifyItemGuardianApprovalReviewCompleted, map[string]any{
		"reviewId":       "rev-1",
		"decisionSource": "agent",
		"startedAtMs":    1000,
		"completedAtMs":  1001,
		"threadId":       "thr-m2",
		"turnId":         "turn-rev-1",
		"targetItemId":   "cmd-denied-1",
		"action":         map[string]any{"type": "command", "command": "rm -rf /tmp/x"},
		"review": map[string]any{
			"status":    "denied",
			"rationale": "dangerous path",
		},
	})
	cmdDeclined := agentproto.TurnItem{ID: "cmd-denied-1", Kind: "command", Status: "declined"}
	drv.enrichSessionThreadItem(sess.ID, "thr-m2", nil, &cmdDeclined)
	if cmdDeclined.Output != "Auto-review denied this command: dangerous path" {
		t.Fatalf("expected denied rationale in Output, got %q", cmdDeclined.Output)
	}

	// 4. Exited vs live open command liveness check on turn completion (#42212).
	mu.Lock()
	events = nil
	activeTerms = []map[string]any{{"processId": "pid-live"}}
	mu.Unlock()
	drv.turnTrack.onLiveItemStarted("thr-m2", "turn-bg-1", agentproto.TurnItem{ID: "cmd-live", Kind: "command", ProcessID: "pid-live", Status: "running"})
	drv.turnTrack.onLiveItemStarted("thr-m2", "turn-bg-1", agentproto.TurnItem{ID: "cmd-exited", Kind: "command", ProcessID: "pid-dead", Status: "running"})
	tr.emitNotify(context.Background(), protocol.NotifyTurnCompleted, map[string]any{
		"threadId": "thr-m2",
		"turn":     map[string]any{"id": "turn-bg-1", "status": "completed", "items": []any{}},
	})
	mu.Lock()
	var cancelledCmdIDs []string
	for _, ev := range events {
		if ev.Type == "item_completed" && ev.Item != nil && ev.Item.Status == "cancelled" {
			cancelledCmdIDs = append(cancelledCmdIDs, ev.Item.ID)
		}
	}
	mu.Unlock()
	if !slices.Equal(cancelledCmdIDs, []string{"cmd-exited"}) {
		t.Fatalf("expected only cmd-exited settled as cancelled, got %v", cancelledCmdIDs)
	}
	if _, tracked := drv.turnTrack.takeUnknownCommand("thr-m2", "cmd-live"); !tracked {
		t.Fatal("expected cmd-live tracked for late item/completed")
	}
	if !drv.turnTrack.takeLeftRunning("thr-m2", "cmd-live") || drv.turnTrack.takeLeftRunning("thr-m2", "cmd-exited") {
		t.Fatal("expected only cmd-live marked as left running")
	}
}

func TestItemFormatDeliveryBase64AndQuotedPatchPath(t *testing.T) {
	asyncDeliv := protocol.AgentMessageDelivery("async")
	ti, ok := convertThreadItem(&protocol.AgentMessageThreadItem{
		ID:       "msg-async",
		Text:     "background done",
		Delivery: &asyncDeliv,
	})
	if !ok || ti.Delivery != "async" {
		t.Fatalf("expected Delivery=async preserved, got %+v (ok=%v)", ti, ok)
	}

	dyn, ok := convertThreadItem(&protocol.DynamicToolCallThreadItem{
		ID:     "dyn-media",
		Tool:   "screenshot",
		Status: protocol.DynamicToolCallStatusCompleted,
		ContentItems: []protocol.DynamicToolCallOutputContentItemWrapper{
			{Value: &protocol.InputImageDynamicToolCallOutputContentItem{ImageURL: "data:image/png;base64,AAAA"}},
		},
	})
	if !ok || len(dyn.Media) != 1 || dyn.Media[0].URL != "" || !strings.Contains(dyn.Media[0].Detail, "stripped") {
		t.Fatalf("expected inline base64 data URI stripped into Detail, got %+v", dyn.Media)
	}

	if got := agentproto.QuoteGitPatchPath("a/", "dir\tfile\n.txt"); got != `"a/dir\tfile\n.txt"` {
		t.Fatalf("QuoteGitPatchPath control chars = %q", got)
	}
}

func TestWave3PushHooksPropagateIntoCodexApprovals(t *testing.T) {
	dir := t.TempDir()
	hooksDir := filepath.Join(dir, ".git", "hooks")
	if err := os.MkdirAll(hooksDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".git", "config"), []byte("[core]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hooksDir, "pre-push"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	var captured []agentsvc.ApprovalRequest
	drv := &Driver{
		sessionsByThread: map[string]*Session{
			"thr-hook": {
				nativeThreadID: "thr-hook",
				onApproval: func(_ context.Context, req agentsvc.ApprovalRequest) (agentproto.RequestDecision, error) {
					captured = append(captured, req)
					return agentproto.RequestDecision{Action: "decline"}, nil
				},
			},
		},
	}
	_, _ = drv.handleCommandApproval(context.Background(), protocol.CommandExecutionRequestApprovalParams{
		ThreadID: "thr-hook",
		TurnID:   "t1",
		ItemID:   "cmd-hook-1",
		Command:  protocol.Ptr("git push origin main"),
		Cwd:      protocol.Ptr(dir),
	})
	if len(captured) != 1 || !slices.Equal(captured[0].PushHooks, []string{"pre-push"}) {
		t.Fatalf("expected PushHooks=[pre-push] on command approval, got %+v", captured)
	}
}
