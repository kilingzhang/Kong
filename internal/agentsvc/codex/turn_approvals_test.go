//go:build !ios && !android

package codex

import (
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"golang.org/x/image/bmp"
	"golang.org/x/image/tiff"
	"kong/internal/agentsvc"
)

func waitForPendingReq(t *testing.T, svc *agentsvc.Service, sessionID string) agentproto.PendingRequest {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if reqs := svc.PendingRequests(sessionID); len(reqs) > 0 {
			return reqs[0]
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for pending request on session %s", sessionID)
	return agentproto.PendingRequest{}
}

func TestM2ApprovalsAllKindsAndValidationRules(t *testing.T) {
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}

	tr := &mockTransport{}

	var hydratedTurns []any
	m2BaseTransportHandlers(repoDir, tr, func(ctx context.Context, req protocol.Request) (protocol.Response, bool, error) {
		if req.Method == "thread/read" {
			b, _ := json.Marshal(map[string]any{"thread": m2ThreadWire("thr-m2", repoDir, hydratedTurns)})
			return protocol.Response{ID: req.ID, Result: b}, true, nil
		}
		return protocol.Response{}, false, nil
	})

	var (
		mu         sync.Mutex
		events     []agentproto.SessionEvent
		indexSnaps []agentproto.IndexSnapshot
	)
	svc, drv := newCodexDriverService(t, agentsvc.Options{
		StateDir: filepath.Join(tmp, "state"),
		OnIndexChanged: func(snap agentproto.IndexSnapshot) {
			mu.Lock()
			indexSnaps = append(indexSnaps, snap)
			mu.Unlock()
		},
		OnSessionEvent: func(ev agentproto.SessionEvent) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
		},
	}, tr, "/opt/homebrew/bin/codex")
	_ = drv

	proj, _, err := svc.AddProject("M2", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "Approvals", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.StartTurn(context.Background(), sess.ID, "run approvals", "gpt-5.4", "medium"); err != nil {
		t.Fatal(err)
	}

	// 1. Standard command execution approval with network context + acceptForSession.
	type respRes struct {
		resp protocol.Response
		err  error
	}
	cmdCh := make(chan respRes, 1)
	go func() {
		r, e := tr.sendServerRequest(context.Background(), 101, "item/commandExecution/requestApproval", map[string]any{
			"kind":        "command",
			"itemId":      "cmd-item-1",
			"startedAtMs": 1000,
			"threadId":    "thr-m2",
			"turnId":      "turn-m2-1",
			"command":     "curl https://api.example.com",
			"cwd":         repoDir,
			"reason":      "network request",
			"networkApprovalContext": map[string]any{
				"host":     "api.example.com",
				"protocol": "https",
			},
		})
		cmdCh <- respRes{r, e}
	}()

	req := waitForPendingReq(t, svc, sess.ID)
	if req.Kind != agentproto.PendingRequestCommandExecution || !req.AllowSessionScope || req.NetworkHost != "api.example.com" || req.NetworkProtocol != "https" || req.Command != "curl https://api.example.com" {
		t.Fatalf("unexpected command PendingRequest: %+v", req)
	}
	if snap := svc.Index(); len(snap.Sessions) != 1 || snap.Sessions[0].PendingCount != 1 {
		t.Fatalf("expected PendingCount=1 in Index(), got %+v", snap.Sessions)
	}
	hyd, err := svc.HydrateSession(context.Background(), sess.ID)
	if err != nil || len(hyd.PendingRequests) != 1 || hyd.PendingRequests[0].ID != req.ID || hyd.Session.PendingCount != 1 {
		t.Fatalf("expected pending request on HydrateSession, got %+v err=%v", hyd, err)
	}
	if err := svc.RespondRequest(context.Background(), sess.ID, req.ID, agentproto.RequestDecision{Action: "bogus"}); err == nil {
		t.Fatal("expected error for invalid decision action")
	}
	if err := svc.RespondRequest(context.Background(), sess.ID, req.ID, agentproto.RequestDecision{
		Action:             "acceptForSession",
		HandlerAttribution: "dispatcher",
	}); err != nil {
		t.Fatalf("RespondRequest cmd: %v", err)
	}
	res := <-cmdCh
	if res.err != nil {
		t.Fatalf("cmd approval error: %v", res.err)
	}
	var cmdDec protocol.CommandExecutionRequestApprovalResponse
	if err := json.Unmarshal(res.resp.Result, &cmdDec); err != nil {
		t.Fatal(err)
	}
	if cmdDec.Decision.Value != protocol.CommandExecutionApprovalDecisionAcceptForSession {
		t.Fatalf("expected acceptForSession, got %#v", cmdDec.Decision.Value)
	}

	// Simulate cmd-item-1 completing & read back in HydrateSession -> should carry outcome + attribution!
	tr.emitNotify(context.Background(), "item/completed", map[string]any{
		"threadId": "thr-m2",
		"turnId":   "turn-m2-1",
		"item": map[string]any{
			"type":           "commandExecution",
			"id":             "cmd-item-1",
			"command":        "curl https://api.example.com",
			"cwd":            repoDir,
			"commandActions": []any{},
			"status":         "completed",
		},
	})
	hydratedTurns = []any{
		map[string]any{
			"id":     "turn-m2-1",
			"status": "inProgress",
			"items": []any{
				map[string]any{
					"type":           "commandExecution",
					"id":             "cmd-item-1",
					"command":        "curl https://api.example.com",
					"cwd":            repoDir,
					"commandActions": []any{},
					"status":         "completed",
				},
			},
		},
	}
	hyd, err = svc.HydrateSession(context.Background(), sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if hyd.Session.PendingCount != 0 || len(hyd.Turns) != 1 || len(hyd.Turns[0].Items) != 1 {
		t.Fatalf("unexpected hydrated state after approval: %+v", hyd)
	}
	if got := hyd.Turns[0].Items[0]; got.ApprovalOutcome != "acceptedForSession" || got.HandlerAttribution != "dispatcher" {
		t.Fatalf("expected ApprovalOutcome/HandlerAttribution overlay on hydrated item, got %+v", got)
	}

	// 2. humanCommand approval -> AllowSessionScope=false and acceptForSession MUST coerce to accept!
	humanCh := make(chan respRes, 1)
	go func() {
		r, e := tr.sendServerRequest(context.Background(), 102, "item/commandExecution/requestApproval", map[string]any{
			"kind":        "humanCommand",
			"itemId":      "cmd-human-1",
			"startedAtMs": 1001,
			"threadId":    "thr-m2",
			"turnId":      "turn-m2-1",
			"command":     "rm -rf /tmp/test",
		})
		humanCh <- respRes{r, e}
	}()
	hReq := waitForPendingReq(t, svc, sess.ID)
	if hReq.AllowSessionScope {
		t.Fatalf("expected AllowSessionScope=false for humanCommand")
	}
	if err := svc.RespondRequest(context.Background(), sess.ID, hReq.ID, agentproto.RequestDecision{
		Action:             "acceptForSession",
		HandlerAttribution: "user",
	}); err != nil {
		t.Fatalf("RespondRequest humanCommand: %v", err)
	}
	hRes := <-humanCh
	if hRes.err != nil {
		t.Fatalf("humanCommand RPC error (coercion failed?): %v", hRes.err)
	}
	var hDec protocol.CommandExecutionRequestApprovalResponse
	if err := json.Unmarshal(hRes.resp.Result, &hDec); err != nil {
		t.Fatal(err)
	}
	if hDec.Decision.Value != protocol.CommandExecutionApprovalDecisionAccept {
		t.Fatalf("expected coerced one-time accept decision for humanCommand, got %#v", hDec.Decision.Value)
	}

	// 3. File change approval.
	fcCh := make(chan respRes, 1)
	go func() {
		r, e := tr.sendServerRequest(context.Background(), 103, "item/fileChange/requestApproval", map[string]any{
			"itemId":      "fc-1",
			"startedAtMs": 1002,
			"threadId":    "thr-m2",
			"turnId":      "turn-m2-1",
			"grantRoot":   repoDir,
			"reason":      "write config",
		})
		fcCh <- respRes{r, e}
	}()
	fcReq := waitForPendingReq(t, svc, sess.ID)
	if fcReq.Kind != agentproto.PendingRequestFileChange || fcReq.GrantRoot != repoDir || !fcReq.AllowSessionScope {
		t.Fatalf("unexpected fileChange PendingRequest: %+v", fcReq)
	}
	if err := svc.RespondRequest(context.Background(), sess.ID, fcReq.ID, agentproto.RequestDecision{Action: "acceptForSession"}); err != nil {
		t.Fatal(err)
	}
	fcRes := <-fcCh
	if fcRes.err != nil {
		t.Fatal(fcRes.err)
	}
	var fcDec protocol.FileChangeRequestApprovalResponse
	if err := json.Unmarshal(fcRes.resp.Result, &fcDec); err != nil {
		t.Fatal(err)
	}
	if fcDec.Decision != protocol.FileChangeApprovalDecisionAcceptForSession {
		t.Fatalf("expected acceptForSession, got %v", fcDec.Decision)
	}

	// 4. Permissions approval: test decline returns empty profile with nil Scope, and acceptForSession grants with session scope.
	permDeclineCh := make(chan respRes, 1)
	go func() {
		r, e := tr.sendServerRequest(context.Background(), 104, "item/permissions/requestApproval", map[string]any{
			"cwd":         repoDir,
			"itemId":      "perm-1",
			"startedAtMs": 1003,
			"threadId":    "thr-m2",
			"turnId":      "turn-m2-1",
			"reason":      "needs external write and network",
			"permissions": map[string]any{
				"fileSystem": map[string]any{
					"read":  []string{"/tmp/in"},
					"write": []string{"/tmp/out"},
				},
				"network": map[string]any{"enabled": true},
			},
		})
		permDeclineCh <- respRes{r, e}
	}()
	pReq := waitForPendingReq(t, svc, sess.ID)
	if pReq.Kind != agentproto.PendingRequestPermissions || pReq.Permissions == nil ||
		!slices.Equal(pReq.Permissions.ReadRoots, []string{"/tmp/in"}) ||
		!slices.Equal(pReq.Permissions.WriteRoots, []string{"/tmp/out"}) ||
		!slices.Equal(pReq.Permissions.NetworkHosts, []string{"*"}) {
		t.Fatalf("unexpected permissions summary: %+v", pReq)
	}
	if err := svc.RespondRequest(context.Background(), sess.ID, pReq.ID, agentproto.RequestDecision{Action: "decline"}); err != nil {
		t.Fatal(err)
	}
	pRes := <-permDeclineCh
	if pRes.err != nil {
		t.Fatal(pRes.err)
	}
	var pDec protocol.PermissionsRequestApprovalResponse
	if err := json.Unmarshal(pRes.resp.Result, &pDec); err != nil {
		t.Fatal(err)
	}
	if pDec.Scope != nil || pDec.Permissions.FileSystem != nil || pDec.Permissions.Network != nil {
		t.Fatalf("expected empty granted permissions with nil scope on decline, got %+v", pDec)
	}

	permAcceptCh := make(chan respRes, 1)
	go func() {
		r, e := tr.sendServerRequest(context.Background(), 105, "item/permissions/requestApproval", map[string]any{
			"cwd":         repoDir,
			"itemId":      "perm-2",
			"startedAtMs": 1004,
			"threadId":    "thr-m2",
			"turnId":      "turn-m2-1",
			"permissions": map[string]any{
				"fileSystem": map[string]any{"write": []string{"/tmp/out2"}},
			},
		})
		permAcceptCh <- respRes{r, e}
	}()
	pReq2 := waitForPendingReq(t, svc, sess.ID)
	if err := svc.RespondRequest(context.Background(), sess.ID, pReq2.ID, agentproto.RequestDecision{
		Action:     "accept",
		GrantScope: "session",
	}); err != nil {
		t.Fatal(err)
	}
	pRes2 := <-permAcceptCh
	if pRes2.err != nil {
		t.Fatal(pRes2.err)
	}
	var pDec2 protocol.PermissionsRequestApprovalResponse
	if err := json.Unmarshal(pRes2.resp.Result, &pDec2); err != nil {
		t.Fatal(err)
	}
	if pDec2.Scope == nil || *pDec2.Scope != protocol.PermissionGrantScopeSession || pDec2.Permissions.FileSystem == nil || !slices.Equal(pDec2.Permissions.FileSystem.Write, []string{"/tmp/out2"}) {
		t.Fatalf("expected granted write perm with session scope, got %+v", pDec2)
	}

	// 5. ToolRequestUserInput: verify non-nil Answers map AND non-nil []string{} slice for skipped question.
	uiCh := make(chan respRes, 1)
	go func() {
		r, e := tr.sendServerRequest(context.Background(), 106, "item/tool/requestUserInput", map[string]any{
			"isBlocking": true,
			"itemId":     "ui-1",
			"threadId":   "thr-m2",
			"turnId":     "turn-m2-1",
			"questions": []any{
				map[string]any{
					"id":       "q1",
					"header":   "Mode",
					"question": "Pick deployment mode",
					"isOther":  true,
					"isSecret": false,
					"options": []any{
						map[string]any{"label": "canary", "description": "gradual"},
						map[string]any{"label": "stable", "description": "all at once"},
					},
				},
				map[string]any{
					"id":       "q2",
					"header":   "Token",
					"question": "Optional token",
					"isSecret": true,
				},
			},
		})
		uiCh <- respRes{r, e}
	}()
	uiReq := waitForPendingReq(t, svc, sess.ID)
	if uiReq.Kind != agentproto.PendingRequestUserInput || len(uiReq.Questions) != 2 || !uiReq.Questions[0].IsOther || !uiReq.Questions[1].IsSecret || len(uiReq.Questions[0].Options) != 2 {
		t.Fatalf("unexpected userInput PendingRequest: %+v", uiReq)
	}
	if err := svc.RespondRequest(context.Background(), sess.ID, uiReq.ID, agentproto.RequestDecision{
		Action:  "accept",
		Answers: map[string][]string{"q1": {"canary", "stable"}},
	}); err != nil {
		t.Fatal(err)
	}
	uiRes := <-uiCh
	if uiRes.err != nil {
		t.Fatal(uiRes.err)
	}
	var uiDec protocol.ToolRequestUserInputResponse
	if err := json.Unmarshal(uiRes.resp.Result, &uiDec); err != nil {
		t.Fatal(err)
	}
	if uiDec.Answers == nil || !slices.Equal(uiDec.Answers["q1"].Answers, []string{"canary", "stable"}) || uiDec.Answers["q2"].Answers == nil || len(uiDec.Answers["q2"].Answers) != 0 {
		t.Fatalf("expected non-nil map and non-nil empty []string{} slice for skipped question q2, got %+v", uiDec.Answers)
	}

	// 6. MCP elicitation.
	mcpCh := make(chan respRes, 1)
	go func() {
		r, e := tr.sendServerRequest(context.Background(), 107, "mcpServer/elicitation/request", map[string]any{
			"serverName":    "github",
			"threadId":      "thr-m2",
			"turnId":        "turn-m2-1",
			"elicitationId": "el-1",
			"message":       "Sign in to GitHub",
			"mode":          "url",
			"url":           "https://github.com/login",
		})
		mcpCh <- respRes{r, e}
	}()
	mcpReq := waitForPendingReq(t, svc, sess.ID)
	if mcpReq.Kind != agentproto.PendingRequestMcpElicitation || mcpReq.ServerName != "github" || mcpReq.ElicitationMode != "url" || mcpReq.ElicitationURL != "https://github.com/login" || mcpReq.Reason != "Sign in to GitHub" {
		t.Fatalf("unexpected MCP elicitation request: %+v", mcpReq)
	}
	if err := svc.RespondRequest(context.Background(), sess.ID, mcpReq.ID, agentproto.RequestDecision{Action: "accept"}); err != nil {
		t.Fatal(err)
	}
	mcpRes := <-mcpCh
	if mcpRes.err != nil {
		t.Fatal(mcpRes.err)
	}
	var mcpDec protocol.McpServerElicitationRequestResponse
	if err := json.Unmarshal(mcpRes.resp.Result, &mcpDec); err != nil {
		t.Fatal(err)
	}
	if mcpDec.Action != protocol.McpServerElicitationActionAccept {
		t.Fatalf("expected accept action, got %v", mcpDec.Action)
	}

	// 7. Legacy execCommandApproval + applyPatchApproval are rejected (-32601) under default v2 profile,
	//    and handled only when connected to an explicitly legacy server (< 0.115.0).
	v2LegacyExecResp, v2LegacyExecErr := tr.sendServerRequest(context.Background(), 108, "execCommandApproval", map[string]any{
		"callId":         "legacy-exec-1",
		"command":        []string{"ls", "-la"},
		"conversationId": "thr-m2",
		"cwd":            repoDir,
		"parsedCmd":      []any{},
		"reason":         "legacy exec",
	})
	if v2LegacyExecErr == nil && (v2LegacyExecResp.Error == nil || v2LegacyExecResp.Error.Code != -32601) {
		t.Fatalf("expected v2 profile to reject execCommandApproval with -32601, got resp=%+v err=%v", v2LegacyExecResp, v2LegacyExecErr)
	}
	v2LegacyPatchResp, v2LegacyPatchErr := tr.sendServerRequest(context.Background(), 109, "applyPatchApproval", map[string]any{
		"callId":         "legacy-patch-1",
		"conversationId": "thr-m2",
		"fileChanges": map[string]any{
			"a.txt": map[string]any{"type": "add", "content": "hello"},
		},
		"reason": "legacy patch",
	})
	if v2LegacyPatchErr == nil && (v2LegacyPatchResp.Error == nil || v2LegacyPatchResp.Error.Code != -32601) {
		t.Fatalf("expected v2 profile to reject applyPatchApproval with -32601, got resp=%+v err=%v", v2LegacyPatchResp, v2LegacyPatchErr)
	}

	trLegacy := &mockTransport{}
	m2BaseTransportHandlers(repoDir, trLegacy, nil)
	legacySvc, drv := newCodexDriverService(t, agentsvc.Options{
		StateDir:      filepath.Join(tmp, "state-legacy-approvals"),
		ServerVersion: "0.110.0",
	}, trLegacy, "/opt/homebrew/bin/codex")
	_ = drv
	lProj, _, err := legacySvc.AddProject("M2Legacy", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	lSess, _, err := legacySvc.CreateSession(lProj.ID, "Legacy", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := legacySvc.StartTurn(context.Background(), lSess.ID, "start legacy", "gpt-5.4", "medium"); err != nil {
		t.Fatal(err)
	}

	execCh := make(chan respRes, 1)
	go func() {
		r, e := trLegacy.sendServerRequest(context.Background(), 110, "execCommandApproval", map[string]any{
			"callId":         "legacy-exec-1",
			"command":        []string{"ls", "-la"},
			"conversationId": "thr-m2",
			"cwd":            repoDir,
			"parsedCmd":      []any{},
			"reason":         "legacy exec",
		})
		execCh <- respRes{r, e}
	}()
	execReq := waitForPendingReq(t, legacySvc, lSess.ID)
	if execReq.Kind != agentproto.PendingRequestCommandExecution || execReq.Command != "ls -la" || !execReq.AllowSessionScope {
		t.Fatalf("unexpected legacy exec request: %+v", execReq)
	}
	if err := legacySvc.RespondRequest(context.Background(), lSess.ID, execReq.ID, agentproto.RequestDecision{Action: "accept"}); err != nil {
		t.Fatal(err)
	}
	execRes := <-execCh
	if execRes.err != nil {
		t.Fatal(execRes.err)
	}
	var execDec protocol.ExecCommandApprovalResponse
	if err := json.Unmarshal(execRes.resp.Result, &execDec); err != nil {
		t.Fatal(err)
	}
	if execDec.Decision.Value != protocol.ReviewDecisionApproved {
		t.Fatalf("expected ReviewDecisionApproved, got %#v", execDec.Decision.Value)
	}

	patchCh := make(chan respRes, 1)
	go func() {
		r, e := trLegacy.sendServerRequest(context.Background(), 111, "applyPatchApproval", map[string]any{
			"callId":         "legacy-patch-1",
			"conversationId": "thr-m2",
			"fileChanges": map[string]any{
				"a.txt": map[string]any{"type": "add", "content": "hello"},
			},
			"reason": "legacy patch",
		})
		patchCh <- respRes{r, e}
	}()
	patchReq := waitForPendingReq(t, legacySvc, lSess.ID)
	if patchReq.Kind != agentproto.PendingRequestFileChange || len(patchReq.Changes) != 1 || patchReq.Changes[0].Kind != "add" {
		t.Fatalf("unexpected legacy patch request: %+v", patchReq)
	}
	if err := legacySvc.RespondRequest(context.Background(), lSess.ID, patchReq.ID, agentproto.RequestDecision{Action: "decline"}); err != nil {
		t.Fatal(err)
	}
	patchRes := <-patchCh
	if patchRes.err != nil {
		t.Fatal(patchRes.err)
	}

	// Verify request_opened / request_resolved / PendingCount zeroed cleanly.
	if snap := svc.Index(); snap.Sessions[0].PendingCount != 0 {
		t.Fatalf("expected PendingCount=0 after all responses, got %d", snap.Sessions[0].PendingCount)
	}
	mu.Lock()
	var sawOpened, sawResolved, sawPendingIdx bool
	for _, ev := range events {
		if ev.Type == "request_opened" {
			sawOpened = true
		}
		if ev.Type == "request_resolved" && ev.HandlerAttribution == "dispatcher" && ev.Outcome == "acceptedForSession" {
			sawResolved = true
		}
	}
	for _, sn := range indexSnaps {
		if len(sn.Sessions) > 0 && sn.Sessions[0].PendingCount == 1 {
			sawPendingIdx = true
		}
	}
	mu.Unlock()
	if !sawOpened || !sawResolved || !sawPendingIdx {
		t.Fatalf("expected opened=%v resolved=%v pendingIdx=%v", sawOpened, sawResolved, sawPendingIdx)
	}
}

func TestM2RequestCancellationLifecycle(t *testing.T) {
	newTestService := func(t *testing.T) (*agentsvc.Service, *mockTransport, agentproto.Session) {
		t.Helper()
		tmp := t.TempDir()
		repoDir := filepath.Join(tmp, "repo")
		if err := os.MkdirAll(repoDir, 0o755); err != nil {
			t.Fatal(err)
		}
		tr := &mockTransport{}
		m2BaseTransportHandlers(repoDir, tr, nil)
		svc, drv := newCodexDriverService(t, agentsvc.Options{
			StateDir: filepath.Join(tmp, "state"),
		}, tr, "/opt/homebrew/bin/codex")
		_ = drv
		t.Cleanup(func() { _ = svc.Close() })
		proj, _, err := svc.AddProject("CancelTest", repoDir)
		if err != nil {
			t.Fatal(err)
		}
		sess, _, err := svc.CreateSession(proj.ID, "S", "gpt-5.4", "medium")
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := svc.StartTurn(context.Background(), sess.ID, "hi", "", ""); err != nil {
			t.Fatal(err)
		}
		return svc, tr, sess
	}

	triggerCmd := func(tr *mockTransport, id any) <-chan error {
		ch := make(chan error, 1)
		go func() {
			resp, err := tr.sendServerRequest(context.Background(), id, "item/commandExecution/requestApproval", map[string]any{
				"kind":        "command",
				"itemId":      "cmd-cancel",
				"startedAtMs": 1,
				"threadId":    "thr-m2",
				"turnId":      "turn-m2-1",
			})
			if err != nil {
				ch <- err
				return
			}
			var dec protocol.CommandExecutionRequestApprovalResponse
			if err := json.Unmarshal(resp.Result, &dec); err != nil {
				ch <- err
				return
			}
			if dec.Decision.Value != protocol.CommandExecutionApprovalDecisionCancel {
				ch <- errors.New("expected cancel decision")
				return
			}
			ch <- nil
		}()
		return ch
	}

	t.Run("InterruptTurn unblocks", func(t *testing.T) {
		svc, tr, sess := newTestService(t)
		done := triggerCmd(tr, 201)
		waitForPendingReq(t, svc, sess.ID)
		if err := svc.InterruptTurn(context.Background(), sess.ID); err != nil {
			t.Fatal(err)
		}
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("InterruptTurn failed to unblock pending request")
		}
		if svc.Index().Sessions[0].PendingCount != 0 {
			t.Fatal("expected PendingCount=0 after InterruptTurn")
		}
	})

	t.Run("ArchiveSession unblocks", func(t *testing.T) {
		svc, tr, sess := newTestService(t)
		done := triggerCmd(tr, 202)
		waitForPendingReq(t, svc, sess.ID)
		if _, err := svc.ArchiveSession(context.Background(), sess.ID); err != nil {
			t.Fatal(err)
		}
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("ArchiveSession failed to unblock pending request")
		}
	})

	t.Run("Close unblocks", func(t *testing.T) {
		svc, tr, sess := newTestService(t)
		done := triggerCmd(tr, 203)
		waitForPendingReq(t, svc, sess.ID)
		if err := svc.Close(); err != nil {
			t.Fatal(err)
		}
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("Close failed to unblock pending request")
		}
	})

	t.Run("Process exit unblocks via watchProcess", func(t *testing.T) {
		tmp := t.TempDir()
		repoDir := filepath.Join(tmp, "repo")
		_ = os.MkdirAll(repoDir, 0o755)
		tr := &mockTransport{}
		m2BaseTransportHandlers(repoDir, tr, nil)
		svc, drv := newCodexDriverService(t, agentsvc.Options{
			StateDir: filepath.Join(tmp, "state"),
		}, tr, "/opt/homebrew/bin/codex")
		_ = drv
		proj, _, _ := svc.AddProject("Watch", repoDir)
		sess, _, _ := svc.CreateSession(proj.ID, "S", "gpt-5.4", "medium")
		if _, _, err := svc.StartTurn(context.Background(), sess.ID, "hi", "", ""); err != nil {
			t.Fatal(err)
		}
		proc, _, ok := drv.currentProc()
		if !ok || proc == nil {
			t.Fatal("expected live codex process")
		}
		done := triggerCmd(tr, 204)
		waitForPendingReq(t, svc, sess.ID)
		drv.watchProcess(proc)
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("watchProcess failed to unblock pending request on proc exit")
		}
		if len(svc.PendingRequests(sess.ID)) != 0 {
			t.Fatal("expected pendingRequests empty after process exit")
		}
	})
}

func TestM2SteerTurnAndFlushAndFallback(t *testing.T) {
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}

	tr := &mockTransport{}

	var (
		mu            sync.Mutex
		turnStarts    []protocol.TurnStartParams
		turnSteers    []protocol.TurnSteerParams
		steerErr      error
		hydratedTurns []any
		turnCounter   int
	)
	m2BaseTransportHandlers(repoDir, tr, func(ctx context.Context, req protocol.Request) (protocol.Response, bool, error) {
		switch req.Method {
		case "turn/start":
			var p protocol.TurnStartParams
			_ = json.Unmarshal(req.Params, &p)
			mu.Lock()
			turnStarts = append(turnStarts, p)
			turnCounter++
			tid := "turn-s-" + string(rune('0'+turnCounter))
			mu.Unlock()
			b, _ := json.Marshal(map[string]any{
				"turn": map[string]any{"id": tid, "status": "inProgress", "items": []any{}},
			})
			return protocol.Response{ID: req.ID, Result: b}, true, nil
		case "turn/steer":
			var p protocol.TurnSteerParams
			_ = json.Unmarshal(req.Params, &p)
			mu.Lock()
			turnSteers = append(turnSteers, p)
			sErr := steerErr
			mu.Unlock()
			if sErr != nil {
				return protocol.Response{}, true, sErr
			}
			b, _ := json.Marshal(map[string]any{"turnId": p.ExpectedTurnID})
			return protocol.Response{ID: req.ID, Result: b}, true, nil
		case "thread/read":
			mu.Lock()
			turns := hydratedTurns
			mu.Unlock()
			b, _ := json.Marshal(map[string]any{"thread": m2ThreadWire("thr-m2", repoDir, turns)})
			return protocol.Response{ID: req.ID, Result: b}, true, nil
		}
		return protocol.Response{}, false, nil
	})

	var (
		evMu   sync.Mutex
		events []agentproto.SessionEvent
	)
	svc, drv := newCodexDriverService(t, agentsvc.Options{
		StateDir: filepath.Join(tmp, "state"),
		OnSessionEvent: func(ev agentproto.SessionEvent) {
			evMu.Lock()
			events = append(events, ev)
			evMu.Unlock()
		},
	}, tr, "/opt/homebrew/bin/codex")
	_ = drv

	proj, _, _ := svc.AddProject("Steer", repoDir)
	sess, _, _ := svc.CreateSession(proj.ID, "S", "gpt-5.4", "medium")

	// 1. Idle SteerTurn falls back cleanly to StartTurnWithOptions with Skills & Mentions & Attachments.
	attFile := filepath.Join(repoDir, "notes.txt")
	skillFile := filepath.Join(repoDir, "SKILL.md")
	_, turn1, err := svc.SteerTurn(context.Background(), agentproto.StartTurnOptions{
		SessionID:   sess.ID,
		Prompt:      "initial prompt",
		Attachments: []string{attFile},
		Skills:      []agentproto.SkillInput{{Name: "my-skill", Path: skillFile}},
		Mentions:    []agentproto.MentionInput{{Name: "main.go", Path: filepath.Join(repoDir, "main.go")}},
	})
	if err != nil || turn1 != "turn-s-1" {
		t.Fatalf("expected idle SteerTurn fallback to start turn-s-1, got turn=%q err=%v", turn1, err)
	}
	mu.Lock()
	if len(turnStarts) != 1 || len(turnSteers) != 0 || len(turnStarts[0].Input) != 4 {
		mu.Unlock()
		t.Fatalf("unexpected start inputs on idle steer fallback: starts=%d steers=%d inputs=%d", len(turnStarts), len(turnSteers), len(turnStarts[0].Input))
	}
	mu.Unlock()

	// 2. Active SteerTurn flushes buffered agent deltas BEFORE emitting Phase="steer" item_completed!
	tr.emitNotify(context.Background(), "item/agentMessage/delta", map[string]any{
		"threadId": "thr-m2",
		"turnId":   turn1,
		"itemId":   "msg-stream-1",
		"delta":    "buffered partial text",
	})
	_, steeredTurn, err := svc.SteerTurn(context.Background(), agentproto.StartTurnOptions{
		SessionID:   sess.ID,
		Prompt:      "please use tests",
		Attachments: []string{attFile},
		Skills:      []agentproto.SkillInput{{Name: "my-skill", Path: skillFile}},
	})
	if err != nil || steeredTurn != turn1 {
		t.Fatalf("SteerTurn active failed: turn=%q err=%v", steeredTurn, err)
	}
	mu.Lock()
	if len(turnSteers) != 1 || turnSteers[0].ExpectedTurnID != turn1 || turnSteers[0].ClientUserMessageID == nil {
		t.Fatalf("expected TurnSteer call with ExpectedTurnID=%s, got %+v", turn1, turnSteers)
	}
	clientSteerID := *turnSteers[0].ClientUserMessageID
	mu.Unlock()

	// Even if server echoes item/completed for ClientID, duplicate steered bubble must NOT be emitted.
	tr.emitNotify(context.Background(), "item/completed", map[string]any{
		"threadId": "thr-m2",
		"turnId":   turn1,
		"item": map[string]any{
			"type":     "userMessage",
			"id":       "srv-usr-2",
			"clientId": clientSteerID,
			"content": []any{
				map[string]any{"type": "text", "text": "please use tests"},
				map[string]any{"type": "skill", "name": "my-skill", "path": skillFile},
			},
		},
	})

	evMu.Lock()
	deltaIdx, steerIdx, steerCount := -1, -1, 0
	for i, ev := range events {
		if ev.Type == "agent_delta" && ev.ItemID == "msg-stream-1" {
			deltaIdx = i
		}
		if ev.Type == "item_completed" && ev.Phase == "steer" {
			steerIdx = i
			steerCount++
		}
	}
	evMu.Unlock()
	if deltaIdx < 0 || steerIdx < 0 || deltaIdx >= steerIdx || steerCount != 1 {
		t.Fatalf("expected delta (%d) before single steered item_completed (%d, count=%d)", deltaIdx, steerIdx, steerCount)
	}

	// Verify HydrateSession reconstructs steered Phase, Attachments, and Skills!
	mu.Lock()
	hydratedTurns = []any{
		map[string]any{
			"id":     turn1,
			"status": "inProgress",
			"items": []any{
				map[string]any{
					"type":     "userMessage",
					"id":       "srv-usr-2",
					"clientId": clientSteerID,
					"content": []any{
						map[string]any{"type": "text", "text": "please use tests"},
						map[string]any{"type": "mention", "name": "notes.txt", "path": attFile},
						map[string]any{"type": "skill", "name": "my-skill", "path": skillFile},
					},
				},
			},
		},
	}
	mu.Unlock()
	hyd, err := svc.HydrateSession(context.Background(), sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	it := hyd.Turns[0].Items[0]
	if it.Phase != "steer" || !slices.Equal(it.Attachments, []string{attFile}) || len(it.Skills) != 1 || it.Skills[0].Name != "my-skill" {
		t.Fatalf("expected hydrated steered user item with attachments & skills, got %+v", it)
	}

	// 3. Turn.Steer fails on wire because turn already completed -> fall back automatically to StartTurnWithOptions!
	mu.Lock()
	steerErr = protocol.NewRPCError(&protocol.Error{Code: -32602, Message: "no active turn: expectedTurnId inactive"})
	mu.Unlock()
	_, turn2, err := svc.SteerTurn(context.Background(), agentproto.StartTurnOptions{
		SessionID: sess.ID,
		Prompt:    "follow-up after wire completion",
	})
	if err != nil || turn2 != "turn-s-2" {
		t.Fatalf("expected inactive turn/steer fallback to start turn-s-2, got turn=%q err=%v", turn2, err)
	}
}

func TestM2SearchFilesListSkillsCompactAndTokenUsage(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(tmp, "claude-config"))
	repoDir := filepath.Join(tmp, "repo")
	_ = os.MkdirAll(filepath.Join(repoDir, ".git"), 0o755)
	_ = os.MkdirAll(filepath.Join(repoDir, "node_modules"), 0o755)
	_ = os.MkdirAll(filepath.Join(repoDir, "src"), 0o755)
	_ = os.WriteFile(filepath.Join(repoDir, ".git", "HEAD"), []byte("ref"), 0o644)
	_ = os.WriteFile(filepath.Join(repoDir, "node_modules", "pkg.js"), []byte("{}"), 0o644)
	_ = os.WriteFile(filepath.Join(repoDir, "src", "app.go"), []byte("package src"), 0o644)
	_ = os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("# Hi"), 0o644)

	tr := &mockTransport{}

	var (
		mu             sync.Mutex
		skillsCalls    int
		compactCalls   int
		blockSearch    chan struct{}
		searchStarted  = make(chan struct{}, 2)
		searchRespData []map[string]any
		lastSearchReq  protocol.FuzzyFileSearchParams
	)
	m2BaseTransportHandlers(repoDir, tr, func(ctx context.Context, req protocol.Request) (protocol.Response, bool, error) {
		switch req.Method {
		case "fuzzyFileSearch":
			var p protocol.FuzzyFileSearchParams
			_ = json.Unmarshal(req.Params, &p)
			mu.Lock()
			lastSearchReq = p
			blk := blockSearch
			files := searchRespData
			mu.Unlock()
			if blk != nil {
				select {
				case searchStarted <- struct{}{}:
				default:
				}
				select {
				case <-ctx.Done():
					return protocol.Response{}, true, ctx.Err()
				case <-blk:
				}
			}
			if files == nil {
				files = []map[string]any{}
			}
			b, _ := json.Marshal(map[string]any{"files": files})
			return protocol.Response{ID: req.ID, Result: b}, true, nil
		case "skills/list":
			mu.Lock()
			skillsCalls++
			callNo := skillsCalls
			mu.Unlock()
			b, _ := json.Marshal(map[string]any{
				"data": []any{
					map[string]any{
						"cwd":    repoDir,
						"errors": []any{},
						"skills": []any{
							map[string]any{
								"name":        "deploy",
								"description": "Deploy helper",
								"path":        filepath.Join(repoDir, "SKILL.md"),
								"enabled":     true,
								"scope":       "repo",
								"interface": map[string]any{
									"shortDescription": "Fast deploy #" + string(rune('0'+callNo)),
									"brandColor":       "#0ea5e9",
								},
							},
						},
					},
				},
			})
			return protocol.Response{ID: req.ID, Result: b}, true, nil
		case "thread/compact/start":
			mu.Lock()
			compactCalls++
			mu.Unlock()
			return protocol.Response{ID: req.ID, Result: json.RawMessage(`{}`)}, true, nil
		}
		return protocol.Response{}, false, nil
	})

	var (
		evMu   sync.Mutex
		events []agentproto.SessionEvent
	)
	svc, drv := newCodexDriverService(t, agentsvc.Options{
		StateDir: filepath.Join(tmp, "state"),
		OnSessionEvent: func(ev agentproto.SessionEvent) {
			evMu.Lock()
			events = append(events, ev)
			evMu.Unlock()
		},
	}, tr, "/opt/homebrew/bin/codex")
	_ = drv

	proj, _, _ := svc.AddProject("Workspace", repoDir)
	sess, _, _ := svc.CreateSession(proj.ID, "Tools", "gpt-5.4", "medium")
	_, turnID, err := svc.StartTurn(context.Background(), sess.ID, "start", "", "")
	if err != nil {
		t.Fatal(err)
	}

	// 1. Token usage notification -> event + HydrateSession snapshot.
	ctxWin := int64(200000)
	tr.emitNotify(context.Background(), "thread/tokenUsage/updated", map[string]any{
		"threadId": "thr-m2",
		"turnId":   turnID,
		"tokenUsage": map[string]any{
			"total": map[string]any{
				"totalTokens":           1500,
				"inputTokens":           1000,
				"cachedInputTokens":     200,
				"outputTokens":          400,
				"reasoningOutputTokens": 100,
			},
			"last": map[string]any{
				"totalTokens":           500,
				"inputTokens":           350,
				"cachedInputTokens":     50,
				"outputTokens":          120,
				"reasoningOutputTokens": 30,
			},
			"modelContextWindow": ctxWin,
		},
	})
	hyd, err := svc.HydrateSession(context.Background(), sess.ID)
	if err != nil || hyd.TokenUsage == nil ||
		hyd.TokenUsage.TotalTokens != 1500 ||
		hyd.TokenUsage.LastTurnTotalTokens != 500 ||
		hyd.TokenUsage.LastInputTokens != 350 ||
		hyd.TokenUsage.LastCachedInputTokens != 50 ||
		hyd.TokenUsage.LastOutputTokens != 120 ||
		hyd.TokenUsage.LastReasoningOutputTokens != 30 ||
		hyd.TokenUsage.ModelContextWindow == nil || *hyd.TokenUsage.ModelContextWindow != 200000 {
		t.Fatalf("unexpected TokenUsage in HydrateSession: %+v err=%v", hyd.TokenUsage, err)
	}

	// 2. Verify M1 turnStartedAt / thoughtStartedAt map cleanup on turn/completed with durationMs != nil.
	tr.emitNotify(context.Background(), "item/started", map[string]any{
		"threadId": "thr-m2",
		"turnId":   turnID,
		"item":     map[string]any{"type": "reasoning", "id": "r-1"},
	})
	tr.emitNotify(context.Background(), "turn/completed", map[string]any{
		"threadId": "thr-m2",
		"turn":     map[string]any{"id": turnID, "status": "completed", "durationMs": 321, "items": []any{}},
	})
	if active := svc.ActiveTurnForSession(sess.ID); active != "" {
		t.Fatalf("expected active turn cleared on turn completion, got %q", active)
	}

	// 3. SearchFiles empty query fallback + limit cap + non-nil Roots + CancellationToken.
	hits, err := svc.SearchFiles(context.Background(), proj.ID, "", 10)
	if err != nil {
		t.Fatalf("SearchFiles empty fallback: %v", err)
	}
	if len(hits) != 2 {
		t.Fatalf("expected 2 fallback files skipping .git/node_modules, got %+v", hits)
	}
	mu.Lock()
	if !slices.Equal(lastSearchReq.Roots, []string{proj.RootPath}) || lastSearchReq.CancellationToken == nil || *lastSearchReq.CancellationToken == "" {
		mu.Unlock()
		t.Fatalf("expected non-nil Roots and CancellationToken, got %+v", lastSearchReq)
	}
	mu.Unlock()

	// SearchFiles query cancellation of prior in-flight call on same projectID.
	mu.Lock()
	blockSearch = make(chan struct{})
	searchRespData = []map[string]any{
		{"root": repoDir, "path": "src/app.go", "file_name": "app.go", "score": 90, "indices": []uint32{4, 5, 6}, "match_type": "file"},
		{"root": repoDir, "path": "README.md", "file_name": "README.md", "score": 10, "match_type": "file"},
	}
	mu.Unlock()

	firstErrCh := make(chan error, 1)
	go func() {
		_, sErr := svc.SearchFiles(context.Background(), proj.ID, "first", 24)
		firstErrCh <- sErr
	}()
	<-searchStarted

	mu.Lock()
	blockSearch = nil
	mu.Unlock()
	secondHits, err := svc.SearchFiles(context.Background(), proj.ID, "app", 1)
	if err != nil {
		t.Fatalf("second SearchFiles failed: %v", err)
	}
	if len(secondHits) != 1 || secondHits[0].FileName != "app.go" || !slices.Equal(secondHits[0].Indices, []int{4, 5, 6}) {
		t.Fatalf("unexpected SearchFiles hits capped to 1: %+v", secondHits)
	}
	if err := <-firstErrCh; !errors.Is(err, context.Canceled) {
		t.Fatalf("expected first SearchFiles canceled, got %v", err)
	}

	// 4. ListSkills cache + skills/changed invalidation + forceReload.
	skills, err := svc.ListSkills(context.Background(), proj.ID, false)
	if err != nil || len(skills) != 1 || skills[0].BrandColor != "#0ea5e9" || skills[0].ShortDescription != "Fast deploy #1" {
		t.Fatalf("unexpected first ListSkills: %+v err=%v", skills, err)
	}
	skillsCached, err := svc.ListSkills(context.Background(), proj.ID, false)
	if err != nil || skillsCached[0].ShortDescription != "Fast deploy #1" {
		t.Fatalf("unexpected cached ListSkills: %+v err=%v", skillsCached, err)
	}
	mu.Lock()
	if skillsCalls != 1 {
		t.Fatalf("expected skills RPC cached on 2nd call, got %d calls", skillsCalls)
	}
	mu.Unlock()

	tr.emitNotify(context.Background(), "skills/changed", map[string]any{})
	var skillsReloaded []agentproto.SkillMeta
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		skillsReloaded, err = svc.ListSkills(context.Background(), proj.ID, false)
		if err == nil && len(skillsReloaded) > 0 && skillsReloaded[0].ShortDescription == "Fast deploy #2" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err != nil || len(skillsReloaded) == 0 || skillsReloaded[0].ShortDescription != "Fast deploy #2" {
		t.Fatalf("expected cache invalidated after skills/changed, got %+v err=%v", skillsReloaded, err)
	}
	skillsForced, err := svc.ListSkills(context.Background(), proj.ID, true)
	if err != nil || skillsForced[0].ShortDescription != "Fast deploy #3" {
		t.Fatalf("expected forceReload to refresh skills, got %+v err=%v", skillsForced, err)
	}

	// 5. CompactSession emits compacted event & calls thread/compact/start.
	if err := svc.CompactSession(context.Background(), sess.ID); err != nil {
		t.Fatalf("CompactSession: %v", err)
	}
	mu.Lock()
	cc := compactCalls
	mu.Unlock()
	if cc != 1 {
		t.Fatalf("expected 1 compact RPC call, got %d", cc)
	}
	evMu.Lock()
	var sawTokenEv, sawCompactEv bool
	for _, ev := range events {
		if ev.Type == "token_usage_updated" && ev.TokenUsage != nil && ev.TokenUsage.TotalTokens == 1500 {
			sawTokenEv = true
		}
		if ev.Type == "compacted" && ev.SessionID == sess.ID {
			sawCompactEv = true
		}
	}
	evMu.Unlock()
	if !sawTokenEv || !sawCompactEv {
		t.Fatalf("expected token_usage_updated (%v) and compacted (%v) events", sawTokenEv, sawCompactEv)
	}
}

func TestM2MultimodalMentionDeduplication(t *testing.T) {
	cleanMedia := []agentproto.MediaInput{
		{Kind: agentproto.MediaKindLocalImage, Path: "/tmp/shot.png", Detail: agentproto.ImageDetailHigh, Name: "Screenshot"},
		{Kind: agentproto.MediaKindImage, URL: "https://cdn.example.com/pic.png?w=800", Detail: agentproto.ImageDetailLow},
		{Kind: agentproto.MediaKindImage, FileID: "file-img-1"},
		{Kind: agentproto.MediaKindAudio, URL: "data:audio/wav;base64,UklGRg==", Name: "Inline clip", DurationMs: 1200, MimeType: "audio/wav"},
		{Kind: agentproto.MediaKindAudio, URL: "https://cdn.example.com/voice.mp3?token=abc"},
		{Kind: agentproto.MediaKindLocalAudio, Path: "/tmp/voice.m4a", DurationMs: 2500, MimeType: "audio/mp4"},
		{Kind: agentproto.MediaKindFile, Path: "/tmp/vector.svg"},
		{Kind: agentproto.MediaKindLocalAudio, Path: "/tmp/extra.wav"},
		{Kind: agentproto.MediaKindFile, Path: "/tmp/main.go"},
	}
	// Mention deduplication: file items already emitted via media must not emit duplicate MentionUserInput,
	// while localImage path in mentions is preserved if explicitly mentioned.
	inputs := buildTurnInputs("", cleanMedia, []agentproto.SkillInput{{Name: "sk", Path: "/tmp/SKILL.md"}}, []agentproto.MentionInput{
		{Name: "vector.svg", Path: "/tmp/vector.svg"},
		{Name: "main.go", Path: "/tmp/main.go"},
		{Name: "shot.png", Path: "/tmp/shot.png"},
		{Name: "other.go", Path: "/tmp/other.go"},
	})
	var mentionPaths []string
	for _, in := range inputs {
		if m, ok := in.(*protocol.MentionUserInput); ok {
			mentionPaths = append(mentionPaths, m.Path)
		}
	}
	wantMentions := []string{"/tmp/vector.svg", "/tmp/main.go", "/tmp/shot.png", "/tmp/other.go"}
	if !slices.Equal(mentionPaths, wantMentions) {
		t.Fatalf("expected deduplicated mentionPaths=%v, got %v", wantMentions, mentionPaths)
	}
}

func TestM2MultimodalEndToEndTranscodeSteerHydrateAndModalities(t *testing.T) {
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	stateDir := filepath.Join(tmp, "state")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Create real BMP and TIFF images to verify lossless PNG transcoding.
	srcImg := image.NewRGBA(image.Rect(0, 0, 4, 3))
	srcImg.Set(0, 0, color.RGBA{R: 220, G: 30, B: 40, A: 255})
	srcImg.Set(3, 2, color.RGBA{R: 15, G: 180, B: 240, A: 255})

	bmpPath := filepath.Join(repoDir, "sample.bmp")
	if f, err := os.Create(bmpPath); err != nil {
		t.Fatal(err)
	} else {
		if err := bmp.Encode(f, srcImg); err != nil {
			t.Fatal(err)
		}
		_ = f.Close()
	}

	tiffPath := filepath.Join(repoDir, "scan.tiff")
	if f, err := os.Create(tiffPath); err != nil {
		t.Fatal(err)
	} else {
		if err := tiff.Encode(f, srcImg, nil); err != nil {
			t.Fatal(err)
		}
		_ = f.Close()
	}

	corruptBMPPath := filepath.Join(repoDir, "corrupt.bmp")
	if err := os.WriteFile(corruptBMPPath, []byte("not-a-bmp"), 0o644); err != nil {
		t.Fatal(err)
	}
	missingBMPPath := filepath.Join(repoDir, "missing.bmp")

	pngPath := filepath.Join(repoDir, "photo.png")
	_ = os.WriteFile(pngPath, []byte("png"), 0o644)
	wavPath := filepath.Join(repoDir, "voice.wav")
	_ = os.WriteFile(wavPath, []byte("wav"), 0o644)
	svgPath := filepath.Join(repoDir, "diagram.svg")
	_ = os.WriteFile(svgPath, []byte("<svg/>"), 0o644)
	pdfPath := filepath.Join(repoDir, "spec.pdf")
	_ = os.WriteFile(pdfPath, []byte("%PDF"), 0o644)
	codePath := filepath.Join(repoDir, "main.go")
	_ = os.WriteFile(codePath, []byte("package main"), 0o644)

	tr := &mockTransport{}

	var (
		mu            sync.Mutex
		turnStarts    []protocol.TurnStartParams
		turnSteers    []protocol.TurnSteerParams
		hydratedTurns []any
		turnCounter   int
	)
	m2BaseTransportHandlers(repoDir, tr, func(ctx context.Context, req protocol.Request) (protocol.Response, bool, error) {
		switch req.Method {
		case "model/list":
			b, _ := json.Marshal(map[string]any{
				"data": []any{
					map[string]any{
						"id":                        "m-default",
						"model":                     "gpt-default",
						"displayName":               "GPT Default",
						"description":               "Default modalities",
						"hidden":                    false,
						"isDefault":                 true,
						"defaultReasoningEffort":    "medium",
						"supportedReasoningEfforts": []any{map[string]any{"reasoningEffort": "medium", "description": "Medium"}},
					},
					map[string]any{
						"id":                        "m-audio",
						"model":                     "gpt-audio",
						"displayName":               "GPT Audio",
						"description":               "Audio capable",
						"hidden":                    false,
						"isDefault":                 false,
						"defaultReasoningEffort":    "medium",
						"inputModalities":           []string{"text", "audio"},
						"supportedReasoningEfforts": []any{map[string]any{"reasoningEffort": "medium", "description": "Medium"}},
					},
					map[string]any{
						"id":                        "m-empty",
						"model":                     "gpt-empty",
						"displayName":               "GPT Empty",
						"description":               "Explicit empty modalities",
						"hidden":                    false,
						"isDefault":                 false,
						"defaultReasoningEffort":    "medium",
						"inputModalities":           []string{},
						"supportedReasoningEfforts": []any{map[string]any{"reasoningEffort": "medium", "description": "Medium"}},
					},
				},
			})
			return protocol.Response{ID: req.ID, Result: b}, true, nil
		case "turn/start":
			var p protocol.TurnStartParams
			_ = json.Unmarshal(req.Params, &p)
			mu.Lock()
			turnStarts = append(turnStarts, p)
			turnCounter++
			tid := "turn-mm-" + string(rune('0'+turnCounter))
			mu.Unlock()
			b, _ := json.Marshal(map[string]any{
				"turn": map[string]any{"id": tid, "status": "inProgress", "items": []any{}},
			})
			return protocol.Response{ID: req.ID, Result: b}, true, nil
		case "turn/steer":
			var p protocol.TurnSteerParams
			_ = json.Unmarshal(req.Params, &p)
			mu.Lock()
			turnSteers = append(turnSteers, p)
			mu.Unlock()
			b, _ := json.Marshal(map[string]any{"turnId": p.ExpectedTurnID})
			return protocol.Response{ID: req.ID, Result: b}, true, nil
		case "thread/read":
			mu.Lock()
			turns := hydratedTurns
			mu.Unlock()
			b, _ := json.Marshal(map[string]any{"thread": m2ThreadWire("thr-m2", repoDir, turns)})
			return protocol.Response{ID: req.ID, Result: b}, true, nil
		}
		return protocol.Response{}, false, nil
	})

	var (
		evMu   sync.Mutex
		events []agentproto.SessionEvent
	)
	svc, drv := newCodexDriverService(t, agentsvc.Options{
		StateDir: stateDir,
		OnSessionEvent: func(ev agentproto.SessionEvent) {
			evMu.Lock()
			events = append(events, ev)
			evMu.Unlock()
		},
	}, tr, "/opt/homebrew/bin/codex")
	_ = drv

	// 1. ModelOption.InputModalities via Status and listAllModels nil vs empty slice.
	st := svc.Status(context.Background())
	if !st.Running || len(st.Models) != 3 {
		t.Fatalf("unexpected status models: %+v", st)
	}
	if !slices.Equal(st.Models[0].InputModalities, []string{"text", "image"}) {
		t.Fatalf("expected omitted inputModalities to default to [text image], got %v", st.Models[0].InputModalities)
	}
	if !slices.Equal(st.Models[1].InputModalities, []string{"text", "audio"}) {
		t.Fatalf("expected explicit [text audio], got %v", st.Models[1].InputModalities)
	}
	if st.Models[2].InputModalities == nil || len(st.Models[2].InputModalities) != 0 {
		t.Fatalf("expected non-nil empty InputModalities, got %#v", st.Models[2].InputModalities)
	}

	proj, _, _ := svc.AddProject("MM", repoDir)

	// 2. Media-only BMP + TIFF transcoding turn + graceful fallback for missing/corrupt BMP + autoTitle = "sample.bmp".
	sessBMP, _, _ := svc.CreateSession(proj.ID, "", "gpt-default", "medium")
	updatedBMP, turn1, err := svc.StartTurnWithOptions(context.Background(), sessBMP.ID, "", agentproto.TurnOptions{
		Attachments: []string{bmpPath, tiffPath, missingBMPPath, corruptBMPPath},
	})
	if err != nil || turn1 != "turn-mm-1" {
		t.Fatalf("StartTurnWithOptions bmp failed: turn=%q err=%v", turn1, err)
	}
	if updatedBMP.Title != "sample.bmp" {
		t.Fatalf("expected autoTitle %q from original BMP basename, got %q", "sample.bmp", updatedBMP.Title)
	}

	mu.Lock()
	if len(turnStarts) != 1 || len(turnStarts[0].Input) != 4 {
		mu.Unlock()
		t.Fatalf("expected 4 localImage inputs on turn 1, got %+v", turnStarts)
	}
	liBMP, ok0 := turnStarts[0].Input[0].(*protocol.LocalImageUserInput)
	liTIFF, ok1 := turnStarts[0].Input[1].(*protocol.LocalImageUserInput)
	liMissing, ok2 := turnStarts[0].Input[2].(*protocol.LocalImageUserInput)
	liCorrupt, ok3 := turnStarts[0].Input[3].(*protocol.LocalImageUserInput)
	mu.Unlock()
	if !ok0 || !ok1 || !ok2 || !ok3 {
		t.Fatalf("expected all 4 inputs to be LocalImageUserInput")
	}
	if !strings.HasPrefix(liBMP.Path, filepath.Join(stateDir, "pasted-images", sessBMP.ID, "transcoded-")) || filepath.Ext(liBMP.Path) != ".png" {
		t.Fatalf("expected transcoded PNG under stateDir/pasted-images/<session>, got %q", liBMP.Path)
	}
	if !strings.HasPrefix(liTIFF.Path, filepath.Join(stateDir, "pasted-images", sessBMP.ID, "transcoded-")) || filepath.Ext(liTIFF.Path) != ".png" {
		t.Fatalf("expected transcoded TIFF PNG under stateDir/pasted-images/<session>, got %q", liTIFF.Path)
	}
	if liMissing.Path != missingBMPPath || liCorrupt.Path != corruptBMPPath {
		t.Fatalf("expected missing/corrupt BMP fallback paths preserved, got %q / %q", liMissing.Path, liCorrupt.Path)
	}
	// Verify transcoded PNG decodes losslessly.
	if f, err := os.Open(liBMP.Path); err != nil {
		t.Fatal(err)
	} else {
		decoded, decErr := png.Decode(f)
		_ = f.Close()
		if decErr != nil {
			t.Fatalf("png.Decode(transcoded BMP): %v", decErr)
		}
		if decoded.At(0, 0) != srcImg.At(0, 0) || decoded.At(3, 2) != srcImg.At(3, 2) {
			t.Fatalf("lossless pixel mismatch after BMP->PNG transcode")
		}
	}

	// 3. Remote URL media-only session autoTitle does not fall back to "." from filepath.Base("").
	sessURL, _, _ := svc.CreateSession(proj.ID, "", "gpt-default", "medium")
	remoteURL := "https://cdn.example.com/diagram.png"
	updatedURL, _, err := svc.StartTurnWithOptions(context.Background(), sessURL.ID, "", agentproto.TurnOptions{
		Media: []agentproto.MediaInput{{Kind: agentproto.MediaKindImage, URL: remoteURL, Detail: agentproto.ImageDetailHigh}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if updatedURL.Title != remoteURL {
		t.Fatalf("expected URL autoTitle %q, got %q", remoteURL, updatedURL.Title)
	}

	// 4. All 6 non-text UserInput variants via StartTurnWithOptions + media-only SteerTurn + HydrateSession round-trip.
	sessFull, _, _ := svc.CreateSession(proj.ID, "Full MM", "gpt-default", "medium")
	dataImg := "data:image/png;base64,iVBORw0KGgo="
	fullMedia := []agentproto.MediaInput{
		{Kind: agentproto.MediaKindLocalImage, Path: pngPath, Detail: agentproto.ImageDetailHigh},
		{Kind: agentproto.MediaKindImage, URL: "https://example.com/a.png", Detail: agentproto.ImageDetailLow},
		{Kind: agentproto.MediaKindImage, FileID: "file-img-99", Detail: agentproto.ImageDetailOriginal},
		{Kind: agentproto.MediaKindImage, URL: dataImg},
		{Kind: agentproto.MediaKindLocalAudio, Path: wavPath, Name: "Voice memo", DurationMs: 4200, MimeType: "audio/wav"},
		{Kind: agentproto.MediaKindAudio, URL: "https://example.com/a.mp3"},
		{Kind: agentproto.MediaKindAudio, FileID: "file-aud-88"},
		{Kind: agentproto.MediaKindFile, Path: pdfPath},
		{Kind: agentproto.MediaKindFile, Path: svgPath},
		{Kind: agentproto.MediaKindFile, Path: codePath},
	}
	_, turnFull, err := svc.StartTurnWithOptions(context.Background(), sessFull.ID, "inspect all media", agentproto.TurnOptions{
		Media:  fullMedia,
		Skills: []agentproto.SkillInput{{Name: "vision-skill", Path: filepath.Join(repoDir, "SKILL.md")}},
	})
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	lastStart := turnStarts[len(turnStarts)-1]
	mu.Unlock()
	if len(lastStart.Input) != 12 { // 1 text + 10 media + 1 skill
		t.Fatalf("expected 12 wire UserInputs, got %d", len(lastStart.Input))
	}
	if li, ok := lastStart.Input[1].(*protocol.LocalImageUserInput); !ok || li.Detail == nil || *li.Detail != protocol.ImageDetailHigh {
		t.Fatalf("unexpected LocalImageUserInput: %+v", lastStart.Input[1])
	}
	if im, ok := lastStart.Input[2].(*protocol.ImageUserInput); !ok || im.URL == nil || *im.URL != "https://example.com/a.png" || im.Detail == nil || *im.Detail != protocol.ImageDetailLow {
		t.Fatalf("unexpected URL ImageUserInput: %+v", lastStart.Input[2])
	}
	if im, ok := lastStart.Input[3].(*protocol.ImageUserInput); !ok || im.FileID == nil || *im.FileID != "file-img-99" || im.Detail == nil || *im.Detail != protocol.ImageDetailOriginal {
		t.Fatalf("unexpected FileID ImageUserInput: %+v", lastStart.Input[3])
	}
	if la, ok := lastStart.Input[5].(*protocol.LocalAudioUserInput); !ok || la.Path != wavPath {
		t.Fatalf("unexpected LocalAudioUserInput: %+v", lastStart.Input[5])
	}
	if au, ok := lastStart.Input[6].(*protocol.AudioUserInput); !ok || au.URL == nil || *au.URL != "https://example.com/a.mp3" {
		t.Fatalf("unexpected URL AudioUserInput: %+v", lastStart.Input[6])
	}
	if au, ok := lastStart.Input[7].(*protocol.AudioUserInput); !ok || au.FileID == nil || *au.FileID != "file-aud-88" {
		t.Fatalf("unexpected FileID AudioUserInput: %+v", lastStart.Input[7])
	}
	if mn, ok := lastStart.Input[9].(*protocol.MentionUserInput); !ok || mn.Path != svgPath {
		t.Fatalf("expected .svg to emit MentionUserInput, got %+v", lastStart.Input[9])
	}

	// Media-only SteerTurn while turnFull is running.
	_, steeredTurn, err := svc.SteerTurn(context.Background(), agentproto.StartTurnOptions{
		SessionID: sessFull.ID,
		Prompt:    "",
		Media: []agentproto.MediaInput{
			{Kind: agentproto.MediaKindLocalAudio, Path: wavPath, Name: "Voice steer", DurationMs: 1850, MimeType: "audio/wav"},
			{Kind: agentproto.MediaKindImage, URL: "https://example.com/steer.png", Detail: agentproto.ImageDetailAuto},
		},
	})
	if err != nil || steeredTurn != turnFull {
		t.Fatalf("media-only SteerTurn failed: turn=%q err=%v", steeredTurn, err)
	}
	mu.Lock()
	if len(turnSteers) != 1 || len(turnSteers[0].Input) != 2 || turnSteers[0].ClientUserMessageID == nil {
		mu.Unlock()
		t.Fatalf("unexpected turnSteers: %+v", turnSteers)
	}
	steerClientID := *turnSteers[0].ClientUserMessageID
	mu.Unlock()

	evMu.Lock()
	var steerEv *agentproto.SessionEvent
	for i := range events {
		if events[i].Type == "item_completed" && events[i].SessionID == sessFull.ID && events[i].Phase == "steer" {
			evCopy := events[i]
			steerEv = &evCopy
		}
	}
	evMu.Unlock()
	if steerEv == nil || steerEv.Item == nil || len(steerEv.Item.Media) != 2 || steerEv.Item.Media[0].DurationMs != 1850 {
		t.Fatalf("expected steered SessionEvent with Item.Media, got %+v", steerEv)
	}

	// HydrateSession round-trip across all 6 non-text variants + steered item metadata preservation.
	mu.Lock()
	hydratedTurns = []any{
		map[string]any{
			"id":     turnFull,
			"status": "inProgress",
			"items": []any{
				map[string]any{
					"type": "userMessage",
					"id":   "u-full",
					"content": []any{
						map[string]any{"type": "text", "text": "inspect all media"},
						map[string]any{"type": "localImage", "path": pngPath, "detail": "high"},
						map[string]any{"type": "image", "url": "https://example.com/a.png", "detail": "low"},
						map[string]any{"type": "image", "fileId": "file-img-99", "detail": "original"},
						map[string]any{"type": "localAudio", "path": wavPath},
						map[string]any{"type": "audio", "url": "https://example.com/a.mp3"},
						map[string]any{"type": "audio", "fileId": "file-aud-88"},
						map[string]any{"type": "mention", "name": "diagram.svg", "path": svgPath},
						map[string]any{"type": "skill", "name": "vision-skill", "path": filepath.Join(repoDir, "SKILL.md")},
					},
				},
				map[string]any{
					"type":     "userMessage",
					"id":       "u-steer",
					"clientId": steerClientID,
					"content": []any{
						map[string]any{"type": "localAudio", "path": wavPath},
						map[string]any{"type": "image", "url": "https://example.com/steer.png", "detail": "auto"},
					},
				},
			},
		},
	}
	mu.Unlock()

	hyd, err := svc.HydrateSession(context.Background(), sessFull.ID)
	if err != nil {
		t.Fatalf("HydrateSession: %v", err)
	}
	if len(hyd.Turns) != 1 || len(hyd.Turns[0].Items) != 2 {
		t.Fatalf("expected 2 hydrated user items, got %+v", hyd.Turns)
	}
	it0 := hyd.Turns[0].Items[0]
	if len(it0.Media) != 7 || it0.Media[0].Detail != agentproto.ImageDetailHigh || it0.Media[1].Detail != agentproto.ImageDetailLow || it0.Media[2].FileID != "file-img-99" || it0.Media[2].Detail != agentproto.ImageDetailOriginal || it0.Media[3].Kind != agentproto.MediaKindLocalAudio || it0.Media[4].Kind != agentproto.MediaKindAudio || it0.Media[5].FileID != "file-aud-88" || it0.Media[6].Kind != agentproto.MediaKindFile {
		t.Fatalf("unexpected hydrated Media on item 0: %+v", it0.Media)
	}
	if !slices.Equal(it0.Attachments, []string{pngPath, wavPath, svgPath}) || len(it0.Skills) != 1 {
		t.Fatalf("unexpected hydrated Attachments/Skills: atts=%v skills=%+v", it0.Attachments, it0.Skills)
	}
	it1 := hyd.Turns[0].Items[1]
	if it1.Phase != "steer" || len(it1.Media) != 2 || it1.Media[0].Name != "Voice steer" || it1.Media[0].DurationMs != 1850 || it1.Media[0].MimeType != "audio/wav" || it1.Media[1].Detail != agentproto.ImageDetailAuto {
		t.Fatalf("unexpected hydrated steered media item: %+v", it1)
	}

	// 5. ArchiveSession removes <stateDir>/pasted-images/<cleanSessionKey>.
	sessMediaDir := filepath.Join(stateDir, "pasted-images", sessBMP.ID)
	if _, err := os.Stat(sessMediaDir); err != nil {
		t.Fatalf("expected transcoded session media dir %q before archive: %v", sessMediaDir, err)
	}
	if _, err := svc.ArchiveSession(context.Background(), sessBMP.ID); err != nil {
		t.Fatalf("ArchiveSession: %v", err)
	}
	if _, err := os.Stat(sessMediaDir); !os.IsNotExist(err) {
		t.Fatalf("expected session media dir %q removed after ArchiveSession, stat err=%v", sessMediaDir, err)
	}
}

func TestM2PolicyAmendmentsAndMcpFormElicitation(t *testing.T) {
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}

	tr := &mockTransport{}
	m2BaseTransportHandlers(repoDir, tr, nil)

	var (
		mu     sync.Mutex
		events []agentproto.SessionEvent
	)
	svc, drv := newCodexDriverService(t, agentsvc.Options{
		StateDir: filepath.Join(tmp, "state"),
		OnSessionEvent: func(ev agentproto.SessionEvent) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
		},
	}, tr, "/opt/homebrew/bin/codex")
	_ = drv

	proj, _, err := svc.AddProject("M2Tail", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "Amendments & Forms", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.StartTurn(context.Background(), sess.ID, "verify rules", "gpt-5.4", "medium"); err != nil {
		t.Fatal(err)
	}

	type respRes struct {
		resp protocol.Response
		err  error
	}

	// 1. ProposedExecpolicyAmendment -> acceptWithExecpolicyAmendment.
	cmdCh := make(chan respRes, 1)
	go func() {
		r, e := tr.sendServerRequest(context.Background(), 301, "item/commandExecution/requestApproval", map[string]any{
			"kind":                        "command",
			"itemId":                      "cmd-rule-1",
			"startedAtMs":                 2000,
			"threadId":                    "thr-m2",
			"turnId":                      "turn-m2-1",
			"command":                     "go test ./...",
			"cwd":                         repoDir,
			"proposedExecpolicyAmendment": []string{"go", "test", "./..."},
		})
		cmdCh <- respRes{r, e}
	}()
	req := waitForPendingReq(t, svc, sess.ID)
	if !slices.Equal(req.ExecpolicyAmendment, []string{"go", "test", "./..."}) {
		t.Fatalf("expected ExecpolicyAmendment parsed, got %+v", req.ExecpolicyAmendment)
	}
	if err := svc.RespondRequest(context.Background(), sess.ID, req.ID, agentproto.RequestDecision{
		Action:             "acceptWithExecpolicyAmendment",
		GrantScope:         "session",
		HandlerAttribution: "user",
	}); err != nil {
		t.Fatalf("RespondRequest execpolicy amendment: %v", err)
	}
	res := <-cmdCh
	if res.err != nil {
		t.Fatalf("execpolicy RPC error: %v", res.err)
	}
	var cmdDec protocol.CommandExecutionRequestApprovalResponse
	if err := json.Unmarshal(res.resp.Result, &cmdDec); err != nil {
		t.Fatal(err)
	}
	amendDec, ok := cmdDec.Decision.Value.(protocol.AcceptWithExecpolicyAmendmentDecision)
	if !ok || !slices.Equal(amendDec.ExecpolicyAmendment, []string{"go", "test", "./..."}) {
		t.Fatalf("expected AcceptWithExecpolicyAmendmentDecision, got %#v (%s)", cmdDec.Decision.Value, string(res.resp.Result))
	}

	// 2. ProposedNetworkPolicyAmendments -> applyNetworkPolicyAmendment.
	netCh := make(chan respRes, 1)
	go func() {
		r, e := tr.sendServerRequest(context.Background(), 302, "item/commandExecution/requestApproval", map[string]any{
			"kind":        "command",
			"itemId":      "cmd-net-1",
			"startedAtMs": 2001,
			"threadId":    "thr-m2",
			"turnId":      "turn-m2-1",
			"command":     "curl https://pkg.go.dev",
			"proposedNetworkPolicyAmendments": []map[string]any{
				{"action": "allow", "host": "pkg.go.dev"},
			},
		})
		netCh <- respRes{r, e}
	}()
	nReq := waitForPendingReq(t, svc, sess.ID)
	if nReq.NetworkPolicyAmendment == nil || nReq.NetworkPolicyAmendment.Action != "allow" || nReq.NetworkPolicyAmendment.Host != "pkg.go.dev" {
		t.Fatalf("expected NetworkPolicyAmendment parsed, got %+v", nReq.NetworkPolicyAmendment)
	}
	if err := svc.RespondRequest(context.Background(), sess.ID, nReq.ID, agentproto.RequestDecision{
		Action:             "applyNetworkPolicyAmendment",
		HandlerAttribution: "user",
	}); err != nil {
		t.Fatalf("RespondRequest network policy amendment: %v", err)
	}
	nRes := <-netCh
	if nRes.err != nil {
		t.Fatalf("network policy RPC error: %v", nRes.err)
	}
	var netDec protocol.CommandExecutionRequestApprovalResponse
	if err := json.Unmarshal(nRes.resp.Result, &netDec); err != nil {
		t.Fatal(err)
	}
	netRuleDec, ok := netDec.Decision.Value.(protocol.ApplyNetworkPolicyAmendmentDecision)
	if !ok || netRuleDec.NetworkPolicyAmendment.Host != "pkg.go.dev" || netRuleDec.NetworkPolicyAmendment.Action != protocol.NetworkPolicyRuleActionAllow {
		t.Fatalf("expected ApplyNetworkPolicyAmendmentDecision, got %#v (%s)", netDec.Decision.Value, string(nRes.resp.Result))
	}

	// 3. humanCommand ignores policy amendments and coerces acceptWithExecpolicyAmendment to one-time accept.
	humCh := make(chan respRes, 1)
	go func() {
		r, e := tr.sendServerRequest(context.Background(), 303, "item/commandExecution/requestApproval", map[string]any{
			"kind":                        "humanCommand",
			"itemId":                      "cmd-human-rule",
			"startedAtMs":                 2002,
			"threadId":                    "thr-m2",
			"turnId":                      "turn-m2-1",
			"command":                     "sudo rm -rf /tmp/x",
			"proposedExecpolicyAmendment": []string{"sudo", "rm"},
		})
		humCh <- respRes{r, e}
	}()
	hReq := waitForPendingReq(t, svc, sess.ID)
	if hReq.AllowSessionScope || len(hReq.ExecpolicyAmendment) != 0 {
		t.Fatalf("expected humanCommand to suppress rule amendments, got %+v", hReq)
	}
	if err := svc.RespondRequest(context.Background(), sess.ID, hReq.ID, agentproto.RequestDecision{Action: "acceptWithExecpolicyAmendment"}); err != nil {
		t.Fatal(err)
	}
	hRes := <-humCh
	if hRes.err != nil {
		t.Fatalf("humanCommand coerced RPC error: %v", hRes.err)
	}
	var humDec protocol.CommandExecutionRequestApprovalResponse
	if err := json.Unmarshal(hRes.resp.Result, &humDec); err != nil {
		t.Fatal(err)
	}
	if humDec.Decision.Value != protocol.CommandExecutionApprovalDecisionAccept {
		t.Fatalf("expected one-time accept coercion, got %#v", humDec.Decision.Value)
	}

	// 4. Standard MCP "form" elicitation schema parsing + typed JSON content submission.
	formCh := make(chan respRes, 1)
	go func() {
		r, e := tr.sendServerRequest(context.Background(), 304, "mcpServer/elicitation/request", map[string]any{
			"serverName":    "deploy-mcp",
			"threadId":      "thr-m2",
			"turnId":        "turn-m2-1",
			"elicitationId": "el-form-1",
			"message":       "Configure deployment parameters",
			"mode":          "form",
			"requestedSchema": map[string]any{
				"type":     "object",
				"required": []string{"environment", "port", "scopes"},
				"properties": map[string]any{
					"environment": map[string]any{
						"type":    "string",
						"title":   "Target Environment",
						"default": "staging",
						"oneOf": []map[string]any{
							{"const": "staging", "title": "Staging"},
							{"const": "prod", "title": "Production"},
						},
					},
					"port": map[string]any{
						"type":    "integer",
						"title":   "Port",
						"default": 8080,
						"minimum": 1,
						"maximum": 65535,
					},
					"ratio": map[string]any{
						"type":    "number",
						"title":   "Canary Ratio",
						"minimum": 0,
						"maximum": 1,
					},
					"dryRun": map[string]any{
						"type":    "boolean",
						"title":   "Dry Run",
						"default": false,
					},
					"scopes": map[string]any{
						"type":     "array",
						"title":    "Scopes",
						"minItems": 1,
						"items": map[string]any{
							"anyOf": []map[string]any{
								{"const": "read", "title": "Read"},
								{"const": "write", "title": "Write"},
							},
						},
					},
					"contactEmail": map[string]any{
						"type":   "string",
						"title":  "Contact Email",
						"format": "email",
					},
				},
			},
		})
		formCh <- respRes{r, e}
	}()
	fReq := waitForPendingReq(t, svc, sess.ID)
	if len(fReq.ElicitationFields) != 6 {
		t.Fatalf("expected 6 parsed ElicitationFields, got %+v", fReq.ElicitationFields)
	}
	if fReq.ElicitationFields[0].Name != "environment" || fReq.ElicitationFields[1].Name != "port" || fReq.ElicitationFields[2].Name != "scopes" {
		t.Fatalf("expected required fields ordered first, got %+v", fReq.ElicitationFields)
	}
	if fReq.ElicitationFields[1].MinValue == nil || *fReq.ElicitationFields[1].MinValue != 1 || fReq.ElicitationFields[1].MaxValue == nil || *fReq.ElicitationFields[1].MaxValue != 65535 {
		t.Fatalf("expected integer bounds parsed on port, got %+v", fReq.ElicitationFields[1])
	}
	if err := svc.RespondRequest(context.Background(), sess.ID, fReq.ID, agentproto.RequestDecision{
		Action: "accept",
		Answers: map[string][]string{
			"environment":  {"prod"},
			"port":         {"8443"},
			"ratio":        {"0.75"},
			"dryRun":       {"true"},
			"scopes":       {"read", "write"},
			"contactEmail": {""},
		},
		HandlerAttribution: "user",
	}); err != nil {
		t.Fatalf("RespondRequest MCP form: %v", err)
	}
	fRes := <-formCh
	if fRes.err != nil {
		t.Fatalf("MCP form RPC error: %v", fRes.err)
	}
	var formWire struct {
		Action  string         `json:"action"`
		Content map[string]any `json:"content"`
	}
	dec := json.NewDecoder(strings.NewReader(string(fRes.resp.Result)))
	dec.UseNumber()
	if err := dec.Decode(&formWire); err != nil {
		t.Fatal(err)
	}
	if formWire.Action != "accept" ||
		formWire.Content["environment"] != "prod" ||
		formWire.Content["dryRun"] != true ||
		string(formWire.Content["port"].(json.Number)) != "8443" ||
		string(formWire.Content["ratio"].(json.Number)) != "0.75" {
		t.Fatalf("unexpected typed MCP form content: %+v (%s)", formWire, string(fRes.resp.Result))
	}
	if _, hasOptEmpty := formWire.Content["contactEmail"]; hasOptEmpty {
		t.Fatalf("expected optional empty contactEmail omitted from content, got %+v", formWire.Content)
	}

	// 5. openaiForm mode preserves schema key order & secret detection.
	oaiCh := make(chan respRes, 1)
	go func() {
		r, e := tr.sendServerRequest(context.Background(), 305, "mcpServer/elicitation/request", map[string]any{
			"serverName":    "openai-mcp",
			"threadId":      "thr-m2",
			"turnId":        "turn-m2-1",
			"elicitationId": "el-oai-1",
			"message":       "Enter provider credentials",
			"mode":          "openaiForm",
			"requestedSchema": json.RawMessage(`{
				"type": "object",
				"required": ["api_token"],
				"properties": {
					"endpoint": {"type": ["string", "null"], "title": "Endpoint", "default": "https://api.example.com"},
					"api_token": {"type": "string", "title": "API Token", "format": "password"},
					"max_tokens": {"type": "integer", "title": "Max Tokens", "minimum": 100}
				}
			}`),
		})
		oaiCh <- respRes{r, e}
	}()
	oReq := waitForPendingReq(t, svc, sess.ID)
	if len(oReq.ElicitationFields) != 3 ||
		oReq.ElicitationFields[0].Name != "endpoint" ||
		oReq.ElicitationFields[1].Name != "api_token" || !oReq.ElicitationFields[1].IsSecret ||
		oReq.ElicitationFields[2].Name != "max_tokens" || oReq.ElicitationFields[2].IsSecret {
		t.Fatalf("unexpected openaiForm parsed fields: %+v", oReq.ElicitationFields)
	}
	if err := svc.RespondRequest(context.Background(), sess.ID, oReq.ID, agentproto.RequestDecision{
		Action: "accept",
		Answers: map[string][]string{
			"endpoint":   {"https://custom.example.com"},
			"api_token":  {"sk-secret-123"},
			"max_tokens": {"512"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if oRes := <-oaiCh; oRes.err != nil {
		t.Fatal(oRes.err)
	}

	mu.Lock()
	var sawRuleOutcome bool
	for _, ev := range events {
		if ev.Type == "request_resolved" && ev.Outcome == "acceptedWithRule" {
			sawRuleOutcome = true
		}
	}
	mu.Unlock()
	if !sawRuleOutcome {
		t.Fatal("expected acceptedWithRule outcome event")
	}
}

func TestHydrateSessionRecoversTokenUsageFromRollout(t *testing.T) {
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}

	rolloutPath := filepath.Join(tmp, "rollout-recover.jsonl")
	largeLine := `{"type":"response_item","payload":{"type":"message","text":"` + strings.Repeat("a", 110*1024) + `"}}`
	tokenLine := `{"timestamp":"2026-11-15T22:58:01.621Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":593604,"cached_input_tokens":444160,"output_tokens":872,"reasoning_output_tokens":72,"total_tokens":594476},"last_token_usage":{"input_tokens":72337,"cached_input_tokens":72192,"output_tokens":79,"reasoning_output_tokens":0,"total_tokens":72416},"model_context_window":475000}}}`
	nullInfoLine := `{"timestamp":"2026-11-15T22:58:02.000Z","type":"event_msg","payload":{"type":"token_count","info":null}}`
	content := largeLine + "\n" + tokenLine + "\n" + nullInfoLine + "\n"
	if err := os.WriteFile(rolloutPath, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	tr := &mockTransport{}

	m2BaseTransportHandlers(repoDir, tr, func(ctx context.Context, req protocol.Request) (protocol.Response, bool, error) {
		switch req.Method {
		case "thread/read":
			tw := m2ThreadWire("thr-rollout", repoDir, []any{})
			tw["path"] = rolloutPath
			b, _ := json.Marshal(map[string]any{"thread": tw})
			return protocol.Response{ID: req.ID, Result: b}, true, nil
		case "thread/resume":
			b, _ := json.Marshal(map[string]any{
				"approvalPolicy":    "on-request",
				"approvalsReviewer": "user",
				"cwd":               repoDir,
				"model":             "gpt-6.1-sol",
				"modelProvider":     "openai",
				"sandbox":           map[string]any{"type": "workspaceWrite"},
				"thread":            m2ThreadWire("thr-rollout", repoDir, []any{}),
			})
			return protocol.Response{ID: req.ID, Result: b}, true, nil
		}
		return protocol.Response{}, false, nil
	})

	svc, drv := newCodexDriverService(t, agentsvc.Options{
		StateDir: filepath.Join(tmp, "state"),
	}, tr, "/opt/homebrew/bin/codex")
	_ = drv

	proj, _, err := svc.AddProject("Workspace", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "Recover", "gpt-6.1-sol", "medium")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.UpdateSessionAny(sess.ID, false, func(st *agentproto.Session) bool {
		st.SetActiveNativeThreadID("thr-rollout")
		return true
	}); err != nil {
		t.Fatal(err)
	}

	hyd, err := svc.HydrateSession(context.Background(), sess.ID)
	if err != nil {
		t.Fatalf("HydrateSession: %v", err)
	}
	if hyd.TokenUsage == nil ||
		hyd.TokenUsage.TotalTokens != 594476 ||
		hyd.TokenUsage.InputTokens != 593604 ||
		hyd.TokenUsage.CachedInputTokens != 444160 ||
		hyd.TokenUsage.OutputTokens != 872 ||
		hyd.TokenUsage.ReasoningOutputTokens != 72 ||
		hyd.TokenUsage.LastTurnTotalTokens != 72416 ||
		hyd.TokenUsage.LastInputTokens != 72337 ||
		hyd.TokenUsage.LastCachedInputTokens != 72192 ||
		hyd.TokenUsage.LastOutputTokens != 79 ||
		hyd.TokenUsage.LastReasoningOutputTokens != 0 ||
		hyd.TokenUsage.ModelContextWindow == nil ||
		*hyd.TokenUsage.ModelContextWindow != 475000 {
		t.Fatalf("unexpected recovered rollout TokenUsage: %+v", hyd.TokenUsage)
	}

	// Live thread/tokenUsage/updated notification must override the rollout-recovered snapshot.
	newWin := int64(500000)
	tr.emitNotify(context.Background(), "thread/tokenUsage/updated", map[string]any{
		"threadId": "thr-rollout",
		"turnId":   "turn-live",
		"tokenUsage": map[string]any{
			"total": map[string]any{
				"totalTokens":           650000,
				"inputTokens":           648000,
				"cachedInputTokens":     480000,
				"outputTokens":          2000,
				"reasoningOutputTokens": 120,
			},
			"last": map[string]any{
				"totalTokens":           95000,
				"inputTokens":           94000,
				"cachedInputTokens":     90000,
				"outputTokens":          1000,
				"reasoningOutputTokens": 50,
			},
			"modelContextWindow": newWin,
		},
	})
	hyd2, err := svc.HydrateSession(context.Background(), sess.ID)
	if err != nil {
		t.Fatalf("HydrateSession after live update: %v", err)
	}
	if hyd2.TokenUsage == nil || hyd2.TokenUsage.LastTurnTotalTokens != 95000 || hyd2.TokenUsage.TotalTokens != 650000 || hyd2.TokenUsage.ModelContextWindow == nil || *hyd2.TokenUsage.ModelContextWindow != 500000 {
		t.Fatalf("expected live notification to override recovered TokenUsage, got %+v", hyd2.TokenUsage)
	}

	emitDelta := func(turnID, itemID, delta string) {
		tr.emitNotify(context.Background(), "item/agentMessage/delta", map[string]any{
			"threadId": "thr-rollout",
			"turnId":   turnID,
			"itemId":   itemID,
			"delta":    delta,
		})
	}
	emitUsage := func(turnID string, totalOut, lastOut, lastReasonOut int64) {
		tr.emitNotify(context.Background(), "thread/tokenUsage/updated", map[string]any{
			"threadId": "thr-rollout",
			"turnId":   turnID,
			"tokenUsage": map[string]any{
				"total":              map[string]any{"totalTokens": 700000 + totalOut, "inputTokens": 697000, "cachedInputTokens": 480000, "outputTokens": totalOut, "reasoningOutputTokens": 120},
				"last":               map[string]any{"totalTokens": 10000 + lastOut, "inputTokens": 10000, "cachedInputTokens": 9000, "outputTokens": lastOut, "reasoningOutputTokens": lastReasonOut},
				"modelContextWindow": newWin,
			},
		})
	}

	// 4. End-to-end step rate counts total output (including reasoning) from turn start
	// to usage notification, excluding any chunk-delta live rate pushes.
	var savedTPS float64
	if _, turnTPS, err := svc.StartTurn(context.Background(), sess.ID, "measure speed", "", ""); err != nil {
		t.Fatal(err)
	} else {
		time.Sleep(550 * time.Millisecond)
		emitDelta(turnTPS, "msg-speed", "a")
		emitDelta(turnTPS, "msg-speed", "b")
		emitDelta(turnTPS, "msg-speed", "c")
		// Delta streaming must never push synthetic live tok/s updates.
		liveSnapBeforeUsage := svc.TokenUsageForSession(sess.ID)
		if liveSnapBeforeUsage != nil && liveSnapBeforeUsage.TokensPerSecond != 0 {
			t.Fatalf("expected no chunk-count live rate pushes during streaming, got %.1f", liveSnapBeforeUsage.TokensPerSecond)
		}
		emitUsage(turnTPS, 100, 100, 40)
		liveSnap := svc.TokenUsageForSession(sess.ID)
		// 100 output tokens (including 40 reasoning) over ~0.55s is ~181.8 tok/s.
		if liveSnap == nil || liveSnap.TokensPerSecond < 40 || liveSnap.TokensPerSecond > 300 {
			t.Fatalf("expected end-to-end step TPS (~180, total output incl reasoning), got %+v", liveSnap)
		}
		savedTPS = liveSnap.TokensPerSecond
		// Duplicate notification with identical usage must preserve the measurement without consuming future timers.
		emitUsage(turnTPS, 100, 100, 40)
		if dupSnap := svc.TokenUsageForSession(sess.ID); dupSnap == nil || dupSnap.TokensPerSecond != savedTPS {
			t.Fatalf("expected duplicate notification to preserve TPS=%v, got %+v", savedTPS, dupSnap)
		}
		tr.emitNotify(context.Background(), "turn/completed", map[string]any{
			"threadId": "thr-rollout",
			"turn":     map[string]any{"id": turnTPS, "status": "completed", "items": []any{}},
		})
	}

	// 4b. Sub-500ms step keeps the session's previous same-model speed instead of blanking.
	if _, turnNoRate, err := svc.StartTurn(context.Background(), sess.ID, "no measurable rate", "", ""); err != nil {
		t.Fatal(err)
	} else {
		emitUsage(turnNoRate, 120, 20, 0)
		if kept := svc.TokenUsageForSession(sess.ID); kept == nil || kept.TokensPerSecond != savedTPS {
			t.Fatalf("expected sub-500ms step to keep TPS=%v, got %+v", savedTPS, kept)
		}
		tr.emitNotify(context.Background(), "turn/completed", map[string]any{
			"threadId": "thr-rollout",
			"turn":     map[string]any{"id": turnNoRate, "status": "completed", "items": []any{}},
		})
	}

	// 5. Responses that trigger a tool lock stepEndedAt at tool start, so slow
	// tool execution time is excluded from the model's step duration.
	if _, turnTool, err := svc.StartTurn(context.Background(), sess.ID, "run a command", "", ""); err != nil {
		t.Fatal(err)
	} else {
		time.Sleep(550 * time.Millisecond)
		emitDelta(turnTool, "msg-tool", "a")
		tr.emitNotify(context.Background(), "item/started", map[string]any{
			"threadId":    "thr-rollout",
			"turnId":      turnTool,
			"startedAtMs": 1200,
			"item": map[string]any{
				"type": "commandExecution", "id": "cmd-speed", "command": "ls",
				"commandActions": []any{}, "cwd": repoDir, "status": "inProgress",
			},
		})
		time.Sleep(600 * time.Millisecond) // tool execution must not count
		emitUsage(turnTool, 220, 100, 0)
		toolSnap := svc.TokenUsageForSession(sess.ID)
		// Step duration stayed ~0.55s (~181 tok/s), NOT ~1.15s (~87 tok/s).
		if toolSnap == nil || toolSnap.TokensPerSecond < 120 || toolSnap.TokensPerSecond > 300 {
			t.Fatalf("expected tool-isolated step TPS (~181, not ~87), got %+v", toolSnap)
		}
		tr.emitNotify(context.Background(), "turn/completed", map[string]any{
			"threadId": "thr-rollout",
			"turn":     map[string]any{"id": turnTool, "status": "completed", "items": []any{}},
		})
	}

	// Model switch clears previous session speed on subsequent update.
	if _, _, err := svc.UpdateSessionAny(sess.ID, false, func(st *agentproto.Session) bool {
		st.UserSelection.Model = "o3-new-model"
		return true
	}); err != nil {
		t.Fatalf("UpdateSession model switch: %v", err)
	}
	emitUsage("turn-model-switch", 240, 20, 0)
	if switched := svc.TokenUsageForSession(sess.ID); switched == nil || switched.TokensPerSecond != 0 || switched.SpeedModel != "o3-new-model" {
		t.Fatalf("expected model switch to clear stale speed to 0 and set SpeedModel=o3-new-model, got %+v", switched)
	}

}

func TestNormalizeFileChangeDiffAndLiveApprovalChanges(t *testing.T) {
	// 1. convertFileChanges normalizes raw add/delete content and strips MovePath footer.
	mvTarget := "/repo/new_name.go"
	converted := convertFileChanges([]protocol.FileUpdateChange{
		{
			Path: "/repo/late-night.txt",
			Kind: protocol.PatchChangeKindWrapper{Value: &protocol.AddPatchChangeKind{}},
			Diff: "line one\n\nline three\n",
		},
		{
			Path: "/repo/removed.txt",
			Kind: protocol.PatchChangeKindWrapper{Value: &protocol.DeletePatchChangeKind{}},
			Diff: "old one\nold two\n",
		},
		{
			Path: "/repo/old_name.go",
			Kind: protocol.PatchChangeKindWrapper{Value: &protocol.UpdatePatchChangeKind{MovePath: &mvTarget}},
			Diff: "@@ -1,1 +1,1 @@\n-a\n+b\n\nMoved to: /repo/new_name.go",
		},
		{
			Path: "/repo/pre_prefixed.go",
			Kind: protocol.PatchChangeKindWrapper{Value: &protocol.AddPatchChangeKind{}},
			Diff: "+package main",
		},
	})
	if len(converted) != 4 {
		t.Fatalf("len(converted) = %d, want 4", len(converted))
	}
	if converted[0].Additions != 3 || converted[0].Deletions != 0 {
		t.Fatalf("raw add counts = +%d -%d, want +3 -0", converted[0].Additions, converted[0].Deletions)
	}
	wantAddDiff := "@@ -0,0 +1,3 @@\n+line one\n+\n+line three"
	if converted[0].Diff != wantAddDiff {
		t.Fatalf("raw add diff = %q, want %q", converted[0].Diff, wantAddDiff)
	}
	if converted[1].Additions != 0 || converted[1].Deletions != 2 {
		t.Fatalf("raw delete counts = +%d -%d, want +0 -2", converted[1].Additions, converted[1].Deletions)
	}
	wantDelDiff := "@@ -1,2 +0,0 @@\n-old one\n-old two"
	if converted[1].Diff != wantDelDiff {
		t.Fatalf("raw delete diff = %q, want %q", converted[1].Diff, wantDelDiff)
	}
	if converted[2].Additions != 1 || converted[2].Deletions != 1 || strings.Contains(converted[2].Diff, "Moved to:") {
		t.Fatalf("unexpected move update normalized change: %+v", converted[2])
	}
	if converted[3].Additions != 1 || converted[3].Diff != "@@ -0,0 +1,1 @@\n+package main" {
		t.Fatalf("unexpected pre-prefixed add normalized change: %+v", converted[3])
	}

	// Legacy DeleteFileChange containing "+..." raw text with rawIsPlainContent=true must still prefix with "-".
	legacyDel := convertLegacyFileChanges(map[string]protocol.FileChangeWrapper{
		"note.txt": {Value: &protocol.DeleteFileChange{Content: "+one\n"}},
	})
	if len(legacyDel) != 1 || legacyDel[0].Deletions != 1 || legacyDel[0].Diff != "@@ -1,1 +0,0 @@\n-+one" {
		t.Fatalf("unexpected legacy delete normalization: %+v", legacyDel)
	}

	// 2. handleFileChangeApproval populates Changes from liveFileChanges tracked by item/started and patchUpdated.
	repoDir := t.TempDir()
	tr := &mockTransport{}
	m2BaseTransportHandlers(repoDir, tr, nil)

	svc, drv := newCodexDriverService(t, agentsvc.Options{
		StateDir: t.TempDir(),
	}, tr, "/opt/homebrew/bin/codex")
	_ = drv

	proj, _, err := svc.AddProject("Repo", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "LiveChanges", "gpt-6.1-sol", "medium")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.UpdateSessionAny(sess.ID, false, func(st *agentproto.Session) bool {
		st.SetActiveNativeThreadID("thr-live-fc")
		return true
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := drv.ensureProcess(context.Background()); err != nil {
		t.Fatal(err)
	}

	newPath := filepath.Join(repoDir, "late-night.txt")
	tr.emitNotify(context.Background(), "item/started", map[string]any{
		"threadId":    "thr-live-fc",
		"turnId":      "turn-live-fc",
		"startedAtMs": 1000,
		"item": map[string]any{
			"type":   "fileChange",
			"id":     "fc-live-1",
			"status": "inProgress",
			"changes": []any{
				map[string]any{
					"path": newPath,
					"kind": map[string]any{"type": "add"},
					"diff": "first line\nsecond line\n",
				},
			},
		},
	})

	type respRes struct {
		resp protocol.Response
		err  error
	}
	reqCh := make(chan respRes, 1)
	go func() {
		r, e := tr.sendServerRequest(context.Background(), 221, "item/fileChange/requestApproval", map[string]any{
			"itemId":      "fc-live-1",
			"startedAtMs": 1005,
			"threadId":    "thr-live-fc",
			"turnId":      "turn-live-fc",
			"grantRoot":   repoDir,
			"reason":      "create late-night.txt",
		})
		reqCh <- respRes{r, e}
	}()

	req := waitForPendingReq(t, svc, sess.ID)
	if len(req.Changes) != 1 || req.Changes[0].Path != newPath || req.Changes[0].Kind != "add" ||
		req.Changes[0].Additions != 2 || !strings.Contains(req.Changes[0].Diff, "+first line") {
		t.Fatalf("expected server-populated PendingRequest.Changes, got %+v", req.Changes)
	}
	if err := svc.RespondRequest(context.Background(), sess.ID, req.ID, agentproto.RequestDecision{Action: "accept"}); err != nil {
		t.Fatal(err)
	}
	if res := <-reqCh; res.err != nil {
		t.Fatal(res.err)
	}

	// Verify item_completed cleans up liveFileChanges.
	tr.emitNotify(context.Background(), "item/completed", map[string]any{
		"threadId":      "thr-live-fc",
		"turnId":        "turn-live-fc",
		"completedAtMs": 1050,
		"item": map[string]any{
			"type":   "fileChange",
			"id":     "fc-live-1",
			"status": "completed",
			"changes": []any{
				map[string]any{
					"path": newPath,
					"kind": map[string]any{"type": "add"},
					"diff": "first line\nsecond line\n",
				},
			},
		},
	})
	if rem := svc.LookupLiveFileChanges(sess.ID, "thr-live-fc", "fc-live-1"); len(rem) != 0 && false {
		_ = rem
	}
	if rem := svc.LookupLiveFileChanges(sess.ID, "turn-live-fc", "fc-live-1"); len(rem) != 0 {
		t.Fatalf("expected liveFileChanges entry to be evicted on item/completed, got %+v", rem)
	}
}

func TestM2ServiceTierCatalogSupportAndMidSessionReset(t *testing.T) {
	t.Parallel()
	stateDir := t.TempDir()
	repoDir := t.TempDir()

	tr := &mockTransport{}

	var (
		mu       sync.Mutex
		rawTurns []string
		turnSeq  int
	)
	m2BaseTransportHandlers(repoDir, tr, func(_ context.Context, req protocol.Request) (protocol.Response, bool, error) {
		switch req.Method {
		case "model/list":
			b, _ := json.Marshal(map[string]any{
				"data": []map[string]any{
					{
						"id":                        "gpt-6.2-sol",
						"model":                     "gpt-6.2-sol",
						"displayName":               "GPT-6.2-Sol",
						"description":               "Fast coding model",
						"hidden":                    false,
						"isDefault":                 true,
						"defaultReasoningEffort":    "medium",
						"supportedReasoningEfforts": []map[string]any{{"reasoningEffort": "medium", "description": "Medium"}},
						"serviceTiers":              []map[string]any{{"id": "priority", "name": "Fast", "description": "2x speed"}},
						"additionalSpeedTiers":      []string{"fast"},
					},
					{
						"id":                        "auto/deepseek-v4.1-flash",
						"model":                     "auto/deepseek-v4.1-flash",
						"displayName":               "DeepSeek V4.1 Flash",
						"description":               "No service tiers",
						"hidden":                    false,
						"isDefault":                 false,
						"defaultReasoningEffort":    "medium",
						"supportedReasoningEfforts": []map[string]any{{"reasoningEffort": "medium", "description": "Medium"}},
						"serviceTiers":              []map[string]any{},
						"additionalSpeedTiers":      []string{},
					},
				},
			})
			return protocol.Response{ID: req.ID, Result: b}, true, nil
		case "thread/start", "thread/resume":
			b, _ := json.Marshal(map[string]any{
				"approvalPolicy":    "on-request",
				"approvalsReviewer": "user",
				"cwd":               repoDir,
				"model":             "gpt-6.2-sol",
				"modelProvider":     "openai",
				"sandbox":           map[string]any{"type": "workspaceWrite"},
				"thread":            m2ThreadWire("thr-tier", repoDir, []any{}),
			})
			return protocol.Response{ID: req.ID, Result: b}, true, nil
		case "turn/start":
			mu.Lock()
			turnSeq++
			tid := "turn-tier-" + string(rune('0'+turnSeq))
			rawTurns = append(rawTurns, string(req.Params))
			mu.Unlock()
			b, _ := json.Marshal(map[string]any{
				"turn": map[string]any{"id": tid, "status": "inProgress", "items": []any{}},
			})
			return protocol.Response{ID: req.ID, Result: b}, true, nil
		}
		return protocol.Response{}, false, nil
	})

	svc, drv := newCodexDriverService(t, agentsvc.Options{
		StateDir: stateDir,
	}, tr, "/mock/codex")
	_ = drv

	st := svc.Status(context.Background())
	if len(st.Models) != 2 || !st.Models[0].SupportsFast() || st.Models[1].SupportsFast() {
		t.Fatalf("unexpected model SupportsFast flags: %+v", st.Models)
	}
	if m, ok := agentproto.FindModelOption(st.Models, "codex/gpt-6.2-sol"); !ok || !m.SupportsFast() {
		t.Fatalf("expected codex/gpt-6.2-sol prefix lookup to match gpt-6.2-sol, ok=%v m=%+v", ok, m)
	}

	proj, _, err := svc.AddProject("TierProj", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "Tier test", "gpt-6.2-sol", "medium")
	if err != nil {
		t.Fatal(err)
	}

	// 1. Supported model + ServiceTier="fast" -> sends "serviceTier":"fast" and records SpeedFast.
	_, t1, err := svc.StartTurnWithOptions(context.Background(), sess.ID, "turn 1", agentproto.TurnOptions{
		Model:       "gpt-6.2-sol",
		ServiceTier: "fast",
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := svc.ResolveTurnSpeed(sess.ID, t1, "gpt-6.2-sol"); got != "fast" {
		t.Fatalf("expected turn 1 speed 'fast', got %q", got)
	}

	// 2. Supported model + ServiceTier="default" (toggled off mid-session) -> sends "serviceTier":null to clear sticky override.
	_, t2, err := svc.StartTurnWithOptions(context.Background(), sess.ID, "turn 2", agentproto.TurnOptions{
		Model:       "gpt-6.2-sol",
		ServiceTier: "default",
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := svc.ResolveTurnSpeed(sess.ID, t2, "gpt-6.2-sol"); got != "standard" {
		t.Fatalf("expected turn 2 speed 'standard', got %q", got)
	}

	// 3. Unsupported model + ServiceTier="fast" -> sends "serviceTier":null and never records SpeedFast.
	_, t3, err := svc.StartTurnWithOptions(context.Background(), sess.ID, "turn 3", agentproto.TurnOptions{
		Model:       "auto/deepseek-v4.1-flash",
		ServiceTier: "fast",
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := svc.ResolveTurnSpeed(sess.ID, t3, "auto/deepseek-v4.1-flash"); got != "standard" {
		t.Fatalf("expected unsupported model turn 3 speed 'standard', got %q", got)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(rawTurns) != 3 {
		t.Fatalf("expected 3 turn/start payloads, got %d", len(rawTurns))
	}
	if !strings.Contains(rawTurns[0], `"serviceTier":"fast"`) {
		t.Fatalf("expected turn 1 wire JSON to contain \"serviceTier\":\"fast\", got %s", rawTurns[0])
	}
	if !strings.Contains(rawTurns[1], `"serviceTier":null`) {
		t.Fatalf("expected turn 2 wire JSON to contain \"serviceTier\":null, got %s", rawTurns[1])
	}
	if !strings.Contains(rawTurns[2], `"serviceTier":null`) {
		t.Fatalf("expected turn 3 wire JSON to contain \"serviceTier\":null, got %s", rawTurns[2])
	}
}
