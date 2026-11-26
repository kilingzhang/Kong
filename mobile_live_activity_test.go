//go:build !ios && !android

package main

import (
	"context"
	"iter"
	"strings"
	"sync"
	"testing"

	"kong/internal/agentsvc"
	"kong/internal/kongd"
	"kong/internal/liveactivity"
)

type fakeLiveActivityService struct {
	mu      sync.Mutex
	updates []liveactivity.Snapshot
	ends    int
	closed  bool
	tokenCh chan liveactivity.PushTokenEvent
}

func (f *fakeLiveActivityService) Supported() bool { return true }
func (f *fakeLiveActivityService) Update(s liveactivity.Snapshot) error {
	f.mu.Lock()
	f.updates = append(f.updates, s)
	f.mu.Unlock()
	return nil
}
func (f *fakeLiveActivityService) End() error {
	f.mu.Lock()
	f.ends++
	f.mu.Unlock()
	return nil
}
func (f *fakeLiveActivityService) WatchPushTokens(ctx context.Context) iter.Seq2[liveactivity.PushTokenEvent, error] {
	return func(yield func(liveactivity.PushTokenEvent, error) bool) {
		if f.tokenCh == nil {
			<-ctx.Done()
			return
		}
		for {
			select {
			case <-ctx.Done():
				return
			case ev, ok := <-f.tokenCh:
				if !ok {
					return
				}
				if !yield(ev, nil) {
					return
				}
			}
		}
	}
}
func (f *fakeLiveActivityService) Close() error {
	f.mu.Lock()
	f.closed = true
	f.mu.Unlock()
	return nil
}

func TestMobileLiveActivityPriorityDirtyCheckAndSessionDeepLink(t *testing.T) {
	a, svc, proj, sess1, blk, _ := newMobileAdaptiveTestApp(t, false)
	sess2, snap, err := svc.CreateSession(proj.ID, "Deploy release", "", "")
	if err != nil {
		t.Fatalf("create second session: %v", err)
	}

	fake := &fakeLiveActivityService{}
	a.mobileLiveActivity.backend = fake

	// 1. Running session starts Live Activity with deep link.
	for i := range snap.Sessions {
		if snap.Sessions[i].ID == sess1.ID {
			snap.Sessions[i].Status = "running"
		}
	}
	a.applyAgentIndex(snap)

	fake.mu.Lock()
	if len(fake.updates) != 1 {
		t.Fatalf("expected 1 Live Activity update for running session, got %d", len(fake.updates))
	}
	u1 := fake.updates[0]
	fake.mu.Unlock()
	if u1.Phase != "running" || u1.ActiveCount != 1 || u1.SessionID != sess1.ID || u1.DeepLink != "kong://session/"+sess1.ID {
		t.Fatalf("unexpected running snapshot: %+v", u1)
	}

	// 2. Dirty-check: redundant sync with identical visible state emits 0 extra updates.
	a.syncMobileLiveActivity()
	fake.mu.Lock()
	if len(fake.updates) != 1 {
		t.Fatalf("expected dirty-check to skip redundant Live Activity update, got %d", len(fake.updates))
	}
	fake.mu.Unlock()

	// 3. Approval needed on sess2 preempts running sess1 (highest priority).
	sv2 := a.agent.ensureSessionView(sess2.ID)
	sv2.pendingRequests = []agentsvc.PendingRequest{{ID: "req-1", Kind: "command_approval"}}
	a.syncMobileLiveActivity()

	fake.mu.Lock()
	if len(fake.updates) != 2 {
		t.Fatalf("expected 2nd Live Activity update for approval priority, got %d", len(fake.updates))
	}
	u2 := fake.updates[1]
	fake.mu.Unlock()
	if u2.Phase != "waiting_for_approval" || u2.SessionID != sess2.ID || u2.AttentionCount != 1 {
		t.Fatalf("expected approval request on sess2 to preempt running sess1, got %+v", u2)
	}
	if len(u2.Rows) != 2 || u2.Rows[0].SessionID != sess2.ID || u2.Rows[1].SessionID != sess1.ID {
		t.Fatalf("expected prioritized multi-agent Rows [sess2, sess1], got %+v", u2.Rows)
	}
	if u2.HeaderTitle == "" || u2.AttentionLabel == "" || u2.CompactLabel == "" || u2.StaleLabel == "" || u2.DoneLabel == "" {
		t.Fatalf("expected all localized Live Activity copy labels populated, got %+v", u2)
	}
	if u2.Rows[0].StatusLabel == "" || u2.Rows[0].DeepLink != "kong://session/"+sess2.ID {
		t.Fatalf("expected row 0 status & deep link populated, got %+v", u2.Rows[0])
	}

	// 4. Clearing active work & approvals transitions cleanly to completed then idle -> End().
	sv2.pendingRequests = nil
	for i := range snap.Sessions {
		snap.Sessions[i].Status = "idle"
	}
	a.applyAgentIndex(snap)
	fake.mu.Lock()
	if len(fake.updates) != 3 || fake.updates[2].Phase != "completed" {
		t.Fatalf("expected completed transition after work finished, got %+v", fake.updates)
	}
	fake.mu.Unlock()

	// Next sync when already completed with no active work transitions to idle -> End().
	a.syncMobileLiveActivity()
	fake.mu.Lock()
	if fake.ends != 1 {
		t.Fatalf("expected End() called once when returning to idle, got %d", fake.ends)
	}
	fake.mu.Unlock()

	// 4b. Direct SSE status transition via setAgentSessionStatus pushes immediately without waiting for index refresh.
	a.setAgentSessionStatus(sess1.ID, "running", "")
	fake.mu.Lock()
	if len(fake.updates) != 4 || fake.updates[3].Phase != "running" || fake.updates[3].SessionID != sess1.ID {
		t.Fatalf("expected setAgentSessionStatus to push Live Activity immediately, got %+v", fake.updates)
	}
	fake.mu.Unlock()
	a.setAgentSessionStatus(sess1.ID, "idle", "")

	// 5. Deep link routing: kong://session/<sess2.ID> exits session list and opens sess2.
	a.phoneOnSessionList = true
	a.handleOpenURL("kong://session/" + sess2.ID)
	if a.phoneOnSessionList {
		t.Fatal("expected kong://session deep link to enter phone Thread view")
	}
	if blk.SessionID != sess2.ID {
		t.Fatalf("expected active pane bound to %q via deep link, got %q", sess2.ID, blk.SessionID)
	}

	// 6. Cold-start deep link for an arriving session flushes automatically when index loads.
	sess3, snap3, err := svc.CreateSession(proj.ID, "Cold start target", "", "")
	if err != nil {
		t.Fatalf("create third session: %v", err)
	}
	a.phoneOnSessionList = true
	a.handleOpenURL("kong://session/" + sess3.ID)
	if blk.SessionID == sess3.ID {
		t.Fatal("expected unknown session deep link queued until index arrives")
	}
	a.applyAgentIndex(snap3)
	if a.phoneOnSessionList || blk.SessionID != sess3.ID {
		t.Fatalf("expected queued cold-start deep link to open %q on index load, got session=%q onList=%v", sess3.ID, blk.SessionID, a.phoneOnSessionList)
	}

	// 7. Push token sync to connected remote kongd hosts (start + update + dirty-check + unregister).
	var (
		regMu   sync.Mutex
		regLog  []kongd.LiveActivityRegisterInput
		unregCt int
	)
	a.agent.stateDir = t.TempDir()
	a.gw.mu.Lock()
	if a.gw.nodes == nil {
		a.gw.nodes = make(map[string]*meshNodeState)
	}
	a.gw.nodes["mac-studio"] = &meshNodeState{serverConnState: serverConnState{connected: true}}
	a.gw.mu.Unlock()
	a.mobileLiveActivity.testRegisterHook = func(sid string, in kongd.LiveActivityRegisterInput) error {
		regMu.Lock()
		regLog = append(regLog, in)
		regMu.Unlock()
		return nil
	}
	a.mobileLiveActivity.testUnregisterHook = func(sid string, in kongd.LiveActivityUnregisterInput) error {
		regMu.Lock()
		unregCt++
		regMu.Unlock()
		return nil
	}

	startTok := strings.Repeat("aa", 32)
	updTok := strings.Repeat("bb", 32)
	a.handleMobileLiveActivityPushTokenEvent(liveactivity.PushTokenEvent{
		Kind:        "start",
		TokenHex:    startTok,
		Environment: "production",
		Active:      true,
	})
	a.syncLiveActivityTokensToServer("mac-studio") // identical signature -> dirty-checked (0 extra calls)
	a.handleMobileLiveActivityPushTokenEvent(liveactivity.PushTokenEvent{
		Kind:        "update",
		ActivityID:  "act-99",
		TokenHex:    updTok,
		Environment: "production",
		Active:      true,
	})

	// Connecting a 2nd remote host flips MultiHost from false -> true and re-syncs all hosts.
	a.gw.mu.Lock()
	a.gw.nodes["linux-box"] = &meshNodeState{serverConnState: serverConnState{connected: true}}
	a.gw.mu.Unlock()
	a.syncLiveActivityTokensToAllServers()

	a.handleMobileLiveActivityPushTokenEvent(liveactivity.PushTokenEvent{
		Kind:        "update",
		ActivityID:  "act-99",
		TokenHex:    "",
		Environment: "production",
		Active:      false,
	})

	regMu.Lock()
	if len(regLog) != 4 {
		regMu.Unlock()
		t.Fatalf("expected 4 dirty-checked LiveActivityRegister calls (start, start+update, then multi-host sync to both hosts), got %d", len(regLog))
	}
	if regLog[0].PushToStartToken != startTok || regLog[0].PushToken != "" || regLog[0].MultiHost || regLog[0].ServerID != "mac-studio" {
		regMu.Unlock()
		t.Fatalf("unexpected 1st register payload: %+v", regLog[0])
	}
	if regLog[1].PushToStartToken != startTok || regLog[1].PushToken != updTok || regLog[1].ActivityID != "act-99" || regLog[1].MultiHost {
		regMu.Unlock()
		t.Fatalf("unexpected 2nd register payload: %+v", regLog[1])
	}
	if !regLog[2].MultiHost || !regLog[3].MultiHost {
		regMu.Unlock()
		t.Fatalf("expected MultiHost=true once 2nd remote host connected, got %+v %+v", regLog[2], regLog[3])
	}
	if unregCt != 2 {
		regMu.Unlock()
		t.Fatalf("expected 2 unregister calls (one per connected host) when activity ended, got %d", unregCt)
	}
	regMu.Unlock()

	// 8. Foreground refresh forces an ActivityKit snapshot sync even when visible state matches lastSnap.
	a.setAgentSessionStatus(sess1.ID, "running", "")
	fake.mu.Lock()
	updatesBeforeForeground := len(fake.updates)
	fake.mu.Unlock()
	a.refreshMobileLiveActivityOnForeground()
	fake.mu.Lock()
	updatesAfterForeground := len(fake.updates)
	fake.mu.Unlock()
	if updatesAfterForeground != updatesBeforeForeground+1 {
		t.Fatalf("expected refreshMobileLiveActivityOnForeground to force a fresh ActivityKit sync, before=%d after=%d", updatesBeforeForeground, updatesAfterForeground)
	}

	// 9. Both server-qualified escaped and unqualified remote session deep links resolve to @host/sess ID.
	remoteID := "@host:mac-b/sess-remote-42"
	a.agent.index.Sessions = append(a.agent.index.Sessions, agentsvc.Session{
		ID:        remoteID,
		ProjectID: proj.ID,
		Title:     "Remote Task",
		Status:    "running",
	})
	a.agent.sessionIdxByID = nil
	a.phoneOnSessionList = true
	a.handleOpenURL("kong://session/@host:mac-b%2Fsess-remote-42")
	if a.phoneOnSessionList || blk.SessionID != remoteID {
		t.Fatalf("expected escaped qualified remote deep link to resolve to %q, got session=%q onList=%v", remoteID, blk.SessionID, a.phoneOnSessionList)
	}
	blk.SessionID = ""
	a.phoneOnSessionList = true
	a.handleOpenURL("kong://session/sess-remote-42")
	if a.phoneOnSessionList || blk.SessionID != remoteID {
		t.Fatalf("expected unqualified remote deep link to resolve to %q, got session=%q onList=%v", remoteID, blk.SessionID, a.phoneOnSessionList)
	}
}

func TestMobileLiveActivityRegistersIngressGatewayAndPeers(t *testing.T) {
	a, _, _, _, _, _ := newMobileAdaptiveTestApp(t, false)
	a.agent.stateDir = t.TempDir()
	a.server.connected = true
	a.server.status.HostID = "host-mac-ingress"
	a.server.status.HostLabel = "Mac Studio"
	a.gw.mu.Lock()
	a.gw.activeGatewayLabel = "Mac Studio"
	a.gw.nodes = map[string]*meshNodeState{
		"self": {
			Summary: kongd.MeshNodeSummary{
				ID:        "self",
				HostID:    "host-mac-ingress",
				Label:     "Mac Studio",
				IsIngress: true,
				Online:    true,
			},
			inMesh: true,
		},
	}
	a.gw.mu.Unlock()

	type regCall struct {
		sid string
		in  kongd.LiveActivityRegisterInput
	}
	var (
		mu      sync.Mutex
		regs    []regCall
		unregs  []string
	)
	a.mobileLiveActivity.testRegisterHook = func(sid string, in kongd.LiveActivityRegisterInput) error {
		mu.Lock()
		regs = append(regs, regCall{sid: sid, in: in})
		mu.Unlock()
		return nil
	}
	a.mobileLiveActivity.testUnregisterHook = func(sid string, _ kongd.LiveActivityUnregisterInput) error {
		mu.Lock()
		unregs = append(unregs, sid)
		mu.Unlock()
		return nil
	}

	startTok := strings.Repeat("cc", 32)
	a.handleMobileLiveActivityPushTokenEvent(liveactivity.PushTokenEvent{
		Kind:        "start",
		TokenHex:    startTok,
		Environment: "production",
		Active:      true,
	})

	mu.Lock()
	if len(regs) != 1 {
		mu.Unlock()
		t.Fatalf("expected single mobile ingress gateway to receive registration, got %d (%+v)", len(regs), regs)
	}
	if regs[0].sid != localServerID || regs[0].in.ServerID != "" || regs[0].in.HostLabel != "Mac Studio" || regs[0].in.MultiHost {
		mu.Unlock()
		t.Fatalf("unexpected ingress register payload: %+v", regs[0])
	}
	mu.Unlock()

	// Switching ingress gateway to a different host with the exact same label must still register.
	a.server.status.HostID = "host-mac-ingress-2"
	a.syncLiveActivityTokensToAllServers()
	mu.Lock()
	if len(regs) != 2 {
		mu.Unlock()
		t.Fatalf("expected switched ingress host (same label, new HostID) to register, got %d (%+v)", len(regs), regs)
	}
	mu.Unlock()

	// Adding an online peer flips MultiHost=true and registers both ingress and peer.
	a.gw.mu.Lock()
	a.gw.nodes["peer-linux"] = &meshNodeState{
		Summary:         kongd.MeshNodeSummary{ID: "peer-linux", HostID: "host-linux", Label: "Linux Box", Online: true},
		inMesh:          true,
		serverConnState: serverConnState{connected: true},
	}
	a.gw.mu.Unlock()
	a.syncLiveActivityTokensToAllServers()

	mu.Lock()
	if len(regs) != 4 {
		mu.Unlock()
		t.Fatalf("expected ingress re-sync + peer registration (4 total), got %d (%+v)", len(regs), regs)
	}
	if !regs[2].in.MultiHost || !regs[3].in.MultiHost {
		mu.Unlock()
		t.Fatalf("expected MultiHost=true for both ingress and peer, got %+v", regs[2:])
	}
	mu.Unlock()

	// Ending the Live Activity unregisters both ingress and peer.
	a.handleMobileLiveActivityPushTokenEvent(liveactivity.PushTokenEvent{
		Kind:        "update",
		ActivityID:  "act-ingress",
		TokenHex:    "",
		Environment: "production",
		Active:      false,
	})
	mu.Lock()
	if len(unregs) != 2 {
		mu.Unlock()
		t.Fatalf("expected 2 unregister calls (ingress + peer), got %v", unregs)
	}
	mu.Unlock()

	// Desktop client must skip its own local machine node.
	desktopApp, _, _, _, _, _ := newMobileAdaptiveTestApp(t, true)
	desktopApp.server.connected = true
	if got := desktopApp.liveActivityTargetServers(true); len(got) != 0 {
		t.Fatalf("expected desktop client to exclude its own local machine, got %v", got)
	}
}
