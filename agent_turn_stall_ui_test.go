package main

import (
	chat "kong/internal/ui/chat"
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestAgentTurnStallBannerBadgeAndExtendRPC(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.chatCtrl().State.SidebarShelves.WorkingExpanded = true
	gw := a.setTestAgentService(h.svc)
	origFallback := gw.fallback

	extendCh := make(chan string, 4)
	gw.fallback = func(ctx context.Context, target, method string, params json.RawMessage) (any, error) {
		if method == "agent.turn.extend_stall" {
			extendCh <- string(params)
		}
		return origFallback(ctx, target, method, params)
	}

	proj, _, err := h.svc.AddProject("stall-ui-repo", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Stall UI Session", "", "")
	if err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	turnStartMs := now.Add(-6 * time.Minute).UnixMilli()
	stallState := &agentproto.SessionStallState{
		Kind:        agentproto.StallKindSingleCoreSpin,
		SinceMs:     now.Add(-5*time.Minute - 5*time.Second).UnixMilli(),
		WarnedAtMs:  now.UnixMilli(),
		ProcessName: "python3",
		ProcessPID:  97228,
		CPUPercent:  100,
		Command:     "python3 parse.py",
	}
	for i := range snap.Sessions {
		if snap.Sessions[i].ID == sess.ID {
			snap.Sessions[i].Status = "running"
			snap.Sessions[i].TurnStartedAt = &turnStartMs
			snap.Sessions[i].TurnStall = stallState
		}
	}

	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	a.chatCtrl().ApplyAgentIndex(snap)
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Status = "running"
	sv.ActiveTurnID = "t-stall-1"
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u-1", TurnID: "t-stall-1", Kind: "user", Text: "run parser", Status: "completed", Completed: true},
		{ID: "cmd-1", TurnID: "t-stall-1", Kind: "command", Command: "python3 parse.py", Status: "running"},
	}
	a.invalidateAllWindows()
	tt.Frame()

	working, _, _, _, anyRunning := a.agentSidebarShelfBuckets()
	if !anyRunning || len(working) != 1 || working[0].ID != sess.ID {
		t.Fatalf("expected stalled active turn in Working shelf, got working=%+v anyRunning=%v", working, anyRunning)
	}
	if !tt.HasText("python3 (PID 97228) stuck at 100% CPU with no output for 5m") {
		t.Fatalf("expected single-core spin warning banner, texts=%v", tt.Texts())
	}
	if !tt.HasText("Stalled") {
		t.Fatalf("expected sidebar Stalled badge, texts=%v", tt.Texts())
	}
	if tt.HasText("Waiting") {
		t.Fatalf("did not expect Waiting badge for in-turn stall, texts=%v", tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, "Stop"); !ok {
		t.Fatalf("expected Stop button on turn stall banner, texts=%v", tt.Texts())
	}

	click(t, tt, "Keep waiting (+30m)")
	select {
	case rawParams := <-extendCh:
		var got struct {
			SessionID       string `json:"session_id"`
			DurationSeconds int    `json:"duration_seconds"`
		}
		if err := json.Unmarshal([]byte(rawParams), &got); err != nil {
			t.Fatalf("unmarshal extend_stall params: %v", err)
		}
		if got.SessionID != sess.ID || got.DurationSeconds != 1800 {
			t.Fatalf("unexpected extend_stall params: %+v", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for agent.turn.extend_stall RPC")
	}

	// Clearing TurnStall removes the banner and restores normal running status.
	for i := range snap.Sessions {
		if snap.Sessions[i].ID == sess.ID {
			snap.Sessions[i].TurnStall = nil
		}
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	a.invalidateAllWindows()
	tt.Frame()
	if tt.HasText("Keep waiting (+30m)") || tt.HasText("Stalled") {
		t.Fatalf("expected stall banner and badge cleared when TurnStall=nil, texts=%v", tt.Texts())
	}

	// Detached stalled background banner preserves Waiting copy while also offering Keep waiting (+30m).
	for i := range snap.Sessions {
		if snap.Sessions[i].ID == sess.ID {
			snap.Sessions[i].Status = "idle"
			snap.Sessions[i].BackgroundTaskCount = 1
			snap.Sessions[i].BackgroundTaskStalledSinceMs = now.Add(-10*time.Minute - 5*time.Second).UnixMilli()
		}
	}
	sv.Status = "idle"
	sv.ActiveTurnID = ""
	a.chatCtrl().ApplyAgentIndex(snap)
	a.invalidateAllWindows()
	tt.Frame()
	if !tt.HasText("1 background task · No output for 10m") || !tt.HasText("Waiting") {
		t.Fatalf("expected stalled detached background banner and Waiting badge, texts=%v", tt.Texts())
	}
	click(t, tt, "Keep waiting (+30m)")
	select {
	case <-extendCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for extend_stall RPC from stalled background banner")
	}
}

func TestAgentTurnStallReconcileSignatureAndFormatting(t *testing.T) {
	a := newApp()
	sessID := "s-reconcile-stall"
	a.chatCtrl().State.Index = agentproto.IndexSnapshot{
		Sessions: []agentproto.Session{{
			ID:        sessID,
			ProjectID: "p-1",
			Status:    "running",
		}},
	}
	sigEmpty := a.sidebarUI().BucketsSignature()

	st1 := &agentproto.SessionStallState{
		Kind:        agentproto.StallKindIdleProcess,
		SinceMs:     1000,
		ProcessName: "node",
		ProcessPID:  4242,
		CPUPercent:  0,
	}
	auth := agentproto.Session{ID: sessID, Status: "running", TurnStall: st1}
	if !a.chatCtrl().ReconcileAgentSessionRuntimeStatus(sessID, auth) {
		t.Fatal("expected reconcile to report dirty when TurnStall is set")
	}
	if cur, ok := a.chatCtrl().AgentFindSession(sessID); !ok || cur.TurnStall == nil || cur.TurnStall == st1 || *cur.TurnStall != *st1 {
		t.Fatalf("expected cloned TurnStall on session, got %+v", cur.TurnStall)
	}
	if a.chatCtrl().ReconcileAgentSessionRuntimeStatus(sessID, auth) {
		t.Fatal("expected identical TurnStall reconcile to report unchanged")
	}
	sigWarned := a.sidebarUI().BucketsSignature()
	if sigWarned == sigEmpty {
		t.Fatal("expected sidebarBucketsSignature to change when TurnStall appears")
	}

	st2 := *st1
	st2.CPUPercent = 95
	auth.TurnStall = &st2
	if !a.chatCtrl().ReconcileAgentSessionRuntimeStatus(sessID, auth) {
		t.Fatal("expected CPU bucket change to mark reconcile dirty")
	}
	if sigUpdated := a.sidebarUI().BucketsSignature(); sigUpdated == sigWarned {
		t.Fatal("expected sidebarBucketsSignature to change when TurnStall CPU changes")
	}

	auth.TurnStall = nil
	if !a.chatCtrl().ReconcileAgentSessionRuntimeStatus(sessID, auth) {
		t.Fatal("expected clearing TurnStall to mark reconcile dirty")
	}
	if cur, _ := a.chatCtrl().AgentFindSession(sessID); cur.TurnStall != nil {
		t.Fatalf("expected TurnStall cleared, got %+v", cur.TurnStall)
	}

	a.prefs.Interface.Language = "en"
	tx := a.msg()
	now := time.UnixMilli(st1.SinceMs).Add(8*time.Minute + 5*time.Second)
	if got := chat.FormatAgentTurnStallText(tx, now, &agentproto.SessionStallState{
		Kind:        agentproto.StallKindIdleProcess,
		SinceMs:     st1.SinceMs,
		ProcessName: "node",
		ProcessPID:  4242,
	}); got != "node (PID 4242) idle with no output for 8m" {
		t.Fatalf("idle text = %q", got)
	}
	if got := chat.FormatAgentTurnStallText(tx, now, &agentproto.SessionStallState{
		Kind:    agentproto.StallKindChannelSilent,
		SinceMs: st1.SinceMs,
	}); got != "No response from agent for 8m" {
		t.Fatalf("channel silent text = %q", got)
	}
	if got := chat.FormatAgentTurnStallText(tx, now, &agentproto.SessionStallState{
		Kind:    agentproto.StallKindSilentOutput,
		SinceMs: st1.SinceMs,
		Command: "cargo test",
	}); got != "No output for 8m · cargo test" {
		t.Fatalf("silent output cmd text = %q", got)
	}
}
