package codex

import (
	"context"
	"encoding/json"
	"errors"

	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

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

func TestNormalizeFileChangeDiffAndLiveApprovalChanges(t *testing.T) {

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

	legacyDel := convertLegacyFileChanges(map[string]protocol.FileChangeWrapper{
		"note.txt": {Value: &protocol.DeleteFileChange{Content: "+one\n"}},
	})
	if len(legacyDel) != 1 || legacyDel[0].Deletions != 1 || legacyDel[0].Diff != "@@ -1,1 +0,0 @@\n-+one" {
		t.Fatalf("unexpected legacy delete normalization: %+v", legacyDel)
	}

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

	// Verify item/tool/requestUserInput always sets IsOther=true and returns custom text even when isOther=false.
	typedCh := make(chan respRes, 1)
	go func() {
		r, e := tr.sendServerRequest(context.Background(), 222, "item/tool/requestUserInput", map[string]any{
			"isBlocking": true,
			"itemId":     "ui-closed-1",
			"threadId":   "thr-live-fc",
			"turnId":     "turn-live-fc",
			"questions": []any{map[string]any{
				"id":       "q_closed",
				"header":   "Region",
				"question": "Pick deployment region",
				"isOther":  false,
				"options": []any{
					map[string]any{"label": "us-east", "description": "Virginia"},
					map[string]any{"label": "eu-west", "description": "Ireland"},
				},
			}},
		})
		typedCh <- respRes{r, e}
	}()
	typedReq := waitForPendingReq(t, svc, sess.ID)
	if len(typedReq.Questions) != 1 || !typedReq.Questions[0].IsOther {
		t.Fatalf("expected Codex userInput to force IsOther=true even when wire isOther=false, got %+v", typedReq.Questions)
	}
	if err := svc.RespondRequest(context.Background(), sess.ID, typedReq.ID, agentproto.RequestDecision{
		Action:  "accept",
		Answers: map[string][]string{"q_closed": {"ap-northeast-1 custom"}},
	}); err != nil {
		t.Fatal(err)
	}
	typedRes := <-typedCh
	if typedRes.err != nil {
		t.Fatal(typedRes.err)
	}
	var typedDec protocol.ToolRequestUserInputResponse
	if err := json.Unmarshal(typedRes.resp.Result, &typedDec); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(typedDec.Answers["q_closed"].Answers, []string{"ap-northeast-1 custom"}) {
		t.Fatalf("codex custom answer = %+v, want [ap-northeast-1 custom]", typedDec.Answers)
	}
}
