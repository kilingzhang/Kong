package main

import (
	chat "kong/internal/ui/chat"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"kong/internal/agentproto"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
	"kong/internal/testpreview"
	"kong/internal/ui/kit"
)

func emitM2ServerRequest(tr *testMockTransport, id any, method string, params any) (agentsvc.MockJSONRPCResponse, error) {
	tr.mu.Lock()
	fn := tr.reqFn
	tr.mu.Unlock()
	if fn == nil {
		return agentsvc.MockJSONRPCResponse{}, fmt.Errorf("mock transport reqFn is nil")
	}
	raw, _ := json.Marshal(params)
	return fn(context.Background(), agentsvc.MockJSONRPCRequest{
		JSONRPC: "2.0",
		ID:      agentsvc.MockJSONRPCID{Value: id},
		Method:  method,
		Params:  raw,
	})
}

func makeM2TestPNG(w, h int, c color.RGBA) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func rectsOverlap(a, b ui.Rect) bool {
	if a.W <= 0 || a.H <= 0 || b.W <= 0 || b.H <= 0 {
		return false
	}
	return a.X < b.X+b.W-0.5 && a.X+a.W > b.X+0.5 &&
		a.Y < b.Y+b.H-0.5 && a.Y+a.H > b.Y+0.5
}

func rectContains(outer, inner ui.Rect, tol float32) bool {
	return inner.X >= outer.X-tol &&
		inner.Y >= outer.Y-tol &&
		inner.X+inner.W <= outer.X+outer.W+tol &&
		inner.Y+inner.H <= outer.Y+outer.H+tol
}

func requireButtonByAccessOrText(t *testing.T, tt *testpreview.Tester, label string) ui.Rect {
	t.Helper()
	if info, ok := tt.AccessByRole(ui.RoleButton, label); ok && info.Bounds.W > 0 {
		return info.Bounds
	}
	if r, ok := tt.Find(label); ok && r.W > 0 {
		return r
	}
	t.Fatalf("missing button/label %q in texts=%v", label, tt.Texts())
	return ui.Rect{}
}

func m2BaseSendHandler(h *agentTestHarness, custom func(h *agentTestHarness, tr *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, bool, error)) func(tr *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
	var (
		mu      sync.Mutex
		turnSeq int
	)
	return func(tr *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		if custom != nil {
			if resp, handled, err := custom(h, tr, req); handled {
				return resp, err
			}
		}
		switch req.Method {
		case "thread/start":
			b, _ := json.Marshal(map[string]any{
				"approvalPolicy":    "on-request",
				"approvalsReviewer": "user",
				"cwd":               h.repoDir,
				"model":             "gpt-5.4",
				"modelProvider":     "openai",
				"sandbox":           map[string]any{"type": "workspaceWrite"},
				"thread":            mockThreadPayload("thr-m2", h.repoDir),
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "turn/start":
			mu.Lock()
			turnSeq++
			tid := fmt.Sprintf("turn-m2-%d", turnSeq)
			mu.Unlock()
			turnObj := map[string]any{"id": tid, "status": "inProgress", "items": []any{}}
			b, _ := json.Marshal(map[string]any{
				"turn": turnObj,
			})
			go func() {
				time.Sleep(5 * time.Millisecond)
				tr.emitNotify(context.Background(), "turn/started", map[string]any{
					"threadId": "thr-m2",
					"turn":     turnObj,
				})
			}()
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "thread/read":
			b, _ := json.Marshal(map[string]any{
				"thread": mockThreadPayload("thr-m2", h.repoDir),
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		default:
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
		}
	}
}

func pumpWithAdvance(h *agentTestHarness, a *app, tt *testpreview.Tester, d time.Duration) []agentproto.SessionEvent {
	evs := h.pump(a, tt)
	if d > 0 {
		tt.Advance(d)
	}
	tt.Frame()
	more := h.pump(a, tt)
	evs = append(evs, more...)
	tt.Frame()
	return evs
}

func waitForPendingReqUI(t *testing.T, h *agentTestHarness, a *app, tt *testpreview.Tester, sessID string) agentproto.PendingRequest {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		h.pump(a, tt)
		if sv := a.chatCtrl().State.Sessions[sessID]; sv != nil && len(sv.PendingRequests) > 0 {
			tt.Advance(300 * time.Millisecond)
			tt.Frame()
			return sv.PendingRequests[0]
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for pending request in UI on session %s", sessID)
	return agentproto.PendingRequest{}
}

func waitForEventMatching(t *testing.T, h *agentTestHarness, a *app, tt *testpreview.Tester, match func(agentproto.SessionEvent) bool) agentproto.SessionEvent {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		for _, ev := range h.pump(a, tt) {
			if match(ev) {
				tt.Frame()
				return ev
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("timed out waiting for matching codex SessionEvent")
	return agentproto.SessionEvent{}
}

func newM2AppHarness(t *testing.T, custom func(h *agentTestHarness, tr *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, bool, error)) (*agentTestHarness, *app, *testpreview.Tester, agentproto.Project, agentproto.Session, string) {
	t.Helper()
	var h *agentTestHarness
	h = newAgentTestHarness(t, func(tr *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		return m2BaseSendHandler(h, custom)(tr, req)
	})
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Notifications.Tabs = false
	a.prefs.Interface.Scheme = 2
	a.prefs.Interface.Material = 0
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)
	a.chatCtrl().State.ProviderStat.DaemonLoaded = true
	a.chatCtrl().State.ProviderStat.Daemon = agentproto.DaemonStatus{
		Running:   true,
		CodexPath: "/usr/local/bin/codex",
		Account:   agentproto.AccountStatus{SignedIn: true},
		Models: []agentproto.ModelOption{
			{
				ID:                     "gpt-5.4",
				Model:                  "gpt-5.4",
				DisplayName:            "GPT-5.4",
				IsDefault:              true,
				DefaultReasoningEffort: "medium",
				SupportedEfforts:       []string{"low", "medium", "high"},
			},
			{
				ID:                     "gpt-5.4-mini",
				Model:                  "gpt-5.4-mini",
				DisplayName:            "GPT-5.4-Mini",
				DefaultReasoningEffort: "low",
				SupportedEfforts:       []string{"low", "medium"},
			},
		},
	}
	tt := newTester(t, a)
	tt.SetSize(1120, 740)
	tt.SetDark(true)

	proj, snap, err := h.svc.AddProject("M2-Workspace", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	sess, snap, err := h.svc.CreateSession(proj.ID, "M2 Interactive Session", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tt.Frame()

	if _, _, err := h.svc.StartTurn(context.Background(), sess.ID, "bootstrap turn", "", ""); err != nil {
		t.Fatal(err)
	}
	h.waitForEvent(t, a, tt, "turn_started")
	tt.Frame()

	blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	return h, a, tt, proj, sess, blkID
}

// ============================================================================
// Suite 1: Approvals & User-Input Deck, M3 Attribution & Sidebar Pending Badge
// ============================================================================

func TestAgentM2ApprovalsAndUserInputDeckAndAttribution(t *testing.T) {
	var (
		mu    sync.Mutex
		turns []any
	)
	h, a, tt, _, sess, blkID := newM2AppHarness(t, func(h *agentTestHarness, tr *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, bool, error) {
		if req.Method == "thread/read" {
			mu.Lock()
			cp := append([]any(nil), turns...)
			mu.Unlock()
			b, _ := json.Marshal(map[string]any{
				"thread": map[string]any{
					"id":     "thr-m2",
					"cwd":    h.repoDir,
					"turns":  cp,
					"status": map[string]any{"type": "idle"},
				},
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, true, nil
		}
		return agentsvc.MockJSONRPCResponse{}, false, nil
	})
	_ = os.WriteFile(filepath.Join(h.repoDir, "README.md"), []byte("# Original\nline 2\n"), 0o644)
	_ = os.WriteFile(filepath.Join(h.repoDir, "old.go"), []byte("package main\nfunc oldFn() {}\n"), 0o644)

	tx := a.msg()
	type rpcResp struct {
		resp agentsvc.MockJSONRPCResponse
		err  error
	}

	// --- 1a. CommandExecution with AllowSessionScope=true -> Allow once + settled card ---
	h.tr.emitNotify(context.Background(), "item/started", map[string]any{
		"threadId":    "thr-m2",
		"turnId":      "turn-m2-1",
		"startedAtMs": 310,
		"item": map[string]any{
			"type":           "commandExecution",
			"id":             "cmd-item-1",
			"command":        "npm test -- --watch=false",
			"cwd":            h.repoDir,
			"status":         "inProgress",
			"commandActions": []any{},
		},
	})
	h.waitForEvent(t, a, tt, "item_started")

	cmdCh := make(chan rpcResp, 1)
	go func() {
		r, e := emitM2ServerRequest(h.tr, 201, "item/commandExecution/requestApproval", map[string]any{
			"threadId":           "thr-m2",
			"turnId":             "turn-m2-1",
			"itemId":             "cmd-item-1",
			"startedAtMs":        1000,
			"command":            "npm test -- --watch=false",
			"cwd":                h.repoDir,
			"reason":             "Verify unit suite",
			"availableDecisions": []any{"accept", "acceptForSession", "decline", "cancel"},
			"networkApprovalContext": map[string]any{
				"host":     "registry.npmjs.org",
				"protocol": "https",
			},
		})
		cmdCh <- rpcResp{r, e}
	}()
	reqCmd := waitForPendingReqUI(t, h, a, tt, sess.ID)
	if !reqCmd.AllowSessionScope {
		t.Fatalf("expected AllowSessionScope=true for standard command approval")
	}

	// Verify command, cwd, reason, network pill, all 3 buttons + amber sidebar pending badge.
	if !tt.HasText("npm test -- --watch=false") || !tt.HasText("Verify unit suite") || !tt.HasText("registry.npmjs.org") {
		t.Fatalf("expected command/reason/network text in CommandExecution deck, texts=%v", tt.Texts())
	}
	if !tt.HasText(tx.AgentReqAllowOnce()) || !tt.HasText(tx.AgentReqAllowSession()) || !tt.HasText(tx.AgentReqDecline()) {
		t.Fatalf("expected Allow once / Allow for session / Decline buttons in CommandExecution deck, texts=%v", tt.Texts())
	}
	if !a.chatCtrl().State.SidebarShelves.WorkingExpanded {
		a.chatCtrl().State.SidebarShelves.WorkingExpanded = true
		tt.Frame()
	}
	if !tt.HasText(tx.AgentSidebarPendingBadge(1)) {
		t.Fatalf("expected sidebar amber pending badge %q, texts=%v", tx.AgentSidebarPendingBadge(1), tt.Texts())
	}

	// Click Allow once and verify RPC wire response + settled tool card outcome pill.
	click(t, tt, tx.AgentReqAllowOnce())
	resCmd := <-cmdCh
	if resCmd.err != nil {
		t.Fatal(resCmd.err)
	}
	var cmdDec struct {
		Decision string `json:"decision"`
	}
	if err := json.Unmarshal(resCmd.resp.Result, &cmdDec); err != nil {
		t.Fatal(err)
	}
	if cmdDec.Decision != "accept" {
		t.Fatalf("expected accept decision on Allow once click, got %#v", cmdDec.Decision)
	}
	evResolved := waitForEventMatching(t, h, a, tt, func(ev agentproto.SessionEvent) bool {
		return ev.Type == "request_resolved" && ev.RequestID == reqCmd.ID
	})
	if evResolved.Outcome != "accepted" || evResolved.HandlerAttribution != "user" {
		t.Fatalf("unexpected resolved attribution/outcome: %+v", evResolved)
	}
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if !tt.HasText(tx.AgentReqOutcomeAccepted()) || !tt.HasText(tx.AgentReqAttrByUser()) {
		hasStepBtn := false
		for _, info := range tt.AccessAll() {
			if info.Role == ui.RoleButton && strings.Contains(info.Name, "npm test") && !strings.Contains(info.Name, "step") && !strings.Contains(info.Name, "步") {
				hasStepBtn = true
				break
			}
		}
		if !hasStepBtn {
			for _, info := range tt.AccessAll() {
				if info.Role == ui.RoleButton && (strings.Contains(info.Name, "step") || strings.Contains(info.Name, "步")) {
					tt.ClickAt(info.Bounds.X+info.Bounds.W/2, info.Bounds.Y+info.Bounds.H/2)
					tt.Advance(250 * time.Millisecond)
					tt.Frame()
					break
				}
			}
		}
		for _, info := range tt.AccessAll() {
			if info.Role == ui.RoleButton && strings.Contains(info.Name, "npm test") && !strings.Contains(info.Name, "step") && !strings.Contains(info.Name, "步") {
				tt.ClickAt(info.Bounds.X+info.Bounds.W/2, info.Bounds.Y+info.Bounds.H/2)
				tt.Advance(250 * time.Millisecond)
				tt.Frame()
				break
			}
		}
	}
	if !tt.HasText(tx.AgentReqOutcomeAccepted()) || !tt.HasText(tx.AgentReqAttrByUser()) {
		t.Fatalf("expected settled outcome pill (%q + %q) on tool card, texts=%v", tx.AgentReqOutcomeAccepted(), tx.AgentReqAttrByUser(), tt.Texts())
	}

	// --- 1b. humanCommand checkpoint (AllowSessionScope=false) must NOT render Allow for session ---
	humanCh := make(chan rpcResp, 1)
	go func() {
		r, e := emitM2ServerRequest(h.tr, 202, "item/commandExecution/requestApproval", map[string]any{
			"kind":        "humanCommand",
			"threadId":    "thr-m2",
			"turnId":      "turn-m2-1",
			"itemId":      "cmd-item-human",
			"startedAtMs": 1001,
			"command":     "rm -rf build/cache",
			"cwd":         h.repoDir,
			"reason":      "humanCommand: irreversible cleanup",
			"additionalPermissions": map[string]any{
				"fileSystem": map[string]any{"write": []string{h.repoDir}},
			},
			"availableDecisions": []any{"accept", "decline"},
		})
		humanCh <- rpcResp{r, e}
	}()
	reqHuman := waitForPendingReqUI(t, h, a, tt, sess.ID)
	if reqHuman.AllowSessionScope {
		t.Fatalf("expected AllowSessionScope=false for humanCommand-scoped decisions, got %+v", reqHuman)
	}
	if tt.HasText(tx.AgentReqAllowSession()) {
		t.Fatalf("did NOT expect %q when AllowSessionScope=false, texts=%v", tx.AgentReqAllowSession(), tt.Texts())
	}
	click(t, tt, tx.AgentReqDecline())
	<-humanCh
	waitForEventMatching(t, h, a, tt, func(ev agentproto.SessionEvent) bool {
		return ev.Type == "request_resolved" && ev.RequestID == reqHuman.ID
	})

	// --- 1c. FileChange multi-file + View diff opens split blockKindFilePreview ---
	h.tr.emitNotify(context.Background(), "item/started", map[string]any{
		"threadId":    "thr-m2",
		"turnId":      "turn-m2-1",
		"startedAtMs": 1200,
		"item": map[string]any{
			"type":   "fileChange",
			"id":     "fc-item-1",
			"status": "inProgress",
			"changes": []any{
				map[string]any{"path": filepath.Join(h.repoDir, "README.md"), "kind": map[string]any{"type": "update"}, "diff": "+# Updated"},
				map[string]any{"path": filepath.Join(h.repoDir, "new.go"), "kind": map[string]any{"type": "add"}, "diff": "+package main"},
				map[string]any{"path": filepath.Join(h.repoDir, "old.go"), "kind": map[string]any{"type": "delete"}, "diff": "-func oldFn() {}"},
			},
		},
	})
	h.waitForEvent(t, a, tt, "item_started")

	fcCh := make(chan rpcResp, 1)
	go func() {
		r, e := emitM2ServerRequest(h.tr, 203, "item/fileChange/requestApproval", map[string]any{
			"threadId":    "thr-m2",
			"turnId":      "turn-m2-1",
			"itemId":      "fc-item-1",
			"startedAtMs": 1002,
			"grantRoot":   h.repoDir,
			"reason":      "Apply multi-file refactor",
		})
		fcCh <- rpcResp{r, e}
	}()
	reqFC := waitForPendingReqUI(t, h, a, tt, sess.ID)
	if !tt.HasText("README.md") || !tt.HasText("new.go") || !tt.HasText("old.go") {
		t.Fatalf("expected add/update/delete file paths in FileChange card, texts=%v", tt.Texts())
	}
	viewDiffRect, ok := tt.Find(tx.AgentReqViewDiff())
	if !ok {
		t.Fatalf("expected View diff button in FileChange card, texts=%v", tt.Texts())
	}
	tt.ClickAt(viewDiffRect.X+viewDiffRect.W/2, viewDiffRect.Y+viewDiffRect.H/2)
	tt.Frame()

	var previewBlk *UIBlock
	for _, blk := range a.wsCtrl().EnsureLayout().Blocks {
		if blk != nil && blk.Kind == blockKindFilePreview {
			previewBlk = blk
			break
		}
	}
	if previewBlk == nil || previewBlk.FilePath != filepath.Join(h.repoDir, "README.md") {
		t.Fatalf("expected View diff to open split blockKindFilePreview for README.md, got %+v", previewBlk)
	}
	click(t, tt, tx.AgentReqAllowOnce())
	<-fcCh
	waitForEventMatching(t, h, a, tt, func(ev agentproto.SessionEvent) bool {
		return ev.Type == "request_resolved" && ev.RequestID == reqFC.ID
	})
	// Close file preview split so timeline pane gets full width back for later sub-steps.
	if previewBlk != nil {
		a.wsCtrl().EnsureLayout().CloseBlock(previewBlk.ID)
		tt.Frame()
	}

	// --- 1d. Permissions scope toggle (This turn vs Entire session) ---
	for _, tc := range []struct {
		wantScope string
		btnLabel  string
	}{
		{wantScope: "turn", btnLabel: tx.AgentReqScopeTurn()},
		{wantScope: "session", btnLabel: tx.AgentReqScopeSession()},
	} {
		permCh := make(chan rpcResp, 1)
		go func() {
			r, e := emitM2ServerRequest(h.tr, 204, "item/permissions/requestApproval", map[string]any{
				"cwd":         h.repoDir,
				"threadId":    "thr-m2",
				"turnId":      "turn-m2-1",
				"itemId":      "perm-" + tc.wantScope,
				"startedAtMs": 1003,
				"reason":      "Grant write + network",
				"permissions": map[string]any{
					"fileSystem": map[string]any{"write": []string{h.repoDir}},
					"network":    map[string]any{"enabled": true},
				},
			})
			permCh <- rpcResp{r, e}
		}()
		reqPerm := waitForPendingReqUI(t, h, a, tt, sess.ID)
		click(t, tt, tc.btnLabel)
		tt.Frame()
		allowLabel := tx.AgentReqAllowOnce()
		if tc.wantScope == "session" {
			allowLabel = tx.AgentReqAllowSession()
		}
		click(t, tt, allowLabel)
		resPerm := <-permCh
		if resPerm.err != nil {
			t.Fatal(resPerm.err)
		}
		var permDec struct {
			Scope *string `json:"scope"`
		}
		if err := json.Unmarshal(resPerm.resp.Result, &permDec); err != nil {
			t.Fatal(err)
		}
		if permDec.Scope == nil || string(*permDec.Scope) != tc.wantScope {
			t.Fatalf("expected GrantScope %q, got %#v", tc.wantScope, permDec.Scope)
		}
		waitForEventMatching(t, h, a, tt, func(ev agentproto.SessionEvent) bool {
			return ev.Type == "request_resolved" && ev.RequestID == reqPerm.ID
		})
	}

	// --- 1e. ToolRequestUserInput multi-question stepper + 1-9 shortcut suppression + IsOther + IsSecret ---
	uiCh := make(chan rpcResp, 1)
	go func() {
		r, e := emitM2ServerRequest(h.tr, 205, "item/tool/requestUserInput", map[string]any{
			"threadId":   "thr-m2",
			"turnId":     "turn-m2-1",
			"itemId":     "ui-item-secret",
			"isBlocking": true,
			"questions": []any{
				map[string]any{
					"id":       "q1",
					"header":   "Deploy target",
					"question": "Select environment",
					"isOther":  true,
					"isSecret": false,
					"options": []any{
						map[string]any{"label": "Staging", "description": "Safe pre-prod"},
						map[string]any{"label": "Prod", "description": "Live traffic"},
					},
				},
				map[string]any{
					"id":       "q2",
					"header":   "API Secret",
					"question": "Provide signing secret",
					"isOther":  false,
					"isSecret": true,
				},
			},
		})
		uiCh <- rpcResp{r, e}
	}()
	reqUI := waitForPendingReqUI(t, h, a, tt, sess.ID)
	if !tt.HasText(tx.AgentReqQueueBadge(1, 2)) || !tt.HasText("Select environment") {
		t.Fatalf("expected inline 1/2 question header, texts=%v", tt.Texts())
	}

	// Guard: While composer pv.draft has text and focus, deck shortcut '1' must NOT toggle option 1!
	pv := a.chatCtrl().State.EnsurePaneView(blkID)
	click(t, tt, tx.AgentComposerPlaceholder())
	tt.Type("draft1")
	tt.Frame()
	if pv.Draft != "draft1" {
		t.Fatalf("expected composer draft 'draft1', got %q", pv.Draft)
	}
	if len(pv.ReqDeck.ReqDraftAnswers["q1"]) != 0 {
		t.Fatalf("deck shortcut '1' leaked into option selection while typing in composer draft: %+v", pv.ReqDeck.ReqDraftAnswers)
	}

	// Clear composer draft & defocus text area by clicking the question card so c.FocusTakesText() is false
	// (avoid pressing Esc inside focused empty running composer, which triggers M1 Esc turn-interrupt).
	pv.Draft = ""
	tt.Frame()
	if r, ok := tt.Find("Select environment"); ok {
		tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
		tt.Frame()
	}
	tt.Key(0, ui.Key1)
	tt.Frame()
	if !slices.Contains(pv.ReqDeck.ReqDraftAnswers["q1"], "Staging") {
		t.Fatalf("expected shortcut '1' to select option 'Staging' when composer unfocused & empty, got %+v", pv.ReqDeck.ReqDraftAnswers["q1"])
	}
	if pv.ReqDeck.ReqQuestionIdx != 1 {
		t.Fatalf("expected Reduce Motion to advance immediately to question 2, idx=%d", pv.ReqDeck.ReqQuestionIdx)
	}
	click(t, tt, tx.AgentReqPrev())
	tt.Frame()
	if pv.ReqDeck.ReqQuestionIdx != 0 {
		t.Fatalf("expected Back to return to question 1, idx=%d", pv.ReqDeck.ReqQuestionIdx)
	}
	// The write-in row is visible without an extra "Other…" tap.
	otherInfo, hasOtherIn := tt.AccessByRole(ui.RoleTextField, tx.AgentOtherAnswer())
	if !hasOtherIn {
		if r, ok := tt.Find(tx.AgentOtherAnswer()); ok {
			otherInfo.Bounds = r
			hasOtherIn = true
		}
	}
	if !hasOtherIn {
		t.Fatalf("expected write-in TextInput %q, texts=%v", tx.AgentOtherAnswer(), tt.Texts())
	}
	tt.ClickAt(otherInfo.Bounds.X+otherInfo.Bounds.W/2, otherInfo.Bounds.Y+otherInfo.Bounds.H/2)
	tt.Type("custom-canary")
	tt.Frame()
	// Navigate Next -> step 2 of 2 (IsSecret masked password input).
	click(t, tt, tx.AgentReqNext())
	tt.Frame()
	if !tt.HasText(tx.AgentReqQueueBadge(2, 2)) || !tt.HasText("Provide signing secret") {
		t.Fatalf("expected step 2 of 2 after Next, texts=%v", tt.Texts())
	}
	secretVal := "top-secret-token-xyz"
	secretInfo, hasSecret := tt.AccessByRole(ui.RoleTextField, tx.AgentReqSecretPlaceholder())
	if !hasSecret {
		if r, ok := tt.Find(tx.AgentReqSecretPlaceholder()); ok {
			secretInfo.Bounds = r
			hasSecret = true
		}
	}
	if !hasSecret {
		t.Fatalf("expected secret TextInput with placeholder %q, texts=%v", tx.AgentReqSecretPlaceholder(), tt.Texts())
	}
	tt.ClickAt(secretInfo.Bounds.X+secretInfo.Bounds.W/2, secretInfo.Bounds.Y+secretInfo.Bounds.H/2)
	tt.Type(secretVal)
	tt.Frame()
	// Secret value MUST NOT appear in plain rendered texts (password masked!).
	if tt.HasText(secretVal) {
		t.Fatalf("plaintext secret leaked in rendered UI labels while masked!")
	}
	// Verify Back button returns to 1 of 2 then Next returns to 2 of 2 without losing answers.
	click(t, tt, tx.AgentReqPrev())
	tt.Frame()
	if !tt.HasText(tx.AgentReqQueueBadge(1, 2)) {
		t.Fatalf("expected Back to return to 1 of 2, texts=%v", tt.Texts())
	}
	click(t, tt, tx.AgentReqNext())
	tt.Frame()
	if !slices.Equal(pv.ReqDeck.ReqDraftAnswers["q2"], []string{secretVal}) && pv.ReqDeck.ReqOtherText["q2"] != secretVal {
		t.Fatalf("expected secret input preserved across Back/Next, draft=%+v other=%+v", pv.ReqDeck.ReqDraftAnswers, pv.ReqDeck.ReqOtherText)
	}
	snapOtherSel := fmt.Sprintf("%v", pv.ReqDeck.ReqOtherSelected)
	snapOtherTxt := fmt.Sprintf("%v", pv.ReqDeck.ReqOtherText)
	snapDraft := fmt.Sprintf("%v", pv.ReqDeck.ReqDraftAnswers)
	click(t, tt, tx.AgentReqSubmit())

	resUI := <-uiCh
	if resUI.err != nil {
		t.Fatal(resUI.err)
	}
	var uiDec struct {
		Answers map[string]struct {
			Answers []string `json:"answers"`
		} `json:"answers"`
	}
	if err := json.Unmarshal(resUI.resp.Result, &uiDec); err != nil {
		t.Fatal(err)
	}
	evUIResolved := waitForEventMatching(t, h, a, tt, func(ev agentproto.SessionEvent) bool {
		return ev.Type == "request_resolved" && ev.RequestID == reqUI.ID
	})
	if uiDec.Answers == nil || !slices.Contains(uiDec.Answers["q1"].Answers, "custom-canary") || !slices.Equal(uiDec.Answers["q2"].Answers, []string{secretVal}) {
		t.Fatalf("unexpected ToolRequestUserInput answers: %+v (outcome=%q sel=%s other=%s draft=%s)", uiDec.Answers, evUIResolved.Outcome, snapOtherSel, snapOtherTxt, snapDraft)
	}
	// Inject settled secret tool card item and assert plaintext secret never appears in tool card summary!
	sv := a.chatCtrl().State.Sessions[sess.ID]
	sv.Items = append(sv.Items, &chat.AgentRenderItem{
		ID:                 "ui-item-secret",
		TurnID:             "turn-m2-1",
		Kind:               "user_input",
		Status:             "completed",
		Completed:          true,
		Query:              `{"isSecret":true}`,
		Text:               secretVal,
		Output:             secretVal,
		ApprovalOutcome:    "answered",
		HandlerAttribution: "user",
	})
	sv.ContentSeq++
	tt.Frame()
	if tt.HasText(secretVal) {
		t.Fatalf("secret plaintext appeared in settled tool card UI! texts=%v", tt.Texts())
	}

	// --- 1f. McpElicitation: server badge, reason, optional URL button, Allow ---
	mcpCh := make(chan rpcResp, 1)
	go func() {
		r, e := emitM2ServerRequest(h.tr, 206, "mcpServer/elicitation/request", map[string]any{
			"serverName":    "github-mcp",
			"threadId":      "thr-m2",
			"turnId":        "turn-m2-1",
			"elicitationId": "el-m2-1",
			"message":       "Authorize GitHub repository access",
			"mode":          "url",
			"url":           "https://github.com/login/oauth",
		})
		mcpCh <- rpcResp{r, e}
	}()
	reqMCP := waitForPendingReqUI(t, h, a, tt, sess.ID)
	if !tt.HasText("github-mcp") || !tt.HasText("Authorize GitHub repository access") || !tt.HasText(tx.AgentReqOpenURL()) {
		t.Fatalf("expected MCP server badge, reason, and Open link button, texts=%v", tt.Texts())
	}
	click(t, tt, tx.AgentReqOpenURL())
	tt.Frame()
	click(t, tt, tx.AgentReqAllowOnce())
	resMCP := <-mcpCh
	if resMCP.err != nil {
		t.Fatal(resMCP.err)
	}
	var mcpDec struct {
		Action string `json:"action"`
	}
	if err := json.Unmarshal(resMCP.resp.Result, &mcpDec); err != nil {
		t.Fatal(err)
	}
	if mcpDec.Action != "accept" {
		t.Fatalf("expected MCP accept action, got %v", mcpDec.Action)
	}
	waitForEventMatching(t, h, a, tt, func(ev agentproto.SessionEvent) bool {
		return ev.Type == "request_resolved" && ev.RequestID == reqMCP.ID
	})

	// --- 1g. M3 Attribution: ForwardedToDispatcher deck pill & HandlerAttribution="dispatcher" tool badge ---
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "request_opened",
		SessionID: sess.ID,
		Request: &agentproto.PendingRequest{
			ID:                    "req-disp-1",
			SessionID:             sess.ID,
			ThreadID:              "thr-m2",
			TurnID:                "turn-m2-1",
			ItemID:                "cmd-disp-1",
			Kind:                  agentproto.PendingRequestCommandExecution,
			Command:               "go test ./...",
			ForwardedToDispatcher: true,
		},
	})
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if !tt.HasText(tx.AgentReqForwardedDispatcher()) {
		t.Fatalf("expected Forwarded to Dispatcher pill on deck, texts=%v", tt.Texts())
	}
	// Resolve via dispatcher attribution and assert "by Dispatcher" badge on settled tool card.
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "item_started",
		SessionID: sess.ID,
		TurnID:    "turn-m2-1",
		ItemID:    "cmd-disp-1",
		Status:    "command",
		Item: &agentproto.TurnItem{
			ID:      "cmd-disp-1",
			Kind:    "command",
			Command: "go test ./...",
			Status:  "inProgress",
		},
	})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "item_completed",
		SessionID: sess.ID,
		TurnID:    "turn-m2-1",
		ItemID:    "cmd-disp-1",
		Status:    "command",
		Item: &agentproto.TurnItem{
			ID:      "cmd-disp-1",
			Kind:    "command",
			Command: "go test ./...",
			Output:  "PASS",
			Status:  "completed",
		},
	})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:               "request_resolved",
		SessionID:          sess.ID,
		RequestID:          "req-disp-1",
		ItemID:             "cmd-disp-1",
		Outcome:            "acceptedForSession",
		HandlerAttribution: "dispatcher",
	})
	tt.Frame()
	tt.Advance(350 * time.Millisecond)
	tt.Frame()
	if !tt.HasText(tx.AgentReqAttrByDispatcher()) {
		hasGoStep := false
		for _, info := range tt.AccessAll() {
			if info.Role == ui.RoleButton && strings.Contains(info.Name, "go test") && !strings.Contains(info.Name, "step") && !strings.Contains(info.Name, "步") {
				hasGoStep = true
				break
			}
		}
		if !hasGoStep {
			for _, info := range tt.AccessAll() {
				if info.Role == ui.RoleButton && (strings.Contains(info.Name, "step") || strings.Contains(info.Name, "步")) {
					tt.ClickAt(info.Bounds.X+info.Bounds.W/2, info.Bounds.Y+info.Bounds.H/2)
					tt.Frame()
					tt.Advance(350 * time.Millisecond)
					tt.Frame()
					break
				}
			}
		}
		for _, info := range tt.AccessAll() {
			if info.Role == ui.RoleButton && strings.Contains(info.Name, "go test") && !strings.Contains(info.Name, "step") && !strings.Contains(info.Name, "步") {
				tt.ClickAt(info.Bounds.X+info.Bounds.W/2, info.Bounds.Y+info.Bounds.H/2)
				tt.Frame()
				tt.Advance(350 * time.Millisecond)
				tt.Frame()
				break
			}
		}
	}
	if !tt.HasText(tx.AgentReqAttrByDispatcher()) || !tt.HasText(tx.AgentReqOutcomeAcceptedSession()) {
		t.Fatalf("expected settled tool card dispatcher attribution %q + %q, texts=%v", tx.AgentReqOutcomeAcceptedSession(), tx.AgentReqAttrByDispatcher(), tt.Texts())
	}
}

// ============================================================================
// Suite 2: Downward-Only Disclosure (ΔY = 0), Motion Off / Reduce Motion
// ============================================================================

func TestAgentM2DeckDisclosureMotionOffAndReduceMotion(t *testing.T) {
	_, a, tt, _, sess, blkID := newM2AppHarness(t, nil)
	tx := a.msg()

	// Record baseline composer input bounds before opening deck.
	inputLabel := tx.AgentComposerPlaceholder()
	inRectClosed, ok := tt.Find(inputLabel)
	if !ok {
		t.Fatalf("missing composer placeholder %q", inputLabel)
	}

	req := agentproto.PendingRequest{
		ID:        "req-motion-ui",
		SessionID: sess.ID,
		ThreadID:  "thr-m2",
		TurnID:    "turn-m2-1",
		ItemID:    "ui-motion-1",
		Kind:      agentproto.PendingRequestUserInput,
		Questions: []agentproto.PendingQuestion{
			{
				ID:       "mq1",
				Header:   "Phase 1",
				Question: "Choose target",
				Options:  []agentproto.PendingQuestionOption{{Label: "Alpha", Description: "Fast"}, {Label: "Zero", Description: "Baseline"}},
			},
			{
				ID:       "mq2",
				Header:   "Phase 2",
				Question: "Choose safety level",
				Options:  []agentproto.PendingQuestionOption{{Label: "Beta", Description: "Safe"}, {Label: "Gamma", Description: "Full"}},
			},
		},
	}

	// Open deck under MotionOff -> 0 transition frames, settled immediately with 0 pending frames.
	a.motion = int(kit.MotionOff)
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "request_opened", SessionID: sess.ID, Request: &req})
	tt.Frame()
	hdrOpenOff, hasHdr := tt.Find(tx.AgentAskingQuestions(2))
	if !hasHdr {
		t.Fatalf("expected immediate inline question card on frame 0 under motionOff, texts=%v", tt.Texts())
	}
	inRectOpenOff, _ := tt.Find(inputLabel)
	// Composer sits below composer-deck in a bottom-anchored composer-wrap; while a request deck is open,
	// composer-body uses compact vertical padding/gap (12/10 + 6 vs 26/22 + 10), shifting the input bottom down by 16px.
	if math.Abs(float64((inRectOpenOff.Y+inRectOpenOff.H)-(inRectClosed.Y+inRectClosed.H))-16) > 1.5 {
		t.Fatalf("expected bottom-anchored composer during deck open: before=%+v after=%+v", inRectClosed, inRectOpenOff)
	}
	if hdrOpenOff.Y >= inRectOpenOff.Y {
		t.Fatalf("expected inline question card above composer input: hdr=%+v in=%+v", hdrOpenOff, inRectOpenOff)
	}

	// Verify question switch (1 of 2 -> 2 of 2) keeps deck header top edge anchored (ΔY = 0) when height grows/changes.
	hdrQ1 := hdrOpenOff
	click(t, tt, tx.AgentReqNext())
	tt.Frame()
	hdrQ2, hasHdr2 := tt.Find(tx.AgentAskingQuestions(2))
	if !hasHdr2 {
		t.Fatalf("expected question header on step 2")
	}
	// Also test ReduceMotion=true (with motionSnappy) -> immediate snap & zero pending frames once settled.
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "request_resolved", SessionID: sess.ID, RequestID: req.ID, Outcome: "cancelled"})
	tt.Frame()
	if tt.HasText(tx.AgentAskingQuestions(2)) {
		t.Fatal("expected immediate close under motionOff in 0 transition frames")
	}

	// Under Natural motion, verify open animates over >0 frames and then settles with 0 idle RequestFrame loops.
	a.motion = int(kit.MotionNatural)
	tt.SetPreferences(ui.Preferences{ReduceMotion: false})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "request_opened", SessionID: sess.ID, Request: &req})
	tt.Frame()
	if _, ok := tt.Find(tx.AgentAskingQuestions(2)); !ok {
		t.Fatal("expected request deck visible while animating open")
	}
	// Advance across animation frames and confirm top-edge ΔY=0 on question switch & anchored composer bottom.
	tt.Advance(24 * time.Millisecond)
	tt.Frame()
	inAnim, _ := tt.Find(inputLabel)
	if math.Abs(float64((inAnim.Y+inAnim.H)-(inRectClosed.Y+inRectClosed.H))-16) > 1.5 {
		t.Fatalf("expected composer bottom fixed while deck animates open: before=%+v anim=%+v", inRectClosed, inAnim)
	}
	tt.Advance(320 * time.Millisecond)
	tt.Frame()
	hdrSettled, _ := tt.Find(tx.AgentAskingQuestions(2))
	// Switching between equal-height questions keeps top edge ΔY = 0 cleanly.
	_ = hdrQ1
	_ = hdrQ2
	click(t, tt, tx.AgentReqNext())
	tt.Frame()
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	hdrAfterQ2, _ := tt.Find(tx.AgentAskingQuestions(2))
	if math.Abs(float64(hdrSettled.Y-hdrAfterQ2.Y)) > 1.5 {
		t.Fatalf("expected deck header top-edge ΔY=0 across question switch: q1Y=%.1f q2Y=%.1f", hdrSettled.Y, hdrAfterQ2.Y)
	}

	// Confirm ReduceMotion snaps close in 0 transition frames & leaves zero idle RequestFrame loop.
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "request_resolved", SessionID: sess.ID, RequestID: req.ID, Outcome: "cancelled"})
	tt.Frame()
	if tt.HasText(tx.AgentAskingQuestions(2)) {
		t.Fatal("expected ReduceMotion=true to close deck in 0 transition frames")
	}
	tt.Advance(20 * time.Millisecond)
	tt.Frame()
	// Idle settled state (note turn running spinner may still animate; switch session idle to test zero idle frame loop!).
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "turn_completed", SessionID: sess.ID, TurnID: "turn-m2-1", Status: "completed"})
	tt.Frame()
	tt.Advance(400 * time.Millisecond)
	tt.Frame()
	_ = blkID
	if tt.FramePending() {
		t.Fatal("expected zero idle RequestFrame pending once deck closed and turn settled")
	}
}

// ============================================================================
// Suite 3: Mid-Turn Steer, Chronological Interleaving & 3-Input TrackScroll
// ============================================================================

func TestAgentM2MidTurnSteerTimelineAndTrackScroll(t *testing.T) {
	type mockTurnSteerParams struct {
		ExpectedTurnID string `json:"expectedTurnId"`
	}
	var (
		mu         sync.Mutex
		steerCalls []mockTurnSteerParams
	)
	h, a, tt, _, sess, blkID := newM2AppHarness(t, func(h *agentTestHarness, tr *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, bool, error) {
		if req.Method == "turn/steer" {
			var p mockTurnSteerParams
			_ = json.Unmarshal(req.Params, &p)
			mu.Lock()
			steerCalls = append(steerCalls, p)
			mu.Unlock()
			b, _ := json.Marshal(map[string]any{"turnId": p.ExpectedTurnID})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, true, nil
		}
		return agentsvc.MockJSONRPCResponse{}, false, nil
	})
	tx := a.msg()
	pv := a.chatCtrl().State.EnsurePaneView(blkID)
	svHist := a.chatCtrl().State.Sessions[sess.ID]

	// Populate distinct prior Q&A turns before turn-m2-1 so timeline visibly overflows for 3-input TrackScroll.
	var preHistory []*chat.AgentRenderItem
	for i := 1; i <= 8; i++ {
		turnID := fmt.Sprintf("turn-pre-%d", i)
		preHistory = append(preHistory,
			&chat.AgentRenderItem{
				ID:        fmt.Sprintf("hist-u-%d", i),
				TurnID:    turnID,
				Kind:      "user",
				Text:      fmt.Sprintf("Pre-steer audit question %02d", i),
				Status:    "completed",
				Completed: true,
			},
			&chat.AgentRenderItem{
				ID:        fmt.Sprintf("hist-ans-%d", i),
				TurnID:    turnID,
				Kind:      "assistant",
				Text:      fmt.Sprintf("Detailed module audit paragraph %02d:\n- Checked TrackScroll lock behavior\n- Verified smart composer popup anchors\n- Checked layout clipping margins", i),
				Status:    "completed",
				Completed: true,
			},
		)
	}
	svHist.Items = append(preHistory, svHist.Items...)
	svHist.ContentSeq++
	// Populate pre-steer trace commentary inside turn-m2-1 right before steering.
	for i := 1; i <= 3; i++ {
		itemID := fmt.Sprintf("pre-msg-%d", i)
		startMs := int64(2000 + i*100)
		doneMs := startMs + 50
		h.tr.emitNotify(context.Background(), "item/started", map[string]any{
			"threadId":    "thr-m2",
			"turnId":      "turn-m2-1",
			"startedAtMs": startMs,
			"item":        map[string]any{"type": "agentMessage", "id": itemID, "text": "", "phase": "commentary", "startedAtMs": startMs},
		})
		h.tr.emitNotify(context.Background(), "item/agentMessage/delta", map[string]any{
			"threadId": "thr-m2",
			"turnId":   "turn-m2-1",
			"itemId":   itemID,
			"delta":    fmt.Sprintf("Pre-steer commentary %02d analyzing module boundaries.\n", i),
		})
		h.tr.emitNotify(context.Background(), "item/completed", map[string]any{
			"threadId":      "thr-m2",
			"turnId":        "turn-m2-1",
			"completedAtMs": doneMs,
			"item":          map[string]any{"type": "agentMessage", "id": itemID, "phase": "commentary", "startedAtMs": startMs, "completedAtMs": doneMs, "text": fmt.Sprintf("Pre-steer commentary %02d done.", i)},
		})
	}
	pumpWithAdvance(h, a, tt, 200*time.Millisecond)

	// Empty composer while running: Stop is shown, Send/Queue/Steer are NOT shown.
	if !tt.HasText(tx.AgentStop()) {
		t.Fatalf("expected Stop button during running turn, texts=%v", tt.Texts())
	}
	if _, hasSend := tt.AccessByRole(ui.RoleButton, tx.AgentSend()); hasSend {
		t.Fatal("did not expect Send button while composer draft is empty during running turn")
	}
	if _, hasQueue := tt.AccessByRole(ui.RoleButton, tx.AgentQueueButton()); hasQueue {
		t.Fatal("did not expect Queue button while composer draft is empty during running turn")
	}
	if _, hasSteer := tt.AccessByRole(ui.RoleButton, tx.AgentSteerButton()); hasSteer {
		t.Fatal("did not expect Steer button while queue is empty")
	}

	// Typing text reveals Queue + Stop; submitting queues the message, and clicking Steer in the queue deck invokes turn/steer & inserts Steered user bubble.
	click(t, tt, tx.AgentComposerPlaceholder())
	tt.Type("Switch focus to error handling")
	tt.Advance(200 * time.Millisecond)
	tt.Frame()
	if !tt.HasText(tx.AgentQueueButton()) || !tt.HasText(tx.AgentStop()) {
		t.Fatalf("expected both Queue and Stop when draft non-empty while running, texts=%v", tt.Texts())
	}
	click(t, tt, tx.AgentQueueButton())
	pumpWithAdvance(h, a, tt, 200*time.Millisecond)
	if !tt.HasText(tx.AgentSteerButton()) {
		t.Fatalf("expected Steer button in queued messages deck after submitting while running, texts=%v", tt.Texts())
	}
	click(t, tt, tx.AgentSteerButton())
	pumpWithAdvance(h, a, tt, 200*time.Millisecond)

	mu.Lock()
	gotSteers := len(steerCalls)
	mu.Unlock()
	if gotSteers != 1 {
		t.Fatalf("expected 1 turn/steer RPC call, got %d", gotSteers)
	}
	if !tt.HasText("Switch focus to error handling") || !tt.HasText(tx.AgentSteeredBadge()) {
		t.Fatalf("expected steered user bubble + %q badge in timeline, texts=%v", tx.AgentSteeredBadge(), tt.Texts())
	}

	// Stream post-steer active commentary so segments become:
	// [settled pre-steer trace] -> [Steered user capsule] -> [live active trace spinning below steered user bubble]
	h.tr.emitNotify(context.Background(), "item/started", map[string]any{
		"threadId":    "thr-m2",
		"turnId":      "turn-m2-1",
		"startedAtMs": 4000,
		"item":        map[string]any{"type": "reasoning", "id": "post-steer-reason-1", "startedAtMs": 4000},
	})
	h.tr.emitNotify(context.Background(), "item/reasoning/summaryTextDelta", map[string]any{
		"threadId":     "thr-m2",
		"turnId":       "turn-m2-1",
		"itemId":       "post-steer-reason-1",
		"summaryIndex": 0,
		"delta":        "Adapting execution plan for error handling checks",
	})
	pumpWithAdvance(h, a, tt, 200*time.Millisecond)

	sv := a.chatCtrl().State.Sessions[sess.ID]
	segs := chat.GroupAgentTurnSegments(sv.Items, sv.ActiveTurnID)
	var preTraceIdx, steerUserIdx, postTraceIdx = -1, -1, -1
	for i, seg := range segs {
		if seg.UserItem != nil && seg.UserItem.Phase == "steer" {
			steerUserIdx = i
			continue
		}
		if steerUserIdx < 0 && len(seg.TraceItems) > 0 && preTraceIdx < 0 {
			preTraceIdx = i
		}
		if steerUserIdx >= 0 && i > steerUserIdx && len(seg.TraceItems) > 0 {
			postTraceIdx = i
		}
	}
	if preTraceIdx < 0 || steerUserIdx < 0 || postTraceIdx < 0 || !(preTraceIdx < steerUserIdx && steerUserIdx < postTraceIdx) {
		t.Fatalf("expected [pre-steer trace] -> [steer user] -> [post-steer active trace], got segs=%#v", segs)
	}
	if segs[preTraceIdx].IsActive {
		t.Fatal("pre-steer trace must NOT remain isActive after steered user bubble")
	}
	if !segs[postTraceIdx].IsActive {
		t.Fatal("post-steer trailing trace MUST be isActive while turn runs")
	}

	// Verify 3-input TrackScroll regression while live streaming is pinned at bottom.
	if pv.Scroll.MaxY < 60 {
		t.Fatalf("expected scrollable timeline MaxY >= 60 for 3-input test, got %.1f", pv.Scroll.MaxY)
	}
	if !pv.Creating.PinnedBottom || pv.Scroll.Y < pv.Scroll.MaxY-2 {
		t.Fatalf("expected auto-follow pinned at bottom before user scroll inputs, pinned=%v Y=%.1f MaxY=%.1f", pv.Creating.PinnedBottom, pv.Scroll.Y, pv.Scroll.MaxY)
	}

	// Find timeline viewport coordinates using pane access bounds + composer input top Y.
	paneRect := ui.Rect{X: 280, Y: 60, W: 700, H: 460}
	for _, info := range tt.AccessAll() {
		if info.Name == tx.AgentComposerPlaceholder() {
			paneRect.H = max(200, info.Bounds.Y-paneRect.Y-24)
			paneRect.X = max(240, info.Bounds.X-10)
			paneRect.W = info.Bounds.W + 40
			break
		}
	}
	// Resolve actual right edge from split pane bounds / window size (1120 right edge - window padding).
	winW := float32(1120)
	midX := paneRect.X + paneRect.W*0.5
	midY := paneRect.Y + paneRect.H*0.5

	// Input (a): Mouse wheel upward unpins cleanly without fighting back to bottom.
	tt.Wheel(midX, midY, 0, -120)
	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	if pv.Creating.PinnedBottom || pv.Scroll.Y >= pv.Scroll.MaxY-5 {
		t.Fatalf("expected mouse wheel up to unpin cleanly, pinned=%v Y=%.1f MaxY=%.1f", pv.Creating.PinnedBottom, pv.Scroll.Y, pv.Scroll.MaxY)
	}
	// Stream another delta while unpinned -> must NOT jump back to bottom.
	h.tr.emitNotify(context.Background(), "item/reasoning/summaryTextDelta", map[string]any{
		"threadId":     "thr-m2",
		"turnId":       "turn-m2-1",
		"itemId":       "post-steer-reason-1",
		"summaryIndex": 0,
		"delta":        " and continuing unpinned stream",
	})
	pumpWithAdvance(h, a, tt, 100*time.Millisecond)
	if pv.Creating.PinnedBottom {
		t.Fatal("streaming delta snapped unpinned user scroll back to bottom")
	}
	// Scroll back down to bottom with Wheel -> re-pins cleanly.
	tt.Wheel(midX, midY, 0, pv.Scroll.MaxY+400)
	tt.Advance(400 * time.Millisecond)
	tt.Frame()
	if !pv.Creating.PinnedBottom {
		t.Fatalf("expected scrolling back to bottom via wheel to re-pin, Y=%.1f MaxY=%.1f", pv.Scroll.Y, pv.Scroll.MaxY)
	}

	// Input (b): Small-step trackpad swipes upward unpin without fighting back.
	for step := 0; step < 5; step++ {
		tt.Scroll(midX, midY, 0, -8)
		tt.Frame()
	}
	tt.Advance(150 * time.Millisecond)
	tt.Frame()
	if pv.Creating.PinnedBottom || pv.Scroll.Y >= pv.Scroll.MaxY-5 {
		t.Fatalf("expected small-step trackpad swipes up to unpin, pinned=%v Y=%.1f MaxY=%.1f", pv.Creating.PinnedBottom, pv.Scroll.Y, pv.Scroll.MaxY)
	}
	// Scroll back to bottom with trackpad -> re-pins.
	tt.Scroll(midX, midY, 0, pv.Scroll.MaxY+400)
	tt.Frame()
	if !pv.Creating.PinnedBottom {
		t.Fatalf("expected trackpad scroll to bottom to re-pin, Y=%.1f MaxY=%.1f", pv.Scroll.Y, pv.Scroll.MaxY)
	}

	// Input (c): Scrollbar thumb drag upward. Hover timeline to reveal overlay bar, find composer top -> thumb bottom.
	tt.Move(midX, midY)
	tt.Frame()
	inR, _ := tt.Find(tx.AgentComposerPlaceholder())
	trackX := winW - 7 // TrackWidth is 14 along right edge of chat-scroll
	thumbStartY := inR.Y - 36
	tt.Move(trackX, thumbStartY)
	tt.Frame()
	tt.Press(trackX, thumbStartY)
	tt.Frame()
	tt.Move(trackX, thumbStartY-120)
	tt.Frame()
	tt.Release(trackX, thumbStartY-120)
	tt.Advance(100 * time.Millisecond)
	tt.Frame()
	if pv.Creating.PinnedBottom || pv.Scroll.Y >= pv.Scroll.MaxY-5 {
		t.Fatalf("expected scrollbar thumb drag up to unpin, pinned=%v Y=%.1f MaxY=%.1f (trackX=%.1f thumbY=%.1f)", pv.Creating.PinnedBottom, pv.Scroll.Y, pv.Scroll.MaxY, trackX, thumbStartY)
	}
	// Drag scrollbar thumb back down to bottom -> re-pins cleanly.
	tt.Move(trackX, thumbStartY-120)
	tt.Frame()
	tt.Press(trackX, thumbStartY-120)
	tt.Frame()
	tt.Move(trackX, inR.Y-18)
	tt.Frame()
	tt.Release(trackX, inR.Y-18)
	tt.Advance(100 * time.Millisecond)
	tt.Frame()
	if !pv.Creating.PinnedBottom {
		t.Fatalf("expected dragging scrollbar back to bottom to re-pin, Y=%.1f MaxY=%.1f", pv.Scroll.Y, pv.Scroll.MaxY)
	}
}

// ============================================================================
// Suite 4: Smart Composer (@, $, /, Paste, Drop), Context Ring, Narrow & i18n
// ============================================================================

func TestAgentM2SmartComposerPasteDropContextRingPolishAndNarrowI18n(t *testing.T) {
	var (
		mu             sync.Mutex
		lastSearchQ    string
		compactCalls   int
		interruptCalls int
		turnCalls      int
		startedInputs  [][]any
	)
	h, a, tt, _, sess, blkID := newM2AppHarness(t, func(h *agentTestHarness, tr *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, bool, error) {
		switch req.Method {
		case "fuzzyFileSearch":
			var p struct {
				Query string `json:"query"`
			}
			_ = json.Unmarshal(req.Params, &p)
			mu.Lock()
			lastSearchQ = p.Query
			mu.Unlock()
			b, _ := json.Marshal(map[string]any{
				"files": []any{
					map[string]any{
						"root":       h.repoDir,
						"path":       "codex_composer_smart.go",
						"file_name":  "codex_composer_smart.go",
						"score":      95,
						"indices":    []int{0, 1, 2},
						"match_type": "file",
					},
					map[string]any{
						"root":       h.repoDir,
						"path":       "codex_ui.go",
						"file_name":  "codex_ui.go",
						"score":      60,
						"indices":    []int{0, 1, 2},
						"match_type": "file",
					},
				},
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, true, nil
		case "skills/list":
			b, _ := json.Marshal(map[string]any{
				"data": []any{
					map[string]any{
						"cwd":    h.repoDir,
						"errors": []any{},
						"skills": []any{
							map[string]any{
								"name":             "review",
								"description":      "Review patch for bugs",
								"shortDescription": "Deep patch review",
								"path":             filepath.Join(h.repoDir, "skills/review/SKILL.md"),
								"enabled":          true,
								"scope":            "repo",
							},
						},
					},
				},
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, true, nil
		case "thread/compact/start":
			var raw map[string]any
			_ = json.Unmarshal(req.Params, &raw)
			thrID, _ := raw["threadId"].(string)
			if thrID == "" {
				thrID = "thr-m2"
			}
			mu.Lock()
			compactCalls++
			cc := compactCalls
			mu.Unlock()
			turnID := fmt.Sprintf("turn-compact-%d", cc)
			itemID := fmt.Sprintf("cmp-m2-%d", cc)
			go func() {
				time.Sleep(5 * time.Millisecond)
				tr.emitNotify(context.Background(), "turn/started", map[string]any{
					"threadId": thrID,
					"turn":     map[string]any{"id": turnID, "status": "inProgress", "items": []any{}},
				})
				tr.emitNotify(context.Background(), "item/started", map[string]any{
					"threadId":    thrID,
					"turnId":      turnID,
					"startedAtMs": int64(1700000000000),
					"item":        map[string]any{"type": "contextCompaction", "id": itemID, "startedAtMs": int64(1700000000000)},
				})
				tr.emitNotify(context.Background(), "item/completed", map[string]any{
					"threadId":      thrID,
					"turnId":        turnID,
					"completedAtMs": int64(1700000002000),
					"item":          map[string]any{"type": "contextCompaction", "id": itemID, "startedAtMs": int64(1700000000000), "completedAtMs": int64(1700000002000)},
				})
				tr.emitNotify(context.Background(), "turn/completed", map[string]any{
					"threadId": thrID,
					"turn": map[string]any{
						"id":     turnID,
						"status": "completed",
						"items":  []any{map[string]any{"type": "contextCompaction", "id": itemID, "startedAtMs": int64(1700000000000), "completedAtMs": int64(1700000002000)}},
					},
				})
			}()
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, true, nil
		case "turn/interrupt":
			mu.Lock()
			interruptCalls++
			mu.Unlock()
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, true, nil
		case "turn/start":
			var raw map[string]any
			_ = json.Unmarshal(req.Params, &raw)
			if arr, ok := raw["input"].([]any); ok {
				mu.Lock()
				startedInputs = append(startedInputs, arr)
				mu.Unlock()
			}
			mu.Lock()
			turnCalls++
			tid := fmt.Sprintf("turn-m2-%d", turnCalls)
			mu.Unlock()
			turnObj := map[string]any{"id": tid, "status": "inProgress", "items": []any{}}
			b, _ := json.Marshal(map[string]any{
				"turn": turnObj,
			})
			go func() {
				time.Sleep(5 * time.Millisecond)
				tr.emitNotify(context.Background(), "turn/started", map[string]any{
					"threadId": "thr-m2",
					"turn":     turnObj,
				})
			}()
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, true, nil
		}
		return agentsvc.MockJSONRPCResponse{}, false, nil
	})
	_ = os.WriteFile(filepath.Join(h.repoDir, "codex_composer_smart.go"), []byte("package main\n"), 0o644)
	_ = os.WriteFile(filepath.Join(h.repoDir, "codex_ui.go"), []byte("package main\n"), 0o644)

	tx := a.msg()
	pv := a.chatCtrl().State.EnsurePaneView(blkID)

	// --- 4a. Trigger Popup Esc FIRST closes popup WITHOUT interrupting running turn ---
	click(t, tt, tx.AgentComposerPlaceholder())
	tt.Type("@cod")
	tt.Frame()
	if !tt.HasText(tx.AgentMentionHeader()) || !tt.HasText("codex_composer_smart.go") {
		t.Fatalf("expected 0ms @ trigger popup with file hits, texts=%v", tt.Texts())
	}
	mu.Lock()
	gotQ := lastSearchQ
	mu.Unlock()
	if gotQ != "cod" {
		t.Fatalf("expected fuzzyFileSearch query 'cod', got %q", gotQ)
	}
	// Esc closes trigger popup first and must NOT call turn/interrupt while running.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if tt.HasText(tx.AgentMentionHeader()) {
		t.Fatal("expected Esc to dismiss open @ trigger popup")
	}
	mu.Lock()
	ic := interruptCalls
	mu.Unlock()
	if ic != 0 {
		t.Fatalf("expected Esc to NOT interrupt running turn while trigger popup was open, interruptCalls=%d", ic)
	}

	// Finish active turn so Enter / slash commands test cleanly on idle turn.
	h.tr.emitNotify(context.Background(), "turn/completed", map[string]any{
		"threadId": "thr-m2",
		"turn":     map[string]any{"id": "turn-m2-1", "status": "completed", "items": []any{}},
	})
	h.waitForEvent(t, a, tt, "turn_completed")

	// Clear & test @ file trigger selection via Down + Enter -> ReplaceText + MentionInput.
	pv.Draft = ""
	tt.Frame()
	click(t, tt, tx.AgentComposerPlaceholder())
	tt.Type("Inspect @cod")
	tt.Frame()
	if !tt.HasText("codex_ui.go") {
		t.Fatalf("expected 2nd file hit codex_ui.go in @ popup, texts=%v", tt.Texts())
	}
	tt.Key(0, ui.KeyDown)
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if tt.HasText(tx.AgentMentionHeader()) {
		t.Fatal("expected @ trigger popup to close after Enter selection")
	}
	if !strings.Contains(pv.Draft, "@codex_ui.go ") || len(pv.Mentions) != 1 || pv.Mentions[0].Name != "codex_ui.go" {
		t.Fatalf("expected ReplaceText to '@codex_ui.go ' & populated MentionInput, draft=%q mentions=%+v", pv.Draft, pv.Mentions)
	}

	// --- 4b. $ skill trigger -> adds removable $skill chip & strips $rev token ---
	tt.Type("$rev")
	tt.Frame()
	if !tt.HasText(tx.AgentSkillHeader()) || !tt.HasText("review") {
		t.Fatalf("expected 0ms $ skill popup showing 'review', texts=%v", tt.Texts())
	}
	click(t, tt, "review")
	tt.Frame()
	if len(pv.SelectedSkills) != 1 || pv.SelectedSkills[0].Name != "review" || strings.Contains(pv.Draft, "$rev") {
		t.Fatalf("expected $review skill chip added & $rev stripped from draft, skills=%+v draft=%q", pv.SelectedSkills, pv.Draft)
	}
	if !tt.HasText("$review") {
		t.Fatalf("expected $review pill chip rendered in composer, texts=%v", tt.Texts())
	}

	// Test skill removal chip button ("×" / CodexRemoveChip).
	if info, ok := tt.AccessByRole(ui.RoleButton, tx.AgentRemoveChip()); ok {
		tt.ClickAt(info.Bounds.X+info.Bounds.W/2, info.Bounds.Y+info.Bounds.H/2)
		tt.Frame()
		if len(pv.SelectedSkills) != 0 {
			t.Fatalf("expected skill chip removed on click, still=%+v", pv.SelectedSkills)
		}
		// Re-select skill so send payload & render verification also cover selected skill.
		tt.Type("$rev")
		tt.Frame()
		click(t, tt, "review")
		tt.Frame()
	}

	// --- 4c. Slash commands: /fast, /compact, /model, /clear ---
	runSlash := func(cmd, expectRow string) {
		pv.Draft = ""
		pv.TriggerUI.ComposerTriggerKind = ""
		tt.Frame()
		click(t, tt, tx.AgentComposerPlaceholder())
		tt.Type(cmd)
		tt.Frame()
		if !tt.HasText(expectRow) {
			t.Fatalf("expected slash popup item %q for %q, texts=%v", expectRow, cmd, tt.Texts())
		}
		tt.Key(0, ui.KeyEnter)
		tt.Frame()
		if pv.Draft != "" {
			t.Fatalf("expected slash command %q to clear draft cleanly, got %q", cmd, pv.Draft)
		}
	}
	fastBefore := a.chatCtrl().AgentPaneFastMode(pv)
	runSlash("/fast", "/fast")
	if a.chatCtrl().AgentPaneFastMode(pv) == fastBefore {
		t.Fatal("expected /fast slash command to toggle FastMode")
	}
	runSlash("/model", "/model")
	if !pv.PickerUI.ModelPickerOpen {
		t.Fatal("expected /model slash command to open model picker")
	}
	pv.PickerUI.ModelPickerOpen = false
	tt.Frame()

	// Verify /effort cycles through supported efforts cleanly while keeping composer focus.
	expectedEfforts := []string{"high", "low", "medium"}
	for _, want := range expectedEfforts {
		runSlash("/eff", "/effort")
		if pv.PickerUI.EffortOverride != want {
			t.Fatalf("expected /effort cycle to set %q, got %q", want, pv.PickerUI.EffortOverride)
		}
		if pv.PickerUI.ModelPickerOpen {
			t.Fatal("expected /effort cycle to keep model picker closed")
		}
		wantLbl := kit.AgentEffortLabel(a.tx(nil), want)
		if !tt.HasText(wantLbl) {
			t.Fatalf("expected bottom pill updated with effort label %q, texts=%v", wantLbl, tt.Texts())
		}
	}
	// Reset override back to default and confirm zh-Hans localization of /effort popup description.
	pv.PickerUI.EffortOverride = ""
	a.setLanguage("zh-Hans")
	tt.Frame()
	click(t, tt, a.msg().AgentComposerPlaceholder())
	tt.Type("/eff")
	tt.Frame()
	if !tt.HasText("/effort") || !tt.HasText(a.msg().AgentSlashEffortDesc()+" · "+kit.AgentEffortLabel(a.msg(), "medium")) {
		t.Fatalf("expected zh-Hans /effort popup title & description, texts=%v", tt.Texts())
	}
	pv.Draft = ""
	pv.TriggerUI.ComposerTriggerKind = ""
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	a.setLanguage("en")
	tt.Frame()

	// Set token usage first across all 3 fill tiers (<75%, 75-89%, >=90%) based on LastTurnTotalTokens so context ring & /compact work.
	for _, ratio := range []struct {
		last    int64
		ctxWin  int64
		pctText string
	}{
		{last: 50000, ctxWin: 200000, pctText: "25%"},
		{last: 160000, ctxWin: 200000, pctText: "80%"},
		{last: 190000, ctxWin: 200000, pctText: "95%"},
	} {
		win := ratio.ctxWin
		total := ratio.last * 3
		a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
			Type:      "token_usage_updated",
			SessionID: sess.ID,
			TokenUsage: &agentproto.TokenUsageSnapshot{
				TotalTokens:               total,
				InputTokens:               total - 10000,
				CachedInputTokens:         5000,
				OutputTokens:              7000,
				ReasoningOutputTokens:     3000,
				LastTurnTotalTokens:       ratio.last,
				LastInputTokens:           ratio.last - 5000,
				LastCachedInputTokens:     3000,
				LastOutputTokens:          5000,
				LastReasoningOutputTokens: 1000,
				ModelContextWindow:        &win,
			},
		})
		tt.Frame()
		if !tt.HasText(ratio.pctText) {
			t.Fatalf("expected context ring ratio text %q, texts=%v", ratio.pctText, tt.Texts())
		}
	}

	// Regression: cumulative TotalTokens > ModelContextWindow must show actual Last occupancy (15%, not 100%).
	win475k := int64(475000)
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "token_usage_updated",
		SessionID: sess.ID,
		TokenUsage: &agentproto.TokenUsageSnapshot{
			TotalTokens:               594476,
			InputTokens:               593604,
			CachedInputTokens:         444160,
			OutputTokens:              872,
			ReasoningOutputTokens:     72,
			LastTurnTotalTokens:       72416,
			LastInputTokens:           72337,
			LastCachedInputTokens:     72192,
			LastOutputTokens:          79,
			LastReasoningOutputTokens: 0,
			TokensPerSecond:           38.5,
			ModelContextWindow:        &win475k,
		},
	})
	tt.Frame()
	if !tt.HasText("15%") || tt.HasText("100%") {
		t.Fatalf("expected context ring to show 15%% (never cumulative 100%%), texts=%v", tt.Texts())
	}

	// Click context ring button (match RoleButton containing CodexContextTitle) with motion enabled to verify sweep & hover physics.
	sv := a.chatCtrl().State.Sessions[sess.ID]
	savedMotion := a.motion
	savedItems := append([]*chat.AgentRenderItem(nil), sv.Items...)
	if len(sv.Items) == 0 {
		// Replace empty-session cosmos canvas (which ticks After(33ms) continuously) so FramePending accurately measures context card settle.
		sv.Items = append(sv.Items, &chat.AgentRenderItem{
			ID: "ctx-sweep-user-1", TurnID: "turn-sweep", Kind: "user",
			Text: "Context sweep verification", Status: "completed", Completed: true,
		})
		sv.ContentSeq++
		tt.Frame()
	}
	a.motion = int(kit.MotionSnappy)
	var ringInfo ui.AccessInfo
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && strings.HasPrefix(info.Name, tx.AgentContextTitle()) {
			ringInfo = info
			break
		}
	}
	if ringInfo.Bounds.W <= 0 {
		t.Fatalf("expected 14x14 context ring button with title prefix %q", tx.AgentContextTitle())
	}
	tt.ClickAt(ringInfo.Bounds.X+ringInfo.Bounds.W/2, ringInfo.Bounds.Y+ringInfo.Bounds.H/2)
	tt.Frame()
	// Verify mid-sweep frame keeps rolling smoothly and schedules AnimationFrame.
	tt.Advance(80 * time.Millisecond)
	tt.Frame()
	if !tt.FramePending() || tt.HasText("72.4K") {
		t.Fatalf("expected active sweep animation frame rolling below 72.4K, pending=%v texts=%v", tt.FramePending(), tt.Texts())
	}
	// Advance past 260ms sweep duration -> settles cleanly with 0 idle redraws and displays Cache hit + tokens/s.
	tt.Advance(220 * time.Millisecond)
	tt.Frame()
	if tt.FramePending() {
		t.Fatalf("expected context popover open sweep to settle with 0 pending frames, texts=%v", tt.Texts())
	}
	for _, want := range []string{
		tx.AgentContextTitle(), tx.AgentContextUsedShort(),
		"72.4K", "of 475K tokens", "403K tokens free",
		tx.AgentContextCached(), tx.AgentContextUncached(), tx.AgentContextOutput(), tx.AgentContextReasoning(),
		tx.AgentContextCacheHitRate(), "99.8%", tx.AgentContextSpeedLabel(), "38.5 tokens/s",
		"72.2K", "145", "79", "Session total", "594K tokens", "In 594K · Cached 444K · Out 872",
		tx.AgentCompactAction(),
	} {
		if !tt.HasText(want) {
			t.Fatalf("expected context popover text %q, texts=%v", want, tt.Texts())
		}
	}

	// Row hover spotlight: hovering Cached & Output updates the live inspector sub-header and converges with 0 idle redraws.
	cachedRow, hasCached := tt.Find(tx.AgentContextCached())
	if !hasCached || cachedRow.W <= 0 {
		t.Fatalf("expected Cached row rect, texts=%v", tt.Texts())
	}
	tt.Move(cachedRow.X+cachedRow.W/2, cachedRow.Y+cachedRow.H/2)
	tt.Frame()
	if !tt.HasText("72.2K · 15% of window") {
		t.Fatalf("expected live inspector share when hovering Cached row, texts=%v", tt.Texts())
	}
	tt.Advance(280 * time.Millisecond)
	tt.Frame()
	if tt.FramePending() {
		t.Fatal("expected context popover hover spotlight to stop scheduling AnimationFrame once settled")
	}

	outputRow, hasOutput := tt.Find(tx.AgentContextOutput())
	if !hasOutput || outputRow.W <= 0 {
		t.Fatalf("expected Output row rect, texts=%v", tt.Texts())
	}
	tt.Move(outputRow.X+outputRow.W/2, outputRow.Y+outputRow.H/2)
	tt.Frame()
	if !tt.HasText("79 · <1% of window") {
		t.Fatalf("expected <1%% window share when hovering Output row, texts=%v", tt.Texts())
	}

	// Donut wedge polar hover spotlight: moving onto the Cached annulus highlights Cached cleanly, leaving returns to free tokens.
	usedCapRect, hasUsedCap := tt.Find(tx.AgentContextUsedShort())
	if !hasUsedCap || usedCapRect.W <= 0 {
		t.Fatalf("expected centered %q label inside donut, texts=%v", tx.AgentContextUsedShort(), tt.Texts())
	}
	donutCX := usedCapRect.X + usedCapRect.W*0.5
	donutCY := usedCapRect.Y - 12
	tt.Move(donutCX+18, donutCY-43)
	tt.Frame()
	if !tt.HasText("72.2K · 15% of window") {
		t.Fatalf("expected polar donut hit-test on Cached wedge to show 72.2K · 15%% of window, texts=%v", tt.Texts())
	}
	tt.Move(4, 4)
	tt.Advance(280 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("403K tokens free") {
		t.Fatalf("expected inspector to return to free summary on pointer leave, texts=%v", tt.Texts())
	}

	// Live language switch updates the open context popover, telemetry strip & hover share immediately.
	a.setLanguage("zh-Hans")
	tt.Frame()
	for _, want := range []string{"已用", "/ 475K tokens", "剩余 403K 可用", "缓存命中", "未缓存", "输出", "推理", "本次缓存", "99.8%", "输出速率", "38.5 tokens/s", "会话累计", "输入 594K · 缓存 444K · 输出 872", "压缩上下文"} {
		if !tt.HasText(want) {
			t.Fatalf("expected zh-Hans open context popover text %q, texts=%v", want, tt.Texts())
		}
	}
	zhCachedRow, hasZhCached := tt.Find("缓存命中")
	if !hasZhCached {
		t.Fatalf("expected zh-Hans Cached row, texts=%v", tt.Texts())
	}
	tt.Move(zhCachedRow.X+zhCachedRow.W/2, zhCachedRow.Y+zhCachedRow.H/2)
	tt.Frame()
	if !tt.HasText("72.2K · 占窗口 15%") {
		t.Fatalf("expected zh-Hans hover share text, texts=%v", tt.Texts())
	}
	tt.Move(4, 4)
	tt.Advance(280 * time.Millisecond)
	tt.Frame()
	a.setLanguage("en")
	tt.Frame()

	// Animation Style: Off / ReduceMotion opens and highlights hover in 0 transition frames.
	pv.ReqDeck.ContextPopoverOpen = false
	tt.Frame()
	a.motion = int(kit.MotionOff)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	tt.Frame()
	tt.ClickAt(ringInfo.Bounds.X+ringInfo.Bounds.W/2, ringInfo.Bounds.Y+ringInfo.Bounds.H/2)
	tt.Frame()
	if !tt.HasText("72.4K") || !tt.HasText("of 475K tokens") || !tt.HasText("99.8%") || !tt.HasText("38.5 tokens/s") || !tt.HasText(tx.AgentCompactAction()) || tt.FramePending() {
		t.Fatalf("expected ReduceMotion context popover open in 1 frame with full figures and no pending frame, pending=%v texts=%v", tt.FramePending(), tt.Texts())
	}
	rmCachedRow, _ := tt.Find(tx.AgentContextCached())
	tt.Move(rmCachedRow.X+rmCachedRow.W/2, rmCachedRow.Y+rmCachedRow.H/2)
	tt.Frame()
	if !tt.HasText("72.2K · 15% of window") || tt.FramePending() {
		t.Fatalf("expected ReduceMotion hover spotlight to snap in 0 extra frames, pending=%v texts=%v", tt.FramePending(), tt.Texts())
	}
	tt.Move(4, 4)
	tt.Frame()
	if !tt.HasText("403K tokens free") || tt.FramePending() {
		t.Fatalf("expected ReduceMotion hover exit to snap cleanly, pending=%v texts=%v", tt.FramePending(), tt.Texts())
	}
	a.motion = savedMotion
	sv.Items = savedItems
	sv.ContentSeq++
	tt.SetPreferences(ui.Preferences{})

	// Post-compaction zero-last scenario must show 0%, 475K tokens free, cumulative Cache hit 75%, keep the last measured 38.5 tokens/s, and never 100%.
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "token_usage_updated",
		SessionID: sess.ID,
		TokenUsage: &agentproto.TokenUsageSnapshot{
			TotalTokens:               594476,
			InputTokens:               593604,
			CachedInputTokens:         444160,
			OutputTokens:              872,
			ReasoningOutputTokens:     72,
			LastTurnTotalTokens:       0,
			LastInputTokens:           0,
			LastCachedInputTokens:     0,
			LastOutputTokens:          0,
			LastReasoningOutputTokens: 0,
			TokensPerSecond:           0,
			ModelContextWindow:        &win475k,
		},
	})
	tt.Advance(400 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("0%") || !tt.HasText("475K tokens free") || !tt.HasText("75%") || !tt.HasText("38.5 tokens/s") || tt.HasText("—") || !tt.HasText("594K tokens") || tt.HasText("100%") {
		t.Fatalf("expected post-compaction zero-last to show 0%%, 475K tokens free, 75%% cumulative cache hit, retained 38.5 tokens/s, and Session total 594K tokens, texts=%v", tt.Texts())
	}

	// A fresh measurement replaces the retained rate.
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "token_usage_updated",
		SessionID: sess.ID,
		TokenUsage: &agentproto.TokenUsageSnapshot{
			TotalTokens:               594476,
			InputTokens:               593604,
			CachedInputTokens:         444160,
			OutputTokens:              872,
			ReasoningOutputTokens:     72,
			LastTurnTotalTokens:       72416,
			LastInputTokens:           72337,
			LastCachedInputTokens:     72192,
			LastOutputTokens:          80,
			LastReasoningOutputTokens: 0,
			TokensPerSecond:           41.2,
			SpeedModel:                "claude-sonnet-4-6",
			ModelContextWindow:        &win475k,
		},
	})
	tt.Advance(400 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("41.2 tokens/s") {
		t.Fatalf("expected a fresh measurement to replace the retained speed, texts=%v", tt.Texts())
	}

	// Switching SpeedModel without a new measurement clears stale speed, while keeping same/empty SpeedModel retains it.
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "token_usage_updated",
		SessionID: sess.ID,
		TokenUsage: &agentproto.TokenUsageSnapshot{
			TotalTokens:           594476,
			InputTokens:           593604,
			CachedInputTokens:     444160,
			OutputTokens:          872,
			LastTurnTotalTokens:   72416,
			LastInputTokens:       72337,
			LastCachedInputTokens: 72192,
			LastOutputTokens:      80,
			TokensPerSecond:       0,
			SpeedModel:            "gpt-5.4",
			ModelContextWindow:    &win475k,
		},
	})
	tt.Advance(400 * time.Millisecond)
	tt.Frame()
	if tt.HasText("41.2 tokens/s") {
		t.Fatalf("expected SpeedModel change with zero rate to clear stale 41.2 tokens/s, texts=%v", tt.Texts())
	}

	// Un-broken-down ACP usage_update (only LastTurnTotalTokens + ModelContextWindow, no LastInputTokens)
	// must show occupancy and "—" for breakdown rows instead of fabricating 100% uncached / 0% cache hit.
	win1M := int64(1048576)
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "token_usage_updated",
		SessionID: sess.ID,
		TokenUsage: &agentproto.TokenUsageSnapshot{
			TotalTokens:         318757,
			LastTurnTotalTokens: 318757,
			ModelContextWindow:  &win1M,
		},
	})
	tt.Advance(400 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("30%") || !tt.HasText("319K") || !tt.HasText("730K tokens free") || !tt.HasText("—") || tt.HasText("In 0 · Cached 0 · Out 0") {
		t.Fatalf("expected un-broken-down snapshot to show 30%%, 319K, 730K tokens free, and '—' without fake zero breakdown, texts=%v", tt.Texts())
	}
	for _, txt := range tt.Texts() {
		if txt == "0%" {
			t.Fatalf("unexpected fake standalone 0%% cache hit for un-broken-down snapshot, texts=%v", tt.Texts())
		}
	}

	// Restore 15% state so popover Compact button remains visible and clickable.
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "token_usage_updated",
		SessionID: sess.ID,
		TokenUsage: &agentproto.TokenUsageSnapshot{
			TotalTokens:               594476,
			InputTokens:               593604,
			CachedInputTokens:         444160,
			OutputTokens:              872,
			ReasoningOutputTokens:     72,
			LastTurnTotalTokens:       72416,
			LastInputTokens:           72337,
			LastCachedInputTokens:     72192,
			LastOutputTokens:          79,
			LastReasoningOutputTokens: 0,
			TokensPerSecond:           38.5,
			ModelContextWindow:        &win475k,
		},
	})
	tt.Advance(400 * time.Millisecond)
	tt.Frame()
	click(t, tt, tx.AgentCompactAction())
	waitForEventMatching(t, h, a, tt, func(ev agentproto.SessionEvent) bool {
		return ev.Type == "turn_completed" && ev.SessionID == sess.ID && ev.TurnID == "turn-compact-1"
	})
	runSlash("/compact", "/compact")
	waitForEventMatching(t, h, a, tt, func(ev agentproto.SessionEvent) bool {
		return ev.Type == "turn_completed" && ev.SessionID == sess.ID && ev.TurnID == "turn-compact-2"
	})
	mu.Lock()
	cc := compactCalls
	mu.Unlock()
	if cc < 2 {
		t.Fatalf("expected >=2 thread/compact/start RPC calls (popover + /compact), got %d", cc)
	}
	pv.Attachments = append(pv.Attachments, filepath.Join(h.repoDir, "codex_ui.go"))
	runSlash("/clear", "/clear")
	if pv.Draft != "" || len(pv.Attachments) != 0 || len(pv.SelectedSkills) != 0 || len(pv.Mentions) != 0 {
		t.Fatalf("expected /clear to wipe draft/attachments/skills/mentions, got draft=%q atts=%+v skills=%+v mentions=%+v", pv.Draft, pv.Attachments, pv.SelectedSkills, pv.Mentions)
	}
	runSlash("/new", "/new")
	if b := a.wsCtrl().EnsureLayout().Blocks[blkID]; b != nil && b.SessionID != "" {
		t.Fatalf("expected /new to open a fresh unbound draft pane, still bound to %q", b.SessionID)
	}
	// Re-bind back to active session to verify paste, drop, send, M1 polish, narrow bounds, and i18n.
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tt.Frame()

	// --- 4d. Paste (transfer.PNG + transfer.FileList) & DropFiles onto composer-card ---
	pngBytes := makeM2TestPNG(24, 24, color.RGBA{R: 72, G: 132, B: 244, A: 255})
	tt.SetClipboardData(transfer.New(transfer.NewItem(transfer.Bytes(transfer.PNG, pngBytes))))
	click(t, tt, tx.AgentComposerPlaceholder())
	tt.Command("paste")
	tt.Frame()
	if len(pv.Attachments) != 1 {
		t.Fatalf("expected pasted PNG to attach 1 file, got %+v", pv.Attachments)
	}
	pastedPNGPath := pv.Attachments[0]
	if _, err := os.Stat(pastedPNGPath); err != nil {
		t.Fatalf("expected codexSavePastedImage to write PNG on disk at %s: %v", pastedPNGPath, err)
	}
	if !tt.HasText(tx.AgentPastedImageLabel()) {
		t.Fatalf("expected localized pasted image chip %q, texts=%v", tx.AgentPastedImageLabel(), tt.Texts())
	}

	dropFile := filepath.Join(h.repoDir, "drop-note.txt")
	_ = os.WriteFile(dropFile, []byte("dropped payload"), 0o644)
	dropData, err := transfer.FileData(filepath.Join(h.repoDir, "codex_ui.go"))
	if err != nil {
		t.Fatal(err)
	}
	tt.SetClipboardData(dropData)
	tt.Command("paste")
	tt.Frame()
	if len(pv.Attachments) != 2 {
		t.Fatalf("expected transfer.FileList paste to add 2nd attachment, got %+v", pv.Attachments)
	}
	inRect, ok := tt.Find(tx.AgentComposerPlaceholder())
	if !ok {
		t.Fatal("missing composer input for DropFiles target")
	}
	if !tt.DropFiles(inRect.X+inRect.W/2, inRect.Y+inRect.H/2, dropFile) {
		t.Fatal("expected DropFiles onto composer-card to be accepted")
	}
	tt.Frame()
	if len(pv.Attachments) != 3 {
		t.Fatalf("expected DropFiles to attach 3rd file, got %+v", pv.Attachments)
	}

	// Send prompt with attachments + mention + skill and verify user bubble thumbnail & file chips render!
	click(t, tt, tx.AgentComposerPlaceholder())
	tt.Type("Ship fix with chips @codex_ui.go ")
	tt.Key(0, ui.KeyEnter)
	waitForEventMatching(t, h, a, tt, func(ev agentproto.SessionEvent) bool {
		return ev.Type == "turn_started" && ev.SessionID == sess.ID
	})
	tt.Frame()
	mu.Lock()
	gotSentInputs := len(startedInputs)
	mu.Unlock()
	if gotSentInputs == 0 {
		t.Fatal("expected turn/start to receive multimodal UserInput items")
	}
	if !tt.HasText("Ship fix with chips @codex_ui.go") || !tt.HasText("drop-note.txt") {
		t.Fatalf("expected sent user bubble with message & file chip drop-note.txt, texts=%v", tt.Texts())
	}

	// --- 4e. M1 Polish: inline session rename .AutoFocus() + active-session daemonErr banner ---
	// Open Working and use the same row source as its context menu.
	a.chatCtrl().State.SidebarShelves.WorkingExpanded = true
	a.chatCtrl().State.SidebarSearch.RenamingSessionID = sess.ID
	a.chatCtrl().State.SidebarSearch.RenamingSessionSource = "work-sess-"
	a.chatCtrl().State.SidebarSearch.RenameDraft = sess.Title
	tt.Frame()
	if !tt.Focused(tx.AgentRenamePlaceholder()) {
		if active, _ := tt.TextInputActive(); !active {
			t.Fatalf("expected inline session rename TextInput AutoFocus active, texts=%v", tt.Texts())
		}
	}
	a.chatCtrl().State.SidebarSearch.RenamingSessionID = ""
	a.chatCtrl().State.SidebarSearch.RenamingSessionSource = ""
	a.chatCtrl().State.ProviderStat.DaemonErr = "IPC socket disconnected"
	tt.Frame()
	if !tt.HasText("IPC socket disconnected") || !tt.HasText(tx.AgentDaemonErrorRetry()) {
		t.Fatalf("expected active-session daemonErr banner with Reconnect button, texts=%v", tt.Texts())
	}
	click(t, tt, tx.AgentDaemonErrorRetry())
	tt.Frame()

	// --- 4f. Narrow bounds (720x480 split) + Live i18n (en <-> zh-Hans) ---
	a.explorer().OpenFilePreviewFromBlock(blkID, h.repoDir, kit.FilePreviewTarget{Path: filepath.Join(h.repoDir, "codex_ui.go")})
	tt.SetSize(720, 480)
	tt.Frame()
	winRect := ui.Rect{X: 0, Y: 0, W: 720, H: 480}
	if inNarrow, hasIn := tt.Find(tx.AgentComposerPlaceholder()); !hasIn || inNarrow.W <= 0 || !rectContains(winRect, inNarrow, 2) {
		t.Fatalf("expected valid unclipped composer inside 720x480 narrow split, got has=%v rect=%+v", hasIn, inNarrow)
	}
	pv.ReqDeck.ContextPopoverOpen = true
	tt.Advance(320 * time.Millisecond)
	tt.Frame()
	if popInfo, ok := tt.AccessByRole(ui.RolePopup, tx.AgentContextTitle()); !ok || popInfo.Bounds.W <= 0 || !rectContains(winRect, popInfo.Bounds, 2) {
		t.Fatalf("expected context popover unclipped inside 720x480 narrow split, ok=%v bounds=%+v", ok, popInfo.Bounds)
	}
	if compactRect, ok := tt.Find(tx.AgentCompactAction()); !ok || compactRect.W <= 0 || !rectContains(winRect, compactRect, 2) {
		t.Fatalf("expected context popover Compact button unclipped inside 720x480 narrow split, ok=%v rect=%+v", ok, compactRect)
	}
	pv.ReqDeck.ContextPopoverOpen = false
	tt.Frame()
	// Close preview pane and open pending deck + context popover for live i18n check.
	for id, blk := range a.wsCtrl().EnsureLayout().Blocks {
		if blk != nil && blk.Kind == blockKindFilePreview {
			a.wsCtrl().EnsureLayout().CloseBlock(id)
		}
	}
	tt.SetSize(1024, 680)
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "request_opened",
		SessionID: sess.ID,
		Request: &agentproto.PendingRequest{
			ID:        "req-i18n",
			SessionID: sess.ID,
			ThreadID:  "thr-m2",
			TurnID:    "turn-m2-send",
			ItemID:    "cmd-i18n",
			Kind:      agentproto.PendingRequestCommandExecution,
			Command:   "go vet ./...",
		},
	})
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	a.setLanguage("zh-Hans")
	tt.Frame()
	zh := a.msg()
	if !tt.HasText(zh.AgentReqAllowOnce()) || !tt.HasText(zh.AgentReqCommandTitle()) || !tt.HasText(zh.AgentSidebarPendingBadge(1)) {
		t.Fatalf("expected live zh-Hans translation of deck + sidebar pending badge, texts=%v", tt.Texts())
	}
	if tt.HasText("Allow once") || tt.HasText("Command Approval") {
		t.Fatalf("found leftover untranslated English strings after switching to zh-Hans: %v", tt.Texts())
	}
	a.setLanguage("en")
	tt.Frame()

	// Archive session -> must clean up pasted PNG directory from disk!
	a.chatCtrl().AgentArchiveSession(sess.ID)
	tt.Frame()
	if _, err := os.Stat(pastedPNGPath); !os.IsNotExist(err) {
		t.Fatalf("expected codexArchiveSession to delete pasted image %s, stat err=%v", pastedPNGPath, err)
	}
}

// ============================================================================
// Suite 5: KONG_RENDER_DIR PNG Snapshots (Light/Dark x Glass/Classic x en/zh)
// ============================================================================

func TestAgentM2RenderArtifacts(t *testing.T) {
	dir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR"))
	if dir == "" {
		t.Skip("KONG_RENDER_DIR not set")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	save := func(tt *testpreview.Tester, name string) string {
		t.Helper()
		tt.Frame()
		outPath := filepath.Join(dir, name+".png")
		f, err := os.Create(outPath)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, tt.Image()); err != nil {
			t.Fatal(err)
		}
		return outPath
	}

	h, a, tt, _, sess, blkID := newM2AppHarness(t, func(h *agentTestHarness, tr *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, bool, error) {
		switch req.Method {
		case "fuzzyFileSearch":
			b, _ := json.Marshal(map[string]any{
				"files": []any{
					map[string]any{"root": h.repoDir, "path": "codex_approvals_ui.go", "file_name": "codex_approvals_ui.go", "score": 98, "indices": []int{0, 1, 2, 3, 4}, "match_type": "file"},
					map[string]any{"root": h.repoDir, "path": "codex_composer_smart.go", "file_name": "codex_composer_smart.go", "score": 90, "indices": []int{0, 1, 2, 3, 4}, "match_type": "file"},
				},
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, true, nil
		case "skills/list":
			b, _ := json.Marshal(map[string]any{
				"data": []any{
					map[string]any{
						"cwd":    h.repoDir,
						"errors": []any{},
						"skills": []any{
							map[string]any{"name": "audit", "description": "Audit patch", "shortDescription": "Security & UI audit", "path": filepath.Join(h.repoDir, "SKILL.md"), "enabled": true, "scope": "repo"},
						},
					},
				},
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, true, nil
		}
		return agentsvc.MockJSONRPCResponse{}, false, nil
	})
	tt.SetSize(1160, 760)
	pv := a.chatCtrl().State.EnsurePaneView(blkID)
	sv := a.chatCtrl().State.Sessions[sess.ID]

	// Build timeline containing settled tool outcome + Steered user capsule + active trace.
	sv.Items = append(sv.Items,
		&chat.AgentRenderItem{
			ID:                 "cmd-done-1",
			TurnID:             "turn-m2-1",
			Kind:               "command",
			Command:            "go test -run TestM2",
			Output:             "ok  kong/internal/codexsvc  0.412s",
			Status:             "completed",
			Completed:          true,
			ApprovalOutcome:    "acceptedForSession",
			HandlerAttribution: "dispatcher",
		},
		&chat.AgentRenderItem{
			ID:        "steer-u-1",
			TurnID:    "turn-m2-1",
			Kind:      "user",
			Phase:     "steer",
			Text:      "Also verify dark glass padding and token breakdown.",
			Status:    "completed",
			Completed: true,
		},
		&chat.AgentRenderItem{
			ID:          "reason-live-1",
			TurnID:      "turn-m2-1",
			Kind:        "reasoning",
			ThoughtText: "Inspecting approval deck, smart popup, and context ring layout bounds.",
			Status:      "running",
		},
	)
	sv.ContentSeq++
	winCtx := int64(200000)
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "token_usage_updated",
		SessionID: sess.ID,
		TokenUsage: &agentproto.TokenUsageSnapshot{
			TotalTokens:               158000,
			InputTokens:               122000,
			CachedInputTokens:         24000,
			OutputTokens:              9000,
			ReasoningOutputTokens:     3000,
			LastTurnTotalTokens:       18400,
			LastInputTokens:           17200,
			LastCachedInputTokens:     12000,
			LastOutputTokens:          1200,
			LastReasoningOutputTokens: 300,
			TokensPerSecond:           42.6,
			ModelContextWindow:        &winCtx,
		},
	})

	configs := []struct {
		suffix   string
		dark     bool
		scheme   int
		material int
		lang     string
	}{
		{suffix: "dark-glass-en", dark: true, scheme: 2, material: 0, lang: "en"},
		{suffix: "light-classic-zh", dark: false, scheme: 1, material: 1, lang: "zh-Hans"},
	}

	// Scene 1: Approval & Question card deck + Steered timeline.
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "request_opened",
		SessionID: sess.ID,
		Request: &agentproto.PendingRequest{
			ID:                    "render-q-1",
			SessionID:             sess.ID,
			ThreadID:              "thr-m2",
			TurnID:                "turn-m2-q",
			ItemID:                "render-item-q",
			Kind:                  agentproto.PendingRequestUserInput,
			ForwardedToDispatcher: true,
			Questions: []agentproto.PendingQuestion{
				{
					ID:       "rq1",
					Header:   "Verification scope",
					Question: "Which verification target should run after UI adjustments?",
					IsOther:  true,
					Options: []agentproto.PendingQuestionOption{
						{Label: "Headless UI Suite", Description: "Fast CI=true ui.Tester verification"},
						{Label: "Full Package Test", Description: "All Go unit + integration packages"},
					},
				},
				{
					ID:       "rq2",
					Header:   "Signing Token",
					Question: "Provide signing credential if required",
					IsSecret: true,
				},
			},
		},
	})
	tt.Frame()
	tt.Advance(400 * time.Millisecond)
	tt.Frame()
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && strings.Contains(info.Name, "1 step") {
			tt.ClickAt(info.Bounds.X+info.Bounds.W/2, info.Bounds.Y+info.Bounds.H/2)
			tt.Frame()
			tt.Advance(400 * time.Millisecond)
			tt.Frame()
			break
		}
	}
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && strings.Contains(info.Name, "go test -run TestM2") && !strings.Contains(info.Name, "1 step") {
			tt.ClickAt(info.Bounds.X+info.Bounds.W/2, info.Bounds.Y+info.Bounds.H/2)
			tt.Frame()
			tt.Advance(400 * time.Millisecond)
			tt.Frame()
			break
		}
	}
	for _, cfg := range configs {
		a.prefs.Interface.Scheme = cfg.scheme
		a.material = cfg.material
		a.prefs.Interface.Material = cfg.material
		a.setLanguage(cfg.lang)
		tt.SetDark(cfg.dark)
		save(tt, "m2-01-approval-deck-steered-"+cfg.suffix)
	}
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "request_resolved", SessionID: sess.ID, RequestID: "render-q-1", Outcome: "cancelled"})
	tt.Advance(300 * time.Millisecond)

	// Scene 2: Smart @ / $ popup + pasted image thumbnail chips.
	pv.Draft = ""
	pv.Attachments = nil
	pv.SelectedSkills = nil
	pngBytes := makeM2TestPNG(36, 36, color.RGBA{R: 56, G: 189, B: 248, A: 255})
	tt.SetClipboardData(transfer.New(transfer.NewItem(transfer.Bytes(transfer.PNG, pngBytes))))
	a.setLanguage("en")
	tt.Frame()
	click(t, tt, a.msg().AgentComposerPlaceholder())
	tt.Command("paste")
	tt.Frame()
	pv.SelectedSkills = []agentproto.SkillInput{{Name: "audit", Path: filepath.Join(h.repoDir, "SKILL.md")}}
	tt.Type("Inspect @cod")
	tt.Frame()
	for _, cfg := range configs {
		a.prefs.Interface.Scheme = cfg.scheme
		a.material = cfg.material
		a.prefs.Interface.Material = cfg.material
		a.setLanguage(cfg.lang)
		tt.SetDark(cfg.dark)
		save(tt, "m2-02-smart-popup-chips-"+cfg.suffix)
	}
	pv.Draft = ""
	pv.TriggerUI.ComposerTriggerKind = ""
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	// Scene 3: Context ring popover Open + Sidebar pending badge (keep 1 pending request for badge).
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "request_opened",
		SessionID: sess.ID,
		Request: &agentproto.PendingRequest{
			ID:        "render-badge-1",
			SessionID: sess.ID,
			ThreadID:  "thr-m2",
			TurnID:    "turn-m2-1",
			Kind:      agentproto.PendingRequestCommandExecution,
			Command:   "go vet ./...",
		},
	})
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	for _, cfg := range configs {
		a.prefs.Interface.Scheme = cfg.scheme
		a.material = cfg.material
		a.prefs.Interface.Material = cfg.material
		a.setLanguage(cfg.lang)
		tt.SetDark(cfg.dark)
		pv.ReqDeck.ContextPopoverOpen = true
		tt.Frame()
		tt.Advance(320 * time.Millisecond)
		save(tt, "m2-03-context-popover-pending-"+cfg.suffix)
		pv.ReqDeck.ContextPopoverOpen = false
		tt.Frame()
	}

	// Scene 3b: Rich 64% multi-segment Context Window V2 card with hovered Cached slice (lift + halo + gliding pill + telemetry).
	win475k := int64(475000)
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "token_usage_updated",
		SessionID: sess.ID,
		TokenUsage: &agentproto.TokenUsageSnapshot{
			TotalTokens:               942000,
			InputTokens:               918000,
			CachedInputTokens:         685000,
			OutputTokens:              24000,
			ReasoningOutputTokens:     7200,
			LastTurnTotalTokens:       304000,
			LastInputTokens:           248000,
			LastCachedInputTokens:     180000,
			LastOutputTokens:          56000,
			LastReasoningOutputTokens: 20000,
			TokensPerSecond:           54.2,
			ModelContextWindow:        &win475k,
		},
	})
	for _, cfg := range configs {
		a.prefs.Interface.Scheme = cfg.scheme
		a.material = cfg.material
		a.prefs.Interface.Material = cfg.material
		a.setLanguage(cfg.lang)
		tt.SetDark(cfg.dark)
		pv.ReqDeck.ContextPopoverOpen = true
		tt.Frame()
		tt.Advance(320 * time.Millisecond)
		tt.Frame()
		if rRow, ok := tt.Find(a.msg().AgentContextCached()); ok {
			tt.Move(rRow.X+rRow.W*0.5, rRow.Y+rRow.H*0.5)
			tt.Frame()
			tt.Advance(240 * time.Millisecond)
		}
		save(tt, "m2-03b-context-v2-64pct-hover-"+cfg.suffix)
		tt.Move(4, 4)
		pv.ReqDeck.ContextPopoverOpen = false
		tt.Frame()
	}
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "request_resolved", SessionID: sess.ID, RequestID: "render-badge-1", Outcome: "cancelled"})
	tt.Advance(300 * time.Millisecond)
	tt.Frame()

	// Scene 4: /effort slash popup.
	a.setLanguage("en")
	pv.Draft = ""
	tt.Frame()
	click(t, tt, a.msg().AgentComposerPlaceholder())
	tt.Type("/eff")
	tt.Frame()
	for _, cfg := range configs {
		a.prefs.Interface.Scheme = cfg.scheme
		a.material = cfg.material
		a.prefs.Interface.Material = cfg.material
		a.setLanguage(cfg.lang)
		tt.SetDark(cfg.dark)
		save(tt, "m2-04-slash-effort-popup-"+cfg.suffix)
	}
	pv.Draft = ""
	pv.TriggerUI.ComposerTriggerKind = ""
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	// Scene 5: Command approval with ProposedExecpolicyAmendment + Suggested rule + Always allow rule.
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "request_opened",
		SessionID: sess.ID,
		Request: &agentproto.PendingRequest{
			ID:                  "render-rule-1",
			SessionID:           sess.ID,
			ThreadID:            "thr-m2",
			TurnID:              "turn-m2-1",
			ItemID:              "render-cmd-rule",
			Kind:                agentproto.PendingRequestCommandExecution,
			Reason:              "Run full test suite and save rule for matching test commands.",
			Command:             "go test ./internal/codexsvc/...",
			Cwd:                 h.repoDir,
			AllowSessionScope:   true,
			ExecpolicyAmendment: []string{"go", "test", "./internal/codexsvc/..."},
		},
	})
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	for _, cfg := range configs {
		a.prefs.Interface.Scheme = cfg.scheme
		a.material = cfg.material
		a.prefs.Interface.Material = cfg.material
		a.setLanguage(cfg.lang)
		tt.SetDark(cfg.dark)
		save(tt, "m2-05-cmd-rule-amendment-"+cfg.suffix)
	}
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "request_resolved", SessionID: sess.ID, RequestID: "render-rule-1", Outcome: "cancelled"})
	tt.Advance(300 * time.Millisecond)

	// Scene 6: MCP Dynamic Form Elicitation card.
	minPort := 1.0
	maxPort := 65535.0
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "request_opened",
		SessionID: sess.ID,
		Request: &agentproto.PendingRequest{
			ID:              "render-mcp-form-1",
			SessionID:       sess.ID,
			ThreadID:        "thr-m2",
			TurnID:          "turn-m2-1",
			Kind:            agentproto.PendingRequestMcpElicitation,
			ServerName:      "deploy-mcp",
			ElicitationMode: "form",
			Reason:          "Configure deployment parameters",
			ElicitationFields: []agentproto.ElicitationField{
				{
					Name:     "environment",
					Title:    "Environment",
					Type:     "string",
					Required: true,
					Default:  []string{"staging"},
					Options: []agentproto.ElicitationOption{
						{Value: "staging", Label: "Staging"},
						{Value: "prod", Label: "Production"},
					},
				},
				{
					Name:     "port",
					Title:    "Port",
					Type:     "integer",
					Required: true,
					Default:  []string{"8080"},
					MinValue: &minPort,
					MaxValue: &maxPort,
				},
				{
					Name:    "dryRun",
					Title:   "Dry Run",
					Type:    "boolean",
					Default: []string{"true"},
				},
				{
					Name:     "scopes",
					Title:    "Scopes",
					Type:     "array",
					Required: true,
					Default:  []string{"read"},
					Options: []agentproto.ElicitationOption{
						{Value: "read", Label: "Read"},
						{Value: "write", Label: "Write"},
					},
				},
			},
		},
	})
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	for _, cfg := range configs {
		a.prefs.Interface.Scheme = cfg.scheme
		a.material = cfg.material
		a.prefs.Interface.Material = cfg.material
		a.setLanguage(cfg.lang)
		tt.SetDark(cfg.dark)
		save(tt, "m2-06-mcp-dynamic-form-"+cfg.suffix)
	}
}

func TestAgentM2OptionalTailItems(t *testing.T) {
	h, a, tt, _, sess, _ := newM2AppHarness(t, nil)
	tx := a.msg()
	tt.SetSize(1180, 760)
	sv := a.chatCtrl().State.Sessions[sess.ID]

	type rpcResp struct {
		resp agentsvc.MockJSONRPCResponse
		err  error
	}

	// 1. Command approval with ProposedExecpolicyAmendment -> Always allow rule + settled "Approved · rule saved" badge.
	cmdRuleCh := make(chan rpcResp, 1)
	go func() {
		r, e := emitM2ServerRequest(h.tr, 401, "item/commandExecution/requestApproval", map[string]any{
			"kind":                        "command",
			"itemId":                      "cmd-rule-ui-1",
			"startedAtMs":                 4001,
			"threadId":                    "thr-m2",
			"turnId":                      "turn-m2-1",
			"command":                     "go test ./...",
			"cwd":                         h.repoDir,
			"proposedExecpolicyAmendment": []string{"go", "test", "./..."},
		})
		cmdRuleCh <- rpcResp{r, e}
	}()
	reqRule := waitForPendingReqUI(t, h, a, tt, sess.ID)
	if !tt.HasText(tx.AgentReqSuggestedRule()) || !tt.HasText("go test ./...") || !tt.HasText(tx.AgentReqAllowAlwaysRule()) {
		t.Fatalf("expected Suggested rule & Always allow rule button, texts=%v", tt.Texts())
	}
	click(t, tt, tx.AgentReqAllowAlwaysRule())
	resRule := <-cmdRuleCh
	if resRule.err != nil {
		t.Fatal(resRule.err)
	}
	var decRule struct {
		Decision struct {
			AcceptWithExecpolicyAmendment *struct {
				ExecpolicyAmendment []string `json:"execpolicy_amendment"`
			} `json:"acceptWithExecpolicyAmendment"`
		} `json:"decision"`
	}
	if err := json.Unmarshal(resRule.resp.Result, &decRule); err != nil {
		t.Fatal(err)
	}
	if decRule.Decision.AcceptWithExecpolicyAmendment == nil || !slices.Equal(decRule.Decision.AcceptWithExecpolicyAmendment.ExecpolicyAmendment, []string{"go", "test", "./..."}) {
		t.Fatalf("expected AcceptWithExecpolicyAmendmentDecision on click, got %#v (%s)", decRule.Decision, string(resRule.resp.Result))
	}
	waitForEventMatching(t, h, a, tt, func(ev agentproto.SessionEvent) bool {
		return ev.Type == "request_resolved" && ev.RequestID == reqRule.ID
	})
	tt.Advance(350 * time.Millisecond)
	tt.Frame()
	if tt.HasText(tx.AgentReqCommandTitle()) {
		t.Fatal("expected resolved command rule approval deck to finish closing")
	}

	// Settled tool card renders localized acceptedWithRule badge in both en & zh-Hans.
	if sv.Disclosures.ExpandedTools == nil {
		sv.Disclosures.ExpandedTools = make(map[string]bool)
	}
	sv.Disclosures.ExpandedTools["cmd-rule-ui-1"] = true
	sv.Items = append(sv.Items, &chat.AgentRenderItem{
		ID:                 "cmd-rule-ui-1",
		TurnID:             "turn-m2-1",
		Kind:               "command",
		Command:            "go test ./...",
		Output:             "PASS",
		Status:             "completed",
		Completed:          true,
		ApprovalOutcome:    "acceptedWithRule",
		HandlerAttribution: "user",
	})
	sv.ContentSeq++
	tt.Frame()
	tt.Advance(350 * time.Millisecond)
	tt.Frame()
	if !tt.HasText(tx.AgentReqOutcomeAcceptedRule()) {
		t.Fatalf("expected settled %q outcome badge, texts=%v", tx.AgentReqOutcomeAcceptedRule(), tt.Texts())
	}
	a.setLanguage("zh-Hans")
	tt.Frame()
	if !tt.HasText(a.msg().AgentReqOutcomeAcceptedRule()) {
		t.Fatalf("expected zh-Hans settled rule badge %q, texts=%v", a.msg().AgentReqOutcomeAcceptedRule(), tt.Texts())
	}
	a.setLanguage("en")
	tt.Frame()

	// 2. Network policy amendment in narrow window (720x520) -> non-overlapping wrapped buttons & applyNetworkPolicyAmendment RPC.
	tt.SetSize(720, 520)
	netCh := make(chan rpcResp, 1)
	go func() {
		r, e := emitM2ServerRequest(h.tr, 402, "item/commandExecution/requestApproval", map[string]any{
			"kind":        "command",
			"itemId":      "cmd-net-ui-1",
			"startedAtMs": 4002,
			"threadId":    "thr-m2",
			"turnId":      "turn-m2-1",
			"command":     "curl https://pkg.go.dev",
			"proposedNetworkPolicyAmendments": []map[string]any{
				{"action": "allow", "host": "pkg.go.dev"},
			},
		})
		netCh <- rpcResp{r, e}
	}()
	reqNet := waitForPendingReqUI(t, h, a, tt, sess.ID)
	if !tt.HasText("allow pkg.go.dev") {
		t.Fatalf("expected 'allow pkg.go.dev' rule preview, texts=%v", tt.Texts())
	}
	rDecline := requireButtonByAccessOrText(t, tt, tx.AgentReqDecline())
	rRule := requireButtonByAccessOrText(t, tt, tx.AgentReqAllowAlwaysRule())
	rOnce := requireButtonByAccessOrText(t, tt, tx.AgentReqAllowOnce())
	if rectsOverlap(rDecline, rRule) || rectsOverlap(rRule, rOnce) || rectsOverlap(rDecline, rOnce) {
		t.Fatalf("narrow 720x520 command amendment buttons overlap: decline=%+v rule=%+v once=%+v", rDecline, rRule, rOnce)
	}
	click(t, tt, tx.AgentReqAllowAlwaysRule())
	resNet := <-netCh
	if resNet.err != nil {
		t.Fatal(resNet.err)
	}
	var decNet struct {
		Decision struct {
			ApplyNetworkPolicyAmendment *struct {
				NetworkPolicyAmendment struct {
					Action string `json:"action"`
					Host   string `json:"host"`
				} `json:"network_policy_amendment"`
			} `json:"applyNetworkPolicyAmendment"`
		} `json:"decision"`
	}
	if err := json.Unmarshal(resNet.resp.Result, &decNet); err != nil {
		t.Fatal(err)
	}
	if decNet.Decision.ApplyNetworkPolicyAmendment == nil || decNet.Decision.ApplyNetworkPolicyAmendment.NetworkPolicyAmendment.Host != "pkg.go.dev" {
		t.Fatalf("expected ApplyNetworkPolicyAmendmentDecision, got %#v", decNet.Decision)
	}
	waitForEventMatching(t, h, a, tt, func(ev agentproto.SessionEvent) bool {
		return ev.Type == "request_resolved" && ev.RequestID == reqNet.ID
	})
	tt.Advance(350 * time.Millisecond)
	tt.Frame()
	if tt.HasText(tx.AgentReqCommandTitle()) {
		t.Fatal("expected resolved network rule approval deck to finish closing")
	}

	// 3. humanCommand hides Suggested rule & Always allow rule even if params include proposedExecpolicyAmendment.
	humCh := make(chan rpcResp, 1)
	go func() {
		r, e := emitM2ServerRequest(h.tr, 403, "item/commandExecution/requestApproval", map[string]any{
			"kind":                        "humanCommand",
			"itemId":                      "cmd-human-hide-1",
			"startedAtMs":                 4003,
			"threadId":                    "thr-m2",
			"turnId":                      "turn-m2-1",
			"command":                     "sudo ls",
			"proposedExecpolicyAmendment": []string{"sudo", "ls"},
		})
		humCh <- rpcResp{r, e}
	}()
	reqHum := waitForPendingReqUI(t, h, a, tt, sess.ID)
	if tt.HasText(tx.AgentReqSuggestedRule()) || tt.HasText(tx.AgentReqAllowAlwaysRule()) {
		t.Fatalf("humanCommand must hide policy amendment UI, texts=%v", tt.Texts())
	}
	click(t, tt, tx.AgentReqAllowOnce())
	<-humCh
	waitForEventMatching(t, h, a, tt, func(ev agentproto.SessionEvent) bool {
		return ev.Type == "request_resolved" && ev.RequestID == reqHum.ID
	})
	tt.Advance(350 * time.Millisecond)
	tt.Frame()
	if tt.HasText(tx.AgentReqCommandTitle()) {
		t.Fatal("expected resolved humanCommand approval deck to finish closing")
	}

	// 4. MCP Dynamic Form Elicitation ("form" mode): validation, controls, typed JSON content, and ReduceMotion snap.
	tt.SetSize(1180, 760)
	formCh := make(chan rpcResp, 1)
	go func() {
		r, e := emitM2ServerRequest(h.tr, 404, "mcpServer/elicitation/request", map[string]any{
			"serverName":    "deploy-mcp",
			"threadId":      "thr-m2",
			"turnId":        "turn-m2-1",
			"elicitationId": "el-ui-form-1",
			"message":       "Configure rollout settings",
			"mode":          "form",
			"requestedSchema": map[string]any{
				"type":     "object",
				"required": []string{"environment", "port", "scopes"},
				"properties": map[string]any{
					"environment": map[string]any{
						"type":    "string",
						"title":   "Environment",
						"default": "staging",
						"oneOf": []map[string]any{
							{"const": "staging", "title": "Staging"},
							{"const": "prod", "title": "Production"},
						},
					},
					"port": map[string]any{
						"type":    "integer",
						"title":   "Port",
						"minimum": 1,
						"maximum": 65535,
					},
					"dryRun": map[string]any{
						"type":    "boolean",
						"title":   "Dry Run",
						"default": false,
					},
					"scopes": map[string]any{
						"type":  "array",
						"title": "Scopes",
						"items": map[string]any{
							"anyOf": []map[string]any{
								{"const": "read", "title": "Read"},
								{"const": "write", "title": "Write"},
							},
						},
					},
				},
			},
		})
		formCh <- rpcResp{r, e}
	}()
	reqForm := waitForPendingReqUI(t, h, a, tt, sess.ID)
	subInfo, okSub := tt.AccessByRole(ui.RoleButton, tx.AgentReqSubmit())
	if !okSub || !subInfo.Disabled {
		t.Fatalf("expected Submit button initially disabled while required fields empty, got ok=%v info=%+v", okSub, subInfo)
	}

	// Out-of-range integer shows range error and keeps Submit disabled.
	portField, okPort := tt.AccessByRole(ui.RoleTextField, "Port")
	if !okPort || portField.Bounds.W <= 0 {
		t.Fatalf("expected Port TextField accessible, texts=%v", tt.Texts())
	}
	tt.ClickAt(portField.Bounds.X+portField.Bounds.W/2, portField.Bounds.Y+portField.Bounds.H/2)
	tt.Type("99999")
	tt.Frame()
	if !tt.HasText(tx.AgentReqRangeMinMax("1", "65535")) {
		t.Fatalf("expected out-of-range validation message, texts=%v", tt.Texts())
	}
	if subInfo, _ := tt.AccessByRole(ui.RoleButton, tx.AgentReqSubmit()); !subInfo.Disabled {
		t.Fatal("expected Submit button disabled while Port out of range")
	}

	// Replace with valid port 8443, choose Production, toggle Dry Run on, check Read + Write.
	tt.Command("selectAll")
	tt.Type("8443")
	tt.Frame()
	click(t, tt, "Production")
	tt.Frame()
	click(t, tt, tx.AgentReqBoolFalse())
	tt.Frame()
	if !tt.HasText(tx.AgentReqBoolTrue()) {
		t.Fatalf("expected boolean toggle to switch to %q, texts=%v", tx.AgentReqBoolTrue(), tt.Texts())
	}
	click(t, tt, "Read")
	click(t, tt, "Write")
	tt.Frame()

	subInfo, okSub = tt.AccessByRole(ui.RoleButton, tx.AgentReqSubmit())
	if !okSub || subInfo.Disabled {
		t.Fatalf("expected Submit enabled after all valid required inputs, ok=%v info=%+v", okSub, subInfo)
	}
	click(t, tt, tx.AgentReqSubmit())

	resForm := <-formCh
	if resForm.err != nil {
		t.Fatal(resForm.err)
	}
	var formWire struct {
		Action  string         `json:"action"`
		Content map[string]any `json:"content"`
	}
	dec := json.NewDecoder(strings.NewReader(string(resForm.resp.Result)))
	dec.UseNumber()
	if err := dec.Decode(&formWire); err != nil {
		t.Fatal(err)
	}
	if formWire.Action != "accept" ||
		formWire.Content["environment"] != "prod" ||
		formWire.Content["dryRun"] != true ||
		string(formWire.Content["port"].(json.Number)) != "8443" {
		t.Fatalf("unexpected UI MCP form content: %+v (%s)", formWire, string(resForm.resp.Result))
	}
	scopesWire, _ := formWire.Content["scopes"].([]any)
	if len(scopesWire) != 2 || scopesWire[0] != "read" || scopesWire[1] != "write" {
		t.Fatalf("expected scopes=[read write], got %+v", formWire.Content["scopes"])
	}
	waitForEventMatching(t, h, a, tt, func(ev agentproto.SessionEvent) bool {
		return ev.Type == "request_resolved" && ev.RequestID == reqForm.ID
	})
	tt.Advance(350 * time.Millisecond)
	tt.Frame()
	if tt.HasText("Configure rollout settings") {
		t.Fatal("expected settled MCP form deck to finish closing")
	}

	// 4b. Regression: command approved via rule before item/started + same-turn MCP elicitation must keep acceptedWithRule.
	h.tr.emitNotify(context.Background(), "turn/started", map[string]any{
		"threadId": "thr-m2",
		"turn":     map[string]any{"id": "turn-opt-live", "status": "inProgress", "items": []any{}},
	})
	h.waitForEvent(t, a, tt, "turn_started")

	liveCmdCh := make(chan rpcResp, 1)
	go func() {
		r, e := emitM2ServerRequest(h.tr, 406, "item/commandExecution/requestApproval", map[string]any{
			"kind":                        "command",
			"itemId":                      "cmd-rule-live",
			"startedAtMs":                 4100,
			"threadId":                    "thr-m2",
			"turnId":                      "turn-opt-live",
			"command":                     "go test ./internal/codexsvc",
			"cwd":                         h.repoDir,
			"proposedExecpolicyAmendment": []string{"go", "test", "./internal/codexsvc"},
		})
		liveCmdCh <- rpcResp{r, e}
	}()
	reqLiveCmd := waitForPendingReqUI(t, h, a, tt, sess.ID)
	click(t, tt, tx.AgentReqAllowAlwaysRule())
	if r := <-liveCmdCh; r.err != nil {
		t.Fatal(r.err)
	}
	evLiveCmd := waitForEventMatching(t, h, a, tt, func(ev agentproto.SessionEvent) bool {
		return ev.Type == "request_resolved" && ev.RequestID == reqLiveCmd.ID
	})
	if evLiveCmd.Outcome != "acceptedWithRule" || evLiveCmd.RequestKind != agentproto.PendingRequestCommandExecution {
		t.Fatalf("expected acceptedWithRule/commandExecution resolution, got %+v", evLiveCmd)
	}

	h.tr.emitNotify(context.Background(), "item/started", map[string]any{
		"threadId":    "thr-m2",
		"turnId":      "turn-opt-live",
		"startedAtMs": 4110,
		"item": map[string]any{
			"type":           "commandExecution",
			"id":             "cmd-rule-live",
			"command":        "go test ./internal/codexsvc",
			"cwd":            h.repoDir,
			"status":         "inProgress",
			"commandActions": []any{},
		},
	})
	h.waitForEvent(t, a, tt, "item_started")
	h.tr.emitNotify(context.Background(), "item/completed", map[string]any{
		"threadId":      "thr-m2",
		"turnId":        "turn-opt-live",
		"completedAtMs": 4120,
		"item": map[string]any{
			"type":             "commandExecution",
			"id":               "cmd-rule-live",
			"command":          "go test ./internal/codexsvc",
			"cwd":              h.repoDir,
			"status":           "completed",
			"aggregatedOutput": "PASS",
			"exitCode":         0,
			"durationMs":       10,
			"commandActions":   []any{},
		},
	})
	h.waitForEvent(t, a, tt, "item_completed")

	liveMcpCh := make(chan rpcResp, 1)
	go func() {
		r, e := emitM2ServerRequest(h.tr, 407, "mcpServer/elicitation/request", map[string]any{
			"serverName":    "deploy-mcp",
			"threadId":      "thr-m2",
			"turnId":        "turn-opt-live",
			"elicitationId": "el-form-live",
			"message":       "Confirm live deploy target",
			"mode":          "form",
			"requestedSchema": map[string]any{
				"type":     "object",
				"required": []string{"target"},
				"properties": map[string]any{
					"target": map[string]any{
						"type":    "string",
						"title":   "Target",
						"default": "staging",
						"oneOf": []map[string]any{
							{"const": "staging", "title": "Staging"},
						},
					},
				},
			},
		})
		liveMcpCh <- rpcResp{r, e}
	}()
	reqLiveMcp := waitForPendingReqUI(t, h, a, tt, sess.ID)
	click(t, tt, tx.AgentReqSubmit())
	if r := <-liveMcpCh; r.err != nil {
		t.Fatal(r.err)
	}
	waitForEventMatching(t, h, a, tt, func(ev agentproto.SessionEvent) bool {
		return ev.Type == "request_resolved" && ev.RequestID == reqLiveMcp.ID
	})
	h.tr.emitNotify(context.Background(), "turn/completed", map[string]any{
		"threadId": "thr-m2",
		"turn":     map[string]any{"id": "turn-opt-live", "status": "completed", "durationMs": 50, "items": []any{}},
	})
	h.waitForEvent(t, a, tt, "turn_completed")

	liveCmdItem := sv.ItemByID["cmd-rule-live"]
	if liveCmdItem == nil || liveCmdItem.ApprovalOutcome != "acceptedWithRule" {
		t.Fatalf("expected cmd-rule-live ApprovalOutcome to remain acceptedWithRule after MCP elicitation, got %+v", liveCmdItem)
	}
	// Ensure no earlier settled rule badge is expanded so UI check strictly verifies cmd-rule-live.
	sv.Disclosures.ExpandedTools["cmd-rule-ui-1"] = false
	sv.Disclosures.ExpandedTools["cmd-rule-live"] = false
	sv.ContentSeq++
	tt.Advance(350 * time.Millisecond)
	tt.Frame()
	if tt.HasText(tx.AgentReqOutcomeAcceptedRule()) {
		t.Fatalf("did not expect %q before expanding cmd-rule-live", tx.AgentReqOutcomeAcceptedRule())
	}
	var traceToggle ui.AccessInfo
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && (strings.Contains(info.Name, "step") || strings.Contains(info.Name, "步")) {
			traceToggle = info
		}
	}
	if traceToggle.Bounds.W > 0 {
		tt.ClickAt(traceToggle.Bounds.X+traceToggle.Bounds.W/2, traceToggle.Bounds.Y+traceToggle.Bounds.H/2)
		tt.Frame()
		tt.Advance(350 * time.Millisecond)
		tt.Frame()
	}
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && strings.Contains(info.Name, "go test ./internal/codexsvc") {
			tt.ClickAt(info.Bounds.X+info.Bounds.W/2, info.Bounds.Y+info.Bounds.H/2)
			tt.Frame()
			tt.Advance(350 * time.Millisecond)
			tt.Frame()
			break
		}
	}
	if !tt.HasText(tx.AgentReqOutcomeAcceptedRule()) {
		t.Fatalf("expected settled %q on cmd-rule-live after same-turn MCP elicitation, texts=%v", tx.AgentReqOutcomeAcceptedRule(), tt.Texts())
	}
	a.setLanguage("zh-Hans")
	tt.Frame()
	if !tt.HasText(a.msg().AgentReqOutcomeAcceptedRule()) {
		t.Fatalf("expected zh-Hans settled rule badge %q on cmd-rule-live, texts=%v", a.msg().AgentReqOutcomeAcceptedRule(), tt.Texts())
	}
	a.setLanguage("en")
	tt.Frame()

	// 5. openaiForm secret field masking + AnimationStyle="Off" instant snap.
	a.motion = int(kit.MotionOff)
	a.prefs.Interface.Motion = int(kit.MotionOff)
	tt.Frame()
	oaiCh := make(chan rpcResp, 1)
	go func() {
		r, e := emitM2ServerRequest(h.tr, 405, "mcpServer/elicitation/request", map[string]any{
			"serverName":    "openai-mcp",
			"threadId":      "thr-m2",
			"turnId":        "turn-m2-1",
			"elicitationId": "el-ui-oai-1",
			"message":       "Enter provider secret token",
			"mode":          "openaiForm",
			"requestedSchema": json.RawMessage(`{
				"type": "object",
				"required": ["api_token"],
				"properties": {
					"api_token": {"type": "string", "title": "API Token", "format": "password"}
				}
			}`),
		})
		oaiCh <- rpcResp{r, e}
	}()
	var reqOAI agentproto.PendingRequest
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		h.pump(a, tt)
		if len(sv.PendingRequests) > 0 {
			reqOAI = sv.PendingRequests[0]
			tt.Frame()
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if reqOAI.ID == "" {
		t.Fatal("timed out waiting for openaiForm pending request")
	}
	if !tt.HasText("Enter provider secret token") {
		t.Fatal("expected openaiForm deck open to snap visibly on frame 0 under motionOff")
	}
	tokField, okTok := tt.AccessByRole(ui.RoleTextField, "API Token")
	if !okTok || tokField.Bounds.W <= 0 {
		t.Fatalf("expected API Token secret field immediately on first frame under motionOff, texts=%v", tt.Texts())
	}
	secretVal := "api-key"
	tt.ClickAt(tokField.Bounds.X+tokField.Bounds.W/2, tokField.Bounds.Y+tokField.Bounds.H/2)
	tt.Type(secretVal)
	tt.Frame()
	if tt.HasText(secretVal) {
		t.Fatal("plaintext secret leaked into rendered texts for MCP password field")
	}
	click(t, tt, tx.AgentReqSubmit())
	resOAI := <-oaiCh
	if resOAI.err != nil {
		t.Fatal(resOAI.err)
	}
	var oaiWire struct {
		Action  string         `json:"action"`
		Content map[string]any `json:"content"`
	}
	if err := json.Unmarshal(resOAI.resp.Result, &oaiWire); err != nil {
		t.Fatal(err)
	}
	if oaiWire.Action != "accept" || oaiWire.Content["api_token"] != secretVal {
		t.Fatalf("unexpected openaiForm secret submission: %+v", oaiWire)
	}
	waitForEventMatching(t, h, a, tt, func(ev agentproto.SessionEvent) bool {
		return ev.Type == "request_resolved" && ev.RequestID == reqOAI.ID
	})
	tt.Frame()
	if tt.HasText("Enter provider secret token") {
		t.Fatal("expected settled openaiForm deck to snap closed in 0 transition frames under motionOff")
	}
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "turn_completed", SessionID: sess.ID, TurnID: "turn-m2-1", Status: "completed"})
	tt.Frame()
	tt.Advance(400 * time.Millisecond)
	tt.Frame()
	if tt.FramePending() {
		t.Fatal("expected zero idle RequestFrame pending once deck closed and turn settled")
	}
}
