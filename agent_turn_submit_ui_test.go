package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"kong/internal/agentproto"
	chat "kong/internal/ui/chat"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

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
	tt.Resize(1120, 740)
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

	tx := a.tx()
	type rpcResp struct {
		resp agentsvc.MockJSONRPCResponse
		err  error
	}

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
					tt.ClickAt(ui.Point{X: info.Bounds.X + info.Bounds.W/2, Y: info.Bounds.Y + info.Bounds.H/2})
					tt.Advance(250 * time.Millisecond)
					tt.Frame()
					break
				}
			}
		}
		for _, info := range tt.AccessAll() {
			if info.Role == ui.RoleButton && strings.Contains(info.Name, "npm test") && !strings.Contains(info.Name, "step") && !strings.Contains(info.Name, "步") {
				tt.ClickAt(ui.Point{X: info.Bounds.X + info.Bounds.W/2, Y: info.Bounds.Y + info.Bounds.H/2})
				tt.Advance(250 * time.Millisecond)
				tt.Frame()
				break
			}
		}
	}
	if !tt.HasText(tx.AgentReqOutcomeAccepted()) || !tt.HasText(tx.AgentReqAttrByUser()) {
		t.Fatalf("expected settled outcome pill (%q + %q) on tool card, texts=%v", tx.AgentReqOutcomeAccepted(), tx.AgentReqAttrByUser(), tt.Texts())
	}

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
	tt.ClickAt(ui.Point{X: viewDiffRect.X + viewDiffRect.W/2, Y: viewDiffRect.Y + viewDiffRect.H/2})
	tt.Frame()

	var previewBlk *UIBlock
	for _, blk := range a.wsCtrl().EnsureLayout().Blocks {
		if blk != nil && blk.Kind == blockKindFilePreview {
			previewBlk = blk
			break
		}
	}
	if previewBlk == nil || previewBlk.FilePath != filepath.Join(h.repoDir, "README.md") {
		t.Fatalf("expected View diff to open a Right Panel preview for README.md, got %+v", previewBlk)
	}
	click(t, tt, tx.AgentReqAllowOnce())
	<-fcCh
	waitForEventMatching(t, h, a, tt, func(ev agentproto.SessionEvent) bool {
		return ev.Type == "request_resolved" && ev.RequestID == reqFC.ID
	})

	if previewBlk != nil {
		a.wsCtrl().EnsureLayout().CloseBlock(previewBlk.ID)
		tt.Frame()
	}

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

	pv.Draft = ""
	tt.Frame()
	if r, ok := tt.Find("Select environment"); ok {
		tt.ClickAt(ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2})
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
	tt.ClickAt(ui.Point{X: otherInfo.Bounds.X + otherInfo.Bounds.W/2, Y: otherInfo.Bounds.Y + otherInfo.Bounds.H/2})
	tt.Type("custom-canary")
	tt.Frame()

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
	tt.ClickAt(ui.Point{X: secretInfo.Bounds.X + secretInfo.Bounds.W/2, Y: secretInfo.Bounds.Y + secretInfo.Bounds.H/2})
	tt.Type(secretVal)
	tt.Frame()

	if tt.HasText(secretVal) {
		t.Fatalf("plaintext secret leaked in rendered UI labels while masked!")
	}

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
					tt.ClickAt(ui.Point{X: info.Bounds.X + info.Bounds.W/2, Y: info.Bounds.Y + info.Bounds.H/2})
					tt.Frame()
					tt.Advance(350 * time.Millisecond)
					tt.Frame()
					break
				}
			}
		}
		for _, info := range tt.AccessAll() {
			if info.Role == ui.RoleButton && strings.Contains(info.Name, "go test") && !strings.Contains(info.Name, "step") && !strings.Contains(info.Name, "步") {
				tt.ClickAt(ui.Point{X: info.Bounds.X + info.Bounds.W/2, Y: info.Bounds.Y + info.Bounds.H/2})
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

func TestAgentM2DeckDisclosureMotionOffAndReduceMotion(t *testing.T) {
	_, a, tt, _, sess, blkID := newM2AppHarness(t, nil)
	tx := a.tx()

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

	a.motion = int(kit.MotionOff)
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "request_opened", SessionID: sess.ID, Request: &req})
	tt.Frame()
	hdrOpenOff, hasHdr := tt.Find(tx.AgentAskingQuestions(2))
	if !hasHdr {
		t.Fatalf("expected immediate inline question card on frame 0 under motionOff, texts=%v", tt.Texts())
	}
	inRectOpenOff, _ := tt.Find(inputLabel)

	if math.Abs(float64((inRectOpenOff.Y+inRectOpenOff.H)-(inRectClosed.Y+inRectClosed.H))-16) > 1.5 {
		t.Fatalf("expected bottom-anchored composer during deck open: before=%+v after=%+v", inRectClosed, inRectOpenOff)
	}
	if hdrOpenOff.Y >= inRectOpenOff.Y {
		t.Fatalf("expected inline question card above composer input: hdr=%+v in=%+v", hdrOpenOff, inRectOpenOff)
	}

	hdrQ1 := hdrOpenOff
	click(t, tt, tx.AgentReqNext())
	tt.Frame()
	hdrQ2, hasHdr2 := tt.Find(tx.AgentAskingQuestions(2))
	if !hasHdr2 {
		t.Fatalf("expected question header on step 2")
	}

	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "request_resolved", SessionID: sess.ID, RequestID: req.ID, Outcome: "cancelled"})
	tt.Frame()
	if tt.HasText(tx.AgentAskingQuestions(2)) {
		t.Fatal("expected immediate close under motionOff in 0 transition frames")
	}

	a.motion = int(kit.MotionNatural)
	tt.SetPreferences(ui.Preferences{ReduceMotion: false})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "request_opened", SessionID: sess.ID, Request: &req})
	tt.Frame()
	if _, ok := tt.Find(tx.AgentAskingQuestions(2)); !ok {
		t.Fatal("expected request deck visible while animating open")
	}

	tt.Advance(24 * time.Millisecond)
	tt.Frame()
	inAnim, _ := tt.Find(inputLabel)
	if math.Abs(float64((inAnim.Y+inAnim.H)-(inRectClosed.Y+inRectClosed.H))-16) > 1.5 {
		t.Fatalf("expected composer bottom fixed while deck animates open: before=%+v anim=%+v", inRectClosed, inAnim)
	}
	tt.Advance(320 * time.Millisecond)
	tt.Frame()
	hdrSettled, _ := tt.Find(tx.AgentAskingQuestions(2))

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

	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "request_resolved", SessionID: sess.ID, RequestID: req.ID, Outcome: "cancelled"})
	tt.Frame()
	if tt.HasText(tx.AgentAskingQuestions(2)) {
		t.Fatal("expected ReduceMotion=true to close deck in 0 transition frames")
	}
	tt.Advance(20 * time.Millisecond)
	tt.Frame()

	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "turn_completed", SessionID: sess.ID, TurnID: "turn-m2-1", Status: "completed"})
	tt.Frame()
	tt.Advance(400 * time.Millisecond)
	tt.Frame()
	_ = blkID
	if tt.FrameRequested() {
		t.Fatal("expected zero idle RequestFrame pending once deck closed and turn settled")
	}
}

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
	a.prefs.Interface.FollowUpBehavior = "queue" // this test queues first, then steers from the deck
	tx := a.tx()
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

	if pv.Scroll.MaxY() < 60 {
		t.Fatalf("expected scrollable timeline MaxY >= 60 for 3-input test, got %.1f", pv.Scroll.MaxY())
	}
	if pv.Reading.Held == "" || !pv.Follows() {
		t.Fatalf("expected steer message pinned at top before user scroll inputs, held=%q follows=%v Y=%.1f MaxY=%.1f",
			pv.Reading.Held, pv.Follows(), pv.Scroll.Y(), pv.Scroll.MaxY())
	}

	paneRect := ui.Rect{X: 280, Y: 60, W: 700, H: 460}
	for _, info := range tt.AccessAll() {
		if info.Name == tx.AgentComposerPlaceholder() {
			paneRect.H = max(200, info.Bounds.Y-paneRect.Y-24)
			paneRect.X = max(240, info.Bounds.X-10)
			paneRect.W = info.Bounds.W + 40
			break
		}
	}

	winW := float32(1120)
	midX := paneRect.X + paneRect.W*0.5
	midY := paneRect.Y + paneRect.H*0.5

	tt.Wheel(ui.Point{X: midX, Y: midY}, 0, -120, false, 0)
	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	if pv.Follows() || pv.Scroll.Y() >= pv.Scroll.MaxY()-5 {
		t.Fatalf("expected mouse wheel up to unpin cleanly, keepsUp=%v Y=%.1f MaxY=%.1f", pv.Follows(), pv.Scroll.Y(), pv.Scroll.MaxY())
	}

	h.tr.emitNotify(context.Background(), "item/reasoning/summaryTextDelta", map[string]any{
		"threadId":     "thr-m2",
		"turnId":       "turn-m2-1",
		"itemId":       "post-steer-reason-1",
		"summaryIndex": 0,
		"delta":        " and continuing unpinned stream",
	})
	pumpWithAdvance(h, a, tt, 100*time.Millisecond)
	if pv.Follows() {
		t.Fatal("streaming delta snapped unpinned user scroll back to bottom")
	}

	tt.Wheel(ui.Point{X: midX, Y: midY}, 0, pv.Scroll.MaxY()+400, false, 0)
	tt.Advance(400 * time.Millisecond)
	tt.Frame()
	if !pv.Follows() {
		t.Fatalf("expected scrolling back to bottom via wheel to re-pin, Y=%.1f MaxY=%.1f", pv.Scroll.Y(), pv.Scroll.MaxY())
	}

	for step := 0; step < 5; step++ {
		tt.Scroll(ui.Point{X: midX, Y: midY}, 0, -8)
		tt.Frame()
	}
	tt.Advance(150 * time.Millisecond)
	tt.Frame()
	if pv.Follows() || pv.Scroll.Y() >= pv.Scroll.MaxY()-5 {
		t.Fatalf("expected small-step trackpad swipes up to unpin, keepsUp=%v Y=%.1f MaxY=%.1f", pv.Follows(), pv.Scroll.Y(), pv.Scroll.MaxY())
	}

	tt.Scroll(ui.Point{X: midX, Y: midY}, 0, pv.Scroll.MaxY()+400)
	tt.Frame()
	if !pv.Follows() {
		t.Fatalf("expected trackpad scroll to bottom to re-pin, Y=%.1f MaxY=%.1f", pv.Scroll.Y(), pv.Scroll.MaxY())
	}

	tt.MoveTo(ui.Point{X: midX, Y: midY})
	tt.Frame()
	viewport := messagesAt(pv)
	trackX := winW - 7
	thumbStartY := viewport.Y + viewport.H - 20
	tt.MoveTo(ui.Point{X: trackX, Y: thumbStartY})
	tt.Frame()
	tt.Press(ui.Point{X: trackX, Y: thumbStartY}, 0)
	tt.Frame()
	tt.MoveTo(ui.Point{X: trackX, Y: thumbStartY - 120})
	tt.Frame()
	tt.Release(ui.Point{X: trackX, Y: thumbStartY - 120})
	tt.Advance(100 * time.Millisecond)
	tt.Frame()
	if pv.Follows() || pv.Scroll.Y() >= pv.Scroll.MaxY()-5 {
		t.Fatalf("expected scrollbar thumb drag up to unpin, keepsUp=%v Y=%.1f MaxY=%.1f (trackX=%.1f thumbY=%.1f)", pv.Follows(), pv.Scroll.Y(), pv.Scroll.MaxY(), trackX, thumbStartY)
	}

	tt.MoveTo(ui.Point{X: trackX, Y: thumbStartY - 120})
	tt.Frame()
	tt.Press(ui.Point{X: trackX, Y: thumbStartY - 120}, 0)
	tt.Frame()
	tt.MoveTo(ui.Point{X: trackX, Y: viewport.Y + viewport.H})
	tt.Frame()
	tt.Release(ui.Point{X: trackX, Y: viewport.Y + viewport.H})
	tt.Advance(100 * time.Millisecond)
	tt.Frame()
	if !pv.Follows() {
		t.Fatalf("expected dragging scrollbar back to bottom to re-pin, Y=%.1f MaxY=%.1f", pv.Scroll.Y(), pv.Scroll.MaxY())
	}
}
