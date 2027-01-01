package main

import (
	"context"
	"encoding/json"
	"fmt"
	"image/png"
	"kong/internal/agentproto"
	chat "kong/internal/ui/chat"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
	"kong/internal/agentsvc/codex"
	"kong/internal/testpreview"
	"kong/internal/ui/kit"
)

type testMockTransport struct {
	mu       sync.Mutex
	closed   bool
	notifyFn agentsvc.MockJSONRPCNotificationHandler
	reqFn    agentsvc.MockJSONRPCRequestHandler
	onSend   func(ctx context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error)
}

func (m *testMockTransport) Send(ctx context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
	m.mu.Lock()
	handler := m.onSend
	m.mu.Unlock()
	if handler == nil {
		return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
	}
	return handler(ctx, req)
}

func (m *testMockTransport) Notify(context.Context, agentsvc.MockJSONRPCNotification) error {
	return nil
}

func (m *testMockTransport) OnRequest(handler agentsvc.MockJSONRPCRequestHandler) {
	m.mu.Lock()
	m.reqFn = handler
	m.mu.Unlock()
}

func (m *testMockTransport) OnNotify(handler agentsvc.MockJSONRPCNotificationHandler) {
	m.mu.Lock()
	m.notifyFn = handler
	m.mu.Unlock()
}

func (m *testMockTransport) Close() error {
	m.mu.Lock()
	m.closed = true
	m.mu.Unlock()
	return nil
}

func (m *testMockTransport) emitNotify(ctx context.Context, method string, params any) {
	m.mu.Lock()
	fn := m.notifyFn
	m.mu.Unlock()
	if fn == nil {
		return
	}
	raw, _ := json.Marshal(params)
	fn(ctx, agentsvc.MockJSONRPCNotification{
		JSONRPC: "2.0",
		Method:  method,
		Params:  raw,
	})
}

type agentTestHarness struct {
	svc           *agentsvc.Service
	tr            *testMockTransport
	idxCh         chan agentproto.IndexSnapshot
	evtCh         chan agentproto.SessionEvent
	repoDir       string
	diagMu        sync.Mutex
	handlerErrors []string
}

// handlerErrorsSnapshot returns the SDK notification handlers that reported a
// decode failure, as "method: error".
func (h *agentTestHarness) handlerErrorsSnapshot() []string {
	h.diagMu.Lock()
	defer h.diagMu.Unlock()
	return append([]string(nil), h.handlerErrors...)
}

func newAgentTestHarness(t *testing.T, onSend func(tr *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error)) *agentTestHarness {
	t.Helper()
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	tr := &testMockTransport{}
	harness := &agentTestHarness{}
	tr.onSend = func(ctx context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		switch req.Method {
		case "account/read":
			b, _ := json.Marshal(map[string]any{
				"requiresOpenaiAuth": false,
				"account": map[string]any{
					"type":     "chatgpt",
					"email":    "dev@example.com",
					"planType": "plus",
				},
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "model/list":
			b, _ := json.Marshal(map[string]any{
				"data": []any{
					map[string]any{
						"id":                     "gpt-5.4",
						"model":                  "gpt-5.4",
						"displayName":            "GPT-5.4",
						"description":            "Coding model",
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
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		}
		if onSend != nil {
			return onSend(tr, req)
		}
		return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
	}

	idxCh := make(chan agentproto.IndexSnapshot, 32)
	evtCh := make(chan agentproto.SessionEvent, 128)
	svc, err := agentsvc.New(agentsvc.Options{
		StateDir: filepath.Join(tmp, "state"),
		Diag: func(category, event string, fields map[string]any) {
			if category != "agent" || event != "sdk.handler_error" {
				return
			}
			harness.diagMu.Lock()
			harness.handlerErrors = append(harness.handlerErrors, fmt.Sprint(fields["method"], ": ", fields["error"]))
			harness.diagMu.Unlock()
		},
		CodexTransportFactory: func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
			return tr, "/usr/local/bin/codex", nil
		},
		OnIndexChanged: func(snap agentproto.IndexSnapshot) {
			idxCh <- snap
		},
		OnSessionEvent: func(ev agentproto.SessionEvent) {
			evtCh <- ev
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	drv := codex.NewDriver(codex.Options{Service: svc})
	svc.RegisterDriver(drv)
	if err := drv.EnsureProcessReady(context.Background()); err != nil {
		t.Fatal(err)
	}
	harness.svc = svc
	harness.tr = tr
	harness.idxCh = idxCh
	harness.evtCh = evtCh
	harness.repoDir = repoDir
	return harness
}

func (h *agentTestHarness) pump(a *app, tt *testpreview.Tester) []agentproto.SessionEvent {
	var seen []agentproto.SessionEvent
	for {
		select {
		case snap := <-h.idxCh:
			a.chatCtrl().ApplyAgentIndex(snap)
		case ev := <-h.evtCh:
			a.chatCtrl().ApplyAgentSessionEvent(ev)
			seen = append(seen, ev)
		default:
			tt.Frame()
			return seen
		}
	}
}

func (h *agentTestHarness) waitForEvent(t *testing.T, a *app, tt *testpreview.Tester, evType string) {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		for _, ev := range h.pump(a, tt) {
			if ev.Type == evType {
				h.pump(a, tt)
				return
			}
		}
		select {
		case snap := <-h.idxCh:
			a.chatCtrl().ApplyAgentIndex(snap)
		case ev := <-h.evtCh:
			a.chatCtrl().ApplyAgentSessionEvent(ev)
			if ev.Type == evType {
				h.pump(a, tt)
				return
			}
		case <-deadline:
			t.Fatalf("timed out waiting for session event %q", evType)
		}
	}
}

func mockThreadPayload(id, repoDir string) map[string]any {
	return map[string]any{
		"id":            id,
		"projectId":     nil,
		"sessionId":     "wire-" + id,
		"cliVersion":    "1.0.0",
		"createdAt":     1700000000,
		"cwd":           repoDir,
		"modelProvider": "openai",
		"preview":       "",
		"source":        "exec",
		"status":        map[string]any{"type": "idle"},
		"turns":         []any{},
		"updatedAt":     1700000000,
		"ephemeral":     false,
	}
}

func TestAgentNewSessionHeroLayoutGitBranchSandboxAndAutoCreate(t *testing.T) {
	var (
		mu              sync.Mutex
		threadSandboxes []string
		threadApprovals []string
		turnPolicyTypes []string
		turnStartedCh   = make(chan struct{}, 4)
		threadSeq       int
	)
	var harness *agentTestHarness
	harness = newAgentTestHarness(t, func(tr *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		switch req.Method {
		case "thread/start":
			var params struct {
				Sandbox        string `json:"sandbox"`
				ApprovalPolicy string `json:"approvalPolicy"`
			}
			_ = json.Unmarshal(req.Params, &params)
			mu.Lock()
			threadSeq++
			tid := fmt.Sprintf("thr-ns-%d", threadSeq)
			threadSandboxes = append(threadSandboxes, params.Sandbox)
			threadApprovals = append(threadApprovals, params.ApprovalPolicy)
			mu.Unlock()
			b, _ := json.Marshal(map[string]any{
				"approvalPolicy":    params.ApprovalPolicy,
				"approvalsReviewer": "user",
				"cwd":               harness.repoDir,
				"model":             "gpt-5.4",
				"modelProvider":     "openai",
				"sandbox":           map[string]any{"type": "workspaceWrite"},
				"thread":            mockThreadPayload(tid, harness.repoDir),
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil

		case "turn/start":
			var params struct {
				ThreadID      string `json:"threadId"`
				SandboxPolicy *struct {
					Type string `json:"type"`
				} `json:"sandboxPolicy"`
			}
			_ = json.Unmarshal(req.Params, &params)
			mu.Lock()
			if params.SandboxPolicy != nil {
				turnPolicyTypes = append(turnPolicyTypes, params.SandboxPolicy.Type)
			} else {
				turnPolicyTypes = append(turnPolicyTypes, "")
			}
			mu.Unlock()
			turnID := "turn-ns-1"
			b, _ := json.Marshal(map[string]any{
				"turn": map[string]any{"id": turnID, "status": "inProgress", "items": []any{}},
			})
			go func(thrID string) {
				tr.emitNotify(context.Background(), "turn/started", map[string]any{
					"threadId": thrID,
					"turn":     map[string]any{"id": turnID, "status": "inProgress", "items": []any{}},
				})
				turnStartedCh <- struct{}{}
			}(params.ThreadID)
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		}
		return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
	})

	gitDir := filepath.Join(harness.repoDir, ".git")
	if err := os.MkdirAll(gitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gitDir, "HEAD"), []byte("ref: refs/heads/feat/hero-ui\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	plainDir := filepath.Join(t.TempDir(), "plain-docs")
	if err := os.MkdirAll(plainDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Verify detached HEAD & worktree gitdir resolution directly.
	detachedDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(detachedDir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(detachedDir, ".git", "HEAD"), []byte("abcdef1234567890abcdef1234567890abcdef12\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if b, ok := chat.ResolveGitBranchFromDisk(detachedDir); !ok || b != "abcdef1" {
		t.Fatalf("detached HEAD parse got (%q, %v), want (\"abcdef1\", true)", b, ok)
	}
	wtGitTarget := filepath.Join(t.TempDir(), "worktrees", "wt1")
	if err := os.MkdirAll(wtGitTarget, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtGitTarget, "HEAD"), []byte("ref: refs/heads/fix/worktree\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	wtDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(wtDir, ".git"), []byte("gitdir: "+wtGitTarget+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if b, ok := chat.ResolveGitBranchFromDisk(wtDir); !ok || b != "fix/worktree" {
		t.Fatalf("worktree .git parse got (%q, %v), want (\"fix/worktree\", true)", b, ok)
	}
	if b, ok := chat.ResolveGitBranchFromDisk(plainDir); ok || b != "" {
		t.Fatalf("plain dir git check got (%q, %v), want (\"\", false)", b, ok)
	}

	a := newApp()
	a.prefs.Interface.Language = "en"
	a.setTestAgentService(harness.svc)
	tt := newTester(t, a)
	tt.Frame()

	// 1. No projects yet -> Open a Project empty state without "Agent Session" header.
	if tt.HasText("Agent Session") || !tt.HasText("Open a Project") {
		t.Fatal("expected initial Open a Project empty state without Agent Session header")
	}

	// 2. Add git repo + plain folder projects.
	projGit, _, err := harness.svc.AddProject("Kong-Repo", harness.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	projPlain, snap, err := harness.svc.AddProject("Plain-Docs", plainDir)
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	tt.Frame()

	if tt.HasText("Agent Session") || !tt.HasText("KR") || !tt.HasText("Kong-Repo") || !tt.HasText("New Session") {
		t.Fatalf("expected pane header breadcrumb [KR] Kong-Repo / New Session")
	}
	if !tt.HasText(a.tx().AgentEmptySessionReady()) || tt.HasText("or switch or add project") {
		t.Fatal("expected clean New Session hero title without legacy project switcher subtitle")
	}
	if _, ok := tt.AccessByRole(ui.RolePopUpButton, "Kong-Repo"); !ok || !tt.HasText("feat/hero-ui") || !tt.HasText("Full access") {
		t.Fatal("expected Kong-Repo bottom project selector, current branch, and Full access selector")
	}

	// 2b. Narrow split (900x600): metadata wraps cleanly without ellipsizing workspace or project name,
	// and switching one unbound split pane preserves the other unbound pane's project.
	origBlkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	tt.Resize(900, 600)
	tt.Frame()
	a.executeShortcut("pane.split.right")
	tt.Frame()
	var splitLeafIDs []string
	if win := a.wsCtrl().EnsureLayout().ActiveWindow(); win != nil && len(win.Layers) > 0 {
		kit.CollectLeafBlockIDs(win.Layers[0].Layout, &splitLeafIDs)
	}
	if len(splitLeafIDs) != 2 {
		t.Fatalf("expected 2 leaf blocks after split, got %v", splitLeafIDs)
	}
	if brInfo, ok := tt.AccessByRole(ui.RolePopUpButton, "feat/hero-ui"); !ok || brInfo.Bounds.W < 60 {
		t.Fatalf("expected wrapped split branch button width >= 60 (no ellipsis), ok=%v bounds=%+v", ok, brInfo.Bounds)
	}
	if projInfo, ok := tt.AccessByRole(ui.RolePopUpButton, "Kong-Repo"); !ok || projInfo.Bounds.W < 85 {
		t.Fatalf("expected wrapped split Kong-Repo popup selector width >= 85, ok=%v bounds=%+v", ok, projInfo.Bounds)
	}
	leftID, rightID := origBlkID, splitLeafIDs[1]
	if rightID == leftID {
		rightID = splitLeafIDs[0]
	}
	a.chatCtrl().AgentSelectProjectForPane(rightID, projPlain.ID)
	tt.Frame()
	leftProj, leftOK := a.chatCtrl().AgentPaneProject(a.wsCtrl().EnsureLayout().Blocks[leftID])
	rightProj, rightOK := a.chatCtrl().AgentPaneProject(a.wsCtrl().EnsureLayout().Blocks[rightID])
	if !leftOK || !rightOK || leftProj.ID != projGit.ID || rightProj.ID != projPlain.ID {
		t.Fatalf("expected independent split projects (%s vs %s), got left=%+v(%v) right=%+v(%v)", projGit.ID, projPlain.ID, leftProj, leftOK, rightProj, rightOK)
	}
	if !tt.HasText("KR") || !tt.HasText("PD") {
		t.Fatalf("expected both KR and PD monograms visible after switching right split pane, texts=%v", tt.Texts())
	}
	a.wsCtrl().EnsureLayout().CloseBlock(rightID)
	tt.Resize(1100, 760)
	tt.Frame()

	chooseOption := func(label string) {
		t.Helper()
		opt, ok := tt.AccessByRole(ui.RoleListItem, label)
		if !ok {
			t.Fatalf("missing popup option %q", label)
		}
		tt.ClickAt(ui.Point{X: opt.Bounds.X + opt.Bounds.W/2, Y: opt.Bounds.Y + opt.Bounds.H/2})
		tt.Frame()
	}

	// 3. Switch project via bottom-left project selector -> Plain-Docs shows in selector and hides branch badge.
	projTrigger, ok := tt.AccessByRole(ui.RolePopUpButton, "Kong-Repo")
	if !ok {
		t.Fatal("missing bottom-left Kong-Repo project selector")
	}
	tt.ClickAt(ui.Point{X: projTrigger.Bounds.X + projTrigger.Bounds.W/2, Y: projTrigger.Bounds.Y + projTrigger.Bounds.H/2})
	tt.Frame()
	chooseOption("Plain-Docs")
	plainTrigger, ok := tt.AccessByRole(ui.RolePopUpButton, "Plain-Docs")
	if !ok || !tt.HasText("PD") || tt.HasText("feat/hero-ui") {
		t.Fatal("expected Plain-Docs monogram, bottom-left selector label, and hidden git branch badge")
	}
	// Context menu on bottom-left project selector preserves Copy Path.
	tt.RightClickAt(ui.Point{X: plainTrigger.Bounds.X + plainTrigger.Bounds.W/2, Y: plainTrigger.Bounds.Y + plainTrigger.Bounds.H/2})
	if err := tt.ChooseMenuItem("Copy Path"); err != nil {
		t.Fatalf("expected Copy Path context menu on bottom-left project selector (menu=%v): %v", tt.Menu(), err)
	}
	if tt.Clipboard() != projPlain.RootPath {
		t.Fatalf("expected clipboard %q after Copy Path, got %q", projPlain.RootPath, tt.Clipboard())
	}

	// Switch back to Kong-Repo via bottom-left project strip while preserving draft.
	blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	pv := a.chatCtrl().State.EnsurePaneView(blkID)
	pv.Draft = "keep my draft"
	tt.Frame()
	tt.ClickAt(ui.Point{X: plainTrigger.Bounds.X + plainTrigger.Bounds.W/2, Y: plainTrigger.Bounds.Y + plainTrigger.Bounds.H/2})
	tt.Frame()
	chooseOption("Kong-Repo")
	if _, hasKR := tt.AccessByRole(ui.RolePopUpButton, "Kong-Repo"); !hasKR || pv.Draft != "keep my draft" || !tt.HasText("feat/hero-ui") {
		t.Fatal("expected project switch to preserve draft and restore Kong-Repo selector & git metadata")
	}

	// 4. Send the first message without changing the default access mode.
	if !tt.HasText("Full access") {
		t.Fatal("expected Full access shown in sandbox trigger")
	}

	pv.Draft = ""
	tt.Frame()
	inputBounds, ok := tt.Find(a.tx().AgentComposerPlaceholder())
	if !ok {
		t.Fatal("missing New Session composer placeholder")
	}
	tt.ClickAt(ui.Point{X: inputBounds.X + 16, Y: inputBounds.Y + 16})
	tt.Type("Inspect layout tokens")
	tt.Frame()

	sendBtn, ok := tt.AccessByRole(ui.RoleButton, "Send")
	if !ok {
		t.Fatal("missing circular Send button")
	}
	// Verify press with ReduceMotion / Animation Style Off skips Scale gently and submits.
	a.motion = int(kit.MotionOff)
	tt.Frame()
	tt.ClickAt(ui.Point{X: sendBtn.Bounds.X + sendBtn.Bounds.W/2, Y: sendBtn.Bounds.Y + sendBtn.Bounds.H/2})

	select {
	case <-turnStartedCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for auto-created session turn/start")
	}
	harness.pump(a, tt)
	if !tt.HasText("Inspect layout tokens") {
		t.Fatal("expected submitted prompt bubble in timeline after auto-create")
	}
	if tt.HasText(a.tx().AgentEmptySessionReady()) {
		t.Fatal("expected New Session hero to transition to timeline after sending")
	}
	sessions := harness.svc.Index().Sessions
	if len(sessions) != 1 || sessions[0].ProjectID != projGit.ID || sessions[0].RuntimeMode != agentproto.RuntimeModeFullAccess {
		t.Fatalf("unexpected auto-created session: %+v", sessions)
	}
	mu.Lock()
	if len(threadSandboxes) != 1 || threadSandboxes[0] != "danger-full-access" || threadApprovals[0] != "never" {
		mu.Unlock()
		t.Fatalf("unexpected thread/start sandbox/approval: sandboxes=%v approvals=%v", threadSandboxes, threadApprovals)
	}
	if len(turnPolicyTypes) != 1 || turnPolicyTypes[0] != "dangerFullAccess" {
		mu.Unlock()
		t.Fatalf("unexpected turn/start sandboxPolicy: %v", turnPolicyTypes)
	}
	mu.Unlock()

	// 5. Empty session in narrow 720x480 Classic zh-Hans + Read-only sandbox propagation.
	emptySess, snap, err := harness.svc.CreateSession(projPlain.ID, "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	a.chatCtrl().BindActivePaneToSession(emptySess.ID)
	a.material = 1
	a.prefs.Interface.Material = 1
	a.setLanguage("zh-Hans")
	tt.Resize(720, 480)
	tt.Frame()

	fullAccess := a.tx().AgentSandboxFullAccess()
	for _, want := range []string{a.tx().AgentEmptySessionReady(), "Plain-Docs", fullAccess} {
		if !tt.HasText(want) {
			t.Fatalf("expected zh-Hans New Session text %q", want)
		}
	}
	for _, bounded := range []string{fullAccess, "发送"} {
		r, found := tt.Find(bounded)
		if !found || r.W <= 0 || r.X < 0 || r.X+r.W > 720 || r.Y < 0 || r.Y+r.H > 480 {
			t.Fatalf("720x480 element %q out of bounds or missing: found=%v rect=%+v", bounded, found, r)
		}
	}
	// The chat exists, so its chip under the message box shows where it works
	// and picks nothing (docs/specs/devices.md 3.8).
	if pInfo, ok := tt.AccessByRole(ui.RoleButton, "Plain-Docs"); !ok || pInfo.Bounds.W <= 0 || pInfo.Bounds.X < 0 || pInfo.Bounds.X+pInfo.Bounds.W > 720 || pInfo.Bounds.Y < 0 || pInfo.Bounds.Y+pInfo.Bounds.H > 480 {
		t.Fatalf("720x480 project chip out of bounds or missing: ok=%v bounds=%+v", ok, pInfo.Bounds)
	}

	click(t, tt, fullAccess)
	tt.Frame()
	chooseOption("只读访问")
	pv = a.chatCtrl().State.EnsurePaneView(blkID)
	pv.Draft = "检查边界"
	tt.Frame()
	click(t, tt, "发送")
	select {
	case <-turnStartedCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for second turn/start")
	}
	harness.pump(a, tt)
	mu.Lock()
	if len(threadSandboxes) < 2 || threadSandboxes[1] != "read-only" || threadApprovals[1] != "on-request" {
		mu.Unlock()
		t.Fatalf("unexpected second thread/start sandbox/approval: %v / %v", threadSandboxes, threadApprovals)
	}
	if len(turnPolicyTypes) < 2 || turnPolicyTypes[1] != "readOnly" {
		mu.Unlock()
		t.Fatalf("unexpected second turn/start sandboxPolicy: %v", turnPolicyTypes)
	}
	mu.Unlock()

	// 6. Removing all projects restores clean "Open a Project" empty state without "Agent Session" header.
	_, _ = harness.svc.RemoveProject(projGit.ID)
	snap, err = harness.svc.RemoveProject(projPlain.ID)
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	a.chatCtrl().PruneStaleBlockSessions()
	a.setLanguage("en")
	tt.Frame()
	if tt.HasText("Agent Session") || !tt.HasText("Open a Project") {
		t.Fatal("expected restoring Open a Project without Agent Session header after removing all projects")
	}
}

func TestAgentFastModeUnsupportedModelUIAndMidSessionReset(t *testing.T) {
	var (
		mu       sync.Mutex
		notifyWG sync.WaitGroup
		rawTurns []string
		turnSeq  int
	)
	var h *agentTestHarness
	h = newAgentTestHarness(t, func(tr *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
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
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "thread/start", "thread/resume":
			b, _ := json.Marshal(map[string]any{
				"approvalPolicy":    "on-request",
				"approvalsReviewer": "user",
				"cwd":               h.repoDir,
				"model":             "gpt-6.2-sol",
				"modelProvider":     "openai",
				"sandbox":           map[string]any{"type": "workspaceWrite"},
				"thread":            mockThreadPayload("thr-fast-ui", h.repoDir),
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "turn/start":
			mu.Lock()
			turnSeq++
			tid := fmt.Sprintf("turn-fast-ui-%d", turnSeq)
			rawTurns = append(rawTurns, string(req.Params))
			mu.Unlock()
			notifyWG.Add(1)
			go func(id string) {
				defer notifyWG.Done()
				tr.emitNotify(context.Background(), "turn/started", map[string]any{
					"threadId": "thr-fast-ui",
					"turn":     map[string]any{"id": id, "status": "inProgress", "items": []any{}},
				})
				tr.emitNotify(context.Background(), "turn/completed", map[string]any{
					"threadId": "thr-fast-ui",
					"turn":     map[string]any{"id": id, "status": "completed", "durationMs": 50, "items": []any{}},
				})
			}(tid)
			b, _ := json.Marshal(map[string]any{
				"turn": map[string]any{"id": tid, "status": "inProgress", "items": []any{}},
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		}
		return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
	})
	t.Cleanup(func() {
		notifyWG.Wait()
		_ = h.svc.Close()
	})

	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)
	a.chatCtrl().State.ProviderStat.DaemonLoaded = true
	a.chatCtrl().State.ProviderStat.Daemon = agentproto.DaemonStatus{
		Running:   true,
		CodexPath: "/opt/homebrew/bin/codex",
		Models: []agentproto.ModelOption{
			{
				ID:                     "gpt-6.2-sol",
				Model:                  "gpt-6.2-sol",
				DisplayName:            "GPT-6.2-Sol",
				IsDefault:              true,
				DefaultReasoningEffort: "medium",
				SupportedEfforts:       []string{"low", "medium", "high"},
				ServiceTiers:           []string{"priority"},
			},
			{
				ID:                     "auto/deepseek-v4.1-flash",
				Model:                  "auto/deepseek-v4.1-flash",
				DisplayName:            "DeepSeek V4.1 Flash",
				DefaultReasoningEffort: "medium",
				SupportedEfforts:       []string{"low", "medium", "high"},
				ServiceTiers:           []string{},
			},
		},
	}

	proj, snap, err := h.svc.AddProject("Kong-Fast", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	_ = proj
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.SetDark(true)
	tt.SetVibrancy(false)
	tt.Frame()

	blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	blk := a.wsCtrl().EnsureLayout().Blocks[blkID]
	pv := a.chatCtrl().State.EnsurePaneView(blkID)
	a.chatCtrl().AgentSetPaneFastMode(blk, pv, true)
	tt.Frame()

	saveSnap := func(name string) {
		if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
			if err := os.MkdirAll(dir, 0o755); err == nil {
				if f, err := os.Create(filepath.Join(dir, name+".png")); err == nil {
					_ = png.Encode(f, tt.Image())
					_ = f.Close()
				}
			}
		}
	}

	// 1. Supported default model (GPT-6.2-Sol): Fast button is selected; turning it off sends serviceTier:null.
	meBtn, ok := tt.AccessByRole(ui.RoleButton, "Default Model · Medium")
	if !ok {
		t.Fatal("missing model-effort button")
	}
	tt.ClickAt(ui.Point{X: meBtn.Bounds.X + meBtn.Bounds.W/2, Y: meBtn.Bounds.Y + meBtn.Bounds.H/2})
	tt.Frame()
	fastBtn, ok := tt.AccessByRole(ui.RoleButton, a.tx().AgentFastMode())
	if !ok || !fastBtn.Selected {
		t.Fatalf("expected Fast mode button Checked=true on supported model, ok=%v checked=%v", ok, fastBtn.Selected)
	}
	saveSnap("fast-mode-01-supported-on")

	// Toggle Fast OFF mid-session and send turn -> must explicitly reset with "serviceTier":null.
	tt.ClickAt(ui.Point{X: fastBtn.Bounds.X + fastBtn.Bounds.W/2, Y: fastBtn.Bounds.Y + fastBtn.Bounds.H/2})
	tt.Frame()
	if a.chatCtrl().AgentPaneFastMode(blk, pv) {
		t.Fatal("expected FastMode=false after toggle click")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	sendPrompt := func(text string) {
		inBounds, ok := tt.Find(a.tx().AgentComposerPlaceholder())
		if ok {
			tt.ClickAt(ui.Point{X: inBounds.X + 16, Y: inBounds.Y + 14})
		}
		tt.Type(text)
		tt.Frame()
		tt.Key(0, ui.KeyEnter)
		h.waitForEvent(t, a, tt, "turn_completed")
		tt.Frame()
	}
	sendPrompt("check off reset")

	// Re-enable FastMode=true, then switch to DeepSeek V4.1 Flash (ServiceTiers: [] -> unsupported).
	a.chatCtrl().AgentSetPaneFastMode(blk, pv, true)
	pv.PickerUI.ModelOverride = "auto/deepseek-v4.1-flash"
	tt.Frame()

	meBtn2, ok := tt.AccessByRole(ui.RoleButton, "DeepSeek V4.1 Flash · Medium")
	if !ok {
		t.Fatalf("missing DeepSeek V4.1 Flash · Medium button, texts=%v", tt.Texts())
	}
	tt.ClickAt(ui.Point{X: meBtn2.Bounds.X + meBtn2.Bounds.W/2, Y: meBtn2.Bounds.Y + meBtn2.Bounds.H/2})
	tt.Frame()
	fastBtn2, ok := tt.AccessByRole(ui.RoleButton, a.tx().AgentFastMode())
	if !ok || fastBtn2.Checked {
		t.Fatalf("expected Fast mode button Checked=false on unsupported model, ok=%v checked=%v", ok, fastBtn2.Checked)
	}
	saveSnap("fast-mode-02-unsupported-disabled")

	// Clicking disabled Fast button must NOT clear the chat's fast mode for supported models.
	tt.ClickAt(ui.Point{X: fastBtn2.Bounds.X + fastBtn2.Bounds.W/2, Y: fastBtn2.Bounds.Y + fastBtn.Bounds.H/2})
	tt.Frame()
	if !a.chatCtrl().AgentPaneFastMode(blk, pv) {
		t.Fatal("expected clicking disabled Fast button on unsupported model to keep fast mode chosen")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	// Submitting turn on unsupported model sends serviceTier:null despite FastMode=true.
	sendPrompt("check unsupported turn")

	// Switching back to GPT-6.2-Sol automatically restores active Fast mode.
	pv.PickerUI.ModelOverride = "gpt-6.2-sol"
	tt.Frame()
	sendPrompt("check supported fast")

	mu.Lock()
	defer mu.Unlock()
	if len(rawTurns) != 3 {
		t.Fatalf("expected 3 turns sent, got %d", len(rawTurns))
	}
	if !strings.Contains(rawTurns[0], `"serviceTier":null`) {
		t.Fatalf("expected turn 1 (Fast OFF) to send \"serviceTier\":null, got %s", rawTurns[0])
	}
	if !strings.Contains(rawTurns[1], `"serviceTier":null`) {
		t.Fatalf("expected turn 2 (unsupported model) to send \"serviceTier\":null, got %s", rawTurns[1])
	}
	if !strings.Contains(rawTurns[2], `"serviceTier":"fast"`) {
		t.Fatalf("expected turn 3 (supported model with preserved Fast ON) to send \"serviceTier\":\"fast\", got %s", rawTurns[2])
	}
}
